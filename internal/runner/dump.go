package runner

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"

	"server-backup/internal/docker"
	"server-backup/internal/plan"
)

// artifact is a dump or snapshot file written by a step.
type artifact struct {
	path   string
	size   uint64
	sha256 string
	step   int // index of the step that wrote it
}

type dumpCommand struct {
	argv, env []string
	marker    string // text that ends a complete dump
}

func firstEnv(c docker.Container, def string, keys ...string) string {
	for _, k := range keys {
		if v := c.Env[k]; v != "" {
			return v
		}
	}
	return def
}

// credentialVars are the container variables database credentials are read
// from. Each may instead name a file through its _FILE variant (Docker
// secrets), as the official images allow.
var credentialVars = []string{
	"POSTGRES_USER", "POSTGRES_PASSWORD",
	"MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD",
	"MARIADB_USER", "MYSQL_USER", "MARIADB_PASSWORD", "MYSQL_PASSWORD",
}

// maxSecret bounds a credential read from a file.
const maxSecret = 4 << 10

// withSecrets returns c with each credential that is given only as a _FILE
// variable read from that file inside the container.
func (e *Engine) withSecrets(ctx context.Context, c docker.Container) (docker.Container, error) {
	env := make(map[string]string, len(c.Env))
	for k, v := range c.Env {
		env[k] = v
	}
	for _, k := range credentialVars {
		file := env[k+"_FILE"]
		if env[k] != "" || file == "" {
			continue
		}
		var out limitedBuffer
		out.max = maxSecret
		if err := e.docker.Exec(ctx, c.ID, []string{"cat", "--", file}, nil, &out); err != nil {
			return c, fmt.Errorf("cannot read %s_FILE (%s) in the database container: %w", k, file, err)
		}
		if out.over {
			return c, fmt.Errorf("%s_FILE (%s) in the database container is too long for a credential", k, file)
		}
		// As the images' entrypoints read it: trailing newlines removed.
		env[k] = strings.TrimRight(out.String(), "\r\n")
	}
	c.Env = env
	return c, nil
}

