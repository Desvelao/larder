package runner

// Dumps of database servers that run on the host, reached over their Unix
// socket. The dump tool is the host's own (on PATH), run with a fixed argument
// list, as the server's os_user when one is set.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"server-backup/internal/plan"
)

// hostServers reads the servers file afresh, so edits need no restart.
func (e *Engine) hostServers() (map[string]plan.HostServer, error) {
	return plan.LoadHostServers(e.cfg.HostServersFile)
}

func (e *Engine) hostServer(name string) (plan.HostServer, error) {
	servers, err := e.hostServers()
	if err != nil {
		return plan.HostServer{}, err
	}
	h, ok := servers[name]
	if !ok {
		return h, fmt.Errorf("server %q is not listed in %s", name, e.cfg.HostServersFile)
	}
	return h, nil
}

// HostServer serves validation: the server, without its credentials.
func (v env) HostServer(name string) (plan.HostServer, bool, error) {
	servers, err := v.e.hostServers()
	if err != nil {
		return plan.HostServer{}, false, err
	}
	h, ok := servers[name]
	return h, ok, nil
}

// dumpMarker is the text that ends a complete dump of this step type.
func dumpMarker(typ string) string {
	if typ == plan.TypePostgresDump {
		return "PostgreSQL database dump complete"
	}
	return "Dump completed"
}

// hostDumpFor builds the fixed argument list for a dump of a host server.
func hostDumpFor(h plan.HostServer, s plan.Step, password string, lookPath func(string) (string, error)) (dumpCommand, error) {
	d := dumpCommand{marker: dumpMarker(s.Type)}
	if h.Type == plan.HostPostgres {
		d.argv = append(postgresClient(h, "pg_dump"), "--clean", "--if-exists", "--dbname="+s.Database)
		if password != "" {
			d.env = []string{"PGPASSWORD=" + password}
		}
		return d, nil
	}
	tool := "mariadb-dump"
	if _, err := lookPath(tool); err != nil {
		tool = "mysqldump"
	}
	u := h.User
	if u == "" {
		u = "root"
	}
	d.argv = []string{tool, "--protocol=socket", "--socket=" + h.Socket, "--user=" + u,
		"--single-transaction", "--routines", "--triggers", "--events"}
	if u != "root" {
		d.argv = append(d.argv, "--no-tablespaces")
	}
	d.argv = append(d.argv, "--databases", s.Database)
	if password != "" {
		d.env = []string{"MYSQL_PWD=" + password}
	}
	return d, nil
}

// postgresClient is the start of a Postgres client's argument list.
func postgresClient(h plan.HostServer, tool string) []string {
	argv := []string{tool, "--host=" + h.Socket, "--no-password"}
	if h.User != "" {
		argv = append(argv, "--username="+h.User)
	}
	return argv
}

// credential is who a host client runs as; nil keeps the runner's user.
func credential(name string) (*syscall.Credential, error) {
	if name == "" {
		return nil, nil
	}
	u, err := user.Lookup(name)
	if n, nerr := strconv.ParseUint(name, 10, 32); nerr == nil {
		// A number: the user's own group if it is known here, else the same
		// number, as in a container that has no such user.
		if u, err = user.LookupId(name); err != nil {
			return &syscall.Credential{Uid: uint32(n), Gid: uint32(n), Groups: []uint32{}}, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("os_user %q: %w", name, err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}}, nil
}

// runHost runs a database client on the host and sends its output to stdout.
func (e *Engine) runHost(ctx context.Context, h plan.HostServer, argv, env []string, stdout io.Writer) error {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("%s is not installed on the server: %w", argv[0], err)
	}
	cred, err := credential(h.OSUser)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, path, argv[1:]...)
	// A folder every user may enter, as os_user may not read the runner's.
	cmd.Dir = "/"
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TZ=" + os.Getenv("TZ")}, env...)
	if cred != nil {
		if u, err := user.LookupId(strconv.Itoa(int(cred.Uid))); err == nil {
			cmd.Env = append(cmd.Env, "HOME="+u.HomeDir, "USER="+u.Username)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: cred}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = e.cfg.ScriptGrace
	stderr := &tailWriter{}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start %s: %w", argv[0], err)
	}
	err = cmd.Wait()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		msg := strings.TrimSpace(string(stderr.buf))
		if msg == "" {
			msg = exit.Error()
		}
		return fmt.Errorf("%s failed: %s", argv[0], msg)
	}
	return err
}

