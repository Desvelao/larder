package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

// stick plugs a simulated disk; fstype "" is a blank one.
func (r *rig) stick(id, fstype string, change ...func(*drive.FakeInfo)) (data string) {
	r.t.Helper()
	dir := filepath.Join(r.drives, "plugged", id)
	info := drive.FakeInfo{Label: strings.ToUpper(id), FSType: fstype, SizeBytes: 2e12, FreeBytes: 1e12}
	if fstype != "" {
		info.UUID = "uuid-" + id
	}
	for _, c := range change {
		c(&info)
	}
	out, _ := json.Marshal(info)
	write(r.t, dir+"/drive.json", string(out))
	if err := os.MkdirAll(dir+"/data", 0o755); err != nil {
		r.t.Fatal(err)
	}
	return dir + "/data"
}

func (r *rig) candidate(id string) runnerapi.Candidate {
	r.t.Helper()
	list, err := r.e.Candidates(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(c runnerapi.Candidate) bool { return c.Model == "Simulated "+id })
	if i < 0 {
		r.t.Fatalf("no candidate %s in %+v", id, list)
	}
	return list[i]
}

func (r *rig) format(c runnerapi.Candidate, name string) (runnerapi.Formatted, error) {
	return r.e.FormatDrive(context.Background(), runnerapi.FormatRequest{ID: c.ID, Confirm: c.Confirm, Name: name})
}

// encrypted formats a blank disk and trusts it.
func (r *rig) encrypted(mode string) runnerapi.Formatted {
	r.t.Helper()
	r.stick("safe", "")
	out, err := r.format(r.candidate("safe"), "safe")
	if err != nil {
		r.t.Fatal(err)
	}
	err = r.e.TrustEncrypted(context.Background(), runnerapi.TrustEncryptedRequest{UUID: out.UUID, Name: "safe", Key: out.Key, Mode: mode})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func TestFormatRefusals(t *testing.T) {
	cases := map[string]struct {
		arrange func(r *rig)
		alter   func(r *rig, q *runnerapi.FormatRequest)
		code    string
	}{
		"holds a file":        {arrange: func(r *rig) { write(r.t, r.stick("d", "ext4")+"/deep/photo.jpg", "x") }, code: runnerapi.CodeNotEmpty},
		"holds a hidden file": {arrange: func(r *rig) { write(r.t, r.stick("d", "vfat")+"/.secret", "x") }, code: runnerapi.CodeNotEmpty},
		"several partitions":  {arrange: func(r *rig) { r.stick("d", "ext4", func(i *drive.FakeInfo) { i.Partitions = 2 }) }, code: runnerapi.CodeNotEmpty},
		"already encrypted":   {arrange: func(r *rig) { r.stick("d", "ext4", func(i *drive.FakeInfo) { i.Encrypted = true }) }, code: runnerapi.CodeNotEmpty},
		"trusted":             {arrange: func(r *rig) { r.trusted("d") }, code: runnerapi.CodeNotEmpty},
		"wrong confirmation": {arrange: func(r *rig) { r.stick("d", "ext4") },
			alter: func(_ *rig, q *runnerapi.FormatRequest) { q.Confirm = "yes" }, code: runnerapi.CodeBadRequest},
		"bad name": {arrange: func(r *rig) { r.stick("d", "ext4") },
			alter: func(_ *rig, q *runnerapi.FormatRequest) { q.Name = "../x" }, code: runnerapi.CodeBadRequest},
		"name in use": {arrange: func(r *rig) { r.trusted("taken"); r.stick("d", "ext4") },
			alter: func(_ *rig, q *runnerapi.FormatRequest) { q.Name = "taken" }, code: runnerapi.CodeBadRequest},
		"another disk in its place": {arrange: func(r *rig) { r.stick("d", "ext4") },
			alter: func(r *rig, _ *runnerapi.FormatRequest) {
				r.stick("d", "ext4", func(i *drive.FakeInfo) { i.UUID = "other" })
			}, code: runnerapi.CodeNoDrive},
		"something else running": {arrange: func(r *rig) { r.stick("d", "ext4") },
			alter: func(r *rig, _ *runnerapi.FormatRequest) {
				lock, err := r.e.lockFile()
				if err != nil {
					r.t.Fatal(err)
				}
				r.t.Cleanup(func() { lock.Close() })
			}, code: runnerapi.CodeBusy},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			c.arrange(r)
			cand := r.candidate("d")
			q := runnerapi.FormatRequest{ID: cand.ID, Confirm: cand.Confirm, Name: "fresh"}
			if c.alter != nil {
				c.alter(r, &q)
			}
			before := tree(t, r.drives)
			_, err := r.e.FormatDrive(context.Background(), q)
			wantCode(t, err, c.code)
			after := tree(t, r.drives)
			if len(before) != len(after) {
				t.Fatal("the drive changed")
			}
			for path, was := range before {
				if after[path] != was {
					t.Errorf("%s changed", path)
				}
			}
		})
	}
}

