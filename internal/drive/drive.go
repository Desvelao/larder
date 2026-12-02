// Package drive finds, mounts and ejects USB drives. It never partitions or
// wipes anything, and formats only a blank or empty drive that an
// administrator asks to have encrypted (see encrypt.go).
package drive

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"syscall"
)

// Drive is a connected USB file system.
type Drive struct {
	UUID       string `json:"uuid"`
	Label      string `json:"label"`
	Filesystem string `json:"filesystem"`
	Size       uint64 `json:"sizeBytes"`
	MountPoint string `json:"mountPoint,omitempty"`
	ReadOnly   bool   `json:"readOnly"`
	// Encrypted drives are identified by the UUID of their LUKS container, and
	// are Locked until opened with their key.
	Encrypted bool `json:"encrypted,omitempty"`
	Locked    bool `json:"locked,omitempty"`
	// Backing identifies the encrypted container to the backend.
	Backing string `json:"-"`
	// Device identifies the file system to the backend that listed it.
	Device string `json:"-"`
	// Disk is the device node of the physical disk, for health readings.
	Disk string `json:"-"`
}

// ErrNotConnected means no connected drive has the requested UUID.
var ErrNotConnected = errors.New("the drive is not connected")

// Manager is the access to USB drives.
type Manager interface {
	// List returns connected USB file systems without mounting them.
	List(ctx context.Context) ([]Drive, error)
	// Mount mounts the file system (if needed) and returns it.
	Mount(ctx context.Context, uuid string) (Drive, error)
	// Usage reports the capacity and free space of a mounted drive.
	Usage(ctx context.Context, d Drive) (total, free uint64, err error)
	// Eject flushes, unmounts and powers off the drive holding uuid.
	Eject(ctx context.Context, uuid string) error
	// Clones returns the file systems List leaves out because they share a
	// UUID with another connected one.
	Clones(ctx context.Context) ([]Drive, error)
}

// ErrClone means the requested UUID belongs to more than one connected drive.
// It counts as not connected: neither drive is used.
var ErrClone = fmt.Errorf("%w: another connected drive has the same identity (one is probably a copy of the other), so neither is used; unplug one", ErrNotConnected)

// splitClones separates file systems that share a UUID, as a cloned disk
// does: there would be no telling which of them is meant.
func splitClones(drives []Drive) (unique, clones []Drive) {
	count := map[string]int{}
	for _, d := range drives {
		count[d.UUID]++
	}
	unique, clones = []Drive{}, []Drive{}
	for _, d := range drives {
		if count[d.UUID] == 1 {
			unique = append(unique, d)
		} else {
			clones = append(clones, d)
		}
	}
	return unique, clones
}

// Find returns the connected drive with the given UUID.
func Find(ctx context.Context, m Manager, uuid string) (Drive, error) {
	list, err := m.List(ctx)
	if err != nil {
		return Drive{}, err
	}
	for _, d := range list {
		if d.UUID == uuid {
			return d, nil
		}
	}
	if clones, err := m.Clones(ctx); err == nil && slices.ContainsFunc(clones, func(d Drive) bool { return d.UUID == uuid }) {
		return Drive{}, ErrClone
	}
	return Drive{}, ErrNotConnected
}

func statfs(path string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), nil
}
