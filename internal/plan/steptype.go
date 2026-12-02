package plan

// Custom step types are folders kept on the server, each holding a step.yaml and
// the scripts it names. The runner executes those scripts with its own rights,
// so a folder is only used when nobody else could have written to it. The panel
// never sees the scripts and cannot add or change a type.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// CustomPrefix starts the type of a plan step that uses a custom step type.
const CustomPrefix = "custom:"

// Kinds of custom step types.
const (
	// KindFile writes one dated file, which the runner names and checksums.
	KindFile = "file"
	// KindFolder looks after its own folder on the drive.
	KindFolder = "folder"
	// KindAction does something now and may undo it at the end of the run.
	KindAction = "action"
)

const (
	// StepTypeFile is the definition inside a step type's folder.
	StepTypeFile    = "step.yaml"
	maxStepTypes    = 100
	maxTypeEntries  = 200
	maxTypeTimeout  = 7 * 24 * time.Hour
	stepTypeWhat    = "the step type"
	paramTypes      = "text, number, container, database, folder, file"
	maxArtifactName = 100
)

// paramRules lists the optional rules each parameter type accepts.
var paramRules = map[string][]string{
	FieldText:      fieldRules[FieldText],
	FieldNumber:    fieldRules[FieldNumber],
	FieldContainer: fieldRules[FieldContainer],
	FieldDatabase:  fieldRules[FieldDatabase],
	FieldFolder:    fieldRules[FieldFolder],
	FieldFile:      fieldRules[FieldFolder],
}

