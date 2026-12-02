package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const tmpl = `template: 1
name: Test
fields:
  - {id: drive, label: Drive, type: drive}
  - {id: title, label: Title, type: text, default: Backup}
  - {id: src, label: Source, type: folder}
  - {id: sample, label: Sample, type: number, default: 5, min: 1, max: 9}
plan:
  version: 1
  # keep this comment
  name: ${title}
  target:
    trusted_drives: ["${drive}"]
  steps:
    - name: Copy ${title}
      type: copy
      source: ${src}
      dest: Backups/${drive}
    - name: Verify
      type: verify
      sample_files: ${sample}
`

// planBody is the smallest plan body that passes the structural check.
const planBody = "plan:\n  version: 1\n  name: ${v}\n  target: {trusted_drives: [larder]}\n  steps:\n    - {name: Check, type: verify, sample_files: 1}\n"

func render(env fakeEnv, doc string, values map[string]string) Rendered {
	v := map[string]string{"drive": "larder", "src": env.root + "/documents"}
	for k, x := range values {
		v[k] = x
	}
	return Render([]byte(doc), v, env)
}

func TestRenderMakesAValidPlan(t *testing.T) {
	env := newEnv(t)
	out := render(env, tmpl, nil)
	if len(out.Errors) > 0 {
		t.Fatalf("%v", out.Errors)
	}
	res := Validate([]byte(out.YAML), env)
	if !res.Valid {
		t.Fatalf("%v\n%s", res.Errors, out.YAML)
	}
	if res.Plan.Name != "Backup" || res.Plan.Steps[1].SampleFiles != 5 || res.Plan.Steps[0].Dest != "Backups/larder" {
		t.Fatalf("%+v", res.Plan)
	}
	if !strings.Contains(out.YAML, "# keep this comment") {
		t.Fatalf("comment lost:\n%s", out.YAML)
	}
}

// Values must stay single values, whatever they contain.
func TestRenderCannotInject(t *testing.T) {
	env := newEnv(t)
	for _, evil := range []string{
		"x\" , y", "a: b", "# not a comment", "[1, 2]", "{a: 1}", "true", "null", "123", "1e5", "yes",
		"&anchor", "*alias", "!!binary x", "'", `"`, "- item", "x #y", "|", ">", "%", "@", "`", " padded ", "2020-01-01", "<<", "~",
	} {
		out := render(env, tmpl, map[string]string{"title": evil})
		if len(out.Errors) > 0 {
			t.Fatalf("%q: %v", evil, out.Errors)
		}
		res := Validate([]byte(out.YAML), env)
		if res.Plan == nil || res.Plan.Name != evil || len(res.Plan.Steps) != 2 || !res.Valid {
			t.Errorf("%q: %v\n%s", evil, res.Errors, out.YAML)
		}
	}
	if out := render(env, tmpl, map[string]string{"title": "a\n  steps: []"}); len(out.Errors) != 1 || out.YAML != "" {
		t.Errorf("line break accepted: %+v", out)
	}
}

