package plan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeEnv struct {
	root       string
	extra      []string
	dockerDown bool
}

func (e fakeEnv) DataDir() string      { return e.root }
func (e fakeEnv) SourceDirs() []string { return e.extra }
func (e fakeEnv) IsTrustedDrive(name string) bool {
	return name == "larder" || name == "offsite"
}
func (e fakeEnv) ContainerExists(name string) (bool, error) {
	if e.dockerDown {
		return false, errors.New("docker unavailable")
	}
	return name == "immich_postgres" || name == "maria" || name == "app" || name == "runner", nil
}
func (e fakeEnv) ContainerProtected(name string) (bool, error) { return name == "runner", nil }
func (e fakeEnv) HostServer(name string) (HostServer, bool, error) {
	h, ok := map[string]HostServer{
		"pg":    {Name: "pg", Type: HostPostgres, Socket: "/run/postgresql"},
		"mysql": {Name: "mysql", Type: HostMySQL, Socket: "/run/mysqld/mysqld.sock"},
	}[name]
	return h, ok, nil
}

func newEnv(t *testing.T) fakeEnv {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "data")
	for _, d := range []string{"data/immich/library", "data/documents", "data/other", "outside"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "documents/app.db"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	return fakeEnv{root: root}
}

const header = `version: 1
name: Test
target:
  trusted_drives: [larder]
`

func withStep(step string) string { return header + "steps:\n" + step }

const copyStep = `  - name: Docs
    type: copy
    source: $ROOT/documents
    dest: Documents/
`

func check(env fakeEnv, doc string) Result {
	return Validate([]byte(strings.ReplaceAll(doc, "$ROOT", env.root)), env)
}

func TestValidPlan(t *testing.T) {
	env := newEnv(t)
	res := check(env, `version: 1
name: Monthly USB backup
target:
  trusted_drives: [larder, offsite]
  root: /
checks:
  min_free_after: 20GB
  stop_on_error: false
steps:
  - {name: db, type: postgres_dump, container: immich_postgres, database: immich, dest: Databases/immich/, keep_last: 6}
  - {name: my, type: mysql_dump, container: maria, database: app, dest: Databases/app}
  - {name: lite, type: sqlite_snapshot, source: $ROOT/documents/app.db, dest: Databases/lite}
  - {name: docs, type: copy, source: $ROOT/documents, dest: Documents/, exclude: ["*.tmp", ".Trash-*"]}
  - {name: check, type: verify, sample_files: 200}
`)
	if !res.Valid {
		t.Fatalf("expected valid, got %+v", res.Errors)
	}
	p := res.Plan
	if p.Checks.MinFreeAfter != 20e9 || p.Checks.StopOnError || p.Target.Root != "" {
		t.Errorf("unexpected checks/target: %+v %+v", p.Checks, p.Target)
	}
	if len(p.Steps) != 5 || p.Steps[0].Dest != "Databases/immich" {
		t.Errorf("unexpected steps: %+v", p.Steps)
	}
	if len(res.Warnings) != 1 {
		t.Errorf("expected the keep_last warning, got %+v", res.Warnings)
	}
}

func TestAutomationKeys(t *testing.T) {
	env := newEnv(t)
	base := "version: 1\nname: x\ntarget: {trusted_drives: [larder, offsite]}\nsteps:\n" + copyStep
	res := check(env, base+"remind_after_days: 30\nplug_and_go: {drives: [offsite]}\n")
	if !res.Valid || res.Plan.RemindAfterDays != 30 || res.Plan.PlugAndGo.Eject != EjectOnSuccess || len(res.Warnings) != 1 {
		t.Fatalf("%+v %+v", res.Errors, res.Plan)
	}
	for _, mode := range []string{EjectAlways, EjectNever, EjectOnSuccess} {
		if res := check(env, base+"plug_and_go: {drives: [offsite], eject: "+mode+"}\n"); !res.Valid || res.Plan.PlugAndGo.Eject != mode {
			t.Errorf("%s: %+v", mode, res.Errors)
		}
	}
	for doc, want := range map[string]string{
		"remind_after_days: 0\n":                                 "between 1",
		"remind_after_days: 4000\n":                              "between 1",
		"remind_after_days: soon\n":                              "whole number",
		"plug_and_go: true\n":                                    "must be a mapping",
		"plug_and_go: {}\n":                                      `required key "drives"`,
		"plug_and_go: {drives: []}\n":                            "at least one drive",
		"plug_and_go: {drives: [stranger]}\n":                    "must be listed in target",
		"plug_and_go: {drives: [offsite, offsite]}\n":            "listed twice",
		"plug_and_go: {drives: [offsite], eject: sometimes}\n":   "on_success, always or never",
		"plug_and_go: {drives: [offsite], command: reboot}\n":    "cannot run shell commands",
		"plug_and_go: {drives: [offsite], delete_after: true}\n": "never delete",
	} {
		res := check(env, base+doc)
		found := false
		for _, e := range res.Errors {
			found = found || strings.Contains(e.Message, want)
		}
		if res.Valid || !found {
			t.Errorf("%q: want %q in %+v", doc, want, res.Errors)
		}
	}
}

