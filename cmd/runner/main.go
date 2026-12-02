// Command runner is the privileged backup helper. It serves a typed API on a
// Unix socket and has no network listener.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runner"
	"server-backup/internal/version"
)

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// owners reads an extra user id allowed to own custom step types.
func owners(uid string) []int {
	if uid == "" {
		return nil
	}
	n, err := strconv.Atoi(uid)
	if err != nil {
		log.Fatalf("invalid STEP_TYPES_OWNER %q", uid)
	}
	return []int{n}
}

// groupID reads a group as a number or, for the native packages, a name.
func groupID(group string) (int, error) {
	if n, err := strconv.Atoi(group); err == nil {
		return n, nil
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// ownerIDs turns "user:group", by number or name, into "uid:gid". Empty stays
// empty.
func ownerIDs(owner string) (string, error) {
	if owner == "" {
		return "", nil
	}
	name, group, ok := strings.Cut(owner, ":")
	if !ok || name == "" || group == "" {
		return "", fmt.Errorf("%q is not user:group", owner)
	}
	uid, err := strconv.Atoi(name)
	if err != nil {
		u, lerr := user.Lookup(name)
		if lerr != nil {
			return "", lerr
		}
		uid, err = strconv.Atoi(u.Uid)
		if err != nil {
			return "", err
		}
	}
	gid, err := groupID(group)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", uid, gid), nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.Version)
		return
	}
	syscall.Umask(0o022)
	log.Printf("%s runner %s", version.Slug, version.Version)

	var drives drive.Manager
	switch backend := getenv("DRIVE_BACKEND", "udisks"); backend {
	case "fake":
		dir := getenv("FAKE_DRIVES_DIR", "/dev-drives")
		log.Printf("using SIMULATED drives in %s", dir)
		drives = drive.NewFake(dir)
	case "udisks":
		u, err := drive.NewUDisks()
		if err != nil {
			log.Fatal(err)
		}
		drives = u
	default:
		log.Fatalf("unknown DRIVE_BACKEND %q", backend)
	}

	bw, _ := strconv.Atoi(os.Getenv("COPY_BWLIMIT_KBPS"))
	dataDir := getenv("DATA_DIR", plan.DefaultDataDir)
	if err := plan.CheckDataDir(dataDir); err != nil {
		log.Fatalf("DATA_DIR: %v", err)
	}
	sourceDirs, err := plan.ParseSourceDirs(os.Getenv("SOURCE_DIRS"))
	if err != nil {
		log.Fatalf("SOURCE_DIRS: %v", err)
	}
	restoreOwner, err := ownerIDs(os.Getenv("RESTORE_OWNER"))
	if err != nil {
		log.Fatalf("RESTORE_OWNER: %v", err)
	}
	dockerSocket := getenv("DOCKER_SOCKET", "/var/run/docker.sock")
	engine, err := runner.New(runner.Config{
		DockerSocket: dockerSocket,
		DataDir:      dataDir,
		SourceDirs:   sourceDirs,
		ConfigDir:    getenv("CONFIG_DIR", filepath.Join(dataDir, "config")),
		BWLimitKBps:  bw,
		RestoreDir:   os.Getenv("RESTORE_DIR"),
		DumpDir:      os.Getenv("DUMP_DIR"),
		// Custom step types; their scripts run with the runner's rights.
		StepTypesDir:    os.Getenv("STEP_TYPES_DIR"),
		HostServersFile: os.Getenv("DATABASES_FILE"),
		StepTypeOwners:  owners(os.Getenv("STEP_TYPES_OWNER")),
		// Restored files belong to the panel's user, so they can be edited.
		RestoreOwner: restoreOwner,
	}, drives, docker.New(dockerSocket))
	if err != nil {
		log.Fatal(err)
	}

	socket := getenv("RUNNER_SOCKET", "/run/"+version.Slug+"/runner.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		log.Fatal(err)
	}
	// Only the runner's user and the panel's group may connect.
	if gid := os.Getenv("SOCKET_GID"); gid != "" {
		n, err := groupID(gid)
		if err != nil || os.Chown(socket, -1, n) != nil {
			log.Fatalf("cannot give group %q access to the socket", gid)
		}
	}
	if err := os.Chmod(socket, 0o660); err != nil {
		log.Fatal(err)
	}

	engine.Watch()
	engine.Schedule()
	server := &http.Server{Handler: engine.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		<-ctx.Done()
		engine.Shutdown()
		// Let the requests that are still being answered finish.
		wait, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = server.Shutdown(wait)
	}()
	log.Printf("runner listening on %s", socket)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-closed
}
