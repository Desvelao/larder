package plan

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"server-backup/internal/version"
)

const (
	// MaxSize is the largest plan document accepted.
	MaxSize     = 64 << 10
	maxSteps    = 50
	maxExcludes = 100
)

// ReservedDir holds run logs on the drive; no step may write into it.
var ReservedDir = "." + version.Slug

var (
	// DriveNamePattern is the format of a trusted drive's short name.
	DriveNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	containerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	databasePattern  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)
	sizePattern      = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*(B|KB|MB|GB|TB)$`)
)

var stepKeys = map[string][]string{
	TypeCopy:           {"name", "type", "source", "dest", "exclude", "snapshot"},
	TypePostgresDump:   {"name", "type", "container", "server", "database", "dest", "keep_last", "retention"},
	TypeMySQLDump:      {"name", "type", "container", "server", "database", "dest", "keep_last", "retention"},
	TypeSQLiteSnapshot: {"name", "type", "source", "dest", "keep_last", "retention"},
	TypeVerify:         {"name", "type", "sample_files"},
	TypeContainerStop:  {"name", "type", "container"},
	TypeContainerStart: {"name", "type", "container"},
	TypeMaintenanceOn:  {"name", "type", "container", "app"},
	TypeMaintenanceOff: {"name", "type", "container", "app"},
}

// anyStepKey lists every key of every step type.
var anyStepKey = []string{"name", "type", "source", "dest", "exclude", "snapshot", "container", "server", "database", "keep_last", "retention", "sample_files", "app", "params"}

const stepTypes = "copy, postgres_dump, mysql_dump, sqlite_snapshot, verify, container_stop, container_start, maintenance_on, maintenance_off, or custom:<name> for a custom step type"

var customKeys = map[string][]string{
	KindFile:   {"name", "type", "dest", "params", "retention"},
	KindFolder: {"name", "type", "dest", "params"},
	KindAction: {"name", "type", "params"},
}

var requiredKeys = map[string][]string{
	TypeCopy: {"source", "dest"},
	// And either container or server, checked by endpoint.
	TypePostgresDump:   {"database", "dest"},
	TypeMySQLDump:      {"database", "dest"},
	TypeSQLiteSnapshot: {"source", "dest"},
	TypeVerify:         {"sample_files"},
	TypeContainerStop:  {"container"},
	TypeContainerStart: {"container"},
	TypeMaintenanceOn:  {"container", "app"},
	TypeMaintenanceOff: {"container", "app"},
}

type validator struct {
	env      Env
	errors   []Issue
	warnings []Issue
	// structural checks only what a plan says, not the machine: a template's
	// plan before its values are known. Errors about skip nodes (values with
	// placeholders) are left out.
	structural bool
	skip       map[*yaml.Node]bool
}

func (v *validator) errf(n *yaml.Node, format string, args ...any) {
	if n != nil && v.skip[n] {
		return
	}
	v.errors = append(v.errors, Issue{Line: line(n), Message: fmt.Sprintf(format, args...)})
}

func (v *validator) warnf(n *yaml.Node, format string, args ...any) {
	v.warnings = append(v.warnings, Issue{Line: line(n), Message: fmt.Sprintf(format, args...)})
}

func line(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Line
}

// Validate parses data and checks every rule. It never changes anything.
func Validate(data []byte, env Env) Result {
	v := &validator{env: env}
	p := v.document(data)
	res := Result{Errors: v.errors, Warnings: v.warnings, Plan: p, Valid: len(v.errors) == 0 && p != nil}
	if res.Errors == nil {
		res.Errors = []Issue{}
	}
	if res.Warnings == nil {
		res.Warnings = []Issue{}
	}
	return res
}

func (v *validator) document(data []byte) *Plan {
	if len(data) > MaxSize {
		v.errf(nil, "plan is larger than %d KiB", MaxSize>>10)
		return nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			v.errf(nil, "plan is empty")
		} else {
			v.errors = append(v.errors, syntaxIssue(err))
		}
		return nil
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		v.errf(&extra, "a plan file must contain exactly one YAML document")
		return nil
	}
	if !v.noAliases(&doc) {
		return nil
	}
	if len(doc.Content) == 0 {
		v.errf(nil, "plan is empty")
		return nil
	}
	return v.plan(doc.Content[0])
}

// plan checks the plan held in root.
func (v *validator) plan(root *yaml.Node) *Plan {
	top, ok := v.mapping(root, "the plan", "version", "name", "target", "checks", "steps", "remind_after_days", "plug_and_go")
	if !ok {
		return nil
	}

	p := &Plan{Checks: Checks{StopOnError: true}, Steps: []Step{}}

	if n := v.require(root, top, "the plan", "version"); n != nil {
		if i, ok := v.integer(n, "version"); ok {
			p.Version = i
			if i != 1 {
				v.errf(n, "unsupported version %d; only version 1 is supported", i)
			}
		}
	}
	if n := v.require(root, top, "the plan", "name"); n != nil {
		p.Name = v.name(n, "name")
	}
	if n := v.require(root, top, "the plan", "target"); n != nil {
		v.target(n, &p.Target)
	}
	if n := top["checks"]; n != nil {
		v.checks(n, &p.Checks)
	}
	if n := v.require(root, top, "the plan", "steps"); n != nil {
		v.steps(n, p)
	}
	if n := top["remind_after_days"]; n != nil {
		if i, ok := v.integer(n, "remind_after_days"); ok {
			if i < 1 || i > 3650 {
				v.errf(n, "remind_after_days must be between 1 and 3650")
			} else {
				p.RemindAfterDays = i
			}
		}
	}
	if n := top["plug_and_go"]; n != nil {
		v.plugAndGo(n, p)
	}
	return p
}

var syntaxLine = regexp.MustCompile(`line (\d+)`)

func syntaxIssue(err error) Issue {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	issue := Issue{Message: "YAML syntax error: " + msg}
	if m := syntaxLine.FindStringSubmatch(msg); m != nil {
		issue.Line, _ = strconv.Atoi(m[1])
	}
	return issue
}

// noAliases rejects anchors and aliases: they hide what a plan really does.
func (v *validator) noAliases(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		v.errf(n, "YAML anchors and aliases are not allowed")
		return false
	}
	for _, c := range n.Content {
		if !v.noAliases(c) {
			return false
		}
	}
	return true
}

// mapping checks that n is a mapping with only the allowed keys.
func (v *validator) mapping(n *yaml.Node, what string, allowed ...string) (map[string]*yaml.Node, bool) {
	if n.Kind != yaml.MappingNode {
		v.errf(n, "%s must be a mapping of keys to values", what)
		return nil, false
	}
	out := map[string]*yaml.Node{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i], n.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			v.errf(key, "keys in %s must be plain text", what)
			continue
		}
		if _, dup := out[key.Value]; dup {
			v.errf(key, "duplicate key %q", key.Value)
			continue
		}
		if !contains(allowed, key.Value) {
			v.errf(key, "%s", unknownKey(key.Value, what))
			continue
		}
		out[key.Value] = val
	}
	return out, true
}

func unknownKey(key, what string) string {
	lower := strings.ToLower(key)
	for _, word := range []string{"command", "cmd", "shell", "exec", "script", "run", "hook", "entrypoint", "args"} {
		if strings.Contains(lower, word) {
			return fmt.Sprintf("key %q is not allowed: plans cannot run shell commands", key)
		}
	}
	for _, word := range []string{"delete", "mirror", "prune", "remove", "purge", "wipe", "format"} {
		if strings.Contains(lower, word) {
			return fmt.Sprintf("key %q is not allowed: backups never delete, mirror or format", key)
		}
	}
	return fmt.Sprintf("unknown key %q in %s", key, what)
}

func (v *validator) require(parent *yaml.Node, m map[string]*yaml.Node, what, key string) *yaml.Node {
	n := m[key]
	if n == nil {
		v.errf(parent, "%s is missing the required key %q", what, key)
	}
	return n
}

func (v *validator) str(n *yaml.Node, what string) (string, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		v.errf(n, "%s must be text", what)
		return "", false
	}
	if strings.IndexFunc(n.Value, unicode.IsControl) >= 0 {
		v.errf(n, "%s must not contain control characters or line breaks", what)
		return "", false
	}
	return n.Value, true
}

func (v *validator) integer(n *yaml.Node, what string) (int, bool) {
	var i int
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&i) != nil {
		v.errf(n, "%s must be a whole number", what)
		return 0, false
	}
	return i, true
}

func (v *validator) name(n *yaml.Node, what string) string {
	s, ok := v.str(n, what)
	if !ok {
		return ""
	}
	if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 80 {
		v.errf(n, "%s must be 1 to 80 characters", what)
	}
	return s
}

func (v *validator) target(n *yaml.Node, t *Target) {
	m, ok := v.mapping(n, "target", "trusted_drives", "root")
	if !ok {
		return
	}
	if list := v.require(n, m, "target", "trusted_drives"); list != nil {
		if list.Kind != yaml.SequenceNode || len(list.Content) == 0 {
			v.errf(list, "trusted_drives must be a list with at least one drive name")
		} else {
			for _, item := range list.Content {
				name, ok := v.str(item, "a drive name")
				switch {
				case !ok:
				case !DriveNamePattern.MatchString(name):
					v.errf(item, "invalid drive name %q", name)
				case contains(t.TrustedDrives, name):
					v.errf(item, "drive %q is listed twice", name)
				default:
					if !v.env.IsTrustedDrive(name) {
						v.errf(item, "drive %q is not a trusted device", name)
					}
					t.TrustedDrives = append(t.TrustedDrives, name)
				}
			}
		}
	}
	if r := m["root"]; r != nil {
		s, ok := v.str(r, "root")
		if !ok || s == "/" {
			return
		}
		if clean, ok := v.drivePath(r, "root", s); ok {
			t.Root = clean
		}
	}
}

func (v *validator) plugAndGo(n *yaml.Node, p *Plan) {
	m, ok := v.mapping(n, "plug_and_go", "drives", "eject")
	if !ok {
		return
	}
	auto := &PlugAndGo{Eject: EjectOnSuccess}
	if list := v.require(n, m, "plug_and_go", "drives"); list != nil {
		if list.Kind != yaml.SequenceNode || len(list.Content) == 0 {
			v.errf(list, "plug_and_go drives must be a list with at least one drive name")
		} else {
			for _, item := range list.Content {
				name, ok := v.str(item, "a drive name")
				switch {
				case !ok:
				case !contains(p.Target.TrustedDrives, name):
					v.errf(item, "plug_and_go drive %q must be listed in target.trusted_drives", name)
				case contains(auto.Drives, name):
					v.errf(item, "drive %q is listed twice", name)
				default:
					auto.Drives = append(auto.Drives, name)
				}
			}
		}
	}
	if e := m["eject"]; e != nil {
		if s, ok := v.str(e, "eject"); ok {
			if !contains([]string{EjectOnSuccess, EjectAlways, EjectNever}, s) {
				v.errf(e, "eject must be on_success, always or never")
			} else {
				auto.Eject = s
			}
		}
	}
	p.PlugAndGo = auto
	if len(auto.Drives) > 0 {
		after := map[string]string{
			EjectOnSuccess: "the drive is ejected if it succeeds",
			EjectAlways:    "the drive is ejected whether it succeeds or fails",
			EjectNever:     "the drive stays connected",
		}[auto.Eject]
		v.warnf(n, "plug_and_go: this plan starts by itself when %s is plugged in, and %s", strings.Join(auto.Drives, " or "), after)
	}
}

func (v *validator) checks(n *yaml.Node, c *Checks) {
	m, ok := v.mapping(n, "checks", "min_free_after", "stop_on_error")
	if !ok {
		return
	}
	if f := m["min_free_after"]; f != nil {
		if s, ok := v.str(f, `min_free_after (for example "20GB")`); ok {
			size, err := ParseSize(s)
			if err != nil {
				v.errf(f, "min_free_after: %v", err)
			}
			c.MinFreeAfter = size
		}
	}
	if s := m["stop_on_error"]; s != nil {
		if s.Kind != yaml.ScalarNode || s.Tag != "!!bool" || s.Decode(&c.StopOnError) != nil {
			v.errf(s, "stop_on_error must be true or false")
		}
	}
}

// ParseSize reads sizes such as "20GB" (decimal units, as drives are sold).
func ParseSize(s string) (uint64, error) {
	m := sizePattern.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil {
		return 0, fmt.Errorf("invalid size %q; use B, KB, MB, GB or TB", s)
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	mult := map[string]float64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12}[m[2]]
	if f*mult > math.MaxInt64/2 {
		return 0, fmt.Errorf("size %q is too large", s)
	}
	return uint64(f * mult), nil
}

func (v *validator) steps(n *yaml.Node, p *Plan) {
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		v.errf(n, "steps must be a list with at least one step")
		return
	}
	if len(n.Content) > maxSteps {
		v.errf(n, "a plan can have at most %d steps", maxSteps)
		return
	}
	names := map[string]bool{}
	hasData := false
	var items []*yaml.Node // the node of each parsed step
	for i, item := range n.Content {
		s, ok := v.step(item, i+1)
		if !ok {
			continue
		}
		// A missing name is already reported; two of those are not duplicates.
		if s.Name != "" && names[s.Name] {
			v.errf(item, "two steps are named %q", s.Name)
		}
		names[s.Name] = true
		if s.Type == TypeVerify && !hasData {
			v.warnf(item, "step %q verifies nothing: put it after the steps that copy files", s.Name)
		}
		if s.Type == TypeCopy || s.WritesArtifact() {
			hasData = true
		}
		p.Steps = append(p.Steps, s)
		items = append(items, item)
	}
	v.hookOrder(items, p.Steps)
	v.destinations(items, p.Steps)
}

// hookOrder checks that every hook is undone later in the plan and that no
// step needs a container while a hook has it stopped.
func (v *validator) hookOrder(items []*yaml.Node, steps []Step) {
	stopped := map[string]int{}     // container -> step index
	maintenance := map[string]int{} // container -> step index
	for i, s := range steps {
		c, n := s.Container, items[i]
		if c == "" {
			continue
		}
		_, isStopped := stopped[c]
		on, inMaintenance := maintenance[c]
		switch s.Type {
		case TypeContainerStop:
			switch {
			case isStopped:
				v.errf(n, "step %q stops %q, which is already stopped", s.Name, c)
			case inMaintenance:
				v.errf(n, "step %q stops %q while it is in maintenance mode; add maintenance_off first", s.Name, c)
			default:
				stopped[c] = i
			}
		case TypeContainerStart:
			if !isStopped {
				v.errf(n, "step %q starts %q, which no earlier container_stop step stopped", s.Name, c)
			}
			delete(stopped, c)
		case TypeMaintenanceOn:
			switch {
			case isStopped:
				v.errf(n, "step %q needs %q running, but it is stopped at that point", s.Name, c)
			case inMaintenance:
				v.errf(n, "step %q: %q is already in maintenance mode", s.Name, c)
			default:
				maintenance[c] = i
			}
		case TypeMaintenanceOff:
			switch {
			case isStopped:
				v.errf(n, "step %q needs %q running, but it is stopped at that point", s.Name, c)
			case !inMaintenance || steps[on].App != s.App:
				v.errf(n, "step %q has no earlier maintenance_on step for %q and the same app", s.Name, c)
			default:
				delete(maintenance, c)
			}
		case TypePostgresDump, TypeMySQLDump:
			if isStopped {
				v.errf(n, "step %q dumps from %q, which is stopped at that point", s.Name, c)
			}
		}
	}
	for i, s := range steps {
		if j, ok := stopped[s.Container]; ok && j == i {
			v.errf(items[i], "step %q needs a later container_start step for %q", s.Name, s.Container)
		}
		if j, ok := maintenance[s.Container]; ok && j == i {
			v.errf(items[i], "step %q needs a later maintenance_off step for %q", s.Name, s.Container)
		}
	}
}

// overlaps reports whether one destination is, or is inside, the other. Case is
// ignored: many drive file systems ignore it too.
func overlaps(a, b string) bool {
	a, b = strings.ToLower(a)+"/", strings.ToLower(b)+"/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// destinations keeps pruned and snapshot folders to the one step that owns them.
func (v *validator) destinations(items []*yaml.Node, steps []Step) {
	for i, s := range steps {
		if s.Dest == "" || (!s.Snapshot && s.Retention == nil && s.Kind != KindFolder) {
			continue
		}
		base, ext := ArtifactName(s)
		for j, o := range steps {
			if i == j || o.Dest == "" || !overlaps(s.Dest, o.Dest) {
				continue
			}
			switch {
			case s.Kind == KindFolder:
				v.errf(items[i], "step %q looks after %s itself, so step %q must not write into, above or below that folder", s.Name, s.Dest, o.Name)
			case s.Snapshot:
				v.errf(items[i], "step %q keeps snapshots in %s, so step %q must not write into, above or below that folder", s.Name, s.Dest, o.Name)
			case o.Type == TypeCopy:
				v.errf(items[i], "step %q prunes dumps in %s, so copy step %q must not write into, above or below that folder", s.Name, s.Dest, o.Name)
			case o.WritesArtifact() && strings.EqualFold(s.Dest, o.Dest):
				if b, e := ArtifactName(o); strings.EqualFold(b, base) && strings.EqualFold(e, ext) {
					v.errf(items[i], "step %q prunes %s-*%s in %s, which step %q also writes", s.Name, base, ext, s.Dest, o.Name)
				}
			}
		}
	}
}

func (v *validator) retention(n *yaml.Node, s Step) *Retention {
	m, ok := v.mapping(n, "retention", "keep_last", "keep_monthly", "keep_yearly")
	if !ok {
		return nil
	}
	r := &Retention{}
	for _, f := range []struct {
		key string
		max int
		to  *int
	}{{"keep_last", 1000, &r.KeepLast}, {"keep_monthly", 240, &r.KeepMonthly}, {"keep_yearly", 100, &r.KeepYearly}} {
		if x := m[f.key]; x != nil {
			if i, ok := v.integer(x, f.key); ok {
				if i < 1 || i > f.max {
					v.errf(x, "%s must be between 1 and %d", f.key, f.max)
				}
				*f.to = i
			}
		}
	}
	if len(n.Content) == 0 {
		v.errf(n, "retention needs keep_last, keep_monthly or keep_yearly")
		return nil
	}
	v.warnf(n, "retention: step %q deletes older dumps in %s on the drive after a successful run", s.Name, s.Dest)
	return r
}

func (v *validator) step(n *yaml.Node, num int) (Step, bool) {
	var s Step
	what := fmt.Sprintf("step %d", num)
	if n.Kind != yaml.MappingNode {
		v.errf(n, "%s must be a mapping of keys to values", what)
		return s, false
	}
	var typeNode *yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "type" {
			typeNode = n.Content[i+1]
			break
		}
	}
	if typeNode == nil {
		v.errf(n, "%s is missing the required key \"type\"", what)
		// Still report forbidden keys.
		v.mapping(n, what, anyStepKey...)
		return s, false
	}
	typ, ok := v.str(typeNode, "type")
	if !ok {
		return s, false
	}
	allowed, known := stepKeys[typ]
	required := requiredKeys[typ]
	var def *StepType
	if IsCustom(typ) {
		if def = v.customType(typeNode, typ); def == nil {
			v.mapping(n, what, anyStepKey...)
			return s, false
		}
		allowed, known = customKeys[def.Kind], true
		if def.Kind != KindAction {
			required = []string{"dest"}
		}
		s.Def, s.Kind = def, def.Kind
	}
	if !known {
		v.errf(typeNode, "unknown step type %q; allowed: %s", typ, stepTypes)
		v.mapping(n, what, anyStepKey...)
		return s, false
	}
	m, _ := v.mapping(n, fmt.Sprintf("%s (%s)", what, typ), allowed...)
	s.Type = typ
	if nn := v.require(n, m, what, "name"); nn != nil {
		s.Name = v.name(nn, "step name")
	}
	for _, key := range required {
		v.require(n, m, what, key)
	}
	if def != nil {
		s.Params = v.params(n, m["params"], what, def)
		if def.Kind == KindFile {
			s.ArtifactBase, s.ArtifactExt = artifactBase(def, s.Params), def.OutputExt
			if s.ArtifactBase == "" || len(s.ArtifactBase) > maxArtifactName {
				v.errf(n, "%s: its files would have an empty or too long name; check the parameters", what)
			}
		}
		v.warnf(n, "step %q runs a custom script with full access to the server", s.Name)
		if def.Kind == KindFolder {
			v.warnf(n, "step %q is not checked by verify, and its script may change or delete anything in its folder", s.Name)
		}
	}
	if d := m["dest"]; d != nil {
		if str, ok := v.str(d, "dest"); ok {
			if clean, ok := v.drivePath(d, "dest", str); ok {
				s.Dest = clean
			}
		}
	}
	if src := m["source"]; src != nil {
		if str, ok := v.str(src, "source"); ok {
			s.Source = str
			v.source(src, str, typ == TypeSQLiteSnapshot)
		}
	}
	if typ == TypePostgresDump || typ == TypeMySQLDump {
		s.Container, s.Server = v.endpoint(n, m, what, typ)
	} else if c := m["container"]; c != nil {
		if str, ok := v.str(c, "container"); ok {
			s.Container = str
			if v.container(c, str) && IsHook(typ) {
				v.unprotected(c, str)
			}
		}
	}
	if d := m["database"]; d != nil {
		if str, ok := v.str(d, "database"); ok {
			s.Database = str
			if !databasePattern.MatchString(str) {
				v.errf(d, "invalid database name %q", str)
			}
		}
	}
	if e := m["exclude"]; e != nil {
		s.Exclude = v.excludes(e)
	}
	if k := m["keep_last"]; k != nil {
		if i, ok := v.integer(k, "keep_last"); ok {
			s.KeepLast = i
			if i < 1 || i > 1000 {
				v.errf(k, "keep_last must be between 1 and 1000")
			}
			if m["retention"] != nil {
				v.errf(k, "use either keep_last or retention, not both")
			} else {
				v.warnf(k, "keep_last on its own never deletes anything; to prune older dumps use retention: { keep_last: %d }", i)
			}
		}
	}
	if r := m["retention"]; r != nil {
		s.Retention = v.retention(r, s)
	}
	if sn := m["snapshot"]; sn != nil {
		if sn.Kind != yaml.ScalarNode || sn.Tag != "!!bool" || sn.Decode(&s.Snapshot) != nil {
			v.errf(sn, "snapshot must be true or false")
		}
	}
	if a := m["app"]; a != nil {
		if str, ok := v.str(a, "app"); ok {
			s.App = str
			if !contains(MaintenanceApps, str) {
				v.errf(a, "unknown app %q; maintenance mode is available for: %s", str, strings.Join(MaintenanceApps, ", "))
			}
		}
	}
	if f := m["sample_files"]; f != nil {
		if i, ok := v.integer(f, "sample_files"); ok {
			s.SampleFiles = i
			if i < 1 || i > 100000 {
				v.errf(f, "sample_files must be between 1 and 100000")
			}
		}
	}
	return s, true
}

// drivePath checks a path that is written to on the drive and returns it
// cleaned, without a trailing slash.
func (v *validator) drivePath(n *yaml.Node, what, s string) (string, bool) {
	switch {
	case s == "":
		v.errf(n, "%s must not be empty", what)
		return "", false
	case path.IsAbs(s):
		v.errf(n, "%s must be relative to the drive, not an absolute path", what)
		return "", false
	case strings.Contains(s, `\`):
		v.errf(n, "%s must use forward slashes", what)
		return "", false
	case contains(strings.Split(s, "/"), ".."):
		v.errf(n, "%s must not leave the drive (\"..\" is not allowed)", what)
		return "", false
	}
	clean := path.Clean(s)
	if clean == "." {
		v.errf(n, "%s must name a folder on the drive", what)
		return "", false
	}
	for _, part := range strings.Split(clean, "/") {
		if strings.EqualFold(part, ReservedDir) {
			v.errf(n, "%s must not use the reserved folder %q", what, ReservedDir)
			return "", false
		}
	}
	return clean, true
}

func (v *validator) source(n *yaml.Node, s string, wantFile bool) {
	if v.structural {
		if !path.IsAbs(s) || contains(strings.Split(s, "/"), "..") {
			v.errf(n, "source must be a full path under the data folder")
		}
		return
	}
	roots := sourceRoots(v.env)
	root, ok := SourceRoot(roots, s)
	if !ok {
		v.errf(n, "source must be a path under %s", strings.Join(roots, ", "))
		return
	}
	real, err := ResolveSource(root, s, wantFile)
	if err != nil {
		v.errf(n, "%v", err)
		return
	}
	if env, ok := v.env.(interface{ SecretDirs() []string }); ok {
		for _, secret := range env.SecretDirs() {
			if r, err := filepath.EvalSymlinks(secret); err == nil {
				secret = r
			}
			if real == secret || within(secret, real) || within(real, secret) {
				v.errf(n, "source %s would include %s, where drive keys are kept", s, secret)
			}
		}
	}
}

// sourceRoots are the folders sources may come from: the data folder, then
// SourceDirs.
func sourceRoots(env Env) []string {
	roots := []string{path.Clean(env.DataDir())}
	for _, d := range env.SourceDirs() {
		roots = append(roots, path.Clean(d))
	}
	return roots
}

// SourceRoot returns the first of roots that source is strictly inside.
// source must be absolute and free of "..".
func SourceRoot(roots []string, source string) (string, bool) {
	if !path.IsAbs(source) || contains(strings.Split(source, "/"), "..") {
		return "", false
	}
	for _, root := range roots {
		if within(root, path.Clean(source)) {
			return root, true
		}
	}
	return "", false
}

// ResolveSourceIn is ResolveSource with the root source is in.
func ResolveSourceIn(roots []string, source string, wantFile bool) (string, error) {
	root, ok := SourceRoot(roots, source)
	if !ok {
		return "", fmt.Errorf("source %s must be a path under %s", source, strings.Join(roots, ", "))
	}
	return ResolveSource(root, source, wantFile)
}

// ResolveSource follows symlinks in source and confirms the result is still
// under root and of the expected kind. The runner calls it again before use.
func ResolveSource(root, source string, wantFile bool) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", root, err)
	}
	real, err := filepath.EvalSymlinks(source)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("source %s does not exist", source)
	}
	if err != nil {
		return "", fmt.Errorf("cannot read source %s: %w", source, err)
	}
	if !within(realRoot, real) {
		return "", fmt.Errorf("source %s points outside %s through a symlink", source, root)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("cannot read source %s: %w", source, err)
	}
	if wantFile && !info.Mode().IsRegular() {
		return "", fmt.Errorf("source %s must be a file", source)
	}
	if !wantFile && !info.IsDir() {
		return "", fmt.Errorf("source %s must be a folder", source)
	}
	return real, nil
}

// within reports whether p is strictly inside root.
func within(root, p string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/")
}

func (v *validator) container(n *yaml.Node, name string) bool {
	if !containerPattern.MatchString(name) {
		v.errf(n, "invalid container name %q", name)
		return false
	}
	ok, err := v.env.ContainerExists(name)
	switch {
	case err != nil:
		v.errf(n, "cannot check container %q: %v", name, err)
	case !ok:
		v.errf(n, "container %q does not exist", name)
	}
	return err == nil && ok
}

// hostServerEnv is what an Env also answers when it knows the database
// servers on the host.
type hostServerEnv interface {
	HostServer(name string) (HostServer, bool, error)
}

// endpoint reads where a database dump comes from: exactly one of a container
// or a server on the host.
func (v *validator) endpoint(n *yaml.Node, m map[string]*yaml.Node, what, typ string) (container, server string) {
	c, h := m["container"], m["server"]
	switch {
	case c != nil && h != nil:
		v.errf(h, "%s names both a container and a server; use one", what)
		return "", ""
	case c == nil && h == nil:
		v.errf(n, "%s needs either \"container\" (a database in Docker) or \"server\" (one on the host)", what)
		return "", ""
	case c != nil:
		if str, ok := v.str(c, "container"); ok {
			container = str
			v.container(c, str)
		}
		return container, ""
	}
	str, ok := v.str(h, "server")
	if !ok {
		return "", ""
	}
	if !hostServerPattern.MatchString(str) {
		v.errf(h, "invalid server name %q", str)
		return "", str
	}
	if v.structural {
		return "", str
	}
	env, ok := v.env.(hostServerEnv)
	if !ok {
		v.errf(h, "database servers on the host are not available here")
		return "", str
	}
	srv, found, err := env.HostServer(str)
	switch {
	case err != nil:
		v.errf(h, "cannot read the database servers on the host: %v", err)
	case !found:
		v.errf(h, "server %q is not listed in the runner's databases file", str)
	case srv.StepType() != typ:
		v.errf(h, "server %q is a %s server, so it needs a %s step", str, srv.Type, srv.StepType())
	}
	return "", str
}

// unprotected rejects containers that must never be stopped or changed.
func (v *validator) unprotected(n *yaml.Node, name string) {
	protected, err := v.env.ContainerProtected(name)
	switch {
	case err != nil:
		v.errf(n, "cannot check container %q: %v", name, err)
	case protected:
		v.errf(n, "container %q is protected and cannot be stopped or changed by a plan", name)
	}
}

func (v *validator) excludes(n *yaml.Node) []string {
	if n.Kind != yaml.SequenceNode || len(n.Content) > maxExcludes {
		v.errf(n, "exclude must be a list of at most %d patterns", maxExcludes)
		return nil
	}
	var out []string
	for _, item := range n.Content {
		s, ok := v.str(item, "an exclude pattern")
		switch {
		case !ok:
		case s == "" || len(s) > 255:
			v.errf(item, "exclude patterns must be 1 to 255 characters")
		case strings.HasPrefix(s, "-"):
			v.errf(item, "exclude pattern %q looks like a command option, which is not allowed", s)
		// rsync reads these inside --exclude: "+ x" includes x, and "!" drops
		// the patterns before it.
		case strings.HasPrefix(s, "+ ") || s == "!":
			v.errf(item, "exclude pattern %q is an rsync filter rule, which is not allowed", s)
		default:
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
