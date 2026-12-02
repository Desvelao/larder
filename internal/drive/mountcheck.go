package drive

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// udisks mounts on the host. Before a path it reports is read or written, it has
// to be proven that the runner sees the drive there: if the mount did not
// propagate, the path is an ordinary folder that looks empty and takes writes
// meant for the drive.

// mount is one line of /proc/self/mountinfo.
type mount struct {
	id             int
	dev            uint64
	root, at       string
	fstype, source string
}

// verifyMount checks that the mount seen at path is the file system of block,
// and returns the part of that file system which is mounted ("/" is all of it).
func verifyMount(path string, block map[string]dbus.Variant) (root string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	// The mount ID of an open folder names the mount that is really visible.
	info, err := os.ReadFile("/proc/self/fdinfo/" + strconv.Itoa(int(f.Fd())))
	if err != nil {
		return "", err
	}
	id := -1
	for _, line := range strings.Split(string(info), "\n") {
		if v, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			if id, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
				return "", err
			}
		}
	}
	table, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	defer table.Close()
	m, err := findMount(table, id)
	if err != nil {
		return "", err
	}
	return m.root, m.matches(path, block)
}

func findMount(r io.Reader, id int) (mount, error) {
	lines := bufio.NewScanner(r)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		// ID parent major:minor root mountpoint options [tags] - type source options
		before, after, ok := strings.Cut(lines.Text(), " - ")
		a, b := strings.Fields(before), strings.Fields(after)
		if !ok || len(a) < 5 || len(b) < 2 || a[0] != strconv.Itoa(id) {
			continue
		}
		var major, minor uint32
		if _, err := fmt.Sscanf(a[2], "%d:%d", &major, &minor); err != nil {
			return mount{}, err
		}
		return mount{id: id, dev: unix.Mkdev(major, minor), root: unescape(a[3]), at: unescape(a[4]),
			fstype: b[0], source: unescape(b[1])}, nil
	}
	if err := lines.Err(); err != nil {
		return mount{}, err
	}
	return mount{}, errors.New("cannot find the mount in /proc/self/mountinfo")
}

// unescape undoes the octal escapes of mountinfo, such as \040 for a space.
func unescape(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				out.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

// matches reports whether the mount is at path and holds the file system of block.
func (m mount) matches(path string, block map[string]dbus.Variant) error {
	if m.at != path {
		return fmt.Errorf("nothing is mounted at %s here", path)
	}
	if number := prop[uint64](block, "DeviceNumber"); number != 0 && m.dev == number {
		return nil
	}
	// btrfs reports a device number of its own, so its source is compared.
	if m.fstype == "btrfs" && slices.Contains(deviceNames(block), m.source) {
		return nil
	}
	return fmt.Errorf("%s holds something else than the drive", path)
}

func deviceNames(block map[string]dbus.Variant) []string {
	names := append([][]byte{prop[[]byte](block, "Device"), prop[[]byte](block, "PreferredDevice")},
		prop[[][]byte](block, "Symlinks")...)
	var out []string
	for _, n := range names {
		if s := string(bytes.TrimRight(n, "\x00")); s != "" {
			out = append(out, s)
		}
	}
	return out
}
