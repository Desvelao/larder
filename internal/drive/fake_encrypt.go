package drive

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Simulated encryption: drive.json says the drive is encrypted and holds the
// hash of its key. Nothing is really encrypted.

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func fakeCandidate(dir string, info FakeInfo) Candidate {
	c := Candidate{
		ID: candidateID(dir, info.UUID, info.FSType, info.SizeBytes, info.Partitions, info.PartitionTable), Model: "Simulated " + filepath.Base(dir),
		Size: info.SizeBytes, Label: info.Label, Filesystem: info.FSType, UUID: info.UUID,
	}
	if info.Encrypted {
		c.Filesystem = LockedFilesystem
	}
	switch {
	// In the order, and the words, of usbDisks.
	case info.Partitions > 1:
		c.Refused = "it has several partitions"
	case info.PartitionTable && info.Partitions == 0 && info.FSType == "":
		c.Refused = "it has a partition table but no file system"
	case info.ReadOnly:
		c.Refused = "it is read-only"
	case info.Encrypted:
		c.Refused = "it is already encrypted"
	case info.FSType == "btrfs":
		c.Refused = btrfsRefused
	case notFileSystems[info.FSType] || info.FSType == "" && info.Partitions == 1:
		c.Refused = "it holds data that cannot be checked"
	}
	return c
}

// Candidates implements Encryptor.
func (f *Fake) Candidates(context.Context) ([]Candidate, error) {
	found, err := f.scan()
	if err != nil {
		return nil, err
	}
	out := []Candidate{}
	for dir, info := range found {
		out = append(out, fakeCandidate(dir, info))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out, nil
}

func (f *Fake) candidate(id string) (string, FakeInfo, error) {
	found, err := f.scan()
	if err != nil {
		return "", FakeInfo{}, err
	}
	for dir, info := range found {
		if c := fakeCandidate(dir, info); c.ID == id {
			if c.Refused != "" {
				return "", info, errors.New("this drive cannot be formatted: " + c.Refused)
			}
			return dir, info, nil
		}
	}
	return "", FakeInfo{}, errors.New("that drive is no longer connected as it was; look again")
}

// Empty implements Encryptor.
func (f *Fake) Empty(_ context.Context, id string) (bool, error) {
	dir, info, err := f.candidate(id)
	if err != nil || info.FSType == "" {
		return err == nil, err
	}
	return emptyTree(filepath.Join(dir, "data"))
}

// Format implements Encryptor.
func (f *Fake) Format(ctx context.Context, id, key, label string) (string, error) {
	dir, info, err := f.candidate(id)
	if err != nil {
		return "", err
	}
	if err := stillEmpty(ctx, f, id); err != nil {
		return "", err
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	info.UUID, info.Label, info.FSType = fmt.Sprintf("luks-%x", random), label, "ext4"
	info.Encrypted, info.KeyHash, info.Partitions = true, keyHash(key), 0
	data, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		return "", err
	}
	return info.UUID, os.WriteFile(filepath.Join(dir, "drive.json"), append(data, '\n'), 0o644)
}

// Unlock implements Encryptor.
func (f *Fake) Unlock(ctx context.Context, uuid, key string) error {
	d, err := Find(ctx, f, uuid)
	if err != nil {
		return err
	}
	found, err := f.scan()
	if err != nil {
		return err
	}
	info := found[d.Backing]
	if !d.Encrypted {
		return errors.New("the drive is not encrypted")
	}
	if info.KeyHash != keyHash(key) {
		return ErrWrongKey
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlocked[uuid] = true
	return nil
}

// Lock implements Encryptor.
func (f *Fake) Lock(ctx context.Context, uuid string) error {
	if _, err := Find(ctx, f, uuid); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.unlocked, uuid)
	delete(f.mounted, uuid)
	return nil
}
