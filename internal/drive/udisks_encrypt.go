package drive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	ifaceEncrypted = udisksName + ".Encrypted"
	ifaceTable     = udisksName + ".PartitionTable"
	ifacePartition = udisksName + ".Partition"
	noDevice       = dbus.ObjectPath("/")
)

// backing returns the encrypted block a cleartext block was opened from.
func backing(block map[string]dbus.Variant) dbus.ObjectPath {
	if p := prop[dbus.ObjectPath](block, "CryptoBackingDevice"); p != "" {
		return p
	}
	return noDevice
}

// cleartext returns the opened volume of an encrypted block.
func cleartext(objs objects, encrypted dbus.ObjectPath) (dbus.ObjectPath, bool) {
	for path, ifaces := range objs {
		if block := ifaces[ifaceBlock]; block != nil && backing(block) == encrypted {
			return path, true
		}
	}
	return "", false
}

// encryptedDrive describes the LUKS container at path, on a USB drive.
func encryptedDrive(objs objects, path dbus.ObjectPath) Drive {
	block := objs[path][ifaceBlock]
	d := Drive{
		UUID: prop[string](block, "IdUUID"), Label: prop[string](block, "IdLabel"),
		Filesystem: LockedFilesystem, Size: prop[uint64](block, "Size"),
		ReadOnly: prop[bool](block, "ReadOnly"), Device: string(path),
		Encrypted: true, Locked: true, Backing: string(path),
	}
	clear, ok := cleartext(objs, path)
	if !ok {
		return d
	}
	inner, fs := objs[clear][ifaceBlock], objs[clear][ifaceFS]
	if fs == nil {
		return d
	}
	d.Locked, d.Device = false, string(clear)
	d.Label, d.Filesystem = prop[string](inner, "IdLabel"), prop[string](inner, "IdType")
	d.ReadOnly = d.ReadOnly || prop[bool](inner, "ReadOnly")
	if mounts := prop[[][]byte](fs, "MountPoints"); len(mounts) > 0 {
		d.MountPoint = string(bytes.TrimRight(mounts[0], "\x00"))
	}
	return d
}

type udisksCandidate struct {
	Candidate
	target dbus.ObjectPath // the block that would be formatted
}

// usbDisks groups the block devices of each USB disk and says which may be
// formatted: only a blank one, or one holding a single file system.
func usbDisks(objs objects) []udisksCandidate {
	type disk struct {
		whole      dbus.ObjectPath
		partitions []dbus.ObjectPath
		system     bool
	}
	disks := map[dbus.ObjectPath]*disk{}
	for path, ifaces := range objs {
		block := ifaces[ifaceBlock]
		if block == nil || backing(block) != noDevice {
			continue
		}
		physical := prop[dbus.ObjectPath](block, "Drive")
		drv := objs[physical][ifaceDrive]
		if drv == nil || prop[string](drv, "ConnectionBus") != "usb" {
			continue
		}
		d := disks[physical]
		if d == nil {
			d = &disk{}
			disks[physical] = d
		}
		d.system = d.system || prop[bool](block, "HintSystem")
		if ifaces[ifacePartition] != nil {
			d.partitions = append(d.partitions, path)
		} else {
			d.whole = path
		}
	}
	var out []udisksCandidate
	for physical, d := range disks {
		whole := objs[d.whole][ifaceBlock]
		if d.system || whole == nil || prop[uint64](whole, "Size") == 0 {
			continue
		}
		drv := objs[physical][ifaceDrive]
		c := udisksCandidate{target: d.whole}
		c.Model = strings.TrimSpace(prop[string](drv, "Vendor") + " " + prop[string](drv, "Model"))
		c.Size = prop[uint64](whole, "Size")
		_, table := objs[d.whole][ifaceTable]
		switch {
		case len(d.partitions) > 1:
			c.Refused = "it has several partitions"
		case len(d.partitions) == 1:
			c.target = d.partitions[0]
		case table:
			c.Refused = "it has a partition table but no file system"
		}
		block := objs[c.target][ifaceBlock]
		usage, kind := prop[string](block, "IdUsage"), prop[string](block, "IdType")
		c.Label, c.UUID, c.Filesystem = prop[string](block, "IdLabel"), prop[string](block, "IdUUID"), kind
		if c.Refused == "" {
			switch {
			case prop[bool](whole, "ReadOnly") || prop[bool](block, "ReadOnly"):
				c.Refused = "it is read-only"
			case usage == "crypto" || objs[c.target][ifaceEncrypted] != nil:
				c.Refused = "it is already encrypted"
			case kind == "btrfs":
				c.Refused = btrfsRefused
			case usage == "filesystem" && objs[c.target][ifaceFS] != nil:
			case usage == "" && kind == "" && len(d.partitions) == 0:
			default:
				c.Refused = "it holds data that cannot be checked"
			}
		}
		c.ID = candidateID(prop[string](drv, "Serial"), prop[string](drv, "Id"), c.Size, c.target, c.UUID, kind, len(d.partitions), table)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].target < out[j].target })
	return out
}