func TestStopOnErrorDefaultsToTrue(t *testing.T) {
	env := newEnv(t)
	res := check(env, withStep(copyStep))
	if !res.Valid || !res.Plan.Checks.StopOnError {
		t.Fatalf("%+v", res)
	}
}

func TestRejections(t *testing.T) {
	step := func(body string) string { return withStep("  - " + body + "\n") }
	cp := func(source, dest string) string {
		return step("{name: a, type: copy, source: '" + source + "', dest: '" + dest + "'}")
	}
	cases := map[string]struct{ doc, want string }{
		// Section 4: unknown step type or key, or any shell command field.
		"unknown type":        {step("{name: a, type: move}"), "unknown step type"},
		"shell type":          {step("{name: a, type: shell, command: ls}"), "cannot run shell commands"},
		"unknown top key":     {withStep(copyStep) + "extra: 1\n", "unknown key"},
		"unknown step key":    {withStep(copyStep + "    compress: true\n"), "unknown key"},
		"unknown target key":  {"version: 1\nname: x\ntarget: {trusted_drives: [larder], mount: /x}\nsteps:\n" + copyStep, "unknown key"},
		"unknown check key":   {withStep(copyStep) + "checks: {force: true}\n", "unknown key"},
		"command field":       {withStep(copyStep + "    command: rm -rf /\n"), "cannot run shell commands"},
		"pre_exec field":      {withStep(copyStep) + "pre_exec: x\n", "cannot run shell commands"},
		"key of another type": {withStep(copyStep + "    container: immich_postgres\n"), "unknown key"},
		"missing type":        {step("{name: a, source: $ROOT/documents, dest: d}"), `required key "type"`},
		// A delete, mirror or --delete style option.
		"delete key":     {withStep(copyStep + "    delete: true\n"), "never delete"},
		"mirror key":     {withStep(copyStep + "    mirror: true\n"), "never delete"},
		"--delete key":   {withStep(copyStep + "    --delete: true\n"), "never delete"},
		"mirror type":    {step("{name: a, type: mirror}"), "unknown step type"},
		"--delete value": {withStep(copyStep + "    exclude: ['--delete']\n"), "command option"},
		"include rule":   {withStep(copyStep + "    exclude: ['+ **']\n"), "filter rule"},
		"clear rule":     {withStep(copyStep + "    exclude: ['!']\n"), "filter rule"},
		"options key":    {withStep(copyStep + "    options: ['--delete']\n"), "unknown key"},
		// Source outside /srv/data, destination escaping the drive.
		"source outside":      {cp("/etc", "d"), "must be a path under"},
		"source relative":     {cp("documents", "d"), "must be a path under"},
		"source dotdot":       {cp("$ROOT/documents/../../outside", "d"), "must be a path under"},
		"source is root":      {cp("$ROOT", "d"), "must be a path under"},
		"source prefix trick": {cp("$ROOT-evil/x", "d"), "must be a path under"},
		"source symlink":      {cp("$ROOT/escape", "d"), "through a symlink"},
		"source missing":      {cp("$ROOT/nope", "d"), "does not exist"},
		"source is file":      {cp("$ROOT/documents/app.db", "d"), "must be a folder"},
		"sqlite needs file":   {step("{name: a, type: sqlite_snapshot, source: $ROOT/documents, dest: d}"), "must be a file"},
		"dest dotdot":         {cp("$ROOT/documents", "a/../../b"), `".." is not allowed`},
		"dest inner dotdot":   {cp("$ROOT/documents", "a/../b"), `".." is not allowed`},
		"dest absolute":       {cp("$ROOT/documents", "/etc"), "absolute"},
		"dest drive top":      {cp("$ROOT/documents", "./"), "must name a folder"},
		"dest empty":          {cp("$ROOT/documents", ""), "must not be empty"},
		"dest backslash":      {cp("$ROOT/documents", `a\..\b`), "forward slashes"},
		"dest reserved":       {cp("$ROOT/documents", ReservedDir+"/x"), "reserved"},
		"dest newline":        {step(`{name: a, type: copy, source: $ROOT/documents, dest: "a\nb"}`), "control characters"},
		"root dotdot":         {"version: 1\nname: x\ntarget: {trusted_drives: [larder], root: ../x}\nsteps:\n" + copyStep, `".." is not allowed`},
		"root absolute":       {"version: 1\nname: x\ntarget: {trusted_drives: [larder], root: /etc}\nsteps:\n" + copyStep, "absolute"},
		// Untrusted drive.
		"untrusted drive": {"version: 1\nname: x\ntarget: {trusted_drives: [stranger]}\nsteps:\n" + copyStep, "not a trusted device"},
		"no drives":       {"version: 1\nname: x\ntarget: {trusted_drives: []}\nsteps:\n" + copyStep, "at least one drive"},
		"bad drive name":  {"version: 1\nname: x\ntarget: {trusted_drives: ['../x']}\nsteps:\n" + copyStep, "invalid drive name"},
		// Missing container, and argument injection.
		"missing container": {step("{name: a, type: postgres_dump, container: nope, database: d, dest: d}"), "does not exist"},
		"container option":  {step("{name: a, type: postgres_dump, container: --rm, database: d, dest: d}"), "invalid container name"},
		"database option":   {step("{name: a, type: postgres_dump, container: immich_postgres, database: --file=/x, dest: d}"), "invalid database name"},
		"database spaces":   {step("{name: a, type: mysql_dump, container: maria, database: 'a b', dest: d}"), "invalid database name"},
		// Structure.
		"empty":            {"", "empty"},
		"comment only":     {"# nothing\n", "empty"},
		"syntax":           {"version: [1\n", "syntax"},
		"not a mapping":    {"- a\n- b\n", "must be a mapping"},
		"two documents":    {withStep(copyStep) + "---\nversion: 1\n", "exactly one YAML document"},
		"duplicate key":    {withStep(copyStep) + "name: again\n", "duplicate key"},
		"anchor and alias": {header + "steps:\n  - &s {name: a, type: verify, sample_files: 1}\n  - *s\n", "aliases are not allowed"},
		"merge key":        {withStep(copyStep + "    <<: {delete: true}\n"), "keys in"},
		"bad version":      {strings.Replace(withStep(copyStep), "version: 1", "version: 2", 1), "unsupported version"},
		"string version":   {strings.Replace(withStep(copyStep), "version: 1", `version: "1"`, 1), "whole number"},
		"no steps":         {header + "steps: []\n", "at least one step"},
		"missing steps":    {header, `required key "steps"`},
		"missing dest":     {step("{name: a, type: copy, source: $ROOT/documents}"), `required key "dest"`},
		"missing name":     {step("{type: verify, sample_files: 1}"), `required key "name"`},
		"duplicate step":   {withStep(copyStep + copyStep), "two steps are named"},
		"bad size":         {withStep(copyStep) + "checks: {min_free_after: 20 gigs}\n", "invalid size"},
		"bad bool":         {withStep(copyStep) + "checks: {stop_on_error: maybe}\n", "true or false"},
		"zero sample":      {step("{name: a, type: verify, sample_files: 0}"), "between 1"},
		"zero keep_last":   {step("{name: a, type: postgres_dump, container: immich_postgres, database: d, dest: d, keep_last: 0}"), "between 1"},
		"too large":        {"#" + strings.Repeat("x", MaxSize), "larger than"},
	}
	env := newEnv(t)
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			res := check(env, tc.doc)
			if res.Valid {
				t.Fatalf("plan was accepted:\n%s", tc.doc)
			}
			for _, e := range res.Errors {
				if strings.Contains(e.Message, tc.want) {
					return
				}
			}
			t.Fatalf("no error containing %q in %+v", tc.want, res.Errors)
		})
	}
}

