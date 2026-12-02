package panel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testTemplate = "template: 1\nname: T\nfields:\n  - {id: v, label: V, type: text}\nplan:\n  version: 1\n  name: ${v}\n" +
	"  target: {trusted_drives: [usb]}\n  steps:\n    - {name: Check, type: verify, sample_files: 1}\n"

func TestTemplates(t *testing.T) {
	r := newRig(t)
	b := r.admin()
	dir := filepath.Join(r.plans, "templates")

	// Nothing is built in: without files there are no templates.
	if out := b.want(200, "GET", "/api/templates", nil); len(out["templates"].([]any)) != 0 {
		t.Fatalf("%v", out)
	}
	save := func(status int, id, yaml, hash, pw string) map[string]any {
		return b.want(status, "PUT", "/api/templates/"+id, map[string]string{"yaml": yaml, "hash": hash, "password": pw})
	}
	save(403, "t", testTemplate, "", "wrong password!")
	save(422, "t", "template: 1\n", "", password)
	save(400, "..%2Fplan", testTemplate, "", password)
	if _, err := os.Stat(dir + "/t.yaml"); err == nil {
		t.Fatal("saved without the password or while invalid")
	}
	first := save(200, "t", testTemplate, "", password)
	save(409, "t", testTemplate, "", password)
	save(409, "t", testTemplate+"# x\n", "stale", password)
	save(200, "t", testTemplate+"# changed\n", first["hash"].(string), password)
	versions, _ := filepath.Glob(dir + "/.versions/t/*.yaml")
	if len(versions) != 1 {
		t.Fatalf("%v", versions)
	}
	id := strings.TrimSuffix(filepath.Base(versions[0]), ".yaml")
	if out := b.want(200, "GET", "/api/templates/t/versions/"+id, nil); out["yaml"] != testTemplate {
		t.Fatalf("%v", out)
	}
	// A file added by hand shows up, with its errors if it is broken.
	if err := os.WriteFile(dir+"/broken.yaml", []byte("nonsense"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := b.want(200, "GET", "/api/templates", nil)["templates"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["check"].(map[string]any)["valid"] != false {
		t.Fatalf("%v", list)
	}
	out := b.want(200, "POST", "/api/templates/t/render", map[string]any{"values": map[string]string{"v": "x"}})
	if !strings.HasPrefix(out["yaml"].(string), "rendered x from template: 1") {
		t.Fatalf("%v", out)
	}
	b.want(404, "POST", "/api/templates/missing/render", map[string]any{"values": map[string]string{}})
	if out := b.want(200, "POST", "/api/templates/validate", map[string]string{"yaml": "x: 1"}); out["valid"] != false {
		t.Fatalf("%v", out)
	}
	if _, err := os.Stat(r.plans + "/t.yaml"); err == nil {
		t.Fatal("rendering must not save a plan")
	}
}

func TestPlansAndTemplatesCanBeDeletedAndRenamed(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	op := r.operator(admin)
	first := admin.want(200, "PUT", "/api/plans/old", map[string]string{"yaml": "name: one"})
	admin.want(200, "PUT", "/api/plans/old", map[string]string{"yaml": "name: two", "hash": first["hash"].(string)})

	op.want(403, "POST", "/api/plans/old/rename", map[string]string{"to": "new", "password": password})
	admin.want(403, "POST", "/api/plans/old/rename", map[string]string{"to": "new", "password": "wrong password!"})
	admin.want(400, "POST", "/api/plans/old/rename", map[string]string{"to": "../x", "password": password})
	admin.want(200, "PUT", "/api/plans/taken", map[string]string{"yaml": "name: taken"})
	admin.want(409, "POST", "/api/plans/old/rename", map[string]string{"to": "taken", "password": password})
	admin.want(200, "POST", "/api/plans/old/rename", map[string]string{"to": "new", "password": password})
	if _, err := os.Stat(r.plans + "/old.yaml"); err == nil {
		t.Error("the old name is still there")
	}
	if out := admin.want(200, "GET", "/api/plans/new", nil); out["yaml"] != "name: two" {
		t.Fatalf("%v", out)
	}
	// Earlier versions moved along.
	if v, _ := filepath.Glob(r.plans + "/.versions/new/*.yaml"); len(v) != 1 {
		t.Errorf("versions: %v", v)
	}

	doc := admin.want(200, "GET", "/api/plans/new", nil)
	admin.want(409, "POST", "/api/plans/new/delete", map[string]string{"hash": "stale", "password": password})
	admin.want(200, "POST", "/api/plans/new/delete", map[string]string{"hash": doc["hash"].(string), "password": password})
	admin.want(404, "GET", "/api/plans/new", nil)
	admin.want(404, "POST", "/api/plans/new/delete", map[string]string{"password": password})
	// What was deleted stays readable among the versions.
	v, _ := filepath.Glob(r.plans + "/.versions/new/*.yaml")
	if len(v) != 2 {
		t.Fatalf("versions: %v", v)
	}
	if data, _ := os.ReadFile(v[len(v)-1]); string(data) != "name: two" {
		t.Errorf("last version %q", data)
	}

	admin.want(200, "PUT", "/api/templates/t", map[string]string{"yaml": testTemplate, "password": password})
	admin.want(200, "POST", "/api/templates/t/rename", map[string]string{"to": "u", "password": password})
	admin.want(200, "GET", "/api/templates/u", nil)
	admin.want(200, "POST", "/api/templates/u/delete", map[string]string{"password": password})
	admin.want(404, "GET", "/api/templates/u", nil)

	for action, n := range map[string]int{"Plan renamed": 1, "Plan deleted": 1, "Template renamed": 1, "Template deleted": 1} {
		log, _ := r.s.store.AuditLog(action, 0, 100)
		done := 0
		for _, e := range log {
			if e.Outcome == "done" {
				done++
			}
		}
		if done != n {
			t.Errorf("%s: %+v", action, log)
		}
	}
}
