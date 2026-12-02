package drive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/godbus/dbus/v5"
)

// fakeBus is udisks as far as the flows need it: it records every call and
// changes its objects as the daemon would.
type fakeBus struct {
	objs  objects
	calls []string // "path Method"
	// options are those of the last call to each method.
	options map[string]map[string]dbus.Variant
	fail    map[string]error // by "path Method"
	mountAt string           // where Mount puts a file system
	device  string           // what OpenDevice opens
}

func (f *fakeBus) objects(context.Context) (objects, error) { return f.objs, nil }

func (f *fakeBus) call(_ context.Context, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	short := strings.TrimPrefix(method, udisksName+".")
	name := string(path) + " " + short
	f.calls = append(f.calls, name)
	if len(args) > 0 {
		if o, ok := args[len(args)-1].(map[string]dbus.Variant); ok {
			f.options[short] = o
		}
	}
	if err := f.fail[name]; err != nil {
		return &dbus.Call{Err: err}
	}
	switch short {
	case "Filesystem.Mount":
		f.objs[path][ifaceFS]["MountPoints"] = dbus.MakeVariant([][]byte{[]byte(f.mountAt + "\x00")})
		return &dbus.Call{Body: []any{f.mountAt}}
	case "Block.OpenDevice":
		if args[0] != "r" {
			return &dbus.Call{Err: errors.New("opened for writing")}
		}
		file, err := os.Open(f.device)
		if err != nil {
			return &dbus.Call{Err: err}
		}
		defer file.Close()
		// The caller owns and closes what it receives, as with a real D-Bus fd.
		fd, err := syscall.Dup(int(file.Fd()))
		if err != nil {
			return &dbus.Call{Err: err}
		}
		return &dbus.Call{Body: []any{dbus.UnixFD(fd)}}
	case "Filesystem.Unmount":
		delete(f.objs[path][ifaceFS], "MountPoints")
	case "Block.Format":
		f.objs[path] = map[string]props{ifaceBlock: block("Drive", dbus.ObjectPath("/drive/d"),
			"IdUsage", "crypto", "IdType", "crypto_LUKS", "IdUUID", "new"), ifaceEncrypted: {}}
	}
	return &dbus.Call{}
}

// stick is a plugged USB drive with one unmounted ext4 file system, whose
// content is the folder returned.
func stick(t *testing.T) (*UDisks, *fakeBus, string) {
	dir := t.TempDir()
	f := &fakeBus{
		objs: machine("usb", map[string]map[string]props{"sda": {
			ifaceBlock: block("IdUsage", "filesystem", "IdType", "ext4", "IdUUID", "u"), ifaceFS: {}}}),
		options: map[string]map[string]dbus.Variant{}, fail: map[string]error{}, mountAt: dir,
	}
	return &UDisks{bus: f, verify: func(string, map[string]dbus.Variant) (string, error) { return "/", nil }}, f, dir
}

func (f *fakeBus) id(t *testing.T) string {
	t.Helper()
	list := usbDisks(f.objs)
	if len(list) != 1 || list[0].Refused != "" {
		t.Fatalf("%+v", list)
	}
	return list[0].ID
}

const (
	mountCall   = "/block/sda Filesystem.Mount"
	unmountCall = "/block/sda Filesystem.Unmount"
	formatCall  = "/block/sda Block.Format"
)

