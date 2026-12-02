package drive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestEmptyTree(t *testing.T) {
	cases := map[string]bool{
		"":            true,
		"lost+found/": true,
		"a/b/c/":      true,
		"System Volume Information/IndexerVolumeGuid": true,
		"$RECYCLE.BIN/S-1/desktop.ini":                true,
		"$RECYCLE.BIN/S-1/$R1.jpg":                    false,
		"photo.jpg":                                   false,
		".hidden":                                     false,
		"a/b/c/d.txt":                                 false,
		"desktop.ini":                                 false,
		"x/System Volume Information/f":               false,
	}
	for entry, want := range cases {
		root := t.TempDir()
		if entry != "" {
			path := filepath.Join(root, entry)
			if entry[len(entry)-1] == '/' {
				os.MkdirAll(path, 0o755)
			} else {
				os.MkdirAll(filepath.Dir(path), 0o755)
				os.WriteFile(path, nil, 0o644)
			}
		}
		if got, err := emptyTree(root); err != nil || got != want {
			t.Errorf("%q: %v %v", entry, got, err)
		}
	}
	root := t.TempDir()
	os.Symlink("/etc", filepath.Join(root, "link"))
	if got, _ := emptyTree(root); got {
		t.Error("a link counts as content")
	}
}

type props = map[string]dbus.Variant

func variants(kv ...any) props {
	out := props{}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = dbus.MakeVariant(kv[i+1])
	}
	return out
}

// machine builds udisks objects for one disk named d on the given bus.
func machine(bus string, blocks map[string]map[string]props) objects {
	objs := objects{"/drive/d": {ifaceDrive: variants("ConnectionBus", bus, "Serial", "S1", "Model", "Stick")}}
	for name, ifaces := range blocks {
		b := ifaces[ifaceBlock]
		if _, ok := b["Drive"]; !ok {
			b["Drive"] = dbus.MakeVariant(dbus.ObjectPath("/drive/d"))
		}
		objs[dbus.ObjectPath("/block/"+name)] = ifaces
	}
	return objs
}

func block(extra ...any) props {
	return variants(append([]any{"Size", uint64(1000), "CryptoBackingDevice", noDevice}, extra...)...)
}