func TestRenderValueRules(t *testing.T) {
	env := newEnv(t)
	doc := func(field string) string {
		return "template: 1\nname: T\nfields:\n  - " + field + "\n" + planBody
	}
	cases := []struct {
		field, value, want string // want "" means accepted
	}{
		{"{id: v, label: V, type: text}", "hello", ""},
		{"{id: v, label: V, type: text}", "", "required"},
		{"{id: v, label: V, type: text}", strings.Repeat("a", 256), "at most 255"},
		{"{id: v, label: V, type: text}", "${v}", "must not contain"},
		{"{id: v, label: V, type: text, pattern: '[a-z]+'}", "abc", ""},
		{"{id: v, label: V, type: text, pattern: '[a-z]+'}", "abc1", "pattern"},
		{"{id: v, label: V, type: text, pattern: 'a|b'}", "ab", "pattern"},
		{"{id: v, label: V, type: text, pattern: '[a-z]+', message: Letters only}", "1", "Letters only"},
		{"{id: v, label: V, type: text, options: [a, b]}", "b", ""},
		{"{id: v, label: V, type: text, options: [a, b]}", "c", "one of"},
		{"{id: v, label: V, type: text, min_length: 2, max_length: 3}", "a", "at least 2"},
		{"{id: v, label: V, type: text, min_length: 2, max_length: 3}", "abcd", "at most 3"},
		{"{id: v, label: V, type: text, min_length: 2, max_length: 3}", "éé", ""},
		{"{id: v, label: V, type: number, min: 2, max: 5}", "3", ""},
		{"{id: v, label: V, type: number, min: 2, max: 5}", "1", "at least 2"},
		{"{id: v, label: V, type: number, min: 2, max: 5}", "6", "at most 5"},
		{"{id: v, label: V, type: number}", "2.5", "whole number"},
		{"{id: v, label: V, type: number, options: [1, 7]}", "7", ""},
		{"{id: v, label: V, type: number, options: [1, 7]}", "2", "one of"},
		{"{id: v, label: V, type: drive}", "offsite", ""},
		{"{id: v, label: V, type: drive}", "other", "not a trusted device"},
		{"{id: v, label: V, type: drive}", "Bad Name", "not a valid drive name"},
		{"{id: v, label: V, type: container}", "maria", ""},
		{"{id: v, label: V, type: container}", "ghost", "does not exist"},
		{"{id: v, label: V, type: container}", "runner", "protected"},
		{"{id: v, label: V, type: container}", "a b", "not a valid container name"},
		{"{id: v, label: V, type: container, pattern: 'immich_.*'}", "maria", "pattern"},
		{"{id: v, label: V, type: database}", "app_db", ""},
		{"{id: v, label: V, type: database}", "a;drop", "not a valid database name"},
		{"{id: v, label: V, type: folder}", env.root + "/documents", ""},
		{"{id: v, label: V, type: folder}", env.root + "/missing", "does not exist"},
		{"{id: v, label: V, type: folder}", env.root + "/escape", "symlink"},
		{"{id: v, label: V, type: folder}", env.root + "/documents/../..", `without ".."`},
		{"{id: v, label: V, type: folder}", "/etc", "under"},
		{"{id: v, label: V, type: folder}", "documents", "full folder path"},
		{"{id: v, label: V, type: folder}", env.root + "/documents/app.db", "must be a folder"},
	}
	for _, c := range cases {
		out := Render([]byte(doc(c.field)), map[string]string{"v": c.value}, env)
		switch {
		case c.want == "" && (len(out.Errors) > 0 || out.YAML == ""):
			t.Errorf("%s %q: %v", c.field, c.value, out.Errors)
		case c.want != "" && (len(out.Errors) != 1 || out.Errors[0].Field != "v" || !strings.Contains(out.Errors[0].Message, c.want) || out.YAML != ""):
			t.Errorf("%s %q: want %q, got %+v", c.field, c.value, c.want, out)
		}
	}
	out := Render([]byte(doc("{id: v, label: V, type: text}")), map[string]string{"v": "a", "extra": "b"}, env)
	if len(out.Errors) != 1 || out.YAML != "" {
		t.Errorf("unknown value accepted: %+v", out)
	}
}

// withSteps is a template whose plan has these steps, indented as list items.
func withSteps(steps string) string {
	return "template: 1\nname: T\nplan:\n  version: 1\n  name: P\n  target: {trusted_drives: [x]}\n  steps:\n    " + steps + "\n"
}

// Values with placeholders, drives, containers and custom step types are left
// to the time a plan is made.
func TestTemplateStructureSkipsWhatDependsOnTheMachine(t *testing.T) {
	doc := "template: 1\nname: T\nfields:\n  - {id: n, label: N, type: number}\n  - {id: c, label: C, type: container}\n" +
		"plan:\n  version: 1\n  name: P\n  target: {trusted_drives: [not-trusted-here]}\n  steps:\n" +
		"    - {name: Stop, type: container_stop, container: '${c}'}\n" +
		"    - {name: Files, type: copy, source: /srv/data/none, dest: F}\n" +
		"    - {name: Mine, type: 'custom:whatever', dest: M, params: {x: 1}}\n" +
		"    - {name: Start, type: container_start, container: '${c}'}\n" +
		"    - {name: Check, type: verify, sample_files: '${n}'}\n"
	if res := ParseTemplate([]byte(doc)); !res.Valid {
		t.Fatalf("%v", res.Errors)
	}
}