func TestEmptyMountsReadOnlyAndUnmounts(t *testing.T) {
	u, f, dir := stick(t)
	ctx := context.Background()
	if empty, err := u.Empty(ctx, f.id(t)); err != nil || !empty {
		t.Fatalf("%v %v", empty, err)
	}
	if !slices.Equal(f.calls, []string{mountCall, unmountCall}) {
		t.Fatalf("%v", f.calls)
	}
	if got := f.options["Filesystem.Mount"]["options"].Value(); got != "ro" {
		t.Errorf("mounted with %v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "photo.jpg"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if empty, err := u.Empty(ctx, f.id(t)); err != nil || empty {
		t.Fatalf("%v %v", empty, err)
	}
	if !slices.Equal(f.calls, []string{mountCall, unmountCall}) {
		t.Errorf("%v", f.calls)
	}
}

func TestEmptyFailsClosed(t *testing.T) {
	ctx := context.Background()
	// The mount cannot be seen: still unmounted again, never "empty".
	u, f, _ := stick(t)
	u.verify = func(string, map[string]dbus.Variant) (string, error) { return "", errors.New("not propagated") }
	if empty, err := u.Empty(ctx, f.id(t)); err == nil || empty || !slices.Contains(f.calls, unmountCall) {
		t.Errorf("%v %v %v", empty, err, f.calls)
	}
	// Only a part of the drive is mounted.
	u, f, _ = stick(t)
	u.verify = func(string, map[string]dbus.Variant) (string, error) { return "/sub", nil }
	if empty, err := u.Empty(ctx, f.id(t)); err == nil || empty {
		t.Errorf("%v %v", empty, err)
	}
	// It cannot be unmounted afterwards.
	u, f, _ = stick(t)
	f.fail[unmountCall] = errors.New("busy")
	if empty, err := u.Empty(ctx, f.id(t)); err == nil || empty {
		t.Errorf("%v %v", empty, err)
	}
}

func TestFormatChecksThenFormatsTheTarget(t *testing.T) {
	u, f, dir := stick(t)
	ctx := context.Background()
	id := f.id(t)
	file := filepath.Join(dir, "late.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Format(ctx, id, "key", "name"); !errors.Is(err, ErrNotEmpty) || slices.Contains(f.calls, formatCall) {
		t.Fatalf("%v %v", err, f.calls)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	uuid, err := u.Format(ctx, id, "key", "name")
	if err != nil || uuid != "new" {
		t.Fatalf("%q %v", uuid, err)
	}
	if !slices.Equal(f.calls, []string{mountCall, unmountCall, formatCall}) {
		t.Errorf("%v", f.calls)
	}
	o := f.options["Block.Format"]
	if o["encrypt.type"].Value() != "luks2" || o["encrypt.passphrase"].Value() != "key" || o["label"].Value() != "name" {
		t.Errorf("%v", o)
	}
	// The old ID no longer names anything.
	if _, err := u.Format(ctx, id, "key", "name"); err == nil {
		t.Error("formatted again under the old ID")
	}
}

func TestMount(t *testing.T) {
	u, f, dir := stick(t)
	d, err := u.Mount(context.Background(), "u")
	if err != nil || d.MountPoint != dir || !slices.Equal(f.calls, []string{mountCall}) {
		t.Fatalf("%+v %v %v", d, err, f.calls)
	}
	u.verify = func(string, map[string]dbus.Variant) (string, error) { return "", errors.New("not propagated") }
	if _, err := u.Mount(context.Background(), "u"); err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Errorf("%v", err)
	}
}

func TestEjectOrder(t *testing.T) {
	ctx := context.Background()
	u, f, dir := stick(t)
	f.objs["/block/sda"][ifaceFS]["MountPoints"] = dbus.MakeVariant([][]byte{[]byte(dir + "\x00")})
	if err := u.Eject(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{unmountCall, "/drive/d Drive.PowerOff"}) {
		t.Errorf("plain: %v", f.calls)
	}

	// Encrypted: unmount what is inside, close the container, then power off.
	encrypted := func() (*UDisks, *fakeBus) {
		u, f, dir := stick(t)
		f.objs = machine("usb", map[string]map[string]props{"sda": {
			ifaceBlock: block("IdUsage", "crypto", "IdType", "crypto_LUKS", "IdUUID", "u"), ifaceEncrypted: {}}})
		f.objs["/block/dm0"] = map[string]props{
			ifaceBlock: variants("CryptoBackingDevice", dbus.ObjectPath("/block/sda"), "Drive", noDevice, "IdType", "ext4"),
			ifaceFS:    variants("MountPoints", [][]byte{[]byte(dir + "\x00")}),
		}
		return u, f
	}
	u, f = encrypted()
	if err := u.Eject(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	want := []string{"/block/dm0 Filesystem.Unmount", "/block/sda Encrypted.Lock", "/drive/d Drive.PowerOff"}
	if !slices.Equal(f.calls, want) {
		t.Errorf("encrypted: %v", f.calls)
	}

	// A drive in use stays on.
	u, f = encrypted()
	f.fail["/block/dm0 Filesystem.Unmount"] = errors.New("busy")
	if err := u.Eject(ctx, "u"); err == nil || len(f.calls) != 1 {
		t.Errorf("%v %v", err, f.calls)
	}

	// A flush that fails is reported, and the drive is still closed.
	u, f = encrypted()
	f.objs["/block/dm0"][ifaceFS]["MountPoints"] = dbus.MakeVariant([][]byte{[]byte(dir + "/gone\x00")})
	if err := u.Eject(ctx, "u"); !errors.Is(err, ErrNotFlushed) || !slices.Equal(f.calls, want) {
		t.Errorf("%v %v", err, f.calls)
	}
}

func TestUnlock(t *testing.T) {
	u, f, _ := stick(t)
	f.objs = machine("usb", map[string]map[string]props{"sda": {
		ifaceBlock: block("IdUsage", "crypto", "IdType", "crypto_LUKS", "IdUUID", "u"), ifaceEncrypted: {}}})
	f.fail["/block/sda Encrypted.Unlock"] = dbus.Error{Name: udisksName + ".Error.Failed",
		Body: []any{"Failed to activate device: Incorrect passphrase."}}
	if err := u.Unlock(context.Background(), "u", "bad"); !errors.Is(err, ErrWrongKey) {
		t.Errorf("%v", err)
	}
	if err := u.Lock(context.Background(), "u"); err != nil || len(f.calls) != 1 {
		t.Errorf("locking a closed drive: %v %v", err, f.calls)
	}
}

func TestBlankDiskIsReadBeforeItCountsAsBlank(t *testing.T) {
	ctx := context.Background()
	const size = 8 << 20
	device := filepath.Join(t.TempDir(), "sda")
	data := make([]byte, size)
	if err := os.WriteFile(device, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeBus{objs: machine("usb", map[string]map[string]props{"sda": {ifaceBlock: block("Size", uint64(size))}}),
		options: map[string]map[string]dbus.Variant{}, fail: map[string]error{}, device: device}
	u := &UDisks{bus: f}
	if empty, err := u.Empty(ctx, f.id(t)); err != nil || !empty {
		t.Fatalf("zeros: %v %v", empty, err)
	}
	if !slices.Equal(f.calls, []string{"/block/sda Block.OpenDevice"}) {
		t.Errorf("%v", f.calls)
	}
	// Data at the end (a VeraCrypt backup header, say), or anywhere sampled.
	for _, at := range []int{size - 1, 0, size / 64 * 5} {
		data[at] = 1
		if err := os.WriteFile(device, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if empty, err := u.Empty(ctx, f.id(t)); !errors.Is(err, ErrUnrecognised) || empty {
			t.Errorf("data at %d: %v %v", at, empty, err)
		}
		if _, err := u.Format(ctx, f.id(t), "key", "name"); !errors.Is(err, ErrUnrecognised) || slices.Contains(f.calls, formatCall) {
			t.Errorf("formatted with data at %d: %v", at, err)
		}
		data[at] = 0
	}
	// A disk that cannot be read is never blank.
	f.fail["/block/sda Block.OpenDevice"] = errors.New("denied")
	if empty, err := u.Empty(ctx, f.id(t)); err == nil || empty {
		t.Errorf("unreadable: %v %v", empty, err)
	}
}
