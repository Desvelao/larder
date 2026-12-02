package drive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sort"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const (
	udisksName  = "org.freedesktop.UDisks2"
	udisksPath  = "/org/freedesktop/UDisks2"
	ifaceBlock  = udisksName + ".Block"
	ifaceFS     = udisksName + ".Filesystem"
	ifaceDrive  = udisksName + ".Drive"
	ifaceObjMgr = "org.freedesktop.DBus.ObjectManager"
)

// UDisks talks to the host's udisks2 daemon over the system D-Bus.
type UDisks struct {
	bus bus
	// verify proves that a mount point shows the drive; see verifyMount.
	verify func(path string, block map[string]dbus.Variant) (root string, err error)
}

// bus is what UDisks needs of D-Bus: tests stand in for the daemon.
type bus interface {
	// objects lists everything udisks manages.
	objects(ctx context.Context) (objects, error)
	// call runs a method of one udisks object.
	call(ctx context.Context, path dbus.ObjectPath, method string, args ...any) *dbus.Call
}

type systemBus struct{ conn *dbus.Conn }

func (b systemBus) call(ctx context.Context, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	return b.conn.Object(udisksName, path).CallWithContext(ctx, method, 0, args...)
}

// NewUDisks connects to the system bus.
func NewUDisks() (*UDisks, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("cannot reach the system D-Bus: %w", err)
	}
	return &UDisks{bus: systemBus{conn}, verify: verifyMount}, nil
}

type objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func (b systemBus) objects(ctx context.Context) (objects, error) {
	var out objects
	err := b.call(ctx, udisksPath, ifaceObjMgr+".GetManagedObjects").Store(&out)
	if err != nil {
		return nil, fmt.Errorf("udisks2 is not available: %w", err)
	}
	return out, nil
}

func prop[T any](props map[string]dbus.Variant, name string) T {
	v, _ := props[name].Value().(T)
	return v
}

func (u *UDisks) objects(ctx context.Context) (objects, error) { return u.bus.objects(ctx) }

func (u *UDisks) call(ctx context.Context, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	return u.bus.call(ctx, path, method, args...)
}

// usbFilesystems picks the file systems that live on USB drives. Internal
// disks are never listed, so they can never be trusted or written to.
func usbFilesystems(objs objects) []Drive {
	unique, _ := splitClones(allUSBFilesystems(objs))
	return unique
}