func TestWhichDisksMayBeFormatted(t *testing.T) {
	ext4 := func() map[string]props {
		return map[string]props{ifaceBlock: block("IdUsage", "filesystem", "IdType", "ext4", "IdUUID", "u"), ifaceFS: {}}
	}
	part := func(m map[string]props) map[string]props { m[ifacePartition] = props{}; return m }
	table := map[string]props{ifaceBlock: block(), ifaceTable: props{}}
	cases := map[string]struct {
		objs    objects
		offered bool
		refused bool
	}{
		"blank":           {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block()}}), true, false},
		"one file system": {machine("usb", map[string]map[string]props{"sda": ext4()}), true, false},
		"one partition":   {machine("usb", map[string]map[string]props{"sda": table, "sda1": part(ext4())}), true, false},
		"two partitions":  {machine("usb", map[string]map[string]props{"sda": table, "sda1": part(ext4()), "sda2": part(ext4())}), true, true},
		"empty table":     {machine("usb", map[string]map[string]props{"sda": table}), true, true},
		"unknown content": {machine("usb", map[string]map[string]props{"sda": table, "sda1": part(map[string]props{ifaceBlock: block()})}), true, true},
		"btrfs":           {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("IdUsage", "filesystem", "IdType", "btrfs"), ifaceFS: {}}}), true, true},
		"raid member":     {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("IdUsage", "raid", "IdType", "linux_raid_member")}}), true, true},
		"encrypted":       {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("IdUsage", "crypto", "IdType", "crypto_LUKS"), ifaceEncrypted: {}}}), true, true},
		"read-only":       {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("ReadOnly", true)}}), true, true},
		"internal disk":   {machine("sata", map[string]map[string]props{"sda": ext4()}), false, false},
		"system USB disk": {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("HintSystem", true)}}), false, false},
		"no medium":       {machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("Size", uint64(0))}}), false, false},
	}
	for name, c := range cases {
		got := usbDisks(c.objs)
		if (len(got) == 1) != c.offered || c.offered && (got[0].Refused != "") != c.refused {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A different content gets a different ID.
	a := usbDisks(cases["blank"].objs)[0].ID
	if b := usbDisks(cases["one file system"].objs)[0].ID; a == b {
		t.Error("ID does not follow the content")
	}
}

func TestEncryptedDriveListing(t *testing.T) {
	luks := map[string]props{ifaceBlock: block("IdUsage", "crypto", "IdType", "crypto_LUKS", "IdUUID", "luks-1"), ifaceEncrypted: {}}
	objs := machine("usb", map[string]map[string]props{"sda": luks})
	got := usbFilesystems(objs)
	if len(got) != 1 || !got[0].Locked || !got[0].Encrypted || got[0].UUID != "luks-1" {
		t.Fatalf("%+v", got)
	}
	objs["/block/dm0"] = map[string]props{
		ifaceBlock: variants("CryptoBackingDevice", dbus.ObjectPath("/block/sda"), "Drive", noDevice,
			"IdType", "ext4", "IdUUID", "inner", "HintSystem", true),
		ifaceFS: variants("MountPoints", [][]byte{[]byte("/media/x\x00")}),
	}
	got = usbFilesystems(objs)
	if len(got) != 1 || got[0].Locked || got[0].UUID != "luks-1" || got[0].Filesystem != "ext4" ||
		got[0].MountPoint != "/media/x" || got[0].Device != "/block/dm0" || got[0].Backing != "/block/sda" {
		t.Fatalf("%+v", got)
	}
	internal := machine("sata", map[string]map[string]props{"sda": luks})
	if got := usbFilesystems(internal); len(got) != 0 {
		t.Errorf("internal disk listed: %+v", got)
	}
}

func TestFormatChecksAgainThatTheDriveIsEmpty(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "plugged", "usb1", "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	info := []byte(`{"uuid":"u","label":"L","fstype":"ext4","size_bytes":1000}`)
	if err := os.WriteFile(filepath.Join(root, "plugged", "usb1", "drive.json"), info, 0o644); err != nil {
		t.Fatal(err)
	}
	f := NewFake(root)
	ctx := context.Background()
	list, err := f.Candidates(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	if empty, err := f.Empty(ctx, list[0].ID); err != nil || !empty {
		t.Fatalf("%v %v", empty, err)
	}
	// A file arrives between the check and the format.
	if err := os.WriteFile(filepath.Join(data, "late.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Format(ctx, list[0].ID, "key", "new"); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("formatted a drive holding a file: %v", err)
	}
	if after, _ := f.Candidates(ctx); len(after) != 1 || after[0].ID != list[0].ID {
		t.Errorf("the drive changed: %+v", after)
	}
}

func TestUnlockError(t *testing.T) {
	failed := func(name, message string) error {
		return dbus.Error{Name: udisksName + ".Error." + name, Body: []any{message}}
	}
	for _, message := range []string{
		"Error unlocking /dev/sdb1: Failed to activate device: Incorrect passphrase.",
		"Error unlocking /dev/sdb1: Failed to activate device: Operation not permitted",
		"Error unlocking /dev/sdb1: No key available with this passphrase.",
	} {
		if err := unlockError(failed("Failed", message)); !errors.Is(err, ErrWrongKey) {
			t.Errorf("%s: %v", message, err)
		}
	}
	for _, err := range []error{
		failed("NotAuthorized", "Not authorized to perform operation"),
		failed("Failed", "Error unlocking /dev/sdb1: Device or resource busy"),
		failed("Failed", "Failed to open device: No such file or directory"),
		context.Canceled,
	} {
		if got := unlockError(err); errors.Is(got, ErrWrongKey) {
			t.Errorf("%v was taken for a wrong key", err)
		}
	}
}
