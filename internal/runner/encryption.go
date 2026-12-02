package runner

// Encrypted drives: formatting a blank or empty drive, trusting it with its
// recovery key, and unlocking it.

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

var uuidPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// keysDir holds the keys of drives that unlock by themselves. It is readable by
// root only, and no plan may copy it.
func (e *Engine) keysDir() string { return filepath.Join(e.cfg.ConfigDir, "keys") }

func (e *Engine) readKey(uuid string) (string, bool) {
	if !uuidPattern.MatchString(uuid) {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(e.keysDir(), uuid))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(data)), true
}

func (e *Engine) writeKey(uuid, key string) error {
	if !uuidPattern.MatchString(uuid) {
		return fmt.Errorf("invalid drive id %q", uuid)
	}
	if err := os.MkdirAll(e.keysDir(), 0o700); err != nil {
		return err
	}
	return trust.WriteFileAtomic(filepath.Join(e.keysDir(), uuid), []byte(key+"\n"), 0o600)
}

func (e *Engine) removeKey(uuid string) error {
	if !uuidPattern.MatchString(uuid) {
		return nil
	}
	err := os.Remove(filepath.Join(e.keysDir(), uuid))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

const keyAlphabetLength = 32 // 160 bits in base32

// newKey makes a recovery key: groups of four letters and digits.
func newKey() (string, error) {
	var random [20]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return group(base32.StdEncoding.EncodeToString(random[:])), nil
}

func group(s string) string {
	var parts []string
	for len(s) > 4 {
		parts, s = append(parts, s[:4]), s[4:]
	}
	return strings.Join(append(parts, s), "-")
}

// normalKey accepts a key typed with any spacing or case.
func normalKey(typed string) (string, error) {
	s := strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\n' || r == '\t' || r == '\r' {
			return -1
		}
		return r
	}, typed))
	if len(s) != keyAlphabetLength {
		return "", apiErr(runnerapi.CodeBadRequest, "a recovery key has %d letters and digits", keyAlphabetLength)
	}
	if _, err := base32.StdEncoding.DecodeString(s); err != nil {
		return "", apiErr(runnerapi.CodeBadRequest, "this is not a recovery key: it uses the letters A–Z and digits 2–7")
	}
	return group(s), nil
}

// unlocking mounts trusted drives whose key is stored, unlocking them first.
type unlocking struct {
	drive.Manager
	e *Engine
}

func (u unlocking) Mount(ctx context.Context, uuid string) (drive.Drive, error) {
	d, err := drive.Find(ctx, u.Manager, uuid)
	if err != nil {
		return d, err
	}
	if d.Locked {
		trusted, err := u.e.trust.List()
		if err != nil {
			return d, err
		}
		enc, canUnlock := u.Manager.(drive.Encryptor)
		key, stored := u.e.readKey(uuid)
		// Only a trusted drive is ever opened.
		if !canUnlock || !stored || nameOf(trusted, uuid) == "" {
			return d, drive.ErrLocked
		}
		if err := enc.Unlock(ctx, uuid, key); err != nil {
			return d, fmt.Errorf("the stored key could not unlock the drive: %w", err)
		}
	}
	return u.Manager.Mount(ctx, uuid)
}

func (e *Engine) encryptor() (drive.Encryptor, error) {
	enc, ok := e.rawDrives.(drive.Encryptor)
	if !ok {
		return nil, apiErr(runnerapi.CodeBadRequest, "this system cannot encrypt drives")
	}
	return enc, nil
}

// confirmation is the text an administrator types to erase a drive.
func confirmation(c drive.Candidate) string {
	label := c.Label
	if label == "" {
		label = "unlabelled"
	}
	return FormatBytes(c.Size) + " " + label
}

