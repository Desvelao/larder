package drive

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestFindAndMatchMount(t *testing.T) {
	table := strings.Join([]string{
		`36 25 8:17 / /media/root/My\040Drive rw,nosuid shared:1 - ext4 /dev/sdb1 rw`,
		`37 25 0:45 /@ /media/root/pool rw - btrfs /dev/sdc1 rw`,
	}, "\n")
	m, err := findMount(strings.NewReader(table), 36)
	if err != nil || m.at != "/media/root/My Drive" || m.root != "/" {
		t.Fatalf("%+v %v", m, err)
	}
	drive := variants("DeviceNumber", unix.Mkdev(8, 17))
	if err := m.matches("/media/root/My Drive", drive); err != nil {
		t.Error(err)
	}
	if err := m.matches("/media/root/My Drive/sub", drive); err == nil {
		t.Error("a folder inside a mount was accepted")
	}
	if err := m.matches("/media/root/My Drive", variants("DeviceNumber", unix.Mkdev(8, 33))); err == nil {
		t.Error("another device was accepted")
	}
	if err := m.matches("/media/root/My Drive", variants()); err == nil {
		t.Error("an unknown device was accepted")
	}
	btrfs, err := findMount(strings.NewReader(table), 37)
	if err != nil || btrfs.root != "/@" {
		t.Fatalf("%+v %v", btrfs, err)
	}
	if err := btrfs.matches("/media/root/pool", variants("Device", []byte("/dev/sdc1\x00"))); err != nil {
		t.Error(err)
	}
	if err := btrfs.matches("/media/root/pool", variants("Device", []byte("/dev/sdd1\x00"))); err == nil {
		t.Error("another btrfs device was accepted")
	}
	if _, err := findMount(strings.NewReader(table), 99); err == nil {
		t.Error("a missing mount was found")
	}
}

// Against the real mount table: /proc is a mount, a temporary folder is not.
func TestVerifyMount(t *testing.T) {
	var st unix.Stat_t
	if err := unix.Stat("/proc", &st); err != nil {
		t.Skip(err)
	}
	if root, err := verifyMount("/proc", variants("DeviceNumber", st.Dev)); err != nil || root != "/" {
		t.Fatalf("%q %v", root, err)
	}
	if _, err := verifyMount("/proc", variants("DeviceNumber", st.Dev+1)); err == nil {
		t.Error("another device was accepted")
	}
	dir := t.TempDir()
	if err := unix.Stat(dir, &st); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyMount(dir, variants("DeviceNumber", st.Dev)); err == nil {
		t.Error("a plain folder was accepted as a mount")
	}
	if _, err := verifyMount(dir+string(os.PathSeparator)+"missing", variants()); err == nil {
		t.Error("a missing folder was accepted")
	}
}

func TestSyncMountReportsFailure(t *testing.T) {
	if err := syncMount(t.TempDir()); err != nil {
		t.Error(err)
	}
	if err := syncMount(t.TempDir() + "/missing"); !errors.Is(err, ErrNotFlushed) {
		t.Errorf("%v", err)
	}
}