func TestDockerUnavailableRejects(t *testing.T) {
	env := newEnv(t)
	env.dockerDown = true
	res := check(env, withStep("  - {name: a, type: postgres_dump, container: immich_postgres, database: d, dest: d}\n"))
	if res.Valid {
		t.Fatal("a plan whose container cannot be checked must not be accepted")
	}
}

func TestIssueLineNumbers(t *testing.T) {
	env := newEnv(t)
	res := check(env, withStep(copyStep+"    delete: true\n"))
	if len(res.Errors) != 1 || res.Errors[0].Line != 10 {
		t.Fatalf("expected one error on line 10, got %+v", res.Errors)
	}
}

func FuzzValidate(f *testing.F) {
	f.Add([]byte(withStep(copyStep)))
	f.Add([]byte("steps: [{type: copy}]"))
	f.Fuzz(func(t *testing.T, data []byte) {
		Validate(data, fakeEnv{root: "/srv/data"})
	})
}

func TestUnnamedStepsAreNotDuplicates(t *testing.T) {
	res := Validate([]byte("version: 1\nname: x\nsteps:\n  - {type: verify, sample_files: 1}\n  - {type: verify, sample_files: 1}\n"), nil)
	for _, e := range res.Errors {
		if strings.Contains(e.Message, "two steps are named") {
			t.Error(e.Message)
		}
	}
	if res.Valid {
		t.Error("a plan with unnamed steps was accepted")
	}
}

