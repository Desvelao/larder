package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/version"
)

var partialDir = "." + version.Slug + "-partial"

type copyStats struct {
	created     int
	transferred int
	bytes       uint64
	// newer counts files left alone because the drive's copy is newer
	// (--update); newerNames holds the first of them.
	newer      int
	newerNames []string
}

// maxNewerNames bounds the newer-on-the-drive files named in a log or note.
const maxNewerNames = 20

type copyJob struct {
	source, dest string // folders; source is already resolved
	filesystem   string
	excludes     []string
	bwLimit      int
	// linkDest are folders whose unchanged files are hard linked, not copied.
	linkDest []string
}

// rsyncArgs builds the only rsync command lines the runner ever uses. There is
// deliberately no way to add a delete, mirror or in-place option.
func (j copyJob) rsyncArgs(extra ...string) []string {
	args := []string{
		"-rt",
		"--update", // never replace a newer file on the drive
		"--chmod=D755,F644",
		"--8-bit-output",
		"--stats",
		"--no-human-readable", // plain byte counts for the parser
		"--info=skip1",        // says which files --update leaves alone
	}
	switch j.filesystem {
	case "ext2", "ext3", "ext4", "btrfs", "xfs":
		args = append(args, "--links", "--safe-links")
	case "vfat", "msdos":
		args = append(args, "--modify-window=2")
	case "exfat":
		args = append(args, "--modify-window=1")
	}
	for _, x := range j.excludes {
		args = append(args, "--exclude="+x)
	}
	for _, l := range j.linkDest {
		args = append(args, "--link-dest="+l)
	}
	args = append(args, extra...)
	return append(args, "--", j.source+"/", j.dest+"/")
}

// scanCRLF splits on both \n and \r, which rsync uses to redraw progress.
func scanCRLF(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

var (
	progressLine = regexp.MustCompile(`^\s*([0-9,]+)B?\s+[0-9]+%\s`)
	escapedByte  = regexp.MustCompile(`\\#([0-7]{3})`)
	statCreated  = regexp.MustCompile(`^Number of created files: [0-9,]+(?: \((.*)\))?`)
	statRegular  = regexp.MustCompile(`reg: ([0-9,]+)`)
	statXfer     = regexp.MustCompile(`^Number of regular files transferred: ([0-9,]+)`)
	statBytes    = regexp.MustCompile(`^Total transferred file size: ([0-9,]+)`)
)

func number(s string) uint64 {
	n, _ := strconv.ParseUint(strings.ReplaceAll(s, ",", ""), 10, 64)
	return n
}

// unescape reverses rsync's \#ooo notation for control characters.
func unescape(s string) string {
	return escapedByte.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseUint(m[2:], 8, 8)
		return string([]byte{byte(n)})
	})
}

// itemFormat prints one line per changed path: change, size and name.
const (
	itemPrefix = "ITEM|"
	itemFormat = "--out-format=" + itemPrefix + "%i|%l|%n"
)

// maxChanges bounds the list of files a dry run returns per step.
const maxChanges = 500

// isFile reports whether an itemized change writes a regular file.
func isFile(change string) bool {
	return len(change) > 1 && change[1] == 'f' && (change[0] == '>' || change[0] == 'c')
}

