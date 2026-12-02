package drive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/godbus/dbus/v5"
)

// plugged describes a drive to both backends.
type plugged struct {
	uuid, fstype string
	readOnly     bool
}

// backends builds each backend with the same drives plugged in.
var backends = map[string]func(*testing.T, []plugged) Encryptor{
	"simulated": func(t *testing.T, drives []plugged) Encryptor {
		root := t.TempDir()
		for i, d := range drives {
			dir := filepath.Join(root, "plugged", "d"+strconv.Itoa(i))
			if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(FakeInfo{UUID: d.uuid, FSType: d.fstype, SizeBytes: 1000, ReadOnly: d.readOnly})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "drive.json"), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return NewFake(root)
	},
	"udisks": func(t *testing.T, drives []plugged) Encryptor {
		bus := &fakeBus{objs: objects{}, options: map[string]map[string]dbus.Variant{}, fail: map[string]error{}, mountAt: t.TempDir()}
		for i, d := range drives {
			disk := dbus.ObjectPath("/drive/d" + strconv.Itoa(i))
			bus.objs[disk] = map[string]props{ifaceDrive: variants("ConnectionBus", "usb")}
			bus.objs[dbus.ObjectPath("/block/d"+strconv.Itoa(i))] = map[string]props{
				ifaceBlock: block("Drive", disk, "IdUsage", "filesystem", "IdType", d.fstype, "IdUUID", d.uuid, "ReadOnly", d.readOnly),
				ifaceFS:    {},
			}
		}
		return &UDisks{bus: bus, verify: func(string, map[string]dbus.Variant) (string, error) { return "/", nil }}
	},
}

// What the rest of the system relies on, whichever backend it is given.
func TestBackendContract(t *testing.T) {
	ctx := context.Background()
	for name, backend := range backends {
		t.Run(name, func(t *testing.T) {
			b := backend(t, []plugged{{uuid: "plain", fstype: "ext4"}, {uuid: "locked-out", fstype: "ext4", readOnly: true},
				{uuid: "clone", fstype: "ext4"}, {uuid: "clone", fstype: "ext4"}})
			m := b.(Manager)
			list, err := m.List(ctx)
			if err != nil || len(list) != 2 {
				t.Fatalf("cloned drives must be left out: %+v %v", list, err)
			}
			for _, uuid := range []string{"clone", "unknown"} {
				_, mountErr := m.Mount(ctx, uuid)
				for what, err := range map[string]error{
					"mount": mountErr, "eject": m.Eject(ctx, uuid), "lock": b.Lock(ctx, uuid), "unlock": b.Unlock(ctx, uuid, "k"),
				} {
					if !errors.Is(err, ErrNotConnected) {
						t.Errorf("%s of %s: %v", what, uuid, err)
					}
				}
			}
			if d, err := m.Mount(ctx, "plain"); err != nil || d.ReadOnly || d.MountPoint == "" {
				t.Errorf("%+v %v", d, err)
			}
			if d, err := m.Mount(ctx, "locked-out"); err != nil || !d.ReadOnly {
				t.Errorf("read-only: %+v %v", d, err)
			}
			if err := b.Unlock(ctx, "plain", "k"); err == nil {
				t.Error("unlocked a plain drive")
			}
			candidates, err := b.Candidates(ctx)
			if err != nil || len(candidates) != 4 {
				t.Fatalf("%+v %v", candidates, err)
			}
			for _, c := range candidates {
				if (c.UUID == "locked-out") != (c.Refused == "it is read-only") {
					t.Errorf("%+v", c)
				}
			}
		})
	}
}
