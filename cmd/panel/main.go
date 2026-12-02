// Command panel serves the web panel and its REST API.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"server-backup/internal/panel"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/version"
	"server-backup/internal/webui"
)

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// restrict makes sure path, and any side files, are readable only by the panel.
func restrict(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.Version)
		return
	}
	syscall.Umask(0o022)
	root := getenv("DATA_DIR", plan.DefaultDataDir)
	if err := plan.CheckDataDir(root); err != nil {
		log.Fatalf("DATA_DIR: %v", err)
	}
	config := filepath.Join(root, "config")
	dataDir := getenv("PANEL_DATA_DIR", filepath.Join(config, "panel"))
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Fatal(err)
	}
	// The database holds password hashes. SQLite gives its side files the same
	// permissions as the database, so restrict it before opening.
	db := filepath.Join(dataDir, "panel.db")
	if err := restrict(db); err != nil {
		log.Fatal(err)
	}
	store, err := panel.OpenStore(db)
	if err != nil {
		log.Fatalf("cannot open the database: %v", err)
	}
	defer store.Close()

	subnets, err := panel.ParseSubnets(getenv("LAN_SUBNETS", "192.168.0.0/16"))
	if err != nil {
		log.Fatalf("LAN_SUBNETS: %v", err)
	}
	// With an argument, do that instead of serving.
	if args := os.Args[1:]; len(args) > 0 {
		switch {
		case len(args) == 1 && args[0] == "reset-networks":
			if err := store.ResetSubnets(); err != nil {
				log.Fatalf("cannot reset the allowed networks: %v", err)
			}
			log.Printf("the saved networks were removed; the panel now answers %v (LAN_SUBNETS)", subnets)
		case len(args) == 2 && args[0] == "reset-password":
			password, err := store.ResetPassword(args[1])
			if err != nil {
				log.Fatalf("cannot reset the password: %v", err)
			}
			log.Printf("%s is signed out everywhere; sign in with this password and change it under Settings:", args[1])
			fmt.Println(password)
		default:
			log.Fatalf("unknown command %q; use reset-networks, or reset-password <user>", strings.Join(args, " "))
		}
		return
	}
	useTLS := getenv("PANEL_TLS", "on") != "off"
	cfg := panel.Config{
		PlansDir:       getenv("PLANS_DIR", filepath.Join(config, "plans")),
		TemplatesDir:   getenv("TEMPLATES_DIR", filepath.Join(config, "templates")),
		SchedulesDir:   getenv("SCHEDULES_DIR", filepath.Join(config, "schedules")),
		DefaultSubnets: subnets,
		TLS:            useTLS,
		Web:            webui.FS(),
	}
	listen := getenv("PANEL_LISTEN", ":8443")
	server := &http.Server{Addr: listen, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	if useTLS {
		tlsDir := filepath.Join(dataDir, "tls")
		var names []string
		for _, n := range strings.Split(getenv("PANEL_HOSTNAMES", "server.local"), ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		certs, err := panel.NewCertificates(tlsDir, names)
		if err != nil {
			log.Fatalf("TLS: %v", err)
		}
		server.TLSConfig = &tls.Config{GetCertificate: certs.Get, MinVersion: tls.VersionTLS12}
		cfg.CAFile = filepath.Join(tlsDir, "ca.crt")
	}

	app := panel.New(cfg, store, runnerapi.NewClient(getenv("RUNNER_SOCKET", "/run/"+version.Slug+"/runner.sock")))
	server.Handler = app.Handler()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go app.SyncHistory(ctx)
	log.Printf("%s panel %s listening on %s (TLS %v, networks %v)", version.Slug, version.Version, listen, useTLS, subnets)
	run := server.ListenAndServe
	if useTLS {
		run = func() error { return server.ListenAndServeTLS("", "") }
	}
	if err := serve(ctx, server, run); err != nil {
		log.Fatal(err)
	}
}

// shutdownGrace is shorter than the 10 seconds Docker allows by default.
const shutdownGrace = 8 * time.Second

// serve runs the server until ctx ends, and returns once the requests being
// answered then have finished: only after that may the database be closed.
func serve(ctx context.Context, server *http.Server, run func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		wait, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := server.Shutdown(wait); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()
	// run returns as soon as the shutdown begins.
	if err := run(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-drained
	return nil
}
