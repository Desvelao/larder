package runner

// The runner's part of a configuration export: the trusted drive list and the
// stored keys, which only the runner may write.

import (
	"slices"

	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

// ExportDrives returns the trusted drives and the stored keys.
func (e *Engine) ExportDrives() (runnerapi.DriveConfig, error) {
	out := runnerapi.DriveConfig{Keys: map[string]string{}}
	var err error
	if out.Drives, err = e.trust.List(); err != nil {
		return out, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	for _, d := range out.Drives {
		if key, ok := e.readKey(d.UUID); ok {
			out.Keys[d.UUID] = key
		}
	}
	return out, nil
}

// ImportDrives adds drives and keys that are missing. Nothing that exists is
// changed; conflicts are reported. Without apply it only reports.
func (e *Engine) ImportDrives(r runnerapi.ImportDrivesRequest) ([]runnerapi.ImportItem, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if r.Apply && e.busy() {
		return nil, apiErr(runnerapi.CodeBusy, "wait until the running backup or restore has finished")
	}
	have, err := e.trust.List()
	if err != nil {
		return nil, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	out := []runnerapi.ImportItem{}
	for _, d := range r.Config.Drives {
		item := runnerapi.ImportItem{Kind: "drive", Name: d.Name, Action: runnerapi.ImportAdd}
		same := slices.IndexFunc(have, func(x trust.Drive) bool { return x.UUID == d.UUID })
		switch {
		case same >= 0 && have[same].Name == d.Name:
			item.Action = runnerapi.ImportSame
		case same >= 0:
			item.Action, item.Note = runnerapi.ImportSkip, "this drive is already trusted as "+have[same].Name
		case slices.ContainsFunc(have, func(x trust.Drive) bool { return x.Name == d.Name }):
			item.Action, item.Note = runnerapi.ImportSkip, "another drive already has this name"
		case !uuidPattern.MatchString(d.UUID):
			item.Action, item.Note = runnerapi.ImportSkip, "invalid drive id"
		default:
			// The same checks as a damaged list apply to an imported entry.
			if err := d.Check(); err != nil {
				item.Action, item.Note = runnerapi.ImportSkip, err.Error()
			} else if r.Apply {
				if err := e.trust.Add(d); err != nil {
					item.Action, item.Note = runnerapi.ImportSkip, err.Error()
				}
			}
			if item.Action == runnerapi.ImportAdd {
				have = append(have, d)
			}
		}
		out = append(out, item)
		key, ok := r.Config.Keys[d.UUID]
		if !ok || item.Action == runnerapi.ImportSkip {
			continue
		}
		k := runnerapi.ImportItem{Kind: "key", Name: d.Name, Action: runnerapi.ImportAdd}
		current, stored := e.readKey(d.UUID)
		normal, err := normalKey(key)
		switch {
		case err != nil:
			k.Action, k.Note = runnerapi.ImportSkip, "not a valid key"
		case stored && current == normal:
			k.Action = runnerapi.ImportSame
		case stored:
			k.Action, k.Note = runnerapi.ImportSkip, "a different key is already stored"
		case r.Apply:
			if err := e.writeKey(d.UUID, normal); err != nil {
				k.Action, k.Note = runnerapi.ImportSkip, err.Error()
			}
		}
		out = append(out, k)
	}
	return out, nil
}
