package runner

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/runnerapi"
)

const autoCopy = "  - {name: Other, type: copy, source: $ROOT/other, dest: Other}\n"

// autoRig watches an empty set of drives, with one trusted drive set aside.
func autoRig(t *testing.T, opts ...func(*Config)) *rig {
	t.Helper()
	r := newRig(t, append([]func(*Config){func(c *Config) { c.AutoPoll, c.AutoCooldown = 20*time.Millisecond, time.Millisecond }}, opts...)...)
	r.trusted("larder")
	r.unplug("larder")
	r.e.Watch()
	return r
}

func (r *rig) unplug(id string) {
	r.t.Helper()
	if err := os.MkdirAll(r.drives+"/unplugged", 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Rename(r.drives+"/plugged/"+id, r.drives+"/unplugged/"+id); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) replug(id string) {
	r.t.Helper()
	// The watcher must have seen the drive gone.
	time.Sleep(100 * time.Millisecond)
	if err := os.Rename(r.drives+"/unplugged/"+id, r.drives+"/plugged/"+id); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) autoPlan(extra, steps string) {
	r.plan("larder", "", steps+extra)
}

func (r *rig) waitAuto(states ...string) runnerapi.AutoState {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		all := r.e.autoStates()
		for _, s := range all {
			for _, want := range states {
				if s.State == want {
					return s
				}
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("waiting for %v, have %+v", states, all)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// never fails if plug-and-go starts anything.
func (r *rig) nothingStarts() {
	r.t.Helper()
	time.Sleep(200 * time.Millisecond)
	if runs, _ := r.e.Runs(); len(runs) != 0 {
		r.t.Fatalf("a run started: %+v", runs)
	}
}

func (r *rig) connected(id string) bool {
	_, err := os.Stat(r.drives + "/plugged/" + id)
	return err == nil
}

// Acceptance: plug-and-go runs and ejects unattended.
func TestPlugAndGoRunsAndEjects(t *testing.T) {
	r := autoRig(t)
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	r.replug("larder")
	s := r.waitAuto(runnerapi.AutoEjected)
	if r.connected("larder") {
		t.Fatal("still connected")
	}
	if read(t, r.drives+"/unplugged/larder/data/Other/c.txt") != "gamma" {
		t.Error("nothing was copied")
	}
	run, err := r.e.Run(s.RunID)
	if err != nil || run.Status != "completed" || !run.Ejected || run.Trigger != "plug_and_go" || run.StartedBy != "plug-and-go" {
		t.Fatalf("%v %+v", err, run)
	}
	if cur := r.e.currentRun(); !cur.Ejected {
		t.Error("status does not show the eject")
	}
	// Plugging it in again starts again.
	r.replug("larder")
	deadline := time.Now().Add(10 * time.Second)
	for runs, _ := r.e.Runs(); len(runs) < 2; runs, _ = r.e.Runs() {
		if time.Now().After(deadline) {
			t.Fatal("no second run")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPlugAndGoEjectModes(t *testing.T) {
	failing := "  - {name: DB, type: postgres_dump, container: db, database: immich, dest: db}\n"
	for name, tc := range map[string]struct {
		eject, steps, state string
		connected           bool
	}{
		"success default":    {"", autoCopy, runnerapi.AutoEjected, false},
		"success always":     {"always", autoCopy, runnerapi.AutoEjected, false},
		"success never":      {"never", autoCopy, runnerapi.AutoFinished, true},
		"failure on_success": {"on_success", failing, runnerapi.AutoFailed, true},
		"failure always":     {"always", failing, runnerapi.AutoEjected, false},
		"failure never":      {"never", failing, runnerapi.AutoFailed, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := autoRig(t)
			r.docker.fail = true
			extra := "plug_and_go: {drives: [larder]}\n"
			if tc.eject != "" {
				extra = "plug_and_go: {drives: [larder], eject: " + tc.eject + "}\n"
			}
			r.autoPlan(extra, tc.steps)
			r.replug("larder")
			s := r.waitAuto(runnerapi.AutoEjected, runnerapi.AutoFinished, runnerapi.AutoFailed)
			if s.State != tc.state || r.connected("larder") != tc.connected {
				t.Fatalf("%+v, connected %v", s, r.connected("larder"))
			}
			if tc.steps == failing && tc.state == runnerapi.AutoEjected && !strings.Contains(s.Message, "FAILED") {
				t.Errorf("an ejected failure must say so: %q", s.Message)
			}
		})
	}
}

func TestPlugAndGoStoppedRunIsNotEjected(t *testing.T) {
	r := autoRig(t, func(c *Config) { c.BWLimitKBps = 200 })
	write(t, r.root+"/other/big.bin", strings.Repeat("x", 4<<20))
	r.autoPlan("plug_and_go: {drives: [larder], eject: always}\n", autoCopy)
	r.replug("larder")
	r.waitAuto(runnerapi.AutoRunning)
	time.Sleep(200 * time.Millisecond)
	if err := r.e.Stop(); err != nil {
		t.Fatal(err)
	}
	r.waitAuto(runnerapi.AutoFailed)
	time.Sleep(100 * time.Millisecond)
	if !r.connected("larder") {
		t.Fatal("a stopped run ejected the drive")
	}
	if runs, _ := r.e.Runs(); len(runs) != 1 {
		t.Fatalf("it must not start again by itself: %d", len(runs))
	}
}

func TestPlugAndGoIgnoresDrivesPresentAtStart(t *testing.T) {
	r := newRig(t, func(c *Config) { c.AutoPoll = 20 * time.Millisecond })
	r.trusted("larder")
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	r.e.Watch()
	r.nothingStarts()
}

func TestPlugAndGoNeedsTrustAndOptIn(t *testing.T) {
	r := autoRig(t)
	r.autoPlan("", autoCopy) // no plug_and_go
	r.replug("larder")
	r.nothingStarts()
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	data := r.plug("stranger", "ext4", 0)
	r.nothingStarts() // the opted-in drive was already connected; this one is unknown
	before := tree(t, data)
	if len(r.e.autoStates()) != 0 || len(tree(t, data)) != len(before) {
		t.Fatalf("%+v", r.e.autoStates())
	}
}

func TestPlugAndGoSkips(t *testing.T) {
	r := autoRig(t)
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	write(t, r.root+"/config/plans/second.yaml", read(t, r.root+"/config/plans/test.yaml"))
	r.replug("larder")
	if s := r.waitAuto(runnerapi.AutoSkipped); !strings.Contains(s.Message, "several plans") {
		t.Fatalf("%+v", s)
	}
	if err := os.Remove(r.root + "/config/plans/second.yaml"); err != nil {
		t.Fatal(err)
	}
	r.nothingStarts() // a skipped connection stays skipped

	r.autoPlan("plug_and_go: {drives: [larder]}\n", "  - {name: a, type: copy, source: /etc, dest: x}\n")
	r.unplug("larder")
	r.replug("larder")
	if s := r.waitAuto(runnerapi.AutoSkipped); !strings.Contains(s.Message, "not valid") {
		t.Fatalf("%+v", s)
	}

	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	r.unplug("larder")
	write(t, r.drives+"/unplugged/larder/drive.json",
		`{"uuid":"uuid-larder","label":"X","fstype":"ext4","size_bytes":2000000000000,"free_bytes":1000000000000,"smart":{"smart_status":{"passed":false}}}`)
	r.replug("larder")
	if s := r.waitAuto(runnerapi.AutoSkipped); !strings.Contains(s.Message, "failing") {
		t.Fatalf("%+v", s)
	}
	r.nothingStarts()
}

func TestPlugAndGoCooldown(t *testing.T) {
	r := autoRig(t, func(c *Config) { c.AutoCooldown = time.Hour })
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	r.replug("larder")
	r.waitAuto(runnerapi.AutoEjected)
	r.replug("larder")
	if s := r.waitAuto(runnerapi.AutoSkipped); !strings.Contains(s.Message, "by hand") {
		t.Fatalf("%+v", s)
	}
	if !r.connected("larder") {
		t.Error("a skipped drive must stay connected")
	}
}

func TestPlugAndGoWaitsForOtherWork(t *testing.T) {
	r := autoRig(t)
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	lock, err := r.e.lockFile() // stands for a running backup or restore
	if err != nil {
		t.Fatal(err)
	}
	r.replug("larder")
	deadline := time.Now().Add(5 * time.Second)
	for s := r.waitAuto(runnerapi.AutoWaiting); s.Message == ""; s = r.waitAuto(runnerapi.AutoWaiting) {
		if time.Now().After(deadline) {
			t.Fatal("no waiting message")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.nothingStarts()
	lock.Close()
	r.waitAuto(runnerapi.AutoEjected)
}

func TestDriveSettings(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	days := 45
	if err := r.e.SetDrive(runnerapi.DriveSettings{Name: "larder", Location: "offsite", RemindAfterDays: &days}); err != nil {
		t.Fatal(err)
	}
	if err := r.e.RenameDrive("larder", "travel"); err != nil {
		t.Fatal(err)
	}
	e, err := New(r.cfg, drive.NewFake(r.drives), r.docker)
	if err != nil {
		t.Fatal(err)
	}
	d := e.Status(context.Background()).Trusted[0]
	if d.Location != "offsite" || d.LocationSince == "" || *d.RemindAfterDays != 45 {
		t.Fatalf("%+v", d)
	}
	bad := -1
	for _, s := range []runnerapi.DriveSettings{{Name: "travel", Location: "moon"}, {Name: "nope"}, {Name: "travel", RemindAfterDays: &bad}} {
		if err := r.e.SetDrive(s); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	if err := r.e.SetDrive(runnerapi.DriveSettings{Name: "travel"}); err != nil {
		t.Fatal(err)
	}
	if s := read(t, r.root+"/config/trusted-devices.yaml"); strings.Contains(s, "location") || strings.Contains(s, "remind") {
		t.Errorf("cleared settings remain:\n%s", s)
	}
}

// countingDrives counts the health readings.
type countingDrives struct {
	*drive.Fake
	reads *int
}

func (c countingDrives) Health(ctx context.Context, d drive.Drive) (drive.Health, error) {
	*c.reads++
	return c.Fake.Health(ctx, d)
}

func TestWaitingPlugAndGoDoesNotKeepReadingHealth(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.autoPlan("plug_and_go: {drives: [larder]}\n", autoCopy)
	reads := 0
	r.e.rawDrives = countingDrives{drive.NewFake(r.drives), &reads}
	lock, err := r.e.lockFile()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	trusted, err := r.e.trust.List()
	if err != nil {
		t.Fatal(err)
	}
	d, err := drive.Find(context.Background(), r.e.drives, "uuid-larder")
	if err != nil {
		t.Fatal(err)
	}
	r.e.auto.states = map[string]*runnerapi.AutoState{}
	state := runnerapi.AutoState{UUID: d.UUID, DriveName: "larder", State: runnerapi.AutoWaiting}
	r.e.autoStart(context.Background(), state, d, trusted)
	if s := r.e.autoStates(); len(s) != 1 || s[0].Message != waitingMessage || reads != 1 {
		t.Fatalf("%+v, %d reads", s, reads)
	}
	for range 3 {
		r.e.autoStart(context.Background(), r.e.autoStates()[0], d, trusted)
	}
	if reads != 1 {
		t.Errorf("health was read %d times", reads)
	}
}
