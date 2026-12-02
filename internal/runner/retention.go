package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

const stampLayout = "20060102-150405"

// dated is a dump file and the time in its name.
type dated struct {
	name string
	at   time.Time
	n    int // tells apart dumps made within one second
}

// retained returns the names that survive r: the newest KeepLast, plus the
// newest of each of the latest KeepMonthly months and KeepYearly years that
// have a dump.
func retained(dumps []dated, r plan.Retention) map[string]bool {
	sorted := slices.Clone(dumps)
	slices.SortFunc(sorted, func(a, b dated) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return b.n - a.n
	})
	keep := map[string]bool{}
	for _, d := range sorted[:min(r.KeepLast, len(sorted))] {
		keep[d.name] = true
	}
	newestPer := func(layout string, count int) {
		last := ""
		for _, d := range sorted {
			period := d.at.Format(layout)
			if period == last {
				continue
			}
			if count == 0 {
				return
			}
			keep[d.name], last = true, period
			count--
		}
	}
	newestPer("2006-01", r.KeepMonthly)
	newestPer("2006", r.KeepYearly)
	return keep
}

// datedDumps lists the files retention may consider: regular files directly in
// dir, named as this step names its dumps, each with its checksum file.
// Anything else is never touched.
func datedDumps(dir string, s plan.Step) ([]dated, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	regular := map[string]bool{}
	for _, x := range entries {
		if !x.Type().IsRegular() {
			continue
		}
		// An empty checksum file is as good as none.
		if info, err := x.Info(); err != nil || strings.HasSuffix(x.Name(), ".sha256") && info.Size() == 0 {
			continue
		}
		regular[x.Name()] = true
	}
	pattern := artifactPattern(plan.ArtifactName(s))
	var out []dated
	for name := range regular {
		m := pattern.FindStringSubmatch(name)
		if m == nil || !regular[name+".sha256"] {
			continue
		}
		// Names carry the local time, as newArtifact writes it.
		at, err := time.ParseInLocation(stampLayout, m[1], time.Local)
		if err != nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		out = append(out, dated{name, at, n})
	}
	slices.SortFunc(out, func(a, b dated) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// previewRemovals lists the dumps a run made now would prune.
func previewRemovals(d drive.Drive, dir string, exists bool, s plan.Step) ([]string, error) {
	if !exists {
		return nil, nil
	}
	dumps, err := datedDumps(dir, s)
	if err != nil {
		return nil, err
	}
	// The dump the run would write counts towards the rule.
	next := dated{name: "", at: time.Now().Truncate(time.Second)}
	keep := retained(append(slices.Clone(dumps), next), *s.Retention)
	rel := strings.TrimPrefix(strings.TrimPrefix(dir, d.MountPoint), "/")
	var out []string
	for _, x := range dumps {
		if !keep[x.name] {
			out = append(out, path.Join(rel, x.name))
		}
	}
	return out, nil
}

// pruneAll applies every retention rule to the dumps the run has just written.
// With pruneDir it is the only code that deletes anything on a drive.
func (e *Engine) pruneAll(ctx context.Context, a *activeRun, p *plan.Plan, d drive.Drive, written []artifact) error {
	var failed []string
	for _, art := range written {
		s := p.Steps[art.step]
		if s.Retention == nil {
			continue
		}
		n, err := e.prune(ctx, a, p, d, s, filepath.Base(art.path))
		e.update(a, func(r *runnerapi.Run) {
			st := &r.Steps[art.step]
			st.FilesDeleted = n
			if n > 0 {
				st.Detail += fmt.Sprintf(", %d old dump(s) removed", n)
			}
			r.FilesDeleted += n
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			a.logf("%s: retention failed: %v", s.Name, err)
			failed = append(failed, s.Name+": "+err.Error())
		}
	}
	if len(failed) > 0 {
		return fail(runnerapi.CodeStepFailed, "the backup was made, but old dumps could not be pruned (%s)", strings.Join(failed, "; "))
	}
	return nil
}

func (e *Engine) prune(ctx context.Context, a *activeRun, p *plan.Plan, d drive.Drive, s plan.Step, newest string) (int, error) {
	if !e.present(ctx, d) {
		a.cancel(errUnplugged)
		return 0, errUnplugged
	}
	// Resolved again: no symbolic link may lead the deletion elsewhere.
	dir, exists, err := driveDir(d.MountPoint, false, copyDest(p, s)...)
	if err != nil || !exists {
		return 0, errors.Join(err, errors.New("the dump folder is not available"))
	}
	return pruneDir(ctx, dir, s, newest, func(name string) {
		a.logf("%s: removed old dump %s", s.Name, strings.TrimPrefix(filepath.Join(dir, name), d.MountPoint+"/"))
	})
}

// pruneDir applies s's retention rule to one folder. The file named newest is
// always kept.
func pruneDir(ctx context.Context, dir string, s plan.Step, newest string, removedFile func(name string)) (int, error) {
	dumps, err := datedDumps(dir, s)
	if err != nil {
		return 0, err
	}
	keep := retained(dumps, *s.Retention)
	removed := 0
	for _, x := range dumps {
		if keep[x.name] || x.name == newest {
			continue
		}
		if ctx.Err() != nil {
			return removed, ctx.Err()
		}
		file := filepath.Join(dir, x.name)
		if err := os.Remove(file); err != nil {
			return removed, err
		}
		removed++
		removedFile(x.name)
		if err := os.Remove(file + ".sha256"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
	}
	return removed, nil
}
