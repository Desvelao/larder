package plan

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The default plans must be valid, without warnings, on a machine that has the
// folders they name.
func TestDefaultPlans(t *testing.T) {
	files, err := filepath.Glob("../../plans/*.yaml")
	if err != nil || len(files) < 2 {
		t.Fatalf("plans not found: %v %v", files, err)
	}
	env := newEnv(t)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		res := check(env, strings.ReplaceAll(string(data), DefaultDataDir, env.root))
		if !res.Valid || len(res.Warnings) > 0 {
			t.Errorf("%s: %v %v", f, res.Errors, res.Warnings)
		}
	}
}

// sampleStep returns the plan line shown in a step.yaml's leading comment.
func sampleStep(definition string) string {
	var out []string
	for _, line := range strings.Split(definition, "\n") {
		text, comment := strings.CutPrefix(line, "#")
		if !comment {
			break
		}
		if text = strings.TrimSpace(text); strings.HasPrefix(text, "- {") || len(out) > 0 {
			out = append(out, text)
		}
	}
	return "  " + strings.Join(out, " ")
}

func TestExampleStepTypes(t *testing.T) {
	folders, err := filepath.Glob("../../examples/step-types/*")
	if err != nil || len(folders) < 3 {
		t.Fatalf("examples not found: %v %v", folders, err)
	}
	// A copy, so that the checkout's permissions do not matter. Whether the
	// scripts are executable is taken from the checkout.
	types := StepTypes{Dir: filepath.Join(t.TempDir(), "step-types")}
	var ids []string
	for _, folder := range folders {
		id := filepath.Base(folder)
		ids = append(ids, id)
		dir := filepath.Join(types.Dir, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range entries {
			info, err := x.Info()
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(folder, x.Name()))
			if err != nil {
				t.Fatal(err)
			}
			to := filepath.Join(dir, x.Name())
			if err := os.WriteFile(to, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(to, info.Mode().Perm()&0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []string{types.Dir, dir} {
			if err := os.Chmod(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	loaded, problems := types.List()
	if len(problems) > 0 || len(loaded) != len(ids) {
		t.Fatalf("%v: %+v", ids, problems)
	}
	env := typeEnv{fakeEnv: newEnv(t), types: types}
	for _, x := range loaded {
		data, err := os.ReadFile(filepath.Join(x.Dir, StepTypeFile))
		if err != nil {
			t.Fatal(err)
		}
		step := strings.NewReplacer(DefaultDataDir, "$ROOT", "myapp", "app").Replace(sampleStep(string(data)))
		res := validate(env, step+"\n")
		if !res.Valid || !slices.ContainsFunc(res.Plan.Steps, func(s Step) bool { return s.Type == CustomPrefix+x.ID }) {
			t.Errorf("%s: sample %q: %s", x.ID, step, messages(res.Errors))
		}
	}
}
