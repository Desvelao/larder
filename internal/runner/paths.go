package runner

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func readLimited(r io.Reader, max int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, max))
}

// driveDir resolves rel (a validated, relative path) below the mount point.
// Every existing component must be a real folder: a symlink planted on the
// drive could otherwise redirect writes outside it. With create, missing
// folders are made. The mount point itself is never created.
func driveDir(mount string, create bool, rel ...string) (dir string, exists bool, err error) {
	info, err := os.Stat(mount)
	if err != nil || !info.IsDir() {
		return "", false, fmt.Errorf("the drive is no longer mounted at %s", mount)
	}
	dir = mount
	exists = true
	for _, part := range strings.Split(filepath.Join(rel...), string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", false, errors.New("destination leaves the drive")
		}
		dir = filepath.Join(dir, part)
		if !exists {
			continue
		}
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				exists = false
				continue
			}
			if err := os.Mkdir(dir, 0o755); err != nil {
				return "", false, err
			}
			continue
		}
		if err != nil {
			return "", false, err
		}
		if !info.IsDir() {
			return "", false, fmt.Errorf("%s on the drive is not a folder (found a %s)", strings.TrimPrefix(dir, mount+"/"), kind(info.Mode()))
		}
	}
	return dir, exists, nil
}

func kind(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "folder"
	case m&fs.ModeSymlink != 0:
		return "symbolic link"
	case m.IsRegular():
		return "file"
	}
	return "special file"
}

// createNew writes a file that must not exist yet.
func createNew(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
}