func TestFormatBlankAndEmptyDrives(t *testing.T) {
	for _, fstype := range []string{"", "exfat"} {
		r := newRig(t)
		data := r.stick("d", fstype)
		if fstype != "" {
			if err := os.MkdirAll(data+"/System Volume Information", 0o755); err != nil {
				t.Fatal(err)
			}
		}
		out, err := r.format(r.candidate("d"), "offsite")
		if err != nil {
			t.Fatal(fstype, err)
		}
		if len(out.Key) != 39 || strings.Count(out.Key, "-") != 7 {
			t.Errorf("key %q", out.Key)
		}
		// Formatting alone trusts and stores nothing.
		if list, _ := r.e.trust.List(); len(list) != 0 {
			t.Error("trusted before the key was confirmed")
		}
		if got, _ := filepath.Glob(r.root + "/config/keys/*"); len(got) != 0 {
			t.Error("key stored before the drive was trusted")
		}
		d, err := drive.Find(context.Background(), r.e.rawDrives, out.UUID)
		if err != nil || !d.Locked {
			t.Fatalf("%v %+v", err, d)
		}
	}
}

func TestStoredKeyDriveWorksByItself(t *testing.T) {
	r := newRig(t)
	out := r.encrypted(trust.KeyStored)
	info, err := os.Stat(r.root + "/config/keys/" + out.UUID)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(err)
	}
	// As after plugging it in again.
	if err := r.e.rawDrives.(drive.Encryptor).Lock(context.Background(), out.UUID); err != nil {
		t.Fatal(err)
	}
	r.plan("safe", "", defaultSteps)
	run := r.run()
	if run.Status != runnerapi.StatusCompleted || read(t, r.drives+"/plugged/safe/data/Other/c.txt") != "gamma" {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	all := r.log(run.ID) + read(t, r.drives+"/plugged/safe/data/"+plan.ReservedDir+"/"+run.ID+"/manifest.json")
	if strings.Contains(all, out.Key) {
		t.Error("the key reached a log")
	}
	if err := r.e.RemoveDrive("safe"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.e.readKey(out.UUID); ok {
		t.Error("the key outlived the entry")
	}
}

func TestTypedKeyDriveStaysLockedUntilUnlocked(t *testing.T) {
	r := newRig(t)
	out := r.encrypted(trust.KeyTyped)
	if _, ok := r.e.readKey(out.UUID); ok {
		t.Fatal("a typed key was stored")
	}
	ctx := context.Background()
	if err := r.e.rawDrives.(drive.Encryptor).Lock(ctx, out.UUID); err != nil {
		t.Fatal(err)
	}
	s := r.e.Status(ctx)
	if len(s.Drives) != 1 || !s.Drives[0].Locked || s.Drives[0].Error != "" || s.Drives[0].MountPoint != "" {
		t.Fatalf("%+v", s.Drives)
	}
	r.plan("safe", "", defaultSteps)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || !strings.Contains(run.Error, "locked") {
		t.Fatalf("%+v", run)
	}
	wrong := strings.Repeat("AAAA-", 7) + "AAAA"
	wantCode(t, r.e.Unlock(ctx, runnerapi.UnlockRequest{UUID: out.UUID, Key: wrong}), runnerapi.CodeWrongKey)
	wantCode(t, r.e.Unlock(ctx, runnerapi.UnlockRequest{UUID: out.UUID, Key: "short"}), runnerapi.CodeBadRequest)
	// Typed with other case and spacing.
	typed := " " + strings.ToLower(strings.ReplaceAll(out.Key, "-", " "))
	if err := r.e.Unlock(ctx, runnerapi.UnlockRequest{UUID: out.UUID, Key: typed}); err != nil {
		t.Fatal(err)
	}
	if run = r.run(); run.Status != runnerapi.StatusCompleted {
		t.Fatalf("%+v", run)
	}
	if err := r.e.Eject(ctx, out.UUID); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyTheRightKeyTrustsADrive(t *testing.T) {
	r := newRig(t)
	r.stick("d", "")
	out, err := r.format(r.candidate("d"), "d")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wrong := strings.Repeat("AAAA-", 7) + "AAAA"
	q := runnerapi.TrustEncryptedRequest{UUID: out.UUID, Name: "d", Key: wrong, Mode: trust.KeyStored}
	wantCode(t, r.e.TrustEncrypted(ctx, q), runnerapi.CodeWrongKey)
	q.Key, q.Mode = out.Key, "elsewhere"
	wantCode(t, r.e.TrustEncrypted(ctx, q), runnerapi.CodeBadRequest)
	if list, _ := r.e.trust.List(); len(list) != 0 {
		t.Fatal("trusted")
	}
	// The plain way of trusting refuses an encrypted drive.
	wantCode(t, r.e.Trust(ctx, out.UUID, "d", false), runnerapi.CodeBadRequest)
	// An untrusted drive is never unlocked, even if its key happens to be stored.
	if err := r.e.writeKey(out.UUID, out.Key); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.drives.Mount(ctx, out.UUID); err == nil {
		t.Error("an untrusted drive was unlocked")
	}
	wantCode(t, r.e.Unlock(ctx, runnerapi.UnlockRequest{UUID: out.UUID, Key: out.Key}), runnerapi.CodeUntrustedDrive)
}

func TestPlugAndGoReportsALockedDrive(t *testing.T) {
	r := newRig(t, func(c *Config) { c.AutoPoll = time.Hour })
	out := r.encrypted(trust.KeyTyped)
	write(t, r.root+"/config/plans/auto.yaml", strings.ReplaceAll(
		"version: 1\nname: Auto\ntarget: {trusted_drives: [safe]}\nplug_and_go: {drives: [safe]}\nsteps:\n"+defaultSteps, "$ROOT", r.root))
	dir := r.drives + "/plugged/safe"
	away := r.base + "/away"
	if err := os.Rename(dir, away); err != nil {
		t.Fatal(err)
	}
	r.e.Watch()
	if _, err := r.e.rawDrives.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(away, dir); err != nil {
		t.Fatal(err)
	}
	r.e.autoTick(context.Background())
	states := r.e.autoStates()
	if len(states) != 1 || states[0].State != runnerapi.AutoSkipped || !strings.Contains(states[0].Message, "locked") {
		t.Fatalf("%+v %s", states, out.UUID)
	}
}

func TestKeysAreNeverBackedUp(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.encrypted(trust.KeyStored)
	for _, source := range []string{"$ROOT/config", "$ROOT/config/keys"} {
		r.plan("larder", "", "  - {name: C, type: copy, source: "+source+", dest: C}\n")
		_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
		wantCode(t, err, runnerapi.CodeInvalidPlan)
	}
	if err := os.Symlink(r.root+"/config", r.root+"/other/sneaky"); err != nil {
		t.Fatal(err)
	}
	r.plan("larder", "", "  - {name: C, type: copy, source: $ROOT/other/sneaky, dest: C}\n")
	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeInvalidPlan)
	// Other folders of the configuration can still be copied.
	r.plan("larder", "", "  - {name: C, type: copy, source: $ROOT/config/plans, dest: C}\n")
	if run := r.run(); run.Status != runnerapi.StatusCompleted {
		t.Fatalf("%+v", run)
	}
}

func TestDriveExportAndImport(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	out := r.encrypted(trust.KeyStored)
	cfg, err := r.e.ExportDrives()
	if err != nil || len(cfg.Drives) != 2 || cfg.Keys[out.UUID] != out.Key {
		t.Fatalf("%v %+v", err, cfg)
	}
	fresh := newRig(t)
	check := func(apply bool, want string) {
		t.Helper()
		items, err := fresh.e.ImportDrives(runnerapi.ImportDrivesRequest{Config: cfg, Apply: apply})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, i := range items {
			got = append(got, i.Kind+" "+i.Name+" "+i.Action)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%v", got)
		}
	}
	added := "drive larder add, drive safe add, key safe add"
	check(false, added)
	if list, _ := fresh.e.trust.List(); len(list) != 0 {
		t.Fatal("a preview changed something")
	}
	check(true, added)
	check(true, "drive larder same, drive safe same, key safe same")
	if key, ok := fresh.e.readKey(out.UUID); !ok || key != out.Key {
		t.Error("key not restored")
	}
	// Conflicts are skipped, and a hostile id cannot leave the keys folder.
	cfg.Drives[0].UUID = "different"
	cfg.Drives[1].UUID, cfg.Drives[1].Name = "../../evil", "evil"
	cfg.Keys = map[string]string{"../../evil": out.Key}
	check(true, "drive larder skip, drive evil skip")
}

func TestShutdownWaitsForDriveChanges(t *testing.T) {
	r := newRig(t)
	r.trusted("usb1")
	r.plan("usb1", "", defaultSteps)
	release, err := r.e.exclusive()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		r.e.Shutdown()
		close(done)
	}()
	// Wait for Shutdown to begin.
	for {
		r.e.mu.Lock()
		closing := r.e.closing
		r.e.mu.Unlock()
		if closing {
			break
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("shut down while a drive was being changed")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("never shut down")
	}
	_, err = r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test", StartedBy: "tester"})
	if !errors.Is(err, errShuttingDown) {
		t.Errorf("start: %v", err)
	}
	if _, err := r.e.exclusive(); !errors.Is(err, errShuttingDown) {
		t.Errorf("drive change: %v", err)
	}
}

func TestShutdownIsNotAUserStop(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", "  - {name: Dump, type: postgres_dump, container: db, database: x, dest: pg}\n")
	r.docker.hang = true
	run := r.start()
	r.e.Shutdown()
	got, err := r.e.Run(run.ID)
	if err != nil || got.Status != runnerapi.StatusInterrupted || got.Reason != runnerapi.CodeShutdown {
		t.Fatalf("%+v %v", got, err)
	}
}