func (u *UDisks) candidate(ctx context.Context, id string) (udisksCandidate, objects, error) {
	objs, err := u.objects(ctx)
	if err != nil {
		return udisksCandidate{}, nil, err
	}
	for _, c := range usbDisks(objs) {
		if c.ID == id {
			return c, objs, nil
		}
	}
	return udisksCandidate{}, nil, errors.New("that drive is no longer connected as it was; look again")
}

// Candidates implements Encryptor.
func (u *UDisks) Candidates(ctx context.Context) ([]Candidate, error) {
	objs, err := u.objects(ctx)
	if err != nil {
		return nil, err
	}
	out := []Candidate{}
	for _, c := range usbDisks(objs) {
		out = append(out, c.Candidate)
	}
	return out, nil
}

// Empty implements Encryptor.
func (u *UDisks) Empty(ctx context.Context, id string) (empty bool, err error) {
	c, objs, err := u.candidate(ctx, id)
	if err != nil {
		return false, err
	}
	if c.Refused != "" {
		return false, errors.New("this drive cannot be formatted: " + c.Refused)
	}
	if c.Filesystem == "" {
		return u.blank(ctx, c.target, c.Size)
	}
	var at string
	if mounts := prop[[][]byte](objs[c.target][ifaceFS], "MountPoints"); len(mounts) > 0 {
		at = string(bytes.TrimRight(mounts[0], "\x00"))
	} else {
		options := noInteraction()
		options["options"] = dbus.MakeVariant("ro")
		if err := u.call(ctx, c.target, ifaceFS+".Mount", options).Store(&at); err != nil {
			return false, fmt.Errorf("cannot mount the drive to check that it is empty: %w", err)
		}
		defer func() {
			if uerr := u.call(context.WithoutCancel(ctx), c.target, ifaceFS+".Unmount", noInteraction()).Err; uerr != nil && err == nil {
				empty, err = false, fmt.Errorf("cannot unmount the drive after checking it: %w", uerr)
			}
		}()
	}
	root, err := u.verify(at, objs[c.target][ifaceBlock])
	if err != nil {
		return false, notVisible(at, err)
	}
	if root != "/" {
		return false, fmt.Errorf("only a part of the drive is mounted at %s; unmount it and try again", at)
	}
	return emptyTree(at)
}

// blank reads samples of a disk that shows no known signature. Encryption
// such as VeraCrypt, other formats or a damaged file system look the same to
// udisks, so any data found means the disk is not offered as blank.
func (u *UDisks) blank(ctx context.Context, path dbus.ObjectPath, size uint64) (bool, error) {
	var fd dbus.UnixFD
	if err := u.call(ctx, path, ifaceBlock+".OpenDevice", "r", noInteraction()).Store(&fd); err != nil {
		return false, fmt.Errorf("cannot read the drive to check that it is blank: %w", err)
	}
	f := os.NewFile(uintptr(fd), string(path))
	defer f.Close()
	zero, err := allZero(ctx, f, int64(size))
	if err != nil {
		return false, fmt.Errorf("cannot read the drive to check that it is blank: %w", err)
	}
	if !zero {
		return false, ErrUnrecognised
	}
	return true, nil
}

// ErrUnrecognised means a disk with no known format still holds data.
var ErrUnrecognised = errors.New("the drive has no file system that can be recognised, but it holds data " +
	"(for example VeraCrypt, another kind of encryption, or a damaged drive), so it was not touched. " +
	"Only erase it on another computer if you are sure nothing on it is needed")

const (
	sampleChunk = 64 << 10
	sampleEdge  = 1 << 20 // the start and end, where formats keep their headers
	samples     = 64      // further chunks spread over the disk
)

// allZero reads the start and end of a disk and chunks spread between them.
func allZero(ctx context.Context, r io.ReaderAt, size int64) (bool, error) {
	type span struct{ at, n int64 }
	spans := []span{{0, sampleEdge}, {size - sampleEdge, sampleEdge}}
	for i := int64(1); i < samples; i++ {
		spans = append(spans, span{size / samples * i, sampleChunk})
	}
	buf := make([]byte, sampleEdge)
	for _, s := range spans {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		s.at = max(s.at, 0)
		s.n = min(s.n, size-s.at)
		if s.n <= 0 {
			continue
		}
		n, err := r.ReadAt(buf[:s.n], s.at)
		if err != nil && !(errors.Is(err, io.EOF) && int64(n) == s.n) {
			return false, err
		}
		for _, b := range buf[:n] {
			if b != 0 {
				return false, nil
			}
		}
	}
	return true, nil
}