// allUSBFilesystems is usbFilesystems with clones.
func allUSBFilesystems(objs objects) []Drive {
	out := []Drive{}
	for path, ifaces := range objs {
		block, fs := ifaces[ifaceBlock], ifaces[ifaceFS]
		encrypted := ifaces[ifaceEncrypted] != nil
		if block == nil || (fs == nil && !encrypted) || prop[bool](block, "HintSystem") {
			continue
		}
		drv := objs[prop[dbus.ObjectPath](block, "Drive")][ifaceDrive]
		if drv == nil || prop[string](drv, "ConnectionBus") != "usb" {
			continue
		}
		if encrypted {
			if d := encryptedDrive(objs, path); d.UUID != "" {
				out = append(out, d)
			}
			continue
		}
		d := Drive{
			UUID:       prop[string](block, "IdUUID"),
			Label:      prop[string](block, "IdLabel"),
			Filesystem: prop[string](block, "IdType"),
			Size:       prop[uint64](block, "Size"),
			ReadOnly:   prop[bool](block, "ReadOnly"),
			Device:     string(path),
		}
		if d.UUID == "" {
			continue
		}
		if mounts := prop[[][]byte](fs, "MountPoints"); len(mounts) > 0 {
			d.MountPoint = string(bytes.TrimRight(mounts[0], "\x00"))
		}
		out = append(out, d)
	}
	for i := range out {
		// An opened volume belongs to no drive itself; its container does.
		block := out[i].Device
		if out[i].Encrypted {
			block = out[i].Backing
		}
		out[i].Disk = wholeDisk(objs, prop[dbus.ObjectPath](objs[dbus.ObjectPath(block)][ifaceBlock], "Drive"))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out
}

// wholeDisk returns the device node of a physical drive (not of a partition).
func wholeDisk(objs objects, physical dbus.ObjectPath) string {
	for _, ifaces := range objs {
		block := ifaces[ifaceBlock]
		if block == nil || ifaces[udisksName+".Partition"] != nil || prop[dbus.ObjectPath](block, "Drive") != physical {
			continue
		}
		if dev := string(bytes.TrimRight(prop[[]byte](block, "Device"), "\x00")); dev != "" {
			return dev
		}
	}
	return ""
}

// Health implements HealthReader with smartctl.
func (u *UDisks) Health(ctx context.Context, d Drive) (Health, error) {
	return smartctl(ctx, d.Disk)
}

// List implements Manager.
func (u *UDisks) List(ctx context.Context) ([]Drive, error) {
	objs, err := u.objects(ctx)
	if err != nil {
		return nil, err
	}
	return usbFilesystems(objs), nil
}

// Clones implements Manager.
func (u *UDisks) Clones(ctx context.Context) ([]Drive, error) {
	objs, err := u.objects(ctx)
	if err != nil {
		return nil, err
	}
	_, clones := splitClones(allUSBFilesystems(objs))
	return clones, nil
}

func noInteraction() map[string]dbus.Variant {
	return map[string]dbus.Variant{"auth.no_user_interaction": dbus.MakeVariant(true)}
}

// Mount implements Manager.
func (u *UDisks) Mount(ctx context.Context, uuid string) (Drive, error) {
	d, err := Find(ctx, u, uuid)
	if err != nil {
		return d, err
	}
	if d.Locked {
		return d, ErrLocked
	}
	if d.MountPoint == "" {
		err = u.call(ctx, dbus.ObjectPath(d.Device), ifaceFS+".Mount", noInteraction()).Store(&d.MountPoint)
		if err != nil {
			return d, fmt.Errorf("cannot mount the drive: %w", err)
		}
	}
	// The mount happens on the host; it must have propagated to us.
	objs, err := u.objects(ctx)
	if err != nil {
		return d, err
	}
	if _, err := u.verify(d.MountPoint, objs[dbus.ObjectPath(d.Device)][ifaceBlock]); err != nil {
		return d, notVisible(d.MountPoint, err)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(d.MountPoint, &st); err != nil {
		return d, err
	}
	d.ReadOnly = d.ReadOnly || st.Flags&unix.ST_RDONLY != 0
	return d, nil
}

func notVisible(at string, err error) error {
	return fmt.Errorf("drive mounted at %s on the host but not visible to the runner (check the /media volume): %w", at, err)
}

// Usage implements Manager.
func (u *UDisks) Usage(_ context.Context, d Drive) (uint64, uint64, error) {
	if d.MountPoint == "" {
		return 0, 0, errors.New("drive is not mounted")
	}
	return statfs(d.MountPoint)
}

// Eject implements Manager: sync, unmount every file system on the physical
// drive, then power it off.
func (u *UDisks) Eject(ctx context.Context, uuid string) error {
	d, err := Find(ctx, u, uuid)
	if err != nil {
		return err
	}
	objs, err := u.objects(ctx)
	if err != nil {
		return err
	}
	at := d.Device
	if d.Encrypted {
		at = d.Backing
	}
	physical := prop[dbus.ObjectPath](objs[dbus.ObjectPath(at)][ifaceBlock], "Drive")
	var containers []dbus.ObjectPath
	var unflushed error
	for path, ifaces := range objs {
		block, fs := ifaces[ifaceBlock], ifaces[ifaceFS]
		if block == nil {
			continue
		}
		// Volumes opened from a container on this drive count as on it.
		container := backing(block)
		on := prop[dbus.ObjectPath](block, "Drive")
		if container != noDevice {
			on = prop[dbus.ObjectPath](objs[container][ifaceBlock], "Drive")
		}
		if on != physical {
			continue
		}
		if container != noDevice {
			containers = append(containers, container)
		}
		if fs == nil {
			continue
		}
		mounts := prop[[][]byte](fs, "MountPoints")
		if len(mounts) == 0 {
			continue
		}
		// Unmounted even so: that is the best that can still be done.
		if err := syncMount(string(bytes.TrimRight(mounts[0], "\x00"))); err != nil {
			unflushed = err
		}
		call := u.call(ctx, path, ifaceFS+".Unmount", noInteraction())
		if call.Err != nil {
			return fmt.Errorf("cannot unmount the drive (is a file on it in use?): %w", call.Err)
		}
	}
	for _, path := range containers {
		if err := u.call(ctx, path, ifaceEncrypted+".Lock", noInteraction()).Err; err != nil {
			return fmt.Errorf("the drive was unmounted but could not be locked: %w", err)
		}
	}
	unix.Sync()
	call := u.call(ctx, physical, ifaceDrive+".PowerOff", noInteraction())
	if call.Err != nil {
		return errors.Join(unflushed, fmt.Errorf("the drive was unmounted but could not be powered off: %w", call.Err))
	}
	return unflushed
}

// ErrNotFlushed means that writing to a drive failed while it was being closed.
var ErrNotFlushed = errors.New("not everything could be written to the drive, so the copy on it may be incomplete; run the backup again")

// syncMount writes out what is still in memory for the file system at path.
// This is where a failed write shows up.
func syncMount(path string) error {
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		err = unix.Syncfs(int(f.Fd()))
	}
	if err != nil {
		return fmt.Errorf("%w (%v)", ErrNotFlushed, err)
	}
	return nil
}