// limitedBuffer keeps up to max bytes and notes whether more were written.
type limitedBuffer struct {
	buf  []byte
	max  int
	over bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(b.buf)+len(p) > b.max {
		b.over = true
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *limitedBuffer) String() string { return string(b.buf) }

// dumpFor builds the fixed argument list for a database step. Credentials come
// from the database container's own environment, never from the plan.
func (e *Engine) dumpFor(ctx context.Context, s plan.Step, c docker.Container) (dumpCommand, error) {
	c, err := e.withSecrets(ctx, c)
	if err != nil {
		return dumpCommand{}, err
	}
	if s.Type == plan.TypePostgresDump {
		user := firstEnv(c, "postgres", "POSTGRES_USER")
		d := dumpCommand{
			argv:   []string{"pg_dump", "--username=" + user, "--no-password", "--clean", "--if-exists", "--dbname=" + s.Database},
			marker: dumpMarker(s.Type),
		}
		if pw := c.Env["POSTGRES_PASSWORD"]; pw != "" {
			d.env = []string{"PGPASSWORD=" + pw}
		}
		return d, nil
	}
	user, pw := "root", firstEnv(c, "", "MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD")
	if pw == "" {
		user = firstEnv(c, "root", "MARIADB_USER", "MYSQL_USER")
		pw = firstEnv(c, "", "MARIADB_PASSWORD", "MYSQL_PASSWORD")
	}
	tool := "mariadb-dump"
	if err := e.docker.Exec(ctx, c.ID, []string{tool, "--version"}, nil, io.Discard); err != nil {
		tool = "mysqldump"
	}
	argv := []string{tool, "--user=" + user, "--single-transaction", "--routines", "--triggers", "--events"}
	if user != "root" {
		argv = append(argv, "--no-tablespaces")
	}
	d := dumpCommand{argv: append(argv, "--databases", s.Database), marker: dumpMarker(s.Type)}
	if pw != "" {
		d.env = []string{"MYSQL_PWD=" + pw}
	}
	return d, nil
}

func (e *Engine) runningContainer(ctx context.Context, name string) (docker.Container, error) {
	c, err := e.docker.Inspect(ctx, name)
	if errors.Is(err, docker.ErrNotFound) {
		return c, fmt.Errorf("container %q does not exist", name)
	}
	if err == nil && !c.Running {
		err = fmt.Errorf("container %q is not running", name)
	}
	return c, err
}

// newArtifact writes a new, uniquely named file in dir through produce, which
// receives a temporary path. Existing files are never replaced.
func newArtifact(ctx context.Context, dir, base, ext string, produce func(tmp string) error) (artifact, error) {
	var a artifact
	stamp := time.Now().Format("20060102-150405")
	name := base + "-" + stamp
	for i := 2; ; i++ {
		taken, err := anyExists(filepath.Join(dir, name+ext), filepath.Join(dir, name+ext+".sha256"))
		if err != nil {
			return a, err
		}
		if !taken {
			break
		}
		name = base + "-" + stamp + "-" + strconv.Itoa(i)
	}
	final := filepath.Join(dir, name+ext)
	tmp := final + ".part"
	if _, err := os.Lstat(tmp); !errors.Is(err, fs.ErrNotExist) {
		return a, fmt.Errorf("unfinished file %s is in the way", filepath.Base(tmp))
	}
	// tmp is ours: it did not exist a moment ago, so removing it is safe.
	defer os.Remove(tmp)
	if err := produce(tmp); err != nil {
		return a, err
	}
	sum, size, err := hashFile(ctx, tmp, false)
	if err != nil {
		return a, err
	}
	// The checksum is complete and in place before the dump gets its name, so no
	// dump is ever without one. A checksum left alone by a crash is harmless.
	if err := writeChecksum(final+".sha256", sum, filepath.Base(final)); err != nil {
		return a, err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(final + ".sha256")
		return a, err
	}
	return artifact{path: final, size: size, sha256: sum}, nil
}

func anyExists(paths ...string) (bool, error) {
	for _, p := range paths {
		_, err := os.Lstat(p)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// writeChecksum creates the checksum file at path, complete or not at all.
func writeChecksum(path, sum, name string) error {
	tmp := path + ".part"
	f, err := createNew(tmp)
	if err != nil {
		return err
	}
	// createNew made tmp, so removing it is safe.
	defer os.Remove(tmp)
	_, err = fmt.Fprintf(f, "%s  %s\n", sum, name)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// reportUnfinished mentions what interrupted dumps left behind. Nothing but old
// dumps is ever deleted, so the files are only named.
func reportUnfinished(dir, base, ext string, logf func(string, ...any)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	pattern := artifactPattern(base, ext)
	for _, x := range entries {
		name, unfinished := strings.CutSuffix(x.Name(), ".part")
		if unfinished && pattern.MatchString(strings.TrimSuffix(name, ".sha256")) {
			logf("%s is left over from an interrupted dump; it is not a backup and can be deleted by hand", x.Name())
		}
	}
}

type tailWriter struct{ buf []byte }

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-4096:]...)
	}
	return len(p), nil
}

