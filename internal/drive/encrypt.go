package drive

// Encrypted drives, and the one operation in the whole system that formats: it
// turns a blank or empty USB drive into an encrypted one, on an administrator's
// explicit request. Nothing that holds a file is ever formatted.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// LockedFilesystem is the file system shown for a drive that is still locked.
const LockedFilesystem = "crypto_LUKS"

// ErrLocked means an encrypted drive has to be unlocked before use.
var ErrLocked = errors.New("the drive is locked; unlock it with its recovery key")

// ErrWrongKey means a key does not open the drive.
var ErrWrongKey = errors.New("this key does not open the drive")

// ErrNotEmpty means a drive to be formatted holds files.
var ErrNotEmpty = errors.New("this drive holds files, so it was not touched")

// stillEmpty is the last check before formatting, so that erasing nothing that
// holds a file does not depend on what the caller did before.
func stillEmpty(ctx context.Context, e Encryptor, id string) error {
	empty, err := e.Empty(ctx, id)
	if errors.Is(err, ErrUnrecognised) {
		return err
	}
	if err != nil {
		return fmt.Errorf("cannot check that the drive is empty, so it was not touched: %w", err)
	}
	if !empty {
		return ErrNotEmpty
	}
	return nil
}

// btrfsRefused: a mount shows one subvolume, so files in others go unseen.
const btrfsRefused = "it is a btrfs drive, which cannot be checked for files"

// Candidate is a connected USB disk as the formatting screen shows it.
type Candidate struct {
	// ID identifies this disk with its present content: if either changes, a
	// request naming the old ID is refused.
	ID    string `json:"id"`
	Model string `json:"model"`
	Size  uint64 `json:"sizeBytes"`
	Label string `json:"label"`
	// Filesystem is "" for a blank disk.
	Filesystem string `json:"filesystem"`
	// UUID is that of the file system on the disk, if there is one.
	UUID string `json:"uuid,omitempty"`
	// Refused says why the disk may not be formatted; "" if it may, subject to
	// the check that its file system is empty.
	Refused string `json:"refused,omitempty"`
}

// Encryptor is a Manager that can make and open encrypted drives.
type Encryptor interface {
	// Candidates lists connected USB disks without mounting any.
	Candidates(ctx context.Context) ([]Candidate, error)
	// Empty reports whether the file system on a candidate holds no files. It
	// mounts it read-only if it is not mounted, and unmounts it again.
	Empty(ctx context.Context, id string) (bool, error)
	// Format erases a candidate and makes an ext4 file system inside a new
	// LUKS2 container, which it leaves locked. It returns the container's UUID.
	Format(ctx context.Context, id, key, label string) (string, error)
	// Unlock opens the encrypted drive with this UUID.
	Unlock(ctx context.Context, uuid, key string) error
	// Lock closes it again, unmounting it first.
	Lock(ctx context.Context, uuid string) error
}

// candidateID fingerprints a disk and its content.
func candidateID(parts ...any) string {
	sum := sha256.Sum256([]byte(fmt.Sprint(parts...)))
	return hex.EncodeToString(sum[:12])
}

// emptyTree reports whether a file system holds no files. Folders are allowed,
// as are the housekeeping files Windows puts on every drive.
func emptyTree(root string) (bool, error) {
	found := errors.New("found a file")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// A folder that cannot be read might hold anything.
			return err
		}
		if d.IsDir() {
			if path == filepath.Join(root, "System Volume Information") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if strings.HasPrefix(rel, "$RECYCLE.BIN"+string(filepath.Separator)) && strings.EqualFold(d.Name(), "desktop.ini") {
			return nil
		}
		return found
	})
	if errors.Is(err, found) {
		return false, nil
	}
	return err == nil, err
}