// dumpSource prepares a database step's dump: the command and where it runs.
func (e *Engine) dumpSource(ctx context.Context, s plan.Step) (dumpCommand, func(context.Context, []string, []string, io.Writer) error, error) {
	if s.Server != "" {
		h, err := e.hostServer(s.Server)
		if err != nil {
			return dumpCommand{}, nil, err
		}
		pw, err := h.ReadPassword()
		if err != nil {
			return dumpCommand{}, nil, err
		}
		cmd, err := hostDumpFor(h, s, pw, exec.LookPath)
		run := func(ctx context.Context, argv, env []string, w io.Writer) error {
			return e.runHost(ctx, h, argv, env, w)
		}
		return cmd, run, err
	}
	c, err := e.runningContainer(ctx, s.Container)
	if err != nil {
		return dumpCommand{}, nil, err
	}
	cmd, err := e.dumpFor(ctx, s, c)
	run := func(ctx context.Context, argv, env []string, w io.Writer) error {
		return e.docker.Exec(ctx, c.ID, argv, env, w)
	}
	return cmd, run, err
}

// hostDatabaseSize asks a host Postgres server how large a database is.
func (e *Engine) hostDatabaseSize(ctx context.Context, s plan.Step) (uint64, error) {
	h, err := e.hostServer(s.Server)
	if err != nil {
		return 0, err
	}
	pw, err := h.ReadPassword()
	if err != nil {
		return 0, err
	}
	var env []string
	if pw != "" {
		env = []string{"PGPASSWORD=" + pw}
	}
	argv := append(postgresClient(h, "psql"), "--tuples-only", "--no-align", "--dbname="+s.Database,
		"--command=SELECT pg_database_size(current_database())")
	var out strings.Builder
	if err := e.runHost(ctx, h, argv, env, &out); err != nil {
		return 0, err
	}
	return number(strings.TrimSpace(out.String())), nil
}

// checkDumpComplete reads a whole dump and confirms that it ends as a complete
// dump does. It is the restore test of a dump that has no image to load into.
func checkDumpComplete(file, marker string) error {
	zr, err := openGzip(file)
	if err != nil {
		return err
	}
	defer zr.Close()
	tail := &tailWriter{}
	if _, err := io.Copy(tail, bufio.NewReader(zr)); err != nil {
		return fmt.Errorf("%s cannot be decompressed: %w", filepath.Base(file), err)
	}
	if !strings.Contains(string(tail.buf), marker) {
		return fmt.Errorf("%s is incomplete: it does not end like a finished dump", filepath.Base(file))
	}
	return nil
}

// socketPresent reports whether a server's socket is there: for Postgres a
// socket in its folder, for MySQL the socket file itself.
func socketPresent(h plan.HostServer) error {
	if h.Type == plan.HostPostgres {
		found, err := filepath.Glob(filepath.Join(h.Socket, ".s.PGSQL.*[0-9]"))
		if err == nil && len(found) == 0 {
			err = fmt.Errorf("no Postgres socket in %s; is the server running?", h.Socket)
		}
		return err
	}
	info, err := os.Stat(h.Socket)
	switch {
	case err != nil:
		return fmt.Errorf("no socket at %s; is the server running?", h.Socket)
	case info.Mode()&os.ModeSocket == 0:
		return fmt.Errorf("%s is not a socket", h.Socket)
	}
	return nil
}
