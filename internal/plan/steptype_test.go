package plan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fileType = `version: 1
title: Export
kind: file
params:
  - {name: app, label: App, type: text, required: true}
  - {name: level, label: Level, type: number, default: 5, min: 1, max: 9}
  - {name: data, label: Data, type: folder}
output: {name: "export-${app}", ext: .tar.gz}
run: run.sh
`

// typeEnv runs custom step types from a folder.
type typeEnv struct {
	fakeEnv
	types   StepTypes
	network bool
}

func (e typeEnv) StepType(id string) (*StepType, error) { return e.types.Load(id) }
func (e typeEnv) HasNetwork() bool                      { return e.network }

func install(t *testing.T, root, id, definition string, scripts ...string) string {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{StepTypeFile: definition}
	for _, s := range scripts {
		files[s] = "#!/bin/sh\n"
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Whatever the umask of the test run is.
	for _, p := range []string{root, dir} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name := range files {
		if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newTypeEnv(t *testing.T) typeEnv {
	e := typeEnv{fakeEnv: newEnv(t), types: StepTypes{Dir: filepath.Join(t.TempDir(), "step-types")}}
	install(t, e.types.Dir, "export", fileType, "run.sh")
	install(t, e.types.Dir, "sync", "version: 1\ntitle: Sync\nkind: folder\nrun: run.sh\n", "run.sh")
	install(t, e.types.Dir, "pause", "version: 1\ntitle: Pause\nkind: action\nnetwork: true\nrun: run.sh\nundo: undo.sh\n", "run.sh", "undo.sh")
	return e
}

func validate(e typeEnv, steps string) Result {
	return Validate([]byte(strings.ReplaceAll(withStep(steps), "$ROOT", e.root)), e)
}

func messages(issues []Issue) string {
	var out []string
	for _, i := range issues {
		out = append(out, i.Message)
	}
	return strings.Join(out, "\n")
}

func TestCustomStepsValidate(t *testing.T) {
	e := newTypeEnv(t)
	e.network = true
	res := validate(e, `  - {name: A, type: "custom:export", dest: Exports, retention: {keep_last: 2}, params: {app: "my app", data: $ROOT/documents}}
  - {name: B, type: "custom:sync", dest: Sync}
  - {name: C, type: "custom:pause"}
  - {name: V, type: verify, sample_files: 3}
`)
	if !res.Valid {
		t.Fatalf("errors: %s", messages(res.Errors))
	}
	a := res.Plan.Steps[0]
	if base, ext := ArtifactName(a); base != "export-my_app" || ext != ".tar.gz" || a.Params["level"] != "5" || !a.WritesArtifact() {
		t.Errorf("step: %+v %s %s", a, base, ext)
	}
	if w := messages(res.Warnings); !strings.Contains(w, "full access") || strings.Contains(w, "verifies nothing") {
		t.Errorf("warnings: %s", w)
	}
}

func TestCustomStepsRejected(t *testing.T) {
	e := newTypeEnv(t)
	for steps, want := range map[string]string{
		`  - {name: A, type: "custom:nothing"}`:                                                "is not installed",
		`  - {name: A, type: "custom:../export"}`:                                              "invalid step type name",
		`  - {name: A, type: "custom:export", params: {app: x}}`:                               `required key "dest"`,
		`  - {name: A, type: "custom:export", dest: D}`:                                        `parameter "app" is required`,
		`  - {name: A, type: "custom:export", dest: D, params: {app: x, level: 10}}`:           "at most 9",
		`  - {name: A, type: "custom:export", dest: D, params: {app: x, other: 1}}`:            `unknown key "other"`,
		`  - {name: A, type: "custom:export", dest: D, params: {app: [x]}}`:                    "must be text",
		`  - {name: A, type: "custom:export", dest: D, params: {app: x, data: /etc}}`:          "source must be a path under",
		`  - {name: A, type: "custom:export", dest: D, params: {app: x}, source: $ROOT/other}`: `unknown key "source"`,
		`  - {name: A, type: "custom:export", dest: D, params: {app: x}, run: rm}`:             "cannot run shell commands",
		`  - {name: A, type: "custom:pause"}`:                                                  "needs the network",
		`  - {name: A, type: "custom:pause", dest: D}`:                                         `unknown key "dest"`,
		`  - {name: A, type: copy, source: $ROOT/documents, dest: D, params: {a: b}}`:          `unknown key "params"`,
		`  - {name: A, type: "custom:sync", dest: D}
  - {name: B, type: copy, source: $ROOT/documents, dest: D/sub}`: "looks after D itself",
		`  - {name: A, type: "custom:export", dest: D, retention: {keep_last: 1}, params: {app: x}}
  - {name: B, type: "custom:export", dest: D, params: {app: x}}`: "also writes",
	} {
		res := validate(e, steps+"\n")
		if res.Valid || !strings.Contains(messages(res.Errors), want) {
			t.Errorf("%s: want %q, got %q", steps, want, messages(res.Errors))
		}
	}
}

func TestCustomStepsNeedSupport(t *testing.T) {
	res := check(newEnv(t), withStep("  - {name: A, type: \"custom:export\"}\n"))
	if res.Valid || !strings.Contains(messages(res.Errors), "not available") {
		t.Errorf("%s", messages(res.Errors))
	}
}

func TestStepTypeDefinitionsRejected(t *testing.T) {
	head := "version: 1\ntitle: T\n"
	for definition, want := range map[string]string{
		head + "kind: other\nrun: a\n":                                              "kind must be",
		head + "kind: folder\n":                                                     `required key "run"`,
		head + "kind: folder\nrun: ../a\n":                                          "must name a script file",
		head + "kind: folder\nrun: /bin/sh\n":                                       "must name a script file",
		head + "kind: folder\nrun: a\nundo: b\n":                                    "undo only applies",
		head + "kind: action\nrun: a\nestimate: b\n":                                "estimate does not apply",
		head + "kind: file\nrun: a\n":                                               `required key "output"`,
		head + "kind: folder\nrun: a\noutput: {name: a, ext: .b}\n":                 "output only applies",
		head + "kind: file\nrun: a\noutput: {name: a, ext: /b}\n":                   "ext must be",
		head + "kind: file\nrun: a\noutput: {name: a, ext: .part}\n":                "ext must be",
		head + "kind: file\nrun: a\noutput: {name: \"${x}\", ext: .b}\n":            "must name a parameter",
		head + "kind: folder\nrun: a\ntimeout: 5\n":                                 "must be text",
		head + "kind: folder\nrun: a\nparams: [{name: d, label: D, type: drive}]\n": "unknown parameter type",
		head + "kind: folder\nrun: a\nextra: 1\n":                                   `unknown key "extra"`,
	} {
		_, issues := ParseStepType([]byte(definition))
		if !strings.Contains(messages(issues), want) {
			t.Errorf("%q: want %q, got %q", definition, want, messages(issues))
		}
	}
}

func TestStepTypesMustBeProtected(t *testing.T) {
	const def = "version: 1\ntitle: T\nkind: folder\nrun: run.sh\n"
	for name, c := range map[string]struct {
		breakIt func(dir string) error
		want    string
	}{
		"writable script": {func(d string) error { return os.Chmod(d+"/run.sh", 0o775) }, "writable"},
		"writable folder": {func(d string) error { return os.Chmod(d, 0o777) }, "writable"},
		"writable root":   {func(d string) error { return os.Chmod(filepath.Dir(d), 0o777) }, "writable"},
		"not executable":  {func(d string) error { return os.Chmod(d+"/run.sh", 0o644) }, "not executable"},
		"missing script":  {func(d string) error { return os.Remove(d + "/run.sh") }, "does not exist"},
		"link":            {func(d string) error { return os.Symlink("/bin/sh", d+"/helper") }, "not a link"},
	} {
		root := filepath.Join(t.TempDir(), "types")
		dir := install(t, root, "a", def, "run.sh")
		types := StepTypes{Dir: root}
		if _, err := types.Load("a"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := c.breakIt(dir); err != nil {
			t.Fatal(err)
		}
		_, err := types.Load("a")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if list, problems := types.List(); len(list) != 0 || len(problems) != 1 {
			t.Errorf("%s: %v %v", name, list, problems)
		}
	}
	list, problems := StepTypes{Dir: "/nonexistent"}.List()
	if len(list)+len(problems) != 0 {
		t.Error(list, problems, errors.New("a missing folder is empty"))
	}
}
