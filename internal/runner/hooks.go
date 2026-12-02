package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strings"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

// stopGrace is how long a container may take to stop before Docker kills it.
const stopGrace = 60

// maintenanceApp holds the only commands that switch an application's
// maintenance mode. Plans choose an entry; they cannot change one.
type maintenanceApp struct {
	user    string
	on, off []string
	status  []string
	// enabled and disabled are what status prints in either state.
	enabled, disabled string
}

// maintenanceApps must list the same names as plan.MaintenanceApps.
var maintenanceApps = map[string]maintenanceApp{
	// The official Nextcloud image.
	"nextcloud": {
		user:     "www-data",
		on:       []string{"php", "/var/www/html/occ", "maintenance:mode", "--on"},
		off:      []string{"php", "/var/www/html/occ", "maintenance:mode", "--off"},
		status:   []string{"php", "/var/www/html/occ", "maintenance:mode"},
		enabled:  "currently enabled",
		disabled: "currently disabled",
	},
}

func hookPreview(s plan.Step) string {
	if s.Kind == plan.KindAction {
		if s.Def != nil && s.Def.HasUndo {
			return "runs a custom script; its undo script always runs when the run ends"
		}
		return "runs a custom script"
	}
	switch s.Type {
	case plan.TypeContainerStop:
		return "stops " + s.Container + " until its container_start step; always started again"
	case plan.TypeContainerStart:
		return "starts " + s.Container + " again"
	case plan.TypeMaintenanceOn:
		return "turns on maintenance mode in " + s.Container + "; always turned off again"
	}
	return "turns off maintenance mode in " + s.Container
}

// hookTarget looks up a hook's container again: it may have changed since the
// plan was validated.
func (e *Engine) hookTarget(ctx context.Context, name string) (docker.Container, error) {
	c, err := e.docker.Inspect(ctx, name)
	if errors.Is(err, docker.ErrNotFound) {
		return c, fmt.Errorf("container %q does not exist", name)
	}
	if err != nil {
		return c, err
	}
	if _, protected := c.Labels[plan.ProtectedLabel]; protected {
		return c, fmt.Errorf("container %q is protected", name)
	}
	return c, nil
}

// hook performs one hook step. Once begun it is not cancelled: a stop that is
// cut off could still take effect after the container was started again.
func (e *Engine) hook(run context.Context, a *activeRun, s plan.Step) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(run), e.cfg.HookTimeout)
	defer cancel()
	switch s.Type {
	case plan.TypeContainerStop:
		c, err := e.hookTarget(ctx, s.Container)
		if err != nil {
			return "", err
		}
		if !c.Running {
			return s.Container + " was not running; left stopped", nil
		}
		if err := e.addUndo(a, runnerapi.Undo{Type: plan.TypeContainerStart, Container: s.Container}); err != nil {
			return "", err
		}
		if err := e.docker.Stop(ctx, c.ID, stopGrace); err != nil {
			return "", fmt.Errorf("cannot stop %s: %w", s.Container, err)
		}
		return "stopped " + s.Container, nil
	case plan.TypeMaintenanceOn:
		app, ok := maintenanceApps[s.App]
		if !ok {
			return "", fmt.Errorf("unknown app %q", s.App)
		}
		c, err := e.hookTarget(ctx, s.Container)
		if err != nil {
			return "", err
		}
		if !c.Running {
			return "", fmt.Errorf("container %q is not running", s.Container)
		}
		var out strings.Builder
		if err := e.docker.ExecAs(ctx, c.ID, app.user, app.status, nil, &out); err != nil {
			return "", fmt.Errorf("cannot read the maintenance mode of %s: %w", s.Container, err)
		}
		switch state := strings.ToLower(out.String()); {
		case strings.Contains(state, app.enabled):
			return "maintenance mode was already on; left on", nil
		case !strings.Contains(state, app.disabled):
			return "", fmt.Errorf("cannot tell whether %s is in maintenance mode", s.Container)
		}
		if err := e.addUndo(a, runnerapi.Undo{Type: plan.TypeMaintenanceOff, Container: s.Container, App: s.App}); err != nil {
			return "", err
		}
		if err := e.docker.ExecAs(ctx, c.ID, app.user, app.on, nil, io.Discard); err != nil {
			return "", fmt.Errorf("cannot turn on maintenance mode in %s: %w", s.Container, err)
		}
		return "maintenance mode on in " + s.Container, nil
	case plan.TypeContainerStart, plan.TypeMaintenanceOff:
		e.mu.Lock()
		i := slices.IndexFunc(a.run.PendingUndo, func(u runnerapi.Undo) bool {
			return u.Type == s.Type && u.Container == s.Container && u.App == s.App
		})
		var u runnerapi.Undo
		if i >= 0 {
			u = a.run.PendingUndo[i]
		}
		e.mu.Unlock()
		if i < 0 {
			if s.Type == plan.TypeContainerStart {
				return s.Container + " was not stopped by this run; left as it was", nil
			}
			return "maintenance mode was not turned on by this run; left as it was", nil
		}
		if err := e.reverse(ctx, u, a.logf); err != nil {
			return "", err
		}
		e.removeUndo(a, u)
		return undone(u), nil
	}
	return "", fmt.Errorf("unknown step type %q", s.Type)
}

