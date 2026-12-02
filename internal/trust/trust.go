// Package trust stores the list of trusted backup drives. Only the runner
// writes it.
package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"go.yaml.in/yaml/v3"

	"server-backup/internal/plan"
)

// Drive is one trusted drive, identified by file-system UUID.
type Drive struct {
	Name       string `yaml:"name" json:"name"`
	UUID       string `yaml:"uuid" json:"uuid"`
	Label      string `yaml:"label" json:"label"`
	Size       uint64 `yaml:"size_bytes" json:"sizeBytes"`
	Filesystem string `yaml:"filesystem" json:"filesystem"`
	Added      string `yaml:"added" json:"added"`
	// Location is "local", "offsite" or "" (not recorded).
	Location      string `yaml:"location,omitempty" json:"location,omitempty"`
	LocationSince string `yaml:"location_since,omitempty" json:"locationSince,omitempty"`
	// RemindAfterDays is how old this drive's backup may get before the panel
	// reminds; nil means the default for its location, 0 never.
	RemindAfterDays *int `yaml:"remind_after_days,omitempty" json:"remindAfterDays,omitempty"`
	// Encryption is "" for a plain drive, else where its key comes from.
	Encryption string `yaml:"encryption,omitempty" json:"encryption,omitempty"`
}

// Where the key of an encrypted drive comes from.
const (
	KeyStored = "stored" // kept on the server; the drive unlocks by itself
	KeyTyped  = "typed"  // entered in the panel each time
)

// Check reports whether an entry is well formed.
func (d Drive) Check() error {
	switch {
	case !plan.DriveNamePattern.MatchString(d.Name):
		return fmt.Errorf("invalid drive name %q", d.Name)
	case d.UUID == "":
		return fmt.Errorf("drive %q has no id", d.Name)
	case d.Location != "" && d.Location != Local && d.Location != Offsite:
		return fmt.Errorf("drive %q has an invalid location", d.Name)
	case d.Encryption != "" && d.Encryption != KeyStored && d.Encryption != KeyTyped:
		return fmt.Errorf("drive %q has an invalid encryption setting", d.Name)
	}
	return nil
}

// Locations of a drive.
const (
	Local   = "local" // kept with the server
	Offsite = "offsite"

	// legacyHome is what older versions stored for Local. It is read as Local
	// and written back as Local on the next change.
	legacyHome = "home"
)

type file struct {
	Drives []Drive `yaml:"drives"`
}

// Store reads and writes trusted-devices.yaml.
type Store struct {
	path string
	mu   sync.Mutex
}

// Open returns a store backed by path. The file need not exist yet.
func Open(path string) *Store { return &Store{path: path} }

// List returns the trusted drives. A missing file is an empty list; a damaged
// one is an error, so that nothing is treated as trusted by accident.
func (s *Store) List() ([]Drive, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read()
}

func (s *Store) read() ([]Drive, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return []Drive{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", s.path, err)
	}
	names, uuids := map[string]bool{}, map[string]bool{}
	for i, d := range f.Drives {
		if d.Location == legacyHome {
			d.Location = Local
			f.Drives[i].Location = Local
		}
		if err := d.Check(); err != nil {
			return nil, fmt.Errorf("%s is damaged: %w", s.path, err)
		}
		if names[d.Name] || uuids[d.UUID] {
			return nil, fmt.Errorf("%s is damaged: duplicate entry %q", s.path, d.Name)
		}
		names[d.Name], uuids[d.UUID] = true, true
	}
	if f.Drives == nil {
		f.Drives = []Drive{}
	}
	return f.Drives, nil
}

// Add trusts a new drive.
func (s *Store) Add(d Drive) error {
	return s.update(func(list []Drive) ([]Drive, error) {
		if !plan.DriveNamePattern.MatchString(d.Name) {
			return nil, errors.New("name must be lower-case letters, digits and dashes (up to 40)")
		}
		if d.UUID == "" {
			return nil, errors.New("this drive has no file-system UUID and cannot be trusted")
		}
		if err := d.Check(); err != nil {
			return nil, err
		}
		for _, x := range list {
			if x.Name == d.Name {
				return nil, fmt.Errorf("a trusted drive named %q already exists", d.Name)
			}
			if x.UUID == d.UUID {
				return nil, fmt.Errorf("this drive is already trusted as %q", x.Name)
			}
		}
		return append(list, d), nil
	})
}

// Remove forgets a drive. Nothing on the drive is touched.
func (s *Store) Remove(name string) error {
	return s.update(func(list []Drive) ([]Drive, error) {
		for i, x := range list {
			if x.Name == name {
				return append(list[:i], list[i+1:]...), nil
			}
		}
		return nil, fmt.Errorf("no trusted drive named %q", name)
	})
}

// Settings records where a drive is and when to remind about it.
func (s *Store) Settings(name, location string, remindAfterDays *int, today string) error {
	return s.update(func(list []Drive) ([]Drive, error) {
		if location != "" && location != Local && location != Offsite {
			return nil, errors.New("location must be local, offsite or empty")
		}
		if d := remindAfterDays; d != nil && (*d < 0 || *d > 3650) {
			return nil, errors.New("remind after 0 (never) to 3650 days")
		}
		for i := range list {
			if list[i].Name != name {
				continue
			}
			if list[i].Location != location {
				list[i].Location, list[i].LocationSince = location, today
				if location == "" {
					list[i].LocationSince = ""
				}
			}
			list[i].RemindAfterDays = remindAfterDays
			return list, nil
		}
		return nil, fmt.Errorf("no trusted drive named %q", name)
	})
}

// Rename changes the short name used in plans.
func (s *Store) Rename(old, name string) error {
	return s.update(func(list []Drive) ([]Drive, error) {
		if !plan.DriveNamePattern.MatchString(name) {
			return nil, errors.New("name must be lower-case letters, digits and dashes (up to 40)")
		}
		idx := -1
		for i, x := range list {
			if x.Name == old {
				idx = i
			} else if x.Name == name {
				return nil, fmt.Errorf("a trusted drive named %q already exists", name)
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("no trusted drive named %q", old)
		}
		list[idx].Name = name
		return list, nil
	})
}

func (s *Store) update(fn func([]Drive) ([]Drive, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return err
	}
	list, err = fn(list)
	if err != nil {
		return err
	}
	data, err := yaml.Marshal(file{Drives: list})
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.path, data, 0o644)
}

// WriteFileAtomic replaces path so readers see either the old or new content.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	// The rename itself is only safe from a power cut once the folder is.
	return syncDir(filepath.Dir(path))
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("cannot make the change to %s durable: %w", path, err)
	}
	return nil
}
