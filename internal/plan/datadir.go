package plan

import (
	"fmt"
	"path"
	"strings"
)

// DefaultDataDir is the data folder unless DATA_DIR names another one.
const DefaultDataDir = "/srv/data"

// CheckDataDir rejects a data folder that is not a plain absolute path, or is
// the whole file system.
func CheckDataDir(dir string) error {
	if !path.IsAbs(dir) || path.Clean(dir) != dir || dir == "/" {
		return fmt.Errorf("%q must be an absolute folder other than /, without a trailing slash or \"..\"", dir)
	}
	return nil
}

// ParseSourceDirs reads SOURCE_DIRS: comma-separated folders, besides the data
// folder, that plan sources may come from. Each must pass CheckDataDir.
func ParseSourceDirs(s string) ([]string, error) {
	dirs := []string{}
	for _, d := range strings.Split(s, ",") {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if err := CheckDataDir(d); err != nil {
			return nil, err
		}
		for _, seen := range dirs {
			if seen == d {
				return nil, fmt.Errorf("%q is listed twice", d)
			}
		}
		dirs = append(dirs, d)
	}
	return dirs, nil
}
