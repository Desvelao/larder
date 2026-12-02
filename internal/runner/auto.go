package runner

// Plug-and-go: a plan that asks for it starts when one of its drives is
// connected, and ejects it afterwards as the plan says. It goes through the
// same Start and Eject as a person would, so every safety rule applies.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

const plugAndGoUser = "plug-and-go"

type autoWatch struct {
	mu sync.Mutex
	// seen holds the connected drives; nil until the first look.
	seen    map[string]bool
	states  map[string]*runnerapi.AutoState
	started map[string]time.Time

	cancel    context.CancelFunc
	done      chan struct{}
	followers sync.WaitGroup
}

// Watch starts looking for drives being connected. Drives that are already
// connected do not count: a restart must not start backups by itself.
func (e *Engine) Watch() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.auto.mu.Lock()
	e.auto.cancel, e.auto.done = cancel, done
	e.auto.mu.Unlock()
	e.autoTick(ctx)
	go func() {
		defer close(done)
		t := time.NewTicker(e.cfg.AutoPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.autoTick(ctx)
			}
		}
	}()
}

func (e *Engine) stopWatching() {
	e.auto.mu.Lock()
	cancel, done := e.auto.cancel, e.auto.done
	e.auto.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (e *Engine) autoStates() []runnerapi.AutoState {
	e.auto.mu.Lock()
	defer e.auto.mu.Unlock()
	out := []runnerapi.AutoState{}
	for _, s := range e.auto.states {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// autoTick notes which drives came and went, then deals with those waiting.
func (e *Engine) autoTick(ctx context.Context) {
	list, err := e.drives.List(ctx)
	if err != nil {
		return // not proof that anything changed
	}
	trusted, err := e.trust.List()
	if err != nil {
		return
	}
	present := map[string]drive.Drive{}
	connected := map[string]bool{}
	for _, d := range list {
		present[d.UUID], connected[d.UUID] = d, true
	}
	// Nobody may be looking at the panel, so ejected drives are followed here too.
	e.driveMu.Lock()
	e.noteConnected(connected)
	e.driveMu.Unlock()

	e.auto.mu.Lock()
	first := e.auto.seen == nil
	if first {
		e.auto.seen, e.auto.states, e.auto.started = map[string]bool{}, map[string]*runnerapi.AutoState{}, map[string]time.Time{}
	}
	for uuid := range e.auto.seen {
		if _, ok := present[uuid]; ok {
			continue
		}
		delete(e.auto.seen, uuid)
		// What happened stays visible; what was only pending is dropped.
		if s := e.auto.states[uuid]; s != nil && (s.State == runnerapi.AutoWaiting || s.State == runnerapi.AutoSkipped) {
			delete(e.auto.states, uuid)
		}
	}
	for uuid := range present {
		if e.auto.seen[uuid] {
			continue
		}
		e.auto.seen[uuid] = true
		if !first {
			delete(e.auto.states, uuid)
			// A drive trusted only later is not "newly connected" any more.
			if name := nameOf(trusted, uuid); name != "" {
				e.auto.states[uuid] = &runnerapi.AutoState{UUID: uuid, DriveName: name, State: runnerapi.AutoWaiting, At: time.Now()}
			}
		}
	}
	var waiting []runnerapi.AutoState
	for _, s := range e.auto.states {
		if s.State == runnerapi.AutoWaiting {
			waiting = append(waiting, *s)
		}
	}
	e.auto.mu.Unlock()

	for _, s := range waiting {
		if ctx.Err() == nil {
			e.autoStart(ctx, s, present[s.UUID], trusted)
		}
	}
}

func (e *Engine) setAuto(s runnerapi.AutoState) {
	s.At = time.Now()
	e.auto.mu.Lock()
	defer e.auto.mu.Unlock()
	e.auto.states[s.UUID] = &s
}

const waitingMessage = "waiting for the current operation to finish"

type claimant struct {
	id     string
	result plan.Result
}

// claimants returns the plans that want to start when drive name is connected.
func (e *Engine) claimants(ctx context.Context, name string) ([]claimant, error) {
	files, err := filepath.Glob(filepath.Join(e.cfg.ConfigDir, "plans", "*.yaml"))
	if err != nil {
		return nil, err
	}
	var out []claimant
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".yaml")
		if !plan.IDPattern.MatchString(id) {
			continue
		}
		res, err := e.loadPlan(ctx, id)
		if err != nil {
			fmt.Fprintf(os.Stderr, "plug-and-go: cannot read plan %s: %v\n", id, err)
			continue
		}
		if p := res.Plan; p != nil && p.PlugAndGo != nil && slices.Contains(p.PlugAndGo.Drives, name) {
			out = append(out, claimant{id, res})
		}
	}
	return out, nil
}

func (e *Engine) autoStart(ctx context.Context, s runnerapi.AutoState, d drive.Drive, trusted []trust.Drive) {
	// While the drive is already known to be waiting its turn, plans and drive
	// health are not read again and again.
	if s.Message == waitingMessage && e.occupied() {
		return
	}
	if name := nameOf(trusted, s.UUID); name != s.DriveName {
		s.DriveName = name // renamed or removed while waiting
	}
	plans, err := e.claimants(ctx, s.DriveName)
	if err != nil {
		return
	}
	skip := func(format string, args ...any) {
		s.State, s.Message = runnerapi.AutoSkipped, fmt.Sprintf(format, args...)
		e.setAuto(s)
	}
	switch {
	case s.DriveName == "" || len(plans) == 0:
		e.auto.mu.Lock()
		delete(e.auto.states, s.UUID)
		e.auto.mu.Unlock()
		return
	case len(plans) > 1:
		var names []string
		for _, c := range plans {
			names = append(names, c.result.Plan.Name)
		}
		skip("several plans start for drive %s (%s); leave plug_and_go in only one", s.DriveName, strings.Join(names, ", "))
		return
	}
	c := plans[0]
	s.PlanID, s.PlanName = c.id, c.result.Plan.Name
	if !c.result.Valid {
		reason := "see the Plan screen"
		if len(c.result.Errors) > 0 {
			reason = c.result.Errors[0].Message
		}
		skip("plan %q is not valid: %s", s.PlanName, reason)
		return
	}
	e.auto.mu.Lock()
	last := e.auto.started[s.UUID]
	e.auto.mu.Unlock()
	if since := time.Since(last); since < e.cfg.AutoCooldown {
		skip("a backup started for this drive %s ago; start the next one by hand", since.Round(time.Second))
		return
	}
	if _, stored := e.readKey(s.UUID); d.Locked && !stored {
		skip("drive %s is locked; an administrator must unlock it, then start the backup", s.DriveName)
		return
	}
	if h := e.readHealth(ctx, d); h.Status == drive.HealthFailing {
		skip("the drive may be failing (%s); check it before using it", strings.Join(h.Reasons, "; "))
		return
	}

	run, done, err := e.start(ctx, runnerapi.PlanRequest{Plan: c.id, Drive: s.DriveName, StartedBy: plugAndGoUser}, runnerapi.TriggerPlugAndGo)
	var apiError *runnerapi.Error
	if errors.As(err, &apiError) && apiError.Code == runnerapi.CodeBusy {
		s.Message = waitingMessage
		e.setAuto(s)
		return
	}
	if err != nil {
		s.State, s.Message = runnerapi.AutoFailed, err.Error()
		e.setAuto(s)
		return
	}
	s.State, s.Message, s.RunID = runnerapi.AutoRunning, "backing up", run.ID
	e.auto.mu.Lock()
	e.auto.started[s.UUID] = time.Now()
	e.auto.mu.Unlock()
	e.setAuto(s)
	e.auto.followers.Add(1)
	go func() {
		defer e.auto.followers.Done()
		<-done
		e.autoFinish(s, c.result.Plan.PlugAndGo.Eject)
	}()
}

// autoFinish ejects the drive if the plan asks for it.
func (e *Engine) autoFinish(s runnerapi.AutoState, eject string) {
	run, err := e.Run(s.RunID)
	if err != nil {
		s.State, s.Message = runnerapi.AutoFailed, err.Error()
		e.setAuto(s)
		return
	}
	succeeded := run.Status == runnerapi.StatusCompleted
	failed := run.Status == runnerapi.StatusFailed
	if !(succeeded && eject != plan.EjectNever || failed && eject == plan.EjectAlways) {
		s.State, s.Message = runnerapi.AutoFailed, run.Error
		if succeeded {
			s.State, s.Message = runnerapi.AutoFinished, "backup complete; the plan keeps the drive connected"
		} else if !failed {
			s.Message = "not ejected: " + run.Error
		}
		e.setAuto(s)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// A restore started in the meantime keeps the drive busy for a while.
	for {
		err = e.Eject(ctx, s.UUID)
		var apiError *runnerapi.Error
		if !errors.As(err, &apiError) || apiError.Code != runnerapi.CodeBusy || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(e.cfg.AutoPoll):
		}
	}
	if err != nil {
		s.State, s.Message = runnerapi.AutoFailed, "the drive could not be ejected: "+err.Error()
		e.setAuto(s)
		return
	}
	run.Ejected = true
	e.mu.Lock()
	if e.last != nil && e.last.ID == run.ID {
		e.last = snapshot(run)
	}
	e.mu.Unlock()
	e.save(run)
	s.State, s.Message = runnerapi.AutoEjected, "backup complete; safe to unplug"
	if failed {
		s.State, s.Message = runnerapi.AutoEjected, "the backup FAILED; the drive was ejected as the plan asks"
	}
	e.setAuto(s)
}
