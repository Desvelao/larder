package runner

// Browsing a drive and copying from it back to the server. Restores only ever
// write into a new folder below the restore folder, never over live data.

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
	"syscall"

	"server-backup/internal/drive"
	"server-backup/internal/runnerapi"
)

const (
	maxEntries  = 2000
	maxRestores = 200
)

// cleanRel checks a path relative to the top of a drive. "" is the top.
func cleanRel(rel string) (string, error) {
	if rel == "" {
		return "", nil
	}
	clean := path.Clean(rel)
	if path.IsAbs(rel) || slices.Contains(strings.Split(rel, "/"), "..") || strings.ContainsRune(rel, 0) || clean == "." {
		return "", apiErr(runnerapi.CodeBadRequest, "invalid path %q", rel)
	}
	return clean, nil
}

// driveEntry finds rel on the drive without following any symbolic link.
func driveEntry(mount, rel string) (string, fs.FileInfo, error) {
	parent, name := path.Split(rel)
	dir, exists, err := driveDir(mount, false, parent)
	if err != nil {
		return "", nil, apiErr(runnerapi.CodeBadRequest, "%v", err)
	}
	full := filepath.Join(dir, name)
	var info fs.FileInfo
	if exists {
		info, err = os.Lstat(full)
	}
	if !exists || errors.Is(err, fs.ErrNotExist) {
		return "", nil, apiErr(runnerapi.CodeNotFound, "%q is not on the drive", rel)
	}
	if err != nil {
		return "", nil, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	return full, info, nil
}

func entryKind(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "folder"
	case m.IsRegular():
		return "file"
	}
	return "other"
}

// Browse lists one folder of a trusted drive.
func (e *Engine) Browse(ctx context.Context, uuid, rel string) (runnerapi.Listing, error) {
	out := runnerapi.Listing{Entries: []runnerapi.Entry{}}
	rel, err := cleanRel(rel)
	if err != nil {
		return out, err
	}
	out.Path = rel
	e.mu.Lock()
	ejecting := e.ejectng
	e.mu.Unlock()
	if ejecting {
		return out, apiErr(runnerapi.CodeBusy, "a drive is being ejected")
	}
	e.use.RLock()
	defer e.use.RUnlock()
	if _, err := e.trustedDrive(ctx, uuid); err != nil {
		return out, err
	}
	d, err := e.mount(ctx, uuid)
	if err != nil {
		return out, apiErr(runnerapi.CodeNoDrive, "%v", err)
	}
	dir := d.MountPoint
	if rel != "" {
		full, info, err := driveEntry(d.MountPoint, rel)
		if err != nil {
			return out, err
		}
		if !info.IsDir() {
			return out, apiErr(runnerapi.CodeBadRequest, "%q is not a folder", rel)
		}
		dir = full
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, apiErr(runnerapi.CodeInternal, "cannot read the folder: %v", err)
	}
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
	})
	if len(entries) > maxEntries {
		entries, out.Truncated = entries[:maxEntries], true
	}
	for _, x := range entries {
		info, err := x.Info()
		if err != nil {
			continue
		}
		out.Entries = append(out.Entries, runnerapi.Entry{Name: x.Name(), Kind: entryKind(info.Mode()),
			Size: uint64(max(info.Size(), 0)), Modified: info.ModTime()})
	}
	return out, nil
}

// selection cleans the requested paths and drops those inside another one.
func selection(paths []string) ([]string, error) {
	if len(paths) == 0 || len(paths) > maxRestores {
		return nil, apiErr(runnerapi.CodeBadRequest, "choose between 1 and %d files or folders", maxRestores)
	}
	var clean []string
	for _, p := range paths {
		c, err := cleanRel(p)
		if err != nil || c == "" {
			return nil, apiErr(runnerapi.CodeBadRequest, "invalid path %q", p)
		}
		clean = append(clean, c)
	}
	slices.Sort(clean)
	clean = slices.Compact(clean)
	return slices.DeleteFunc(clean, func(p string) bool {
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			if slices.Contains(clean, parent) {
				return true
			}
		}
		return false
	}), nil
}

// restoreRoot returns the restore folder, which must be a real folder.
func (e *Engine) restoreRoot() (string, error) {
	dir := e.cfg.RestoreDir
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return "", fmt.Errorf("cannot create the restore folder %s: %w", dir, err)
		}
		return dir, e.own(dir)
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s must be a folder, not a %s", dir, kind(info.Mode()))
	}
	return dir, nil
}

func (e *Engine) owner() (uid, gid int, ok bool) {
	u, g, found := strings.Cut(e.cfg.RestoreOwner, ":")
	uid, err1 := strconv.Atoi(u)
	gid, err2 := strconv.Atoi(g)
	return uid, gid, found && err1 == nil && err2 == nil
}

// own gives a restored folder to the configured user.
func (e *Engine) own(path string) error {
	if uid, gid, ok := e.owner(); ok {
		return os.Lchown(path, uid, gid)
	}
	return nil
}

