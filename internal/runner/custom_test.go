package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"server-backup/internal/runnerapi"
)

// install adds a custom step type to the rig. Scripts are shell bodies.
func (r *rig) install(id, definition string, scripts map[string]string) {
	r.t.Helper()
	dir := filepath.Join(r.cfg.ConfigDir, "step-types", id)
	write(r.t, dir+"/step.yaml", "version: 1\ntitle: "+id+"\n"+definition)
	for name, body := range scripts {
		write(r.t, dir+"/"+name, "#!/bin/sh\nset -eu\n"+body)
	}
	for _, p := range []string{filepath.Dir(dir), dir, dir + "/step.yaml"} {
		if err := os.Chmod(p, 0o755); err != nil {
			r.t.Fatal(err)
		}
	}
	for name := range scripts {
		if err := os.Chmod(dir+"/"+name, 0o755); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) customTypes() {
	r.install("export", `kind: file
params: [{name: word, label: Word, type: text, required: true}]
output: {name: "export-${word}", ext: .txt}
run: run.sh
estimate: estimate.sh
`, map[string]string{
		"run.sh": `echo "hello from the script"
echo "::progress 3"
echo "::file somewhere"
printf '%s' "$SB_PARAM_WORD" > "$SB_OUTPUT"
echo "::detail exported"
`,
		"estimate.sh": "test \"$SB_DRY_RUN\" = 1\necho '::bytes 1234'\necho '::note rough'\n",
	})
	r.install("sync", "kind: folder\nrun: run.sh\n", map[string]string{
		"run.sh": "echo data > \"$SB_DEST/file\"\necho '::added 1'\necho '::bytes 5'\n",
	})
	r.install("pause", `kind: action
params: [{name: marker, label: Marker, type: text, required: true}]
run: run.sh
undo: undo.sh
`, map[string]string{
		"run.sh":  "echo paused > \"$SB_PARAM_MARKER\"\necho kept > \"$SB_STATE_DIR/was\"\n",
		"undo.sh": "cat \"$SB_STATE_DIR/was\" > \"$SB_PARAM_MARKER.undone\"\nrm -f \"$SB_PARAM_MARKER\"\n",
	})
}

func TestCustomSteps(t *testing.T) {
	r := newRig(t)
	r.customTypes()
	data := r.trusted("larder")
	marker := r.base + "/marker; echo injected"
	r.plan("larder", "", `  - {name: Pause, type: "custom:pause", params: {marker: "`+marker+`"}}
  - {name: Export, type: "custom:export", dest: Exports, retention: {keep_last: 1}, params: {word: "$(id)"}}
  - {name: Sync, type: "custom:sync", dest: Synced}
  - {name: Verify, type: verify, sample_files: 5}
`)
	old := data + "/Exports/export-__id_-20200101-000000.txt"
	write(t, old, "old")
	write(t, old+".sha256", "x")

	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || dry.Steps[1].Bytes != 1234 || dry.Steps[1].Note != "rough" || len(dry.Steps[1].Removals) != 1 {
		t.Fatalf("dry run: %v %+v", err, dry)
	}
	if exists(marker) || exists(data+"/Synced") {
		t.Fatal("a dry run changed something")
	}

	run := r.run()
	log := r.log(run.ID)
	if run.Status != runnerapi.StatusCompleted {
		t.Fatalf("%s: %s\n%s", run.Status, run.Error, log)
	}
	files, _ := filepath.Glob(data + "/Exports/*.txt")
	// Parameters are passed as they are, never run.
	if len(files) != 1 || read(t, files[0]) != "$(id)" || !exists(files[0]+".sha256") || exists(old) {
		t.Errorf("export: %v\n%s", files, log)
	}
	if read(t, data+"/Synced/file") != "data\n" || run.Steps[2].FilesAdded != 1 {
		t.Errorf("sync: %+v", run.Steps[2])
	}
	if exists(marker) || read(t, marker+".undone") != "kept\n" || len(run.PendingUndo) != 0 {
		t.Errorf("undo: %+v\n%s", run.PendingUndo, log)
	}
	if run.Steps[3].Detail != "1 files checked" || !strings.Contains(log, "hello from the script") || strings.Contains(log, "::progress") {
		t.Errorf("verify %q\n%s", run.Steps[3].Detail, log)
	}
	if exists(r.cfg.ConfigDir + "/step-state/" + run.ID) {
		t.Error("state was kept")
	}
}

func TestCustomFailuresAreUndone(t *testing.T) {
	r := newRig(t)
	r.customTypes()
	r.install("broken", "kind: file\noutput: {name: b, ext: .bin}\nrun: run.sh\n", map[string]string{
		"run.sh": "echo half > \"$SB_OUTPUT\"\necho 'it broke' >&2\nexit 3\n",
	})
	r.install("empty", "kind: file\noutput: {name: e, ext: .bin}\nrun: run.sh\n", map[string]string{"run.sh": "true\n"})
	data := r.trusted("larder")
	marker := r.base + "/marker"
	r.plan("larder", "stop_on_error: false", `  - {name: Pause, type: "custom:pause", params: {marker: "`+marker+`"}}
  - {name: Broken, type: "custom:broken", dest: B}
  - {name: Empty, type: "custom:empty", dest: E}
`)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || !strings.Contains(run.Steps[1].Error, "it broke") || !strings.Contains(run.Steps[2].Error, "did not write") {
		t.Fatalf("%+v\n%s", run.Steps, r.log(run.ID))
	}
	if left, _ := filepath.Glob(data + "/[BE]/*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if exists(marker) || !exists(marker+".undone") {
		t.Error("not undone")
	}
}

func TestFailedActionEndsTheRun(t *testing.T) {
	r := newRig(t)
	r.customTypes()
	r.install("bad", "kind: action\nrun: run.sh\nundo: undo.sh\n", map[string]string{"run.sh": "exit 1\n", "undo.sh": "echo cannot >&2\nexit 1\n"})
	r.trusted("larder")
	r.plan("larder", "stop_on_error: false", `  - {name: Bad, type: "custom:bad"}
  - {name: Sync, type: "custom:sync", dest: S}
`)
	run := r.run()
	if run.Reason != runnerapi.CodeNotRestored || run.Steps[1].State == runnerapi.StepDone || len(run.PendingUndo) != 1 || !strings.Contains(run.PendingUndo[0].Error, "cannot") {
		t.Errorf("%+v\n%s", run, r.log(run.ID))
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// gone reports whether no process, other than a zombie, has this id.
func gone(pid string) bool {
	stat, err := os.ReadFile("/proc/" + strings.TrimSpace(pid) + "/stat")
	return err != nil || strings.Contains(string(stat), ") Z ")
}

func TestStoppedScriptLeavesNothingRunning(t *testing.T) {
	for _, how := range []string{"stop", "timeout"} {
		r := newRig(t, func(c *Config) { c.ScriptGrace = 200 * time.Millisecond })
		timeout := ""
		if how == "timeout" {
			timeout = "timeout: 1s\n"
		}
		pidFile := r.base + "/pid"
		// The child ignores the polite signal.
		r.install("slow", "kind: folder\n"+timeout+"run: run.sh\n", map[string]string{
			"run.sh": "sh -c 'trap \"\" TERM; exec sleep 60' &\necho $! > " + pidFile + "\nwait\n",
		})
		r.trusted("larder")
		r.plan("larder", "", "  - {name: Slow, type: \"custom:slow\", dest: S}\n")
		run := r.start()
		waitFor(t, "the script", func() bool { b, _ := os.ReadFile(pidFile); return strings.HasSuffix(string(b), "\n") })
		if how == "stop" {
			if err := r.e.Stop(); err != nil {
				t.Fatal(err)
			}
		}
		r.e.Wait()
		done, _ := r.e.Run(run.ID)
		want := runnerapi.StatusStopped
		if how == "timeout" {
			want = runnerapi.StatusFailed
		}
		if done.Status != want {
			t.Errorf("%s: %s %s", how, done.Status, done.Error)
		}
		pid := read(t, pidFile)
		waitFor(t, "the child to die", func() bool { return gone(pid) })
	}
}

func TestCustomActionsAreUndoneAfterACrash(t *testing.T) {
	r := newRig(t)
	r.customTypes()
	marker := r.base + "/marker"
	write(t, marker, "paused")
	write(t, r.cfg.ConfigDir+"/step-state/20260101-000000-abcdef/1/was", "kept\n")
	run := runnerapi.Run{ID: "20260101-000000-abcdef", Status: runnerapi.StatusRunning, StartedAt: time.Now(),
		PendingUndo: []runnerapi.Undo{{Type: undoCustom, StepType: "pause", Step: "Pause",
			Params: `{"marker":"` + marker + `"}`, State: "20260101-000000-abcdef/1"}}}
	r.e.Shutdown()
	r.e.save(&run)
	e, err := New(r.cfg, r.e.rawDrives, r.docker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Shutdown)
	waitFor(t, "the undo", func() bool {
		done, err := e.Run(run.ID)
		return err == nil && len(done.PendingUndo) == 0 && !exists(r.cfg.ConfigDir+"/step-state/"+run.ID)
	})
	if exists(marker) || read(t, marker+".undone") != "kept\n" {
		t.Error("not undone")
	}
}

func TestUnsafeStepTypeIsNotRun(t *testing.T) {
	r := newRig(t)
	r.customTypes()
	r.trusted("larder")
	r.plan("larder", "", "  - {name: Sync, type: \"custom:sync\", dest: S}\n")
	if err := os.Chmod(r.cfg.ConfigDir+"/step-types/sync/run.sh", 0o777); err != nil {
		t.Fatal(err)
	}
	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeInvalidPlan)
	list := r.e.StepTypes()
	if len(list.Types) != 2 || len(list.Errors) != 1 {
		t.Errorf("%+v", list)
	}
}

func TestScriptOutputIsBounded(t *testing.T) {
	var got []string
	w := &boundedLines{fn: func(s string) { got = append(got, s) }}
	long := strings.Repeat("x", maxScriptLine+100)
	for _, part := range []string{"a\nb", "c\n", long, long + "\nd\r\n", "e"} {
		if n, err := w.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatal(n, err)
		}
	}
	w.flush()
	if len(got) != 5 || got[1] != "bc" || len(got[2]) != maxScriptLine || got[3] != "d" || got[4] != "e" {
		t.Errorf("%d lines: %.20q", len(got), got)
	}
}

func TestRestoreTestOfCustomSteps(t *testing.T) {
	r := newRig(t)
	r.customTypes()
	data := r.trusted("larder")
	r.plan("larder", "", `  - {name: Export, type: "custom:export", dest: Exports, params: {word: hi}}
  - {name: Sync, type: "custom:sync", dest: Synced}
`)
	if run := r.run(); run.Status != runnerapi.StatusCompleted {
		t.Fatalf("%s: %s", run.Status, run.Error)
	}
	job := r.restoreTest()
	if job.Result != runnerapi.ResultPassed || len(job.Items) != 2 {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	for _, i := range job.Items {
		switch i.Name {
		case "Sync":
			if !i.Skipped || !i.Passed {
				t.Errorf("folder step: %+v", i)
			}
		case "Export":
			if i.Skipped || i.Kind != "file" || !strings.Contains(i.Detail, "matches its checksum") {
				t.Errorf("file step: %+v", i)
			}
		}
	}

	files, _ := filepath.Glob(data + "/Exports/*.txt")
	write(t, files[0], "damaged")
	if job := r.restoreTest(); job.Result != runnerapi.ResultFailed {
		t.Errorf("a damaged custom file passed: %+v", job.Items)
	}

	r.plan("larder", "", "  - {name: Sync, type: \"custom:sync\", dest: Synced}\n")
	if job := r.restoreTest(); job.Result != runnerapi.ResultFailed || !strings.Contains(job.Error, "custom folder") {
		t.Errorf("only a folder step: %+v", job)
	}
}