// runRsync executes rsync, calling item for each path it changes and progress
// with the bytes transferred so far.
func runRsync(ctx context.Context, args []string, item func(change string, size uint64, name string), progress func(uint64), logf func(string)) (copyStats, error) {
	var stats copyStats
	cmd := exec.CommandContext(ctx, "rsync", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	// rsync forks; signal the whole group so no child keeps writing.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return stats, err
	}
	var errLines []string
	cmd.Stderr = &lineWriter{fn: func(s string) {
		if len(errLines) < 5 {
			errLines = append(errLines, s)
		}
		logf("rsync: " + s)
	}}
	if err := cmd.Start(); err != nil {
		return stats, fmt.Errorf("cannot start rsync: %w", err)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	sc.Split(scanCRLF)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, itemPrefix); ok {
			change, rest, _ := strings.Cut(rest, "|")
			size, name, _ := strings.Cut(rest, "|")
			item(change, number(size), unescape(name))
		} else if name, ok := strings.CutSuffix(line, " is newer"); ok {
			stats.newer++
			if len(stats.newerNames) < maxNewerNames {
				stats.newerNames = append(stats.newerNames, unescape(name))
			}
		} else if m := progressLine.FindStringSubmatch(line); m != nil {
			progress(number(m[1]))
		} else if m := statCreated.FindStringSubmatch(line); m != nil {
			if r := statRegular.FindStringSubmatch(m[1]); r != nil {
				stats.created = int(number(r[1]))
			}
		} else if m := statXfer.FindStringSubmatch(line); m != nil {
			stats.transferred = int(number(m[1]))
		} else if m := statBytes.FindStringSubmatch(line); m != nil {
			stats.bytes = number(m[1])
		}
	}
	scanErr := sc.Err()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return stats, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == 24 { // source files vanished while copying
			logf("some source files disappeared while copying; they are skipped")
			return stats, scanErr
		}
		return stats, fmt.Errorf("rsync failed (exit %d): %s", exit.ExitCode(), strings.Join(errLines, "; "))
	}
	if err != nil {
		return stats, err
	}
	return stats, scanErr
}