type secretEnv struct {
	fakeEnv
	secret string
}

func (e secretEnv) SecretDirs() []string { return []string{e.secret} }

func TestSourceDirs(t *testing.T) {
	env := newEnv(t)
	base := filepath.Dir(env.root)
	extra := filepath.Join(base, "media")
	for _, d := range []string{"media/photos", "elsewhere"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "elsewhere"), filepath.Join(extra, "escape")); err != nil {
		t.Fatal(err)
	}
	cp := func(src string) string {
		return withStep("  - {name: a, type: copy, source: " + src + ", dest: d}\n")
	}
	validate := func(env Env, doc string) Result { return Validate([]byte(doc), env) }

	if res := validate(env, cp(extra+"/photos")); res.Valid {
		t.Fatal("a folder outside the data folder was accepted without SOURCE_DIRS")
	}
	env.extra = []string{extra}
	if res := validate(env, cp(extra+"/photos")); !res.Valid {
		t.Fatalf("source under SOURCE_DIRS rejected: %+v", res.Errors)
	}
	if res := validate(env, cp(env.root+"/documents")); !res.Valid {
		t.Fatalf("data folder source rejected: %+v", res.Errors)
	}
	for name, tc := range map[string]struct{ src, want string }{
		"outside all":   {filepath.Join(base, "elsewhere"), "must be a path under " + env.root + ", " + extra},
		"extra is root": {extra, "must be a path under"},
		"prefix trick":  {extra + "-evil/x", "must be a path under"},
		"dotdot":        {extra + "/photos/../../elsewhere", "must be a path under"},
		"symlink":       {extra + "/escape", "through a symlink"},
	} {
		t.Run(name, func(t *testing.T) {
			res := validate(env, cp(tc.src))
			if res.Valid || !strings.Contains(fmt.Sprint(res.Errors), tc.want) {
				t.Fatalf("want error %q, got %+v", tc.want, res.Errors)
			}
		})
	}

	// A wide SOURCE_DIRS entry still cannot reach the drive keys.
	keys := filepath.Join(env.root, "config", "keys")
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	wide := secretEnv{fakeEnv{root: env.root, extra: []string{base}}, keys}
	if res := validate(wide, cp(base)); res.Valid {
		t.Fatal("source equal to a SOURCE_DIRS entry was accepted")
	}
	res := validate(wide, cp(filepath.Join(env.root, "config")))
	if res.Valid || !strings.Contains(fmt.Sprint(res.Errors), "drive keys") {
		t.Fatalf("source containing the keys folder: %+v", res.Errors)
	}

	if got, err := ResolveSourceIn([]string{env.root, extra}, extra+"/photos", false); err != nil || got == "" {
		t.Fatalf("ResolveSourceIn: %q, %v", got, err)
	}
	if _, err := ResolveSourceIn([]string{env.root}, extra+"/photos", false); err == nil {
		t.Fatal("ResolveSourceIn accepted a source outside its roots")
	}
}
