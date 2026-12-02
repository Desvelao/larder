package trust

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	for _, content := range []string{"first", "second"} {
		if err := WriteFileAtomic(path, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("%q %v", got, err)
		}
	}
	// A write that fails leaves the old file, and nothing else, behind.
	blocked := filepath.Join(dir, "folder")
	if err := os.MkdirAll(filepath.Join(blocked, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(blocked, []byte("x"), 0o640); err == nil {
		t.Fatal("replaced a folder")
	}
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 2 {
		t.Fatalf("%v %v", left, err)
	}
	if err := syncDir(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing folder cannot be flushed")
	}
}

func TestEntriesAreChecked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trusted-devices.yaml")
	s := Open(path)
	for name, d := range map[string]Drive{
		"location":   {Name: "a", UUID: "u", Location: "moon"},
		"encryption": {Name: "a", UUID: "u", Encryption: "none"},
		"name":       {Name: "A B", UUID: "u"},
		"id":         {Name: "a"},
	} {
		if err := s.Add(d); err == nil {
			t.Errorf("added an entry with a bad %s", name)
		}
	}
	for _, entry := range []string{"{name: a, uuid: u, location: moon}", "{name: a, uuid: u, encryption: none}",
		"{name: 'A B', uuid: u}", "{name: a}"} {
		if err := os.WriteFile(path, []byte("drives: ["+entry+"]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if list, err := s.List(); err == nil {
			t.Errorf("%s was trusted: %v", entry, list)
		}
	}
}

func newStore(t *testing.T) (*Store, string) {
	path := filepath.Join(t.TempDir(), "trusted-devices.yaml")
	return Open(path), path
}

func TestMissingFileTrustsNothing(t *testing.T) {
	s, _ := newStore(t)
	if list, err := s.List(); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("%v %v", list, err)
	}
}

// A file that cannot be understood is an error, never a list of trusted drives,
// and it is left as it was.
func TestDamagedFileTrustsNothing(t *testing.T) {
	for name, content := range map[string]string{
		"empty":          "",
		"not YAML":       "drives: [",
		"wrong shape":    "drives: 5\n",
		"unknown key":    "drives: []\nextra: 1\n",
		"unknown field":  "drives: [{name: a, uuid: u, admin: true}]\n",
		"duplicate name": "drives: [{name: a, uuid: u}, {name: a, uuid: v}]\n",
		"duplicate id":   "drives: [{name: a, uuid: u}, {name: b, uuid: u}]\n",
	} {
		s, path := newStore(t)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if list, err := s.List(); err == nil {
			t.Errorf("%s: trusted %v", name, list)
		}
		if err := s.Add(Drive{Name: "z", UUID: "z"}); err == nil {
			t.Errorf("%s: added to a damaged list", name)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("%s: the file was rewritten", name)
		}
	}
}

// Older versions stored "home" for a local drive. It is still trusted, read as
// local and saved as local on the next change.
func TestLegacyHomeLocationIsLocal(t *testing.T) {
	s, path := newStore(t)
	if err := os.WriteFile(path, []byte("drives: [{name: a, uuid: u, location: home, location_since: 2026-01-01}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Location != Local || list[0].LocationSince != "2026-01-01" {
		t.Fatalf("%v %v", list, err)
	}
	if err := s.Add(Drive{Name: "b", UUID: "v"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "location: local") || strings.Contains(string(got), "home") {
		t.Errorf("not rewritten as local:\n%s", got)
	}
}

func TestAddRenameRemove(t *testing.T) {
	s, path := newStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Error(what + " was accepted")
		}
	}
	must(s.Add(Drive{Name: "one", UUID: "u1"}))
	must(s.Add(Drive{Name: "two", UUID: "u2"}))
	refused("a taken name", s.Add(Drive{Name: "one", UUID: "u3"}))
	refused("a trusted drive", s.Add(Drive{Name: "three", UUID: "u1"}))
	refused("a taken name", s.Rename("one", "two"))
	refused("a bad name", s.Rename("one", "Not Valid"))
	refused("an unknown drive", s.Rename("none", "three"))
	refused("an unknown drive", s.Remove("none"))
	must(s.Rename("one", "one"))
	must(s.Rename("one", "first"))
	must(s.Remove("two"))
	// What was written is what another reader sees.
	list, err := Open(path).List()
	if err != nil || len(list) != 1 || list[0].Name != "first" || list[0].UUID != "u1" {
		t.Fatalf("%v %v", list, err)
	}
}

func TestSettings(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Add(Drive{Name: "one", UUID: "u1"}); err != nil {
		t.Fatal(err)
	}
	days := func(n int) *int { return &n }
	check := func(location, since string, remind *int) {
		t.Helper()
		list, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		d := list[0]
		if d.Location != location || d.LocationSince != since || (d.RemindAfterDays == nil) != (remind == nil) ||
			remind != nil && *d.RemindAfterDays != *remind {
			t.Errorf("%+v", d)
		}
	}
	for _, bad := range []error{
		s.Settings("one", "moon", nil, "2026-01-01"),
		s.Settings("one", Local, days(-1), "2026-01-01"),
		s.Settings("one", Local, days(3651), "2026-01-01"),
		s.Settings("none", Local, nil, "2026-01-01"),
	} {
		if bad == nil {
			t.Error("bad settings were accepted")
		}
	}
	check("", "", nil)
	for _, step := range []struct {
		location, today, since string
		remind                 *int
	}{
		{Offsite, "2026-01-01", "2026-01-01", days(0)},
		// Staying put keeps the date.
		{Offsite, "2026-02-01", "2026-01-01", days(3650)},
		{Local, "2026-03-01", "2026-03-01", nil},
		{"", "2026-04-01", "", nil},
	} {
		if err := s.Settings("one", step.location, step.remind, step.today); err != nil {
			t.Fatal(err)
		}
		check(step.location, step.since, step.remind)
	}
}

func TestConcurrentUpdatesKeepEveryDrive(t *testing.T) {
	s, _ := newStore(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Add(Drive{Name: "d" + strconv.Itoa(i), UUID: "u" + strconv.Itoa(i)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if list, err := s.List(); err != nil || len(list) != 20 {
		t.Fatalf("%d %v", len(list), err)
	}
}