func TestTemplateRejections(t *testing.T) {
	field := func(f string) string { return "template: 1\nname: T\nfields:\n  - " + f + "\nplan:\n  name: ${v}\n" }
	cases := map[string]string{
		"":                                   "empty",
		"template: 2\nname: T\nplan: {}\n":   "unsupported template version",
		"name: T\nplan: {}\n":                "missing the required key \"template\"",
		"template: 1\nname: T\n":             "missing the required key \"plan\"",
		"template: 1\nname: T\nplan: text\n": "must be a mapping",
		"template: 1\nname: T\nplan: {}\nrun: x\n":                                "not allowed",
		"template: 1\nname: T\nplan: {name: '${nope}'}\n":                         "no matching field",
		"template: 1\nname: T\nplan: {name: '${oops'}\n":                          "unfinished placeholder",
		"template: 1\nname: T\nplan:\n  '${v}': x\n":                              "not allowed in keys",
		"template: 1\nname: T\nplan:\n  a: [${v}]\n":                              "in quotes",
		"template: 1\nname: T\nplan: {a: &x 1, b: *x}\n":                          "aliases",
		"template: 1\nname: T\nplan: {}\n---\nx: 1\n":                             "exactly one",
		field("{id: V, label: V, type: text}"):                                    "must start with a lower-case",
		field("{id: v, label: V, type: secret}"):                                  "unknown field type",
		field("{id: v, type: text}"):                                              "label",
		field("{id: v, label: V, type: text, min: 1}"):                            "does not apply",
		field("{id: v, label: V, type: number, pattern: x}"):                      "does not apply",
		field("{id: v, label: V, type: text, pattern: '('}"):                      "regular expression",
		field("{id: v, label: V, type: text, pattern: 'a)|(b'}"):                  "regular expression",
		field("{id: v, label: V, type: text, pattern: 'a\\Q'}"):                   "regular expression",
		field("{id: v, label: V, type: number, min: 5, max: 1}"):                  "min must not be above max",
		field("{id: v, label: V, type: text, min_length: 5, max_length: 1}"):      "min_length",
		field("{id: v, label: V, type: text, options: []}"):                       "options must be",
		field("{id: v, label: V, type: number, options: [a]}"):                    "whole number",
		field("{id: v, label: V, type: number, default: 9, max: 3}"):              "default",
		field("{id: v, label: V, type: text, default: c, options: [a]}"):          "default",
		field("{id: v, label: V, type: drive, default: 'A B'}"):                   "default",
		field("{id: v, label: V, type: folder, default: ../outside}"):             "default",
		field("{id: v, label: V, type: text}\n  - {id: v, label: W, type: text}"): "two fields",
		// The plan's structure is checked before any values are known.
		"template: 1\nname: T\nplan: {}\n":                                                                               "missing the required key \"version\"",
		withSteps("- {name: A, type: rsync, source: /x, dest: A}"):                                                       "unknown step type",
		withSteps("- {name: A, type: copy, source: /x}"):                                                                 "missing the required key \"dest\"",
		withSteps("- {name: A, type: copy, source: /x, dest: A, delete: true}"):                                          "delete",
		withSteps("- {name: A, type: verify, sample_files: 0}"):                                                          "sample_files must be between",
		withSteps("- {name: A, type: copy, source: relative, dest: A}"):                                                  "full path",
		withSteps("- {name: A, type: container_stop, container: app}\n    - {name: B, type: copy, source: /x, dest: B}"): "needs a later container_start",
	}
	for doc, want := range cases {
		res := ParseTemplate([]byte(doc))
		found := false
		for _, e := range res.Errors {
			found = found || strings.Contains(e.Message, want)
		}
		if res.Valid || !found {
			t.Errorf("%q: want %q, got %v", doc, want, res.Errors)
		}
		if out := Render([]byte(doc), nil, fakeEnv{root: "/srv/data"}); out.YAML != "" || len(out.Errors) == 0 {
			t.Errorf("%q rendered", doc)
		}
	}
	res := ParseTemplate([]byte("template: 1\nname: T\nfields:\n  - {id: v, label: V, type: text}\n" + strings.ReplaceAll(planBody, "${v}", "Fixed")))
	if !res.Valid || len(res.Warnings) != 1 {
		t.Errorf("unused field: %+v", res)
	}
}

