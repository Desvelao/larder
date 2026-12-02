package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"server-backup/internal/docker"
	"server-backup/internal/plan"
)

// fakeHooks are the containers hooks act on: "app" and the protected "self".
type fakeHooks struct {
	mu          sync.Mutex
	calls       []string
	stopped     bool
	maintenance bool
	stopError   error
	startError  error
	onStop      func()
}

func (f *fakeDocker) hookContainer(name string) (docker.Container, bool) {
	f.hooks.mu.Lock()
	defer f.hooks.mu.Unlock()
	switch name {
	case "app":
		return docker.Container{ID: "app", Running: !f.hooks.stopped, Env: map[string]string{}}, true
	case "self":
		return docker.Container{ID: "self", Running: true, Labels: map[string]string{plan.ProtectedLabel: "true"}}, true
	}
	return docker.Container{}, false
}

func (f *fakeDocker) Stop(_ context.Context, id string, _ int) error {
	f.hooks.mu.Lock()
	f.hooks.calls = append(f.hooks.calls, "stop "+id)
	err, then := f.hooks.stopError, f.hooks.onStop
	f.hooks.stopped = true
	f.hooks.mu.Unlock()
	if then != nil {
		then()
	}
	return err
}

func (f *fakeDocker) Start(_ context.Context, id string) error {
	f.hooks.mu.Lock()
	defer f.hooks.mu.Unlock()
	f.hooks.calls = append(f.hooks.calls, "start "+id)
	if f.hooks.startError != nil {
		return f.hooks.startError
	}
	f.hooks.stopped = false
	return nil
}

func (f *fakeDocker) ExecAs(_ context.Context, _, user string, argv, _ []string, out io.Writer) error {
	f.hooks.mu.Lock()
	defer f.hooks.mu.Unlock()
	if user != "www-data" {
		return errors.New("wrong user")
	}
	switch last := argv[len(argv)-1]; {
	case last == "--on":
		f.hooks.maintenance = true
	case last == "--off":
		f.hooks.maintenance = false
	default:
		state := "disabled"
		if f.hooks.maintenance {
			state = "enabled"
		}
		_, err := fmt.Fprintf(out, "Maintenance mode is currently %s\n", state)
		return err
	}
	f.hooks.calls = append(f.hooks.calls, "maintenance "+strings.TrimPrefix(argv[len(argv)-1], "--"))
	return nil
}

func (f *fakeHooks) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ", ")
}
