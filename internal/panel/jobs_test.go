package panel

import (
	"context"
	"testing"
	"time"

	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

func (f *fakeRunner) Jobs(context.Context) ([]runnerapi.Job, error) { return f.jobs, nil }

func (f *fakeRunner) Restore(_ context.Context, r runnerapi.RestoreRequest) (runnerapi.Job, error) {
	f.restores = append(f.restores, r)
	return runnerapi.Job{ID: "20260101-000000-aaaaaa", Kind: runnerapi.JobRestore}, nil
}

func (f *fakeRunner) Browse(_ context.Context, uuid, path string) (runnerapi.Listing, error) {
	return runnerapi.Listing{Path: uuid + ":" + path}, nil
}

func TestRestoreRoutes(t *testing.T) {
	r := newRig(t)
	b := r.admin()
	if out := b.want(200, "GET", "/api/drives/abc/files?path=a%2Fb%20c", nil); out["path"] != "abc:a/b c" {
		t.Fatalf("%v", out)
	}
	b.want(200, "POST", "/api/restore", map[string]any{"uuid": "abc", "paths": []string{"x"}})
	if len(r.runner.restores) != 1 || r.runner.restores[0].StartedBy == "" {
		t.Fatalf("%+v", r.runner.restores)
	}
	// A client cannot choose where files are restored to.
	b.want(400, "POST", "/api/restore", map[string]any{"uuid": "abc", "paths": []string{"x"}, "target": "/srv/data/documents"})
	if jobs, err := r.s.store.Jobs(10); err != nil || len(jobs) != 1 {
		t.Fatalf("%v %v", err, jobs)
	}
}

func TestRestoreTestReminder(t *testing.T) {
	now := time.Now()
	drives := []runnerapi.TrustedState{{Drive: trust.Drive{UUID: "a"}}, {Drive: trust.Drive{UUID: "b"}}}
	backups := map[string]runnerapi.Run{"a": {}}
	test := func(result string, age time.Duration) runnerapi.Job {
		return runnerapi.Job{Kind: runnerapi.JobRestoreTest, DriveUUID: "a", Result: result, StartedAt: now.Add(-age)}
	}
	for name, tc := range map[string]struct {
		jobs []runnerapi.Job
		due  bool
	}{
		"never tested":         {nil, true},
		"passed recently":      {[]runnerapi.Job{test("passed", time.Hour)}, false},
		"passed long ago":      {[]runnerapi.Job{test("passed", 31*24*time.Hour)}, true},
		"cut short":            {[]runnerapi.Job{test("", time.Hour)}, true},
		"a restore is no test": {[]runnerapi.Job{{Kind: runnerapi.JobRestore, DriveUUID: "a", StartedAt: now}}, true},
	} {
		got := restoreChecks(drives, backups, tc.jobs, now)
		if got["a"].Due != tc.due || got["b"].Due {
			t.Errorf("%s: %+v", name, got)
		}
	}
	got := restoreChecks(drives, backups, []runnerapi.Job{test("failed", time.Hour), test("passed", 2*time.Hour)}, now)
	if got["a"].Last.Result != "failed" {
		t.Error("the latest result must win")
	}
}
