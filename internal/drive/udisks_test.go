package drive

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestUSBFilesystemsListsOnlyUSB(t *testing.T) {
	v := dbus.MakeVariant
	block := func(drive, uuid string, system bool, mounts ...[]byte) map[string]map[string]dbus.Variant {
		return map[string]map[string]dbus.Variant{
			ifaceBlock: {
				"Drive": v(dbus.ObjectPath(drive)), "IdUUID": v(uuid), "IdLabel": v("L"),
				"IdType": v("ext4"), "Size": v(uint64(10)), "HintSystem": v(system),
			},
			ifaceFS: {"MountPoints": v(mounts)},
		}
	}
	bus := func(b string) map[string]map[string]dbus.Variant {
		return map[string]map[string]dbus.Variant{ifaceDrive: {"ConnectionBus": v(b)}}
	}
	got := usbFilesystems(objects{
		"/d/usb":    bus("usb"),
		"/d/sata":   bus(""),
		"/b/usb1":   block("/d/usb", "AAAA", false, []byte("/media/root/L\x00")),
		"/b/system": block("/d/usb", "SYS", true),
		"/b/sata":   block("/d/sata", "BBBB", false),
		"/b/clone1": block("/d/usb", "CLONE", false),
		"/b/clone2": block("/d/usb", "CLONE", false),
		"/b/nouuid": block("/d/usb", "", false),
	})
	if len(got) != 1 || got[0].UUID != "AAAA" || got[0].MountPoint != "/media/root/L" || got[0].Disk != "" {
		t.Fatalf("got %+v", got)
	}
}