// Format implements Encryptor. Only a blank or empty drive is formatted.
func (u *UDisks) Format(ctx context.Context, id, key, label string) (string, error) {
	c, objs, err := u.candidate(ctx, id)
	if err != nil {
		return "", err
	}
	if c.Refused != "" {
		return "", errors.New("this drive cannot be formatted: " + c.Refused)
	}
	if fs := objs[c.target][ifaceFS]; fs != nil && len(prop[[][]byte](fs, "MountPoints")) > 0 {
		if err := u.call(ctx, c.target, ifaceFS+".Unmount", noInteraction()).Err; err != nil {
			return "", fmt.Errorf("cannot unmount the drive: %w", err)
		}
	}
	// Looked at again now, through a new read-only mount: files may have been
	// written since the caller looked. A drive mounted again after this cannot
	// be formatted.
	if err := stillEmpty(ctx, u, id); err != nil {
		return "", err
	}
	options := noInteraction()
	options["encrypt.passphrase"] = dbus.MakeVariant(key)
	options["encrypt.type"] = dbus.MakeVariant("luks2")
	options["label"] = dbus.MakeVariant(label)
	if err := u.call(ctx, c.target, ifaceBlock+".Format", "ext4", options).Err; err != nil {
		return "", fmt.Errorf("formatting failed: %w", err)
	}
	if objs, err = u.objects(ctx); err != nil {
		return "", err
	}
	uuid := prop[string](objs[c.target][ifaceBlock], "IdUUID")
	if uuid == "" || prop[string](objs[c.target][ifaceBlock], "IdUsage") != "crypto" {
		return "", errors.New("the drive was formatted but cannot be read back; unplug it and plug it in again")
	}
	return uuid, u.Lock(ctx, uuid)
}

// Unlock implements Encryptor.
func (u *UDisks) Unlock(ctx context.Context, uuid, key string) error {
	d, err := Find(ctx, u, uuid)
	if err != nil {
		return err
	}
	if !d.Encrypted {
		return errors.New("the drive is not encrypted")
	}
	if !d.Locked {
		return nil
	}
	var opened dbus.ObjectPath
	objs, err := u.objects(ctx)
	if err != nil {
		return err
	}
	// Open already, but without a file system: closed first, so that the key is
	// really tried and the container is not reported as a wrong key.
	if _, open := cleartext(objs, dbus.ObjectPath(d.Backing)); open {
		if err := u.Lock(ctx, uuid); err != nil {
			return fmt.Errorf("the drive is already open but shows no file system: %w", err)
		}
	}
	if err := u.call(ctx, dbus.ObjectPath(d.Backing), ifaceEncrypted+".Unlock", key, noInteraction()).Store(&opened); err != nil {
		return unlockError(err)
	}
	// The file system inside can take a moment to be recognised.
	deadline := time.Now().Add(10 * time.Second)
	for {
		d, err := Find(ctx, u, uuid)
		if err != nil || !d.Locked {
			return err
		}
		if time.Now().After(deadline) {
			if err := u.Lock(ctx, uuid); err != nil {
				return fmt.Errorf("the drive was unlocked, but no file system appeared inside it, and it could not be closed: %w", err)
			}
			return errors.New("the key opens the drive, but no file system appeared inside it; it was closed again")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// unlockError tells a refused key apart from every other failure. udisks
// reports both as "Failed", so its message is what distinguishes them; the
// message never contains the key.
func unlockError(err error) error {
	var de dbus.Error
	if errors.As(err, &de) && de.Name == udisksName+".Error.Failed" {
		message := strings.ToLower(de.Error())
		// How different versions of libblockdev and cryptsetup word it.
		for _, refused := range []string{"incorrect passphrase", "no key available", "activate device: operation not permitted"} {
			if strings.Contains(message, refused) {
				return fmt.Errorf("%w (%v)", ErrWrongKey, err)
			}
		}
	}
	return fmt.Errorf("cannot unlock the drive: %w", err)
}

// Lock implements Encryptor.
func (u *UDisks) Lock(ctx context.Context, uuid string) error {
	d, err := Find(ctx, u, uuid)
	if err != nil {
		return err
	}
	objs, err := u.objects(ctx)
	if err != nil {
		return err
	}
	path := dbus.ObjectPath(d.Backing)
	clear, ok := cleartext(objs, path)
	if !ok {
		return nil
	}
	var unflushed error
	if fs := objs[clear][ifaceFS]; fs != nil {
		if mounts := prop[[][]byte](fs, "MountPoints"); len(mounts) > 0 {
			unflushed = syncMount(string(bytes.TrimRight(mounts[0], "\x00")))
			if err := u.call(ctx, clear, ifaceFS+".Unmount", noInteraction()).Err; err != nil {
				return fmt.Errorf("cannot unmount the drive (is a file on it in use?): %w", err)
			}
		}
	}
	if err := u.call(ctx, path, ifaceEncrypted+".Lock", noInteraction()).Err; err != nil {
		return errors.Join(unflushed, fmt.Errorf("cannot lock the drive: %w", err))
	}
	return unflushed
}
