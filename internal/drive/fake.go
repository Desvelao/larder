package drive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Fake simulates USB drives with folders, for development and tests:
//
//	<dir>/plugged/<id>/drive.json   description of the drive
//	<dir>/plugged/<id>/data/        its file system
//	<dir>/unplugged/<id>/           drives that are not connected
type Fake struct {
	dir     string
	mu      sync.Mutex
	mounted map[string]bool
	// unlocked holds the encrypted drives that are open.
	unlocked map[string]bool
}

// FakeInfo is the content of drive.json.
type FakeInfo struct {
	UUID      string `json:"uuid"`
	Label     string `json:"label"`
	FSType    string `json:"fstype"`
	SizeBytes uint64 `json:"size_bytes"`
	// FreeBytes simulates the free space; 0 uses the host disk's.
	FreeBytes uint64 `json:"free_bytes"`
	// Smart simulates the drive's SMART data, in smartctl's JSON form.
	Smart json.RawMessage `json:"smart,omitempty"`
	// Encrypted and KeyHash simulate LUKS. A drive with no file system type is
	// blank. Partitions above 1 simulate a partitioned disk, and PartitionTable
	// on a blank one an empty table. ReadOnly is a write-protected disk.
	Encrypted      bool   `json:"encrypted,omitempty"`
	KeyHash        string `json:"key_sha256,omitempty"`
	Partitions     int    `json:"partitions,omitempty"`
	PartitionTable bool   `json:"partition_table,omitempty"`
	ReadOnly       bool   `json:"read_only,omitempty"`
}

// NewFake returns a fake backend rooted at dir.
func NewFake(dir string) *Fake {
	return &Fake{dir: dir, mounted: map[string]bool{}, unlocked: map[string]bool{}}
}

func (f *Fake) scan() (map[string]FakeInfo, error) {
	matches, err := filepath.Glob(filepath.Join(f.dir, "plugged", "*", "drive.json"))
	if err != nil {
		return nil, err
	}
	out := map[string]FakeInfo{}
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue // unplugged while scanning
		}
		var info FakeInfo
		if err := json.Unmarshal(data, &info); err != nil {
			return nil, fmt.Errorf("%s: %w", m, err)
		}
		out[filepath.Dir(m)] = info
	}
	return out, nil
}

// List implements Manager.
func (f *Fake) List(context.Context) ([]Drive, error) {
	all, err := f.all()
	unique, _ := splitClones(all)
	return unique, err
}

// Clones implements Manager.
func (f *Fake) Clones(context.Context) ([]Drive, error) {
	all, err := f.all()
	_, clones := splitClones(all)
	return clones, err
}

func (f *Fake) all() ([]Drive, error) {
	found, err := f.scan()
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Drive{}
	present := map[string]bool{}
	for dir, info := range found {
		if info.FSType == "" || notFileSystems[info.FSType] {
			continue // there is no file system to list
		}
		d := Drive{UUID: info.UUID, Label: info.Label, Filesystem: info.FSType, Size: info.SizeBytes, Device: dir,
			ReadOnly: info.ReadOnly}
		present[info.UUID] = true
		if info.Encrypted {
			d.Encrypted, d.Backing = true, dir
			if !f.unlocked[info.UUID] {
				d.Locked, d.Filesystem = true, LockedFilesystem
				delete(f.mounted, info.UUID)
			}
		}
		if f.mounted[info.UUID] {
			d.MountPoint = filepath.Join(dir, "data")
		}
		out = append(out, d)
	}
	for uuid := range f.mounted {
		if !present[uuid] {
			delete(f.mounted, uuid)
		}
	}
	for uuid := range f.unlocked {
		if !present[uuid] {
			delete(f.unlocked, uuid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UUID < out[j].UUID })
	return out, nil
}

// notFileSystems are values of FSType that a real system would not mount.
var notFileSystems = map[string]bool{"swap": true, "linux_raid_member": true, "LVM2_member": true}

// Mount implements Manager.
func (f *Fake) Mount(ctx context.Context, uuid string) (Drive, error) {
	d, err := Find(ctx, f, uuid)
	if err != nil {
		return d, err
	}
	if d.Locked {
		return d, ErrLocked
	}
	f.mu.Lock()
	f.mounted[uuid] = true
	f.mu.Unlock()
	d.MountPoint = filepath.Join(d.Device, "data")
	return d, nil
}

// Usage implements Manager.
func (f *Fake) Usage(_ context.Context, d Drive) (uint64, uint64, error) {
	data, err := os.ReadFile(filepath.Join(d.Device, "drive.json"))
	if err != nil {
		return 0, 0, err
	}
	var info FakeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return 0, 0, err
	}
	total, free, err := statfs(d.MountPoint)
	if info.FreeBytes > 0 {
		return info.SizeBytes, info.FreeBytes, err
	}
	return total, free, err
}

// Health implements HealthReader from the "smart" key of drive.json.
func (f *Fake) Health(_ context.Context, d Drive) (Health, error) {
	data, err := os.ReadFile(filepath.Join(d.Device, "drive.json"))
	if err != nil {
		return Health{}, err
	}
	var info FakeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return Health{}, err
	}
	if info.Smart == nil {
		return Unknown("this simulated drive reports no SMART data"), nil
	}
	return ParseSmartctl(info.Smart)
}

// Eject implements Manager by moving the drive to the unplugged folder.
func (f *Fake) Eject(ctx context.Context, uuid string) error {
	d, err := Find(ctx, f, uuid)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "unplugged"), 0o755); err != nil {
		return err
	}
	f.mu.Lock()
	delete(f.mounted, uuid)
	delete(f.unlocked, uuid)
	f.mu.Unlock()
	return os.Rename(d.Device, filepath.Join(f.dir, "unplugged", filepath.Base(d.Device)))
}
