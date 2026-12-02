package runner

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// syncFilesystem writes out everything the file system holding path still keeps
// in memory. Until then a copy can be lost by unplugging or a power cut, and
// this is also where a failed write shows up.
func syncFilesystem(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Syncfs(int(f.Fd()))
}

// flush makes sure that what was written below path is on the drive.
func (e *Engine) flush(path string) error {
	if err := e.syncFS(path); err != nil {
		return fmt.Errorf("the files could not be written to the drive: %w", err)
	}
	return nil
}