// Candidates lists the connected drives for the formatting screen. Nothing is
// mounted.
func (e *Engine) Candidates(ctx context.Context) ([]runnerapi.Candidate, error) {
	enc, err := e.encryptor()
	if err != nil {
		return nil, err
	}
	list, err := enc.Candidates(ctx)
	if err != nil {
		return nil, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	trusted, err := e.trust.List()
	if err != nil {
		return nil, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	out := []runnerapi.Candidate{}
	for _, c := range list {
		if name := nameOf(trusted, c.UUID); c.UUID != "" && name != "" {
			c.Refused = "it is trusted as " + name
		}
		out = append(out, runnerapi.Candidate{Candidate: c, Confirm: confirmation(c)})
	}
	return out, nil
}

// exclusive takes the global lock for a short change to a drive.
func (e *Engine) exclusive() (release func(), err error) {
	lock, err := e.lockFile()
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.busy() || e.ejectng {
		e.mu.Unlock()
		lock.Close()
		return nil, apiErr(runnerapi.CodeBusy, "wait until the running backup, restore or eject has finished")
	}
	e.ejectng = true
	for _, cancel := range e.estimates {
		cancel()
	}
	e.mu.Unlock()
	e.use.Lock()
	return func() {
		e.use.Unlock()
		e.mu.Lock()
		e.ejectng = false
		e.mu.Unlock()
		lock.Close()
	}, nil
}

func (e *Engine) freeName(name string) error {
	if !plan.DriveNamePattern.MatchString(name) {
		return apiErr(runnerapi.CodeBadRequest, "the name must be lower-case letters, digits and dashes (up to 40)")
	}
	trusted, err := e.trust.List()
	if err != nil {
		return apiErr(runnerapi.CodeInternal, "%v", err)
	}
	if slices.ContainsFunc(trusted, func(d trust.Drive) bool { return d.Name == name }) {
		return apiErr(runnerapi.CodeBadRequest, "a trusted drive named %q already exists", name)
	}
	return nil
}

// FormatDrive erases a blank or empty drive and encrypts it. It returns the new
// recovery key, which is stored nowhere until the drive is trusted.
func (e *Engine) FormatDrive(ctx context.Context, r runnerapi.FormatRequest) (runnerapi.Formatted, error) {
	var out runnerapi.Formatted
	enc, err := e.encryptor()
	if err != nil {
		return out, err
	}
	if err := e.freeName(r.Name); err != nil {
		return out, err
	}
	release, err := e.exclusive()
	if err != nil {
		return out, err
	}
	defer release()
	// A format that has begun is not cut off by a closed browser tab.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()

	list, err := e.Candidates(ctx)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(list, func(c runnerapi.Candidate) bool { return c.ID == r.ID })
	if i < 0 {
		return out, apiErr(runnerapi.CodeNoDrive, "that drive is no longer connected as it was; look again")
	}
	c := list[i]
	if c.Refused != "" {
		return out, apiErr(runnerapi.CodeNotEmpty, "this drive cannot be formatted: %s", c.Refused)
	}
	if !strings.EqualFold(strings.TrimSpace(r.Confirm), c.Confirm) {
		return out, apiErr(runnerapi.CodeBadRequest, "to confirm, type exactly: %s", c.Confirm)
	}
	empty, err := enc.Empty(ctx, c.ID)
	if errors.Is(err, drive.ErrUnrecognised) {
		return out, apiErr(runnerapi.CodeNotEmpty, "%v", err)
	}
	if err != nil {
		return out, apiErr(runnerapi.CodeNotEmpty, "cannot check that the drive is empty, so it was not touched: %v", err)
	}
	if !empty {
		return out, apiErr(runnerapi.CodeNotEmpty, "this drive holds files, so it was not touched. Only a blank or empty drive can be formatted")
	}
	key, err := newKey()
	if err != nil {
		return out, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	label := r.Name[:min(len(r.Name), 16)] // the longest ext4 allows
	uuid, err := enc.Format(ctx, c.ID, key, label)
	if errors.Is(err, drive.ErrNotEmpty) || errors.Is(err, drive.ErrUnrecognised) {
		return out, apiErr(runnerapi.CodeNotEmpty, "%v", err)
	}
	if err != nil {
		return out, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	return runnerapi.Formatted{UUID: uuid, Name: r.Name, Key: key}, nil
}

// TrustEncrypted trusts an encrypted drive whose key proves to open it: a newly
// formatted one, or one made earlier.
func (e *Engine) TrustEncrypted(ctx context.Context, r runnerapi.TrustEncryptedRequest) error {
	enc, err := e.encryptor()
	if err != nil {
		return err
	}
	if r.Mode != trust.KeyStored && r.Mode != trust.KeyTyped {
		return apiErr(runnerapi.CodeBadRequest, "choose whether the key is stored or typed each time")
	}
	key, err := normalKey(r.Key)
	if err != nil {
		return err
	}
	if err := e.freeName(r.Name); err != nil {
		return err
	}
	release, err := e.exclusive()
	if err != nil {
		return err
	}
	defer release()
	trusted, err := e.trust.List()
	if err != nil {
		return apiErr(runnerapi.CodeInternal, "%v", err)
	}
	if name := nameOf(trusted, r.UUID); name != "" {
		return apiErr(runnerapi.CodeBadRequest, "this drive is already trusted as %q", name)
	}
	d, err := drive.Find(ctx, e.rawDrives, r.UUID)
	if err != nil {
		return apiErr(runnerapi.CodeNoDrive, "%v", err)
	}
	if !d.Encrypted {
		return apiErr(runnerapi.CodeBadRequest, "this drive is not encrypted")
	}
	// Lock first, so that opening it really tests the key.
	if err := enc.Lock(ctx, d.UUID); err != nil {
		return apiErr(runnerapi.CodeInternal, "%v", err)
	}
	if err := enc.Unlock(ctx, d.UUID, key); err != nil {
		return unlockFailure(err)
	}
	opened, err := drive.Find(ctx, e.rawDrives, r.UUID)
	if err != nil || opened.Locked {
		return apiErr(runnerapi.CodeInternal, "the drive was unlocked but has no file system that can be read")
	}
	if r.Mode == trust.KeyStored {
		if err := e.writeKey(d.UUID, key); err != nil {
			return apiErr(runnerapi.CodeInternal, "cannot store the key: %v", err)
		}
	} else if err := e.removeKey(d.UUID); err != nil {
		return apiErr(runnerapi.CodeInternal, "%v", err)
	}
	err = e.trust.Add(trust.Drive{
		Name: r.Name, UUID: d.UUID, Label: opened.Label, Size: opened.Size, Filesystem: opened.Filesystem,
		Added: time.Now().Format("2006-01-02"), Encryption: r.Mode,
	})
	if err != nil {
		_ = e.removeKey(d.UUID)
		return apiErr(runnerapi.CodeBadRequest, "%v", err)
	}
	return nil
}

// Unlock opens a trusted encrypted drive with a typed key.
func (e *Engine) Unlock(ctx context.Context, r runnerapi.UnlockRequest) error {
	enc, err := e.encryptor()
	if err != nil {
		return err
	}
	key, err := normalKey(r.Key)
	if err != nil {
		return err
	}
	trusted, err := e.trustedDrive(ctx, r.UUID)
	if err != nil {
		return err
	}
	e.driveMu.Lock()
	defer e.driveMu.Unlock()
	if err := enc.Unlock(ctx, trusted.UUID, key); err != nil {
		return unlockFailure(err)
	}
	return nil
}

// unlockFailure says that a key is wrong only if that is what went wrong.
func unlockFailure(err error) error {
	if errors.Is(err, drive.ErrWrongKey) {
		return apiErr(runnerapi.CodeWrongKey, "%v", err)
	}
	return apiErr(runnerapi.CodeInternal, "%v", err)
}