var (
	extPattern    = regexp.MustCompile(`^(\.[A-Za-z0-9]{1,10}){1,3}$`)
	scriptPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$`)
)

// StepType is a custom step type.
type StepType struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Kind        string  `json:"kind"`
	Network     bool    `json:"network"`
	Params      []Field `json:"params"`
	// HasUndo says an action is reversed at the end of the run.
	HasUndo bool `json:"hasUndo"`

	// Dir holds the definition and its scripts. Run, Estimate and Undo are
	// file names in it.
	Dir      string        `json:"-"`
	Run      string        `json:"-"`
	Estimate string        `json:"-"`
	Undo     string        `json:"-"`
	Timeout  time.Duration `json:"-"`
	// OutputName may hold ${param} placeholders. File types only.
	OutputName string `json:"-"`
	OutputExt  string `json:"-"`
}

// StepTypeError says why a folder is not a usable step type.
type StepTypeError struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// StepTypes finds custom step types in Dir.
type StepTypes struct {
	Dir string
	// Owners are the user ids, besides root and the current one, that may own
	// the files.
	Owners []int
}

// IsCustom reports whether a step type is a custom one.
func IsCustom(typ string) bool { return strings.HasPrefix(typ, CustomPrefix) }

// List returns the usable step types and the problems of the others. A missing
// folder holds no step types.
func (s StepTypes) List() ([]StepType, []StepTypeError) {
	types, problems := []StepType{}, []StepTypeError{}
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return types, problems
	}
	if err != nil {
		return types, append(problems, StepTypeError{Message: err.Error()})
	}
	for _, x := range entries {
		// Loose files, such as a README, are not step types.
		if strings.HasPrefix(x.Name(), ".") || x.Type().IsRegular() {
			continue
		}
		if len(types) == maxStepTypes {
			problems = append(problems, StepTypeError{Message: fmt.Sprintf("only the first %d step types are used", maxStepTypes)})
			break
		}
		t, err := s.Load(x.Name())
		if err != nil {
			problems = append(problems, StepTypeError{ID: x.Name(), Message: err.Error()})
			continue
		}
		types = append(types, *t)
	}
	return types, problems
}

// Load reads one step type and checks that it is safe to run.
func (s StepTypes) Load(id string) (*StepType, error) {
	if !IDPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid step type name %q: use lower-case letters, digits and -", id)
	}
	dir := filepath.Join(s.Dir, id)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("step type %q is not installed", id)
	}
	if err := s.trusted(s.Dir); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", id)
	}
	// Everything in the folder counts: scripts may read their neighbours.
	n := 0
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxTypeEntries {
			return fmt.Errorf("a step type may hold at most %d files", maxTypeEntries)
		}
		return s.trusted(p)
	})
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, StepTypeFile))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", StepTypeFile, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", StepTypeFile, err)
	}
	t, issues := ParseStepType(data)
	if len(issues) > 0 {
		msg := issues[0].Message
		if issues[0].Line > 0 {
			msg = fmt.Sprintf("line %d: %s", issues[0].Line, msg)
		}
		return nil, fmt.Errorf("%s: %s", StepTypeFile, msg)
	}
	t.ID, t.Dir = id, dir
	for _, script := range []string{t.Run, t.Estimate, t.Undo} {
		if script == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, script))
		switch {
		case err != nil:
			return nil, fmt.Errorf("script %s does not exist", script)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("script %s is not a file", script)
		case info.Mode().Perm()&0o100 == 0:
			return nil, fmt.Errorf("script %s is not executable (chmod +x)", script)
		}
	}
	return t, nil
}

// trusted refuses links and anything another user could have changed.
func (s StepTypes) trusted(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	name, err := filepath.Rel(filepath.Dir(s.Dir), path)
	if err != nil {
		name = path
	}
	switch mode := info.Mode(); {
	case !mode.IsDir() && !mode.IsRegular():
		return fmt.Errorf("%s must be a plain file or folder, not a link or special file", name)
	case mode.Perm()&0o022 != 0:
		return fmt.Errorf("%s is writable by its group or by everyone (chmod go-w)", name)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot tell who owns %s", name)
	}
	if uid := int(st.Uid); uid != 0 && uid != os.Geteuid() && !slices.Contains(s.Owners, uid) {
		return fmt.Errorf("%s belongs to user %d; it must belong to root (chown root)", name, uid)
	}
	return nil
}

// ParseStepType checks a step.yaml. It does not look at the scripts.
func ParseStepType(data []byte) (*StepType, []Issue) {
	v := &validator{}
	t := v.stepType(data)
	return t, v.errors
}

func (v *validator) stepType(data []byte) *StepType {
	if len(data) > MaxSize {
		v.errf(nil, "the file is larger than %d KiB", MaxSize>>10)
		return nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			v.errf(nil, "the file is empty")
		} else {
			v.errors = append(v.errors, syntaxIssue(err))
		}
		return nil
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		v.errf(&extra, "the file must contain exactly one YAML document")
		return nil
	}
	if !v.noAliases(&doc) {
		return nil
	}
	if len(doc.Content) == 0 {
		v.errf(nil, "the file is empty")
		return nil
	}
	root := doc.Content[0]
	top, ok := v.mapping(root, stepTypeWhat, "version", "title", "description", "kind", "network", "timeout", "params", "output", "run", "estimate", "undo")
	if !ok {
		return nil
	}
	t := &StepType{Params: []Field{}}
	if n := v.require(root, top, stepTypeWhat, "version"); n != nil {
		if i, ok := v.integer(n, "version"); ok && i != 1 {
			v.errf(n, "unsupported version %d; only version 1 is supported", i)
		}
	}
	if n := v.require(root, top, stepTypeWhat, "title"); n != nil {
		t.Title = v.name(n, "title")
	}
	if n := top["description"]; n != nil {
		if s, ok := v.str(n, "description"); ok {
			if utf8.RuneCountInString(s) > 300 {
				v.errf(n, "description must be at most 300 characters")
			}
			t.Description = s
		}
	}
	if n := v.require(root, top, stepTypeWhat, "kind"); n != nil {
		if s, ok := v.str(n, "kind"); ok {
			t.Kind = s
			if !contains([]string{KindFile, KindFolder, KindAction}, s) {
				v.errf(n, "kind must be file, folder or action")
				return nil
			}
		}
	}
	if n := top["network"]; n != nil {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || n.Decode(&t.Network) != nil {
			v.errf(n, "network must be true or false")
		}
	}
	if n := top["timeout"]; n != nil {
		if s, ok := v.str(n, `timeout (for example "30m")`); ok {
			d, err := time.ParseDuration(s)
			if err != nil || d < time.Second || d > maxTypeTimeout {
				v.errf(n, `timeout must be a duration from 1s to 168h, such as "30m" or "2h"`)
			}
			t.Timeout = d
		}
	}
	if n := top["params"]; n != nil {
		if n.Kind != yaml.SequenceNode || len(n.Content) > maxFields {
			v.errf(n, "params must be a list of at most %d parameters", maxFields)
		} else {
			seen := map[string]bool{}
			for i, item := range n.Content {
				f, ok := v.field(item, i+1, paramSchema)
				if !ok {
					continue
				}
				if seen[f.ID] {
					v.errf(item, "two parameters are named %q", f.ID)
					continue
				}
				seen[f.ID] = true
				t.Params = append(t.Params, f)
			}
		}
	}
	script := func(key string) string {
		n := top[key]
		if n == nil {
			return ""
		}
		s, ok := v.str(n, key)
		if ok && (!scriptPattern.MatchString(s) || s == StepTypeFile) {
			v.errf(n, "%s must name a script file in the step type's folder", key)
		}
		return s
	}
	v.require(root, top, stepTypeWhat, "run")
	t.Run, t.Estimate, t.Undo = script("run"), script("estimate"), script("undo")
	t.HasUndo = t.Undo != ""
	if n := top["undo"]; n != nil && t.Kind != KindAction {
		v.errf(n, "undo only applies to an action")
	}
	if n := top["estimate"]; n != nil && t.Kind == KindAction {
		v.errf(n, "estimate does not apply to an action")
	}
	switch n := top["output"]; {
	case t.Kind == KindFile:
		if n = v.require(root, top, stepTypeWhat, "output"); n != nil {
			v.output(n, t)
		}
	case n != nil:
		v.errf(n, "output only applies to a file step type")
	}
	return t
}

func (v *validator) output(n *yaml.Node, t *StepType) {
	m, ok := v.mapping(n, "output", "name", "ext")
	if !ok {
		return
	}
	if x := v.require(n, m, "output", "name"); x != nil {
		if s, ok := v.str(x, "output name"); ok {
			t.OutputName = s
			for _, p := range placeholder.FindAllStringSubmatch(s, -1) {
				i := slices.IndexFunc(t.Params, func(f Field) bool { return f.ID == p[1] })
				if i < 0 || !t.Params[i].Required && t.Params[i].Default == "" {
					v.errf(x, "${%s} must name a parameter that is required or has a default", p[1])
				}
			}
			if s == "" || strings.Contains(placeholder.ReplaceAllString(s, ""), "${") {
				v.errf(x, "output name is empty or has an unfinished placeholder")
			}
		}
	}
	if x := v.require(n, m, "output", "ext"); x != nil {
		if s, ok := v.str(x, "output ext"); ok {
			t.OutputExt = s
			last := strings.ToLower(s[strings.LastIndex(s, ".")+1:])
			if !extPattern.MatchString(s) || last == "part" || last == "sha256" {
				v.errf(x, `ext must be a file extension such as ".zip" or ".tar.gz"`)
			}
		}
	}
}

// artifactBase fills a file type's output name with the step's parameters.
func artifactBase(t *StepType, params map[string]string) string {
	s := placeholder.ReplaceAllStringFunc(t.OutputName, func(m string) string { return params[m[2:len(m)-1]] })
	s = unsafeName.ReplaceAllString(s, "_")
	return strings.TrimLeft(s, ".-")
}

// stepTypeEnv is what an Env also answers when it can run custom step types.
type stepTypeEnv interface {
	StepType(id string) (*StepType, error)
	// HasNetwork reports whether scripts could reach a network.
	HasNetwork() bool
}

// customType looks up the definition of a custom step, or reports why not.
func (v *validator) customType(n *yaml.Node, typ string) *StepType {
	if v.structural { // the runner checks custom steps when a plan is made
		return nil
	}
	env, ok := v.env.(stepTypeEnv)
	if !ok {
		v.errf(n, "custom step types are not available here")
		return nil
	}
	t, err := env.StepType(strings.TrimPrefix(typ, CustomPrefix))
	if err != nil {
		v.errf(n, "custom step type %q cannot be used: %v", typ, err)
		return nil
	}
	if t.Network && !env.HasNetwork() {
		v.errf(n, "custom step type %q needs the network, but the runner has none (see compose.network.yml)", typ)
	}
	return t
}

// params checks a custom step's values against its definition and fills in the
// defaults. A parameter that is optional and not set is left out.
func (v *validator) params(step, n *yaml.Node, what string, t *StepType) map[string]string {
	nodes := map[string]*yaml.Node{}
	if n != nil {
		var names []string
		for _, f := range t.Params {
			names = append(names, f.ID)
		}
		var ok bool
		if nodes, ok = v.mapping(n, "params", names...); !ok {
			return nil
		}
	}
	out := map[string]string{}
	for _, f := range t.Params {
		at, s := step, f.Default
		if x := nodes[f.ID]; x != nil {
			given, ok := v.scalar(x, "parameter "+f.ID)
			if !ok {
				continue
			}
			at, s = x, given
		}
		if s == "" {
			if f.Required {
				v.errf(at, "%s: parameter %q is required", what, f.ID)
			}
			continue
		}
		msg := f.check(s)
		if msg == "" {
			msg = checkOnMachine(f, s, v.env)
		}
		if msg != "" {
			v.errf(at, "%s: parameter %q: %s", what, f.ID, msg)
			continue
		}
		if f.Type == FieldNumber {
			i, _ := strconv.Atoi(s)
			s = strconv.Itoa(i)
		}
		out[f.ID] = s
	}
	return out
}
