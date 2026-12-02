package panel

import (
	"context"
	"strings"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

func (f *fakeRunner) SetDrive(context.Context, runnerapi.DriveSettings) error { return nil }
func (f *fakeRunner) RemoveDrive(_ context.Context, name string) error {
	f.removed = append(f.removed, name)
	return nil
}
func (f *fakeRunner) RenameDrive(context.Context, string, string) error { return nil }
func (f *fakeRunner) Eject(_ context.Context, uuid string) error {
	f.ejected = append(f.ejected, uuid)
	return nil
}
func (f *fakeRunner) Estimate(context.Context, runnerapi.PlanRequest) (runnerapi.Estimate, error) {
	return runnerapi.Estimate{}, nil
}
func (f *fakeRunner) Stop(context.Context) error { return nil }
func (f *fakeRunner) Run(context.Context, string) (runnerapi.Run, error) {
	return runnerapi.Run{}, nil
}
func (f *fakeRunner) Log(context.Context, string, int64) (runnerapi.LogChunk, error) {
	return runnerapi.LogChunk{}, nil
}
func (f *fakeRunner) JobLog(context.Context, string, int64) (runnerapi.LogChunk, error) {
	return runnerapi.LogChunk{}, nil
}
func (f *fakeRunner) RestoreTest(context.Context, runnerapi.RestoreTestRequest) (runnerapi.Job, error) {
	return runnerapi.Job{ID: "t"}, nil
}
func (f *fakeRunner) Health(context.Context) (runnerapi.Health, error) {
	return runnerapi.Health{}, nil
}
func (f *fakeRunner) StepTypes(context.Context) (runnerapi.StepTypes, error) {
	return runnerapi.StepTypes{}, nil
}
func (f *fakeRunner) ValidateDumps(_ context.Context, y string) (plan.DumpsResult, error) {
	if strings.Contains(y, "bad") {
		return plan.DumpsResult{Errors: []plan.Issue{{Message: "bad"}}}, nil
	}
	return plan.DumpsResult{Valid: true}, nil
}
func (f *fakeRunner) RunDump(context.Context, string) error { return nil }
func (f *fakeRunner) Candidates(context.Context) ([]runnerapi.Candidate, error) {
	return nil, nil
}
func (f *fakeRunner) FormatDrive(context.Context, runnerapi.FormatRequest) (runnerapi.Formatted, error) {
	return runnerapi.Formatted{UUID: "u", Key: "THE-SECRET-KEY"}, nil
}
func (f *fakeRunner) TrustEncrypted(context.Context, runnerapi.TrustEncryptedRequest) error {
	return nil
}
func (f *fakeRunner) Unlock(context.Context, runnerapi.UnlockRequest) error { return nil }
func (f *fakeRunner) ExportDrives(context.Context) (runnerapi.DriveConfig, error) {
	return f.drives, nil
}
func (f *fakeRunner) ImportDrives(_ context.Context, r runnerapi.ImportDrivesRequest) ([]runnerapi.ImportItem, error) {
	if r.Apply {
		f.drives = r.Config
	}
	return []runnerapi.ImportItem{}, nil
}
