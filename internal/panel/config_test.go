package panel

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

const passphrase = "a long passphrase"

func TestExportRestoresAFreshInstall(t *testing.T) {
	old := newRig(t)
	admin := old.admin()
	op := old.operator(admin)
	admin.want(200, "PUT", "/api/plans/monthly", map[string]string{"yaml": "name: plan-content"})
	admin.want(200, "PUT", "/api/templates/t", map[string]string{"yaml": testTemplate, "password": password})
	admin.want(200, "PUT", "/api/dumps", map[string]string{"yaml": "dumps: []", "password": password})
	admin.want(200, "POST", "/api/settings", map[string]string{"subnets": "192.168.7.0/24,127.0.0.0/8", "password": password})
	old.runner.drives = runnerapi.DriveConfig{Drives: []trust.Drive{{Name: "usb", UUID: "u1"}}, Keys: map[string]string{"u1": "THE-DRIVE-KEY"}}
	// Written by hand: an invalid plan, and one valid once its drive is imported.
	for name, content := range map[string]string{"broken": "delete everything", "later": "needs-drive"} {
		if err := os.WriteFile(old.plans+"/"+name+".yaml", []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	op.want(403, "POST", "/api/config/export", map[string]string{"password": password, "passphrase": passphrase})
	admin.want(403, "POST", "/api/config/export", map[string]string{"password": "wrong password!", "passphrase": passphrase})
	admin.want(400, "POST", "/api/config/export", map[string]string{"password": password, "passphrase": "short"})
	out := admin.want(200, "POST", "/api/config/export", map[string]string{"password": password, "passphrase": passphrase})
	file := out["file"].(string)
	raw, err := base64.StdEncoding.DecodeString(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"THE-DRIVE-KEY", "plan-content", "argon2id", "oper"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%q is readable in the export", secret)
		}
	}

	fresh := newRig(t)
	other := fresh.browser()
	other.want(200, "POST", "/api/setup", credentials{Username: "admin", Password: "another password!"})
	send := func(status int, route, file, phrase string) map[string]any {
		return other.want(status, "POST", "/api/config/"+route,
			map[string]string{"file": file, "passphrase": phrase, "password": "another password!"})
	}
	send(400, "import", file, "the wrong passphrase")
	for _, at := range []int{3, 12, len(raw) - 1} {
		bad := append([]byte(nil), raw...)
		bad[at] ^= 1
		send(400, "import", base64.StdEncoding.EncodeToString(bad), passphrase)
	}
	send(400, "import", base64.StdEncoding.EncodeToString([]byte("junk")), passphrase)

	preview := send(200, "preview", file, passphrase)
	if _, err := os.Stat(fresh.plans + "/monthly.yaml"); err == nil {
		t.Fatal("a preview wrote a file")
	}
	if n, _ := fresh.s.store.UserCount(); n != 1 || fresh.runner.drives.Drives != nil {
		t.Fatal("a preview changed something")
	}
	if len(preview["items"].([]any)) < 5 {
		t.Fatalf("%v", preview)
	}
	notes := map[string]string{}
	for _, i := range preview["items"].([]any) {
		item := i.(map[string]any)
		note, _ := item["note"].(string)
		notes[item["name"].(string)] = item["action"].(string) + " " + note
	}
	if notes["broken"] != "skip not valid: line 1: never delete" || notes["later"] != "add " || notes["monthly"] != "add " {
		t.Errorf("%v", notes)
	}
	other.want(403, "POST", "/api/config/import", map[string]string{"file": file, "passphrase": passphrase, "password": "no"})
	send(200, "import", file, passphrase)

	for path, want := range map[string]string{"/monthly.yaml": "name: plan-content", "/templates/t.yaml": testTemplate, "/schedules/dumps.yaml": "dumps: []"} {
		if data, err := os.ReadFile(fresh.plans + path); err != nil || string(data) != want {
			t.Errorf("%s: %v %q", path, err, data)
		}
	}
	if _, err := os.Stat(fresh.plans + "/broken.yaml"); err == nil {
		t.Error("an invalid plan was imported")
	}
	if fresh.runner.drives.Keys["u1"] != "THE-DRIVE-KEY" {
		t.Error("drives not handed to the runner")
	}
	// Users come with their passwords and roles; the existing one is untouched.
	b := fresh.browser()
	b.want(200, "POST", "/api/login", credentials{Username: "oper", Password: password})
	b.want(403, "GET", "/api/users", nil)
	b.want(200, "POST", "/api/login", credentials{Username: "admin", Password: "another password!"})
	if nets := fresh.s.subnets(); len(nets) != 2 || nets[0].String() != "192.168.7.0/24" {
		t.Errorf("%v", nets)
	}
	log, _ := fresh.s.store.AuditLog("Configuration imported", 0, 10)
	if len(log) == 0 || log[0].Outcome != "done" || !strings.Contains(log[0].Detail, "imported") {
		t.Errorf("%+v", log)
	}
}

func TestKeysAreNotLogged(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	out := admin.want(200, "POST", "/api/drives/format", map[string]string{"id": "x", "confirm": "c", "name": "n", "password": password})
	if out["key"] != "THE-SECRET-KEY" {
		t.Fatalf("%v", out)
	}
	admin.want(200, "POST", "/api/drives/trust-encrypted", map[string]string{"uuid": "u", "name": "n", "key": "TYPED-SECRET", "mode": "typed", "password": password})
	admin.want(200, "POST", "/api/drives/unlock", map[string]string{"uuid": "u", "key": "TYPED-SECRET"})
	admin.want(403, "POST", "/api/drives/format", map[string]string{"id": "x", "name": "n", "password": "bad"})
	log, _ := r.s.store.AuditLog("", 0, 100)
	for _, e := range log {
		if line := e.Target + e.Detail + e.Outcome; strings.Contains(line, "SECRET") {
			t.Errorf("logged a key: %+v", e)
		}
	}
}

func TestImportJudgesIssues(t *testing.T) {
	for _, c := range []struct {
		issues []plan.Issue
		note   string
		ok     bool
	}{
		{[]plan.Issue{{Message: "source /srv/data/x does not exist"}, {Line: 4, Message: `container "db" does not exist`}},
			`check on this server: source /srv/data/x does not exist; line 4: container "db" does not exist`, true},
		{[]plan.Issue{{Message: `drive "usb" is not a trusted device`}}, "", true},
		{[]plan.Issue{{Message: `drive "other" is not a trusted device`}}, `not valid: drive "other" is not a trusted device`, false},
		{[]plan.Issue{{Message: "source /x does not exist"}, {Message: "unknown key"}}, "not valid: unknown key", false},
	} {
		note, ok := judge(c.issues, []string{"usb"})
		if note != c.note || ok != c.ok {
			t.Errorf("%v: %q %v", c.issues, note, ok)
		}
	}
}