type anyEnv struct{ fakeEnv }

func (anyEnv) IsTrustedDrive(string) bool              { return true }
func (anyEnv) ContainerExists(string) (bool, error)    { return true, nil }
func (anyEnv) ContainerProtected(string) (bool, error) { return false, nil }

// Every shipped example must produce a valid plan on a machine that has the
// folders it suggests.
func TestExampleTemplates(t *testing.T) {
	files, err := filepath.Glob("../../examples/templates/*.yaml")
	if err != nil || len(files) < 4 {
		t.Fatalf("examples not found: %v %v", files, err)
	}
	root := filepath.Join(t.TempDir(), "data")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		parsed := ParseTemplate(data)
		if !parsed.Valid || len(parsed.Warnings) > 0 {
			t.Fatalf("%s: %v %v", f, parsed.Errors, parsed.Warnings)
		}
		// Folder defaults follow the data folder, which is not /srv/data here.
		values := map[string]string{"drive": "larder"}
		for _, field := range parsed.Template.Fields {
			if field.Type == FieldFolder {
				if strings.HasPrefix(field.Default, "/") {
					t.Errorf("%s: %s has an absolute default", f, field.ID)
				}
				if err := os.MkdirAll(field.DefaultIn(root), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		env := anyEnv{fakeEnv{root: root}}
		out := Render(data, values, env)
		if len(out.Errors) > 0 {
			t.Fatalf("%s: %v", f, out.Errors)
		}
		if res := Validate([]byte(out.YAML), env); !res.Valid {
			t.Fatalf("%s: %v\n%s", f, res.Errors, out.YAML)
		}
	}
}

func TestLimitsCountCharacters(t *testing.T) {
	// "é" is two bytes.
	doc := func(name, description int) string {
		return "template: 1\nname: " + strings.Repeat("é", name) + "\ndescription: " + strings.Repeat("é", description) + "\n" + strings.ReplaceAll(planBody, "${v}", "P")
	}
	if res := ParseTemplate([]byte(doc(80, 300))); len(res.Errors) > 0 {
		t.Error(res.Errors)
	}
	if res := ParseTemplate([]byte(doc(81, 301))); len(res.Errors) != 2 {
		t.Error(res.Errors)
	}
	f := Field{Type: FieldText}
	if msg := f.check(strings.Repeat("é", maxValue)); msg != "" {
		t.Error(msg)
	}
	if f.check(strings.Repeat("é", maxValue+1)) == "" {
		t.Error("too long a value was accepted")
	}
}

func TestRelativeFolderDefaults(t *testing.T) {
	env := newEnv(t)
	doc := strings.Replace(tmpl, "{id: src, label: Source, type: folder}", "{id: src, label: Source, type: folder, default: documents}", 1)
	if res := ParseTemplate([]byte(doc)); !res.Valid {
		t.Fatalf("%v", res.Errors)
	}
	out := Render([]byte(doc), map[string]string{"drive": "larder"}, env)
	if len(out.Errors) > 0 || !strings.Contains(out.YAML, "source: "+env.root+"/documents") {
		t.Fatalf("%v\n%s", out.Errors, out.YAML)
	}
	// A value typed in is never taken as relative.
	out = Render([]byte(doc), map[string]string{"drive": "larder", "src": "documents"}, env)
	if len(out.Errors) == 0 {
		t.Error("a relative value was accepted")
	}
}
