package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

// A snapshot step writes each run into its own dated folder. Unchanged files
// are hard links to an earlier folder, so they take no extra space.
const (
	snapshotLayout = "20060102-150405"
	// partialSuffix marks a snapshot that is not complete. It is kept.
	partialSuffix = ".partial"
)

var snapshotName = regexp.MustCompile(`^([0-9]{8}-[0-9]{6})(?:-([0-9]+))?(\.partial)?$`)

// hardLinkFS are the file systems with hard links.
var hardLinkFS = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "btrfs": true, "xfs": true, "ntfs": true, "ntfs3": true}

func checkHardLinks(p *plan.Plan, d drive.Drive) error {
	for _, s := range p.Steps {
		if s.Snapshot && !hardLinkFS[d.Filesystem] {
			return fail(runnerapi.CodeNoHardLinks, "step %q keeps snapshots, which need hard links; a %s drive has none (use ext4, NTFS, btrfs or xfs, or remove snapshot). Nothing was copied.", s.Name, d.Filesystem)
		}
	}
	return nil
}

// newestSnapshot returns the latest real folder in dir that is complete, or
// the latest unfinished one.
func newestSnapshot(dir string, partial bool) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	var best, bestKey string
	for _, x := range entries {
		m := snapshotName.FindStringSubmatch(x.Name())
		if m == nil || !x.IsDir() || (m[3] != "") != partial {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if key := fmt.Sprintf("%s-%06d", m[1], n); key > bestKey {
			best, bestKey = filepath.Join(dir, x.Name()), key
		}
	}
	return best, best != ""
}

// latestSnapshot is the newest complete snapshot in dir.
func latestSnapshot(dir string) (string, bool) { return newestSnapshot(dir, false) }

// linkSources are the folders a new snapshot may link to: the last complete
// one, and the last unfinished one so that its files are not copied again.
func linkSources(dir string) []string {
	var out []string
	for _, partial := range []bool{false, true} {
		if s, ok := newestSnapshot(dir, partial); ok {
			out = append(out, s)
		}
	}
	return out
}

type snapshotDir struct{ partial, final string }

// newSnapshot creates the folder of a new snapshot under its unfinished name.
func newSnapshot(dir string, now time.Time) (snapshotDir, error) {
	stamp := now.Format(snapshotLayout)
	name := stamp
	for i := 2; ; i++ {
		s := snapshotDir{filepath.Join(dir, name+partialSuffix), filepath.Join(dir, name)}
		_, err := os.Lstat(s.final)
		if errors.Is(err, fs.ErrNotExist) {
			err = os.Mkdir(s.partial, 0o755)
			if err == nil {
				return s, nil
			}
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return s, err
		}
		name = stamp + "-" + strconv.Itoa(i)
	}
}

// finish gives a complete snapshot its final name.
func (s snapshotDir) finish() error {
	if _, err := os.Lstat(s.final); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot finish the snapshot: %s is in the way", strings.TrimSuffix(filepath.Base(s.final), partialSuffix))
	}
	return os.Rename(s.partial, s.final)
}
