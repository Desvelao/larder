package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// hashFile returns the SHA-256 and size of a file. With fromDisk, cached pages
// are dropped first so the bytes are really read back from the drive.
func hashFile(ctx context.Context, path string, fromDisk bool) (string, uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	if fromDisk {
		dropCache(f)
	}
	h := newHash()
	n, err := io.Copy(h, &ctxReader{ctx, f})
	if err != nil {
		return "", 0, err
	}
	return hexSum(h.Sum(nil)), uint64(n), nil
}

// dropCache makes the next read of f come from the disk.
func dropCache(f *os.File) {
	_ = f.Sync()
	_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// copied records a finished copy step for the verify step.
type copied struct {
	source, dest string
	files        []string // transferred in this run, relative
	started      time.Time
}

type pair struct{ source, dest string }

func sameVersion(a, b fs.FileInfo) bool {
	d := a.ModTime().Sub(b.ModTime())
	return a.Size() == b.Size() && d.Abs() <= 2*time.Second
}

// candidates lists copies that ought to be identical: files transferred in this
// run (unless the source changed since), then files already up to date.
func candidates(ctx context.Context, steps []copied) (fresh, older []pair, err error) {
	for _, c := range steps {
		isFresh := map[string]bool{}
		for _, rel := range c.files {
			isFresh[rel] = true
			src := filepath.Join(c.source, rel)
			info, err := os.Lstat(src)
			if err == nil && info.Mode().IsRegular() && info.ModTime().Before(c.started) {
				fresh = append(fresh, pair{src, filepath.Join(c.dest, rel)})
			}
		}
		err := filepath.WalkDir(c.source, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			rel := strings.TrimPrefix(path, c.source+"/")
			if isFresh[rel] {
				return nil
			}
			src, serr := d.Info()
			dst, derr := os.Lstat(filepath.Join(c.dest, rel))
			if serr == nil && derr == nil && dst.Mode().IsRegular() && sameVersion(src, dst) {
				older = append(older, pair{path, filepath.Join(c.dest, rel)})
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	return fresh, older, nil
}

// verifyCopies compares checksums of a random sample of copied files, and of
// every dump written in this run.
func verifyCopies(ctx context.Context, sample int, steps []copied, dumps []artifact, progress func(done, total int, file string), logf func(string)) (checked int, err error) {
	fresh, older, err := candidates(ctx, steps)
	if err != nil {
		return 0, err
	}
	shuffle := func(p []pair) { rand.Shuffle(len(p), func(i, j int) { p[i], p[j] = p[j], p[i] }) }
	shuffle(fresh)
	shuffle(older)
	// Prefer new files, but keep a quarter of the sample for older ones.
	nFresh := min(len(fresh), max(sample-min(len(older), sample/4), 0))
	picked := append(fresh[:nFresh:nFresh], older[:min(len(older), sample-nFresh)]...)

	var bad []string
	total := len(picked) + len(dumps)
	for i, p := range picked {
		progress(i, total, p.dest)
		want, _, err := hashFile(ctx, p.source, false)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed from the server since it was copied
		}
		if err != nil {
			return checked, err
		}
		got, _, err := hashFile(ctx, p.dest, true)
		if ctx.Err() != nil {
			return checked, ctx.Err()
		}
		checked++
		if err != nil || got != want {
			logf("verification failed: " + p.dest)
			bad = append(bad, p.dest)
		}
	}
	for i, d := range dumps {
		progress(len(picked)+i, total, d.path)
		got, _, err := hashFile(ctx, d.path, true)
		if ctx.Err() != nil {
			return checked, ctx.Err()
		}
		checked++
		if err != nil || got != d.sha256 {
			logf("verification failed: " + d.path)
			bad = append(bad, d.path)
		}
	}
	if len(bad) > 0 {
		return checked, fmt.Errorf("%d of %d checked files do not match, for example %s", len(bad), checked, filepath.Base(bad[0]))
	}
	return checked, nil
}