// restoreArgs copies one entry from the drive into the folder dest. Existing
// files are never replaced, and links on the drive are not recreated.
func (e *Engine) restoreArgs(source, dest string, extra ...string) []string {
	args := []string{"-rt", "--ignore-existing", "--chmod=D755,F644", "--8-bit-output", "--stats",
		"--no-human-readable", "--exclude=" + partialDir}
	if uid, gid, ok := e.owner(); ok {
		args = append(args, "--owner", "--group", fmt.Sprintf("--chown=%d:%d", uid, gid))
	}
	if e.cfg.BWLimitKBps > 0 {
		args = append(args, "--bwlimit="+strconv.Itoa(e.cfg.BWLimitKBps))
	}
	return append(append(args, extra...), "--", source, dest+"/")
}

func freeSpace(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// Restore copies files and folders from a trusted drive into a new folder
// below the restore folder.
func (e *Engine) Restore(ctx context.Context, req runnerapi.RestoreRequest) (*runnerapi.Job, error) {
	paths, err := selection(req.Paths)
	if err != nil {
		return nil, err
	}
	job := runnerapi.Job{Kind: runnerapi.JobRestore, DriveUUID: req.UUID, StartedBy: req.StartedBy, Requested: paths}
	return e.startJob(ctx, job, func(d drive.Drive) (jobWork, error) {
		for _, p := range paths {
			_, info, err := driveEntry(d.MountPoint, p)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return nil, apiErr(runnerapi.CodeBadRequest, "%q is a %s and cannot be restored", p, kind(info.Mode()))
			}
		}
		return func(ctx context.Context, a *activeJob, d drive.Drive) error {
			return e.restore(ctx, a, d, paths)
		}, nil
	})
}

func (e *Engine) restore(ctx context.Context, a *activeJob, d drive.Drive, paths []string) error {
	root, err := e.restoreRoot()
	if err != nil {
		return err
	}
	// Measure first, so that a restore never fills the server halfway.
	sizes := make([]uint64, len(paths))
	var total uint64
	empty, err := os.MkdirTemp("", "backup-empty-*")
	if err != nil {
		return err
	}
	defer os.Remove(empty)
	for i, p := range paths {
		full, _, err := driveEntry(d.MountPoint, p)
		if err != nil {
			return err
		}
		stats, err := runRsync(ctx, e.restoreArgs(full, empty, "--dry-run"), func(string, uint64, string) {}, func(uint64) {}, func(string) {})
		if err != nil {
			return err
		}
		sizes[i] = stats.bytes
		total += stats.bytes
	}
	free, err := freeSpace(root)
	if err != nil {
		return err
	}
	if total > free {
		return fmt.Errorf("not enough space on the server: needs %s, only %s free. Nothing was restored", FormatBytes(total), FormatBytes(free))
	}

	target := filepath.Join(root, a.job.ID+"-"+a.job.DriveName)
	if err := os.Mkdir(target, 0o755); err != nil {
		return err
	}
	if err := e.own(target); err != nil {
		return err
	}
	e.updateJob(a, func(j *runnerapi.Job) { j.Target, j.Bytes = target, total })
	a.logf("Restoring %d item(s), %s, from drive %s into %s", len(paths), FormatBytes(total), a.job.DriveName, target)

	var done uint64
	var failed []string
	for i, p := range paths {
		err := func() error {
			full, _, err := driveEntry(d.MountPoint, p)
			if err != nil {
				return err
			}
			// Recreate the folders above the item inside the target.
			dest := target
			for _, part := range strings.Split(path.Dir(p), "/") {
				if part == "." {
					continue
				}
				dest = filepath.Join(dest, part)
				if err := os.Mkdir(dest, 0o755); err == nil {
					if err := e.own(dest); err != nil {
						return err
					}
				} else if !errors.Is(err, fs.ErrExist) {
					return err
				}
			}
			a.logf("copy %s", p)
			args := e.restoreArgs(full, dest, "--info=progress2", "--no-inc-recursive", "--outbuf=N", itemFormat)
			stats, err := runRsync(ctx, args, func(change string, _ uint64, name string) {
				if isFile(change) {
					e.updateJob(a, func(j *runnerapi.Job) { j.CurrentFile = name })
				}
			}, func(n uint64) {
				e.updateJob(a, func(j *runnerapi.Job) {
					j.Percent = max(j.Percent, 100*float64(done+min(n, sizes[i]))/float64(max(total, 1)))
				})
			}, func(m string) { a.logf("%s", m) })
			e.updateJob(a, func(j *runnerapi.Job) {
				j.Files += stats.transferred
				if err == nil {
					j.Items = append(j.Items, runnerapi.JobItem{Name: p, Kind: "files", Passed: true,
						Detail: fmt.Sprintf("%d file(s), %s", stats.transferred, FormatBytes(stats.bytes))})
				}
			})
			return err
		}()
		done += sizes[i]
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			a.logf("FAILED %s: %v", p, err)
			failed = append(failed, p)
			e.updateJob(a, func(j *runnerapi.Job) {
				j.Items = append(j.Items, runnerapi.JobItem{Name: p, Kind: "files", Detail: err.Error()})
			})
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d item(s) could not be restored: %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}