type counter struct {
	n  uint64
	fn func(uint64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += uint64(len(p))
	c.fn(c.n)
	return len(p), nil
}

func (e *Engine) databaseDump(ctx context.Context, s plan.Step, dir string, progress func(uint64)) (artifact, error) {
	cmd, run, err := e.dumpSource(ctx, s)
	if err != nil {
		return artifact{}, err
	}
	return newArtifact(ctx, dir, s.Database, ".sql.gz", func(tmp string) error {
		f, err := createNew(tmp)
		if err != nil {
			return err
		}
		defer f.Close()
		zw := gzip.NewWriter(io.MultiWriter(f, &counter{fn: progress}))
		end := &tailWriter{}
		if err := run(ctx, cmd.argv, cmd.env, io.MultiWriter(zw, end)); err != nil {
			return err
		}
		if !strings.Contains(string(end.buf), cmd.marker) {
			return errors.New("the database dump is incomplete")
		}
		if err := zw.Close(); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		return f.Close()
	})
}

func sqliteURI(path, query string) string {
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String()
}

type backuper interface {
	NewBackup(string) (*sqlite.Backup, error)
}

const (
	sqliteStepPages   = 1000
	sqliteMaxRestarts = 3
)

// sqliteSnapshot copies a live SQLite database consistently with SQLite's
// online backup API.
func sqliteSnapshot(ctx context.Context, source, dir string, progress func(uint64)) (artifact, error) {
	base, ext := plan.SQLiteName(source)
	return newArtifact(ctx, dir, base, ext, func(tmp string) error {
		f, err := createNew(tmp)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		db, err := sql.Open("sqlite", sqliteURI(source, "mode=ro&_pragma=busy_timeout(10000)"))
		if err != nil {
			return err
		}
		defer db.Close()
		conn, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		var pageSize uint64
		if err := conn.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
			return fmt.Errorf("cannot read %s: %w", source, err)
		}
		err = conn.Raw(func(dc any) error {
			b, ok := dc.(backuper)
			if !ok {
				return errors.New("SQLite driver has no backup API")
			}
			bk, err := b.NewBackup(sqliteURI(tmp, ""))
			if err != nil {
				return err
			}
			// A write by another connection between steps restarts the copy.
			// After a few restarts the rest is copied in one step, which holds
			// a read transaction until it is done and so always finishes.
			var copied, restarts int
			for more := true; more; {
				if err := ctx.Err(); err != nil {
					_ = bk.Finish()
					return err
				}
				n := int32(sqliteStepPages)
				if restarts >= sqliteMaxRestarts {
					n = -1
				}
				if more, err = bk.Step(n); err != nil {
					_ = bk.Finish()
					return err
				}
				done := bk.PageCount() - bk.Remaining()
				if more && done <= copied {
					restarts++
				}
				copied = done
				progress(uint64(done) * pageSize)
			}
			return bk.Finish()
		})
		if err != nil {
			return fmt.Errorf("cannot snapshot %s: %w", source, err)
		}
		return checkSQLite(ctx, tmp)
	})
}

func checkSQLite(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", sqliteURI(path, "mode=ro&immutable=1"))
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("the snapshot is damaged: %s", result)
	}
	return nil
}

var _ driver.Driver = (*sqlite.Driver)(nil)

func hexSum(sum []byte) string { return hex.EncodeToString(sum) }

var newHash = sha256.New

// artifactPattern matches the file names of one database's dumps.
func artifactPattern(base, ext string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(base) + `-([0-9]{8}-[0-9]{6})(?:-([0-9]+))?` + regexp.QuoteMeta(ext) + "$")
}

// newestArtifact returns the latest dump in dir, if any. Names carry the time
// they were made: base-YYYYMMDD-HHMMSS[-n]ext.
func newestArtifact(dir, base, ext string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	name := artifactPattern(base, ext)
	var best, bestKey string
	for _, x := range entries {
		if m := name.FindStringSubmatch(x.Name()); m != nil {
			n, _ := strconv.Atoi(m[2])
			if key := fmt.Sprintf("%s-%06d", m[1], n); key > bestKey {
				best, bestKey = filepath.Join(dir, x.Name()), key
			}
		}
	}
	return best, best != ""
}

// previousArtifact returns the size of the newest earlier dump in dir.
func previousArtifact(dir, base, ext string) (uint64, bool) {
	file, ok := newestArtifact(dir, base, ext)
	if !ok {
		return 0, false
	}
	info, err := os.Lstat(file)
	if err != nil {
		return 0, false
	}
	return uint64(info.Size()), true
}
