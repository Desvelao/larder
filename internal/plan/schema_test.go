package plan

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"
)

// schema/plan.schema.json is editor help only. These tests keep it in step with
// the validator; web/src/schema.test.ts runs its patterns over the same
// fixtures.

type schemaNode struct {
	Required   []string               `json:"required"`
	Properties map[string]*schemaNode `json:"properties"`
	Defs       map[string]*schemaNode `json:"$defs"`
	Items      *schemaNode            `json:"items"`
	Not        *schemaNode            `json:"not"`
	Pattern    string                 `json:"pattern"`
	MaxLength  int                    `json:"maxLength"`
	MaxItems   int                    `json:"maxItems"`
	Maximum    int                    `json:"maximum"`
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func sorted(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return out
}

func TestSchemaMatchesStepKeysAndLimits(t *testing.T) {
	var s schemaNode
	readJSON(t, "../../schema/plan.schema.json", &s)
	defs := map[string]string{
		TypeCopy: "copy", TypePostgresDump: "databaseDump", TypeMySQLDump: "databaseDump",
		TypeSQLiteSnapshot: "sqliteSnapshot", TypeVerify: "verify", TypeContainerStop: "containerHook",
		TypeContainerStart: "containerHook", TypeMaintenanceOn: "maintenanceHook", TypeMaintenanceOff: "maintenanceHook",
	}
	if len(defs) != len(stepKeys) {
		t.Fatal("a step type is missing from this test and perhaps from the schema")
	}
	for typ, name := range defs {
		d := s.Defs[name]
		if d == nil {
			t.Fatalf("no definition %s", name)
		}
		var keys []string
		for k := range d.Properties {
			keys = append(keys, k)
		}
		if got, want := sorted(keys), sorted(stepKeys[typ]); !slices.Equal(got, want) {
			t.Errorf("%s keys: %v, want %v", typ, got, want)
		}
		if got, want := sorted(d.Required), sorted(append([]string{"name", "type"}, requiredKeys[typ]...)); !slices.Equal(got, want) {
			t.Errorf("%s required: %v, want %v", typ, got, want)
		}
		if slices.Contains(stepKeys[typ], "keep_last") && (d.Not == nil || !slices.Equal(sorted(d.Not.Required), []string{"keep_last", "retention"})) {
			t.Errorf("%s: the schema allows keep_last together with retention", typ)
		}
	}
	for what, pair := range map[string][2]any{
		"steps":     {s.Properties["steps"].MaxItems, maxSteps},
		"excludes":  {s.Defs["copy"].Properties["exclude"].MaxItems, maxExcludes},
		"name":      {s.Defs["stepName"].MaxLength, 80},
		"drive":     {s.Defs["driveName"].Pattern, DriveNamePattern.String()},
		"container": {s.Defs["container"].Pattern, containerPattern.String()},
		"database":  {s.Defs["databaseDump"].Properties["database"].Pattern, databasePattern.String()},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: the schema has %v, the validator %v", what, pair[0], pair[1])
		}
	}
}

func TestSchemaFixtures(t *testing.T) {
	var fixtures map[string]struct{ Accept, Reject []string }
	readJSON(t, "../../schema/fixtures.json", &fixtures)
	text := func(v *validator, s string) (*yaml.Node, bool) {
		n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
		_, ok := v.str(n, "value")
		return n, ok
	}
	checks := map[string]func(v *validator, s string){
		"name": func(v *validator, s string) {
			n, _ := text(v, s)
			v.name(n, "name")
		},
		"drivePath": func(v *validator, s string) {
			if n, ok := text(v, s); ok {
				v.drivePath(n, "dest", s)
			}
		},
		"exclude": func(v *validator, s string) {
			n, _ := text(v, s)
			v.excludes(&yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{n}})
		},
	}
	for name, check := range checks {
		f := fixtures[name]
		if len(f.Accept) == 0 || len(f.Reject) == 0 {
			t.Fatalf("no fixtures for %s", name)
		}
		for accept, values := range map[bool][]string{true: f.Accept, false: f.Reject} {
			for _, s := range values {
				v := &validator{}
				check(v, s)
				if (len(v.errors) == 0) != accept {
					t.Errorf("%s %q: accepted %v, want %v (%v)", name, s, !accept, accept, v.errors)
				}
			}
		}
	}
}