// reverse performs one undo. logf receives what an undo script prints.
func (e *Engine) reverse(ctx context.Context, u runnerapi.Undo, logf func(string, ...any)) error {
	if u.Type == undoCustom {
		return e.reverseCustom(ctx, u, logf)
	}
	c, err := e.hookTarget(ctx, u.Container)
	if err != nil {
		return err
	}
	if u.Type == plan.TypeContainerStart {
		if err := e.docker.Start(ctx, c.ID); err != nil {
			return fmt.Errorf("cannot start %s: %w", u.Container, err)
		}
		return nil
	}
	app, ok := maintenanceApps[u.App]
	if !ok {
		return fmt.Errorf("unknown app %q", u.App)
	}
	if err := e.docker.ExecAs(ctx, c.ID, app.user, app.off, nil, io.Discard); err != nil {
		return fmt.Errorf("cannot turn off maintenance mode in %s: %w", u.Container, err)
	}
	return nil
}

func undone(u runnerapi.Undo) string {
	if u.Type == undoCustom {
		return fmt.Sprintf("step %q undone", u.Step)
	}
	if u.Type == plan.TypeContainerStart {
		return "started " + u.Container
	}
	return "maintenance mode off in " + u.Container
}

// addUndo records an undo on disk before the hook acts.
func (e *Engine) addUndo(a *activeRun, u runnerapi.Undo) error {
	e.update(a, func(r *runnerapi.Run) { r.PendingUndo = append(r.PendingUndo, u) })
	if err := e.persist(e.currentRun()); err != nil {
		e.removeUndo(a, u)
		return fmt.Errorf("nothing was changed: cannot record how to undo it: %w", err)
	}
	return nil
}

func (e *Engine) removeUndo(a *activeRun, u runnerapi.Undo) {
	e.update(a, func(r *runnerapi.Run) {
		r.PendingUndo = slices.DeleteFunc(r.PendingUndo, func(x runnerapi.Undo) bool { return x == u })
	})
	e.save(e.currentRun())
}

// undoAll reverses, newest first, every hook the run has not reversed itself.
// It runs however the run ended, so it does not use the run's context.
func (e *Engine) undoAll(a *activeRun) error {
	e.mu.Lock()
	pending := slices.Clone(a.run.PendingUndo)
	e.mu.Unlock()
	var failed []string
	for _, u := range slices.Backward(pending) {
		ctx, cancel := context.WithTimeout(context.Background(), e.cfg.HookTimeout)
		err := e.reverse(ctx, u, a.logf)
		cancel()
		if err != nil {
			a.logf("ATTENTION: %v", err)
			failed = append(failed, err.Error())
			e.update(a, func(r *runnerapi.Run) {
				if i := slices.Index(r.PendingUndo, u); i >= 0 {
					r.PendingUndo[i].Error = err.Error()
				}
			})
			e.save(e.currentRun())
			continue
		}
		a.logf("Restored: %s", undone(u))
		e.removeUndo(a, u)
	}
	if len(failed) > 0 {
		return fmt.Errorf("an application was not put back and needs your attention: %s", strings.Join(failed, "; "))
	}
	return nil
}

// recoverHooks reverses the hooks of a run that a restart cut short, retrying
// while Docker or the application is not ready yet.
func (e *Engine) recoverHooks(ctx context.Context, run runnerapi.Run) {
	deadline := time.Now().Add(e.cfg.HookRetry)
	wait := e.cfg.PollInterval
	for {
		var left []runnerapi.Undo
		for _, u := range slices.Backward(run.PendingUndo) {
			if u.Error != "" {
				left = append(left, u)
				continue
			}
			c, cancel := context.WithTimeout(ctx, e.cfg.HookTimeout)
			err := e.reverse(c, u, log.Printf)
			cancel()
			if ctx.Err() != nil {
				return // shutting down; the next start tries again
			}
			if err != nil {
				if time.Now().After(deadline) {
					u.Error = err.Error()
					run.Warnings = append(run.Warnings, "ATTENTION: "+err.Error())
					run.Error += " It could not put an application back: " + err.Error()
				}
				left = append(left, u)
				continue
			}
			run.Warnings = append(run.Warnings, "after the restart: "+undone(u))
		}
		slices.Reverse(left)
		run.PendingUndo = left
		e.save(&run)
		e.removeState(&run)
		if !slices.ContainsFunc(left, func(u runnerapi.Undo) bool { return u.Error == "" }) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
			wait = min(wait*2, 15*time.Second)
		}
	}
}