type lineWriter struct {
	buf []byte
	fn  func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.fn(string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
}

type preview struct {
	copyStats
	// conflicts are paths where the drive holds a different kind of entry.
	conflicts []string
	// changes are the first files that would be written.
	changes []runnerapi.Change
}

// added and updated split the transferred files the way a run reports them.
func (s copyStats) added() int   { return min(s.created, s.transferred) }
func (s copyStats) updated() int { return s.transferred - s.added() }

// previewCopy does an rsync dry run and reports what a run would do: items in
// conflict are left out of the counts, as the run leaves them out. If dest does
// not exist yet, an empty temporary folder stands in, so nothing is created on
// the drive.
func previewCopy(ctx context.Context, j copyJob, destExists bool) (preview, error) {
	if !destExists {
		tmp, err := os.MkdirTemp("", "backup-empty-*")
		if err != nil {
			return preview{}, err
		}
		defer os.Remove(tmp)
		j.dest = tmp
	}
	p, err := dryRun(ctx, j)
	// A conflicting folder makes rsync fail on its children; the conflict
	// itself is what gets reported.
	if err != nil && len(p.conflicts) == 0 {
		return p, err
	}
	if len(p.conflicts) == 0 {
		return p, nil
	}
	conflicts := p.conflicts
	for _, c := range conflicts {
		j.protect(c)
	}
	p, err = dryRun(ctx, j)
	p.conflicts = conflicts
	return p, err
}

func dryRun(ctx context.Context, j copyJob) (preview, error) {
	var p preview
	var errLog []string
	stats, err := runRsync(ctx, j.rsyncArgs("--dry-run", itemFormat),
		func(change string, size uint64, name string) {
			name = strings.TrimSuffix(name, "/")
			if name == "." || name == "" {
				return
			}
			src, serr := os.Lstat(filepath.Join(j.source, name))
			dst, derr := os.Lstat(filepath.Join(j.dest, name))
			if serr == nil && derr == nil && src.Mode().Type() != dst.Mode().Type() {
				p.conflicts = append(p.conflicts, name)
			} else if isFile(change) && len(p.changes) < maxChanges {
				action := "update"
				if strings.Contains(change, "+++") {
					action = "add"
				}
				p.changes = append(p.changes, runnerapi.Change{Path: name, Action: action, Bytes: size})
			}
		},
		func(uint64) {}, func(s string) { errLog = append(errLog, s) })
	p.copyStats = stats
	return p, err
}

// protect leaves the entry at name alone. rsync applies the first pattern that
// matches, so this goes ahead of the plan's own patterns.
func (j *copyJob) protect(name string) {
	j.excludes = append([]string{excludeFor(name)}, j.excludes...)
}

// excludeFor returns a pattern matching exactly the relative path name.
func excludeFor(name string) string {
	if strings.ContainsAny(name, "*?[") {
		name = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(name)
	}
	return "/" + name
}

// copyFolder performs one copy step. Existing files are never deleted: entries
// whose kind differs between server and drive are left alone and reported.
//
// Known limit: the kinds are compared by a dry run before the copy. rsync reads
// the source again, so an entry that changes kind in between is not protected;
// rsync would then replace a file or an empty folder to make way.
func copyFolder(ctx context.Context, j copyJob, onFile func(string), progress func(uint64), logf func(string)) (copyStats, []string, error) {
	pre, err := previewCopy(ctx, j, true)
	if err != nil {
		return copyStats{}, nil, err
	}
	for _, c := range pre.conflicts {
		j.protect(c)
	}
	collisions, err := caseCollisions(ctx, j)
	if err != nil {
		return copyStats{}, nil, err
	}
	for _, c := range collisions {
		j.protect(c)
	}
	extra := []string{
		"--partial-dir=" + partialDir,
		"--info=progress2", "--no-inc-recursive", "--outbuf=N",
		itemFormat,
	}
	if j.bwLimit > 0 {
		extra = append(extra, "--bwlimit="+strconv.Itoa(j.bwLimit))
	}
	var files []string
	stats, err := runRsync(ctx, j.rsyncArgs(extra...), func(change string, _ uint64, name string) {
		if isFile(change) {
			files = append(files, name)
			onFile(name)
		}
	}, progress, logf)
	if err == nil && len(pre.conflicts) > 0 {
		shown := pre.conflicts
		if len(shown) > 5 {
			shown = shown[:5]
		}
		for _, c := range pre.conflicts {
			logf("not copied, the drive has a different kind of entry at: " + c)
		}
		err = fmt.Errorf("%d item(s) not copied because the drive has a file where the server has a folder (or the reverse); the existing ones were kept: %s",
			len(pre.conflicts), strings.Join(shown, ", "))
	}
	if err == nil && len(collisions) > 0 {
		for _, c := range collisions {
			logf("not copied, the name differs only in case from another one and the drive ignores case: " + c)
		}
		err = fmt.Errorf("%d item(s) not copied because their names differ only in upper and lower case from others, which this %s drive cannot keep apart: %s",
			len(collisions), j.filesystem, strings.Join(collisions[:min(len(collisions), 5)], ", "))
	}
	return stats, files, err
}

// caseInsensitiveFS are drive file systems where names differing only in case
// are one file.
var caseInsensitiveFS = map[string]bool{"vfat": true, "msdos": true, "exfat": true, "ntfs": true, "ntfs3": true}

// caseCollisions lists source entries whose name differs only in case from an
// earlier one in the same folder; on a case-insensitive drive both would land
// in one file. Listing every entry rsync would copy keeps the plan's excludes.
func caseCollisions(ctx context.Context, j copyJob) ([]string, error) {
	if !caseInsensitiveFS[j.filesystem] {
		return nil, nil
	}
	tmp, err := os.MkdirTemp("", "backup-empty-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	j.dest, j.linkDest = tmp, nil
	seen := map[string]string{}
	var collisions []string
	_, err = runRsync(ctx, j.rsyncArgs("--dry-run", itemFormat), func(_ string, _ uint64, name string) {
		name = strings.TrimSuffix(name, "/")
		if name == "." || name == "" {
			return
		}
		for _, c := range collisions { // inside a folder already left out
			if strings.HasPrefix(name, c+"/") {
				return
			}
		}
		key := strings.ToLower(name)
		if first, ok := seen[key]; ok && first != name {
			collisions = append(collisions, name)
			return
		}
		seen[key] = name
	}, func(uint64) {}, func(string) {})
	return collisions, err
}

func copyDest(p *plan.Plan, s plan.Step) []string { return []string{p.Target.Root, s.Dest} }

func isMissing(err error) bool { return errors.Is(err, fs.ErrNotExist) }
