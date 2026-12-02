package plan

// Plan templates are YAML files kept on the server. None are built in. A template
// declares fields and holds a plan with ${field} placeholders; rendering it
// checks every value and returns an ordinary plan.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Field types of a template.
const (
	FieldText      = "text"
	FieldNumber    = "number"
	FieldDrive     = "drive"
	FieldContainer = "container"
	FieldDatabase  = "database"
	FieldFolder    = "folder"
	// FieldFile is a parameter of custom step types only.
	FieldFile = "file"
)

const (
	maxFields    = 30
	maxOptions   = 50
	maxValue     = 255
	maxPattern   = 500
	fieldTypes   = "text, number, drive, container, database, folder"
	templateWhat = "the template"
)

// fieldRules lists the optional rules each field type accepts.
var fieldRules = map[string][]string{
	FieldText:      {"pattern", "message", "options", "min_length", "max_length"},
	FieldNumber:    {"message", "options", "min", "max"},
	FieldDrive:     {"pattern", "message", "options"},
	FieldContainer: {"pattern", "message", "options"},
	FieldDatabase:  {"pattern", "message", "options", "min_length", "max_length"},
	FieldFolder:    {"pattern", "message", "options"},
}

var (
	fieldIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	placeholder    = regexp.MustCompile(`\$\{([^{}]*)\}`)
)

// Template describes a plan template.
type Template struct {
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	Fields      []Field `json:"fields"`
}

// Field is one value the user fills in, and the rules it must follow.
type Field struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Default string   `json:"default,omitempty"`
	Options []string `json:"options,omitempty"`
	// Pattern must match the whole value; Message replaces the error text of a
	// broken rule.
	Pattern   string `json:"pattern,omitempty"`
	Message   string `json:"message,omitempty"`
	Min       *int   `json:"min,omitempty"`
	Max       *int   `json:"max,omitempty"`
	MinLength *int   `json:"min_length,omitempty"`
	MaxLength *int   `json:"max_length,omitempty"`

	// Required applies to parameters of custom step types.
	Required bool `json:"required,omitempty"`

	pattern *regexp.Regexp
}

// TemplateResult is the outcome of checking a template file.
type TemplateResult struct {
	Valid    bool    `json:"valid"`
	Errors   []Issue `json:"errors"`
	Warnings []Issue `json:"warnings"`
	// Template holds whatever could be parsed.
	Template *Template `json:"template,omitempty"`
}

// FieldError says why a value was refused. Field is empty for errors that
// belong to the template as a whole.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Rendered is a plan made from a template. YAML is empty if there are errors.
type Rendered struct {
	Errors []FieldError `json:"errors"`
	YAML   string       `json:"yaml,omitempty"`
}

// ParseTemplate checks a template file. It needs nothing from the machine.
func ParseTemplate(data []byte) TemplateResult {
	v := &validator{}
	t, _ := v.template(data)
	res := TemplateResult{Errors: v.errors, Warnings: v.warnings, Template: t, Valid: len(v.errors) == 0 && t != nil}
	if res.Errors == nil {
		res.Errors = []Issue{}
	}
	if res.Warnings == nil {
		res.Warnings = []Issue{}
	}
	return res
}

// template parses a template and returns it with the node of its plan.
func (v *validator) template(data []byte) (*Template, *yaml.Node) {
	if len(data) > MaxSize {
		v.errf(nil, "template is larger than %d KiB", MaxSize>>10)
		return nil, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			v.errf(nil, "template is empty")
			return nil, nil
		}
		issue := syntaxIssue(err)
		if bytes.Contains(data, []byte("${")) {
			issue.Message += ` (inside [ ] or { }, put placeholders in quotes: ["${drive}"])`
		}
		v.errors = append(v.errors, issue)
		return nil, nil
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		v.errf(&extra, "a template file must contain exactly one YAML document")
		return nil, nil
	}
	if !v.noAliases(&doc) {
		return nil, nil
	}
	if len(doc.Content) == 0 {
		v.errf(nil, "template is empty")
		return nil, nil
	}
	root := doc.Content[0]
	top, ok := v.mapping(root, templateWhat, "template", "name", "description", "fields", "plan")
	if !ok {
		return nil, nil
	}
	t := &Template{Fields: []Field{}}
	if n := v.require(root, top, templateWhat, "template"); n != nil {
		if i, ok := v.integer(n, "template"); ok && i != 1 {
			v.errf(n, "unsupported template version %d; only version 1 is supported", i)
		}
	}
	if n := v.require(root, top, templateWhat, "name"); n != nil {
		t.Name = v.name(n, "name")
	}
	if n := top["description"]; n != nil {
		if s, ok := v.str(n, "description"); ok {
			if utf8.RuneCountInString(s) > 300 {
				v.errf(n, "description must be at most 300 characters")
			}
			t.Description = s
		}
	}
	fieldNodes := map[string]*yaml.Node{}
	if n := top["fields"]; n != nil {
		if n.Kind != yaml.SequenceNode || len(n.Content) > maxFields {
			v.errf(n, "fields must be a list of at most %d fields", maxFields)
		} else {
			for i, item := range n.Content {
				f, ok := v.field(item, i+1, templateSchema)
				if !ok {
					continue
				}
				if fieldNodes[f.ID] != nil {
					v.errf(item, "two fields have the id %q", f.ID)
					continue
				}
				fieldNodes[f.ID] = item
				t.Fields = append(t.Fields, f)
			}
		}
	}
	body := v.require(root, top, templateWhat, "plan")
	if body == nil {
		return t, nil
	}
	if body.Kind != yaml.MappingNode {
		v.errf(body, "plan must be a mapping: the same keys as a plan file")
		return t, nil
	}
	used := map[string]bool{}
	v.placeholders(body, fieldNodes, used)
	for _, f := range t.Fields {
		if !used[f.ID] {
			v.warnf(fieldNodes[f.ID], "field %q is not used in the plan", f.ID)
		}
	}
	// The plan's structure is checked now; the machine and the values only
	// when a plan is made.
	sv := &validator{env: structuralEnv{}, structural: true, skip: map[*yaml.Node]bool{}}
	withPlaceholders(body, sv.skip)
	sv.plan(body)
	v.errors = append(v.errors, sv.errors...)
	return t, body
}

// withPlaceholders collects the values that contain a placeholder.
func withPlaceholders(n *yaml.Node, out map[*yaml.Node]bool) {
	if n.Kind == yaml.ScalarNode && strings.Contains(n.Value, "${") {
		out[n] = true
	}
	for _, c := range n.Content {
		withPlaceholders(c, out)
	}
}

// structuralEnv accepts every drive and container: whether they exist is
// checked when a plan is made from the template.
type structuralEnv struct{}

func (structuralEnv) DataDir() string                         { return "/" }
func (structuralEnv) SourceDirs() []string                    { return nil }
func (structuralEnv) IsTrustedDrive(string) bool              { return true }
func (structuralEnv) ContainerExists(string) (bool, error)    { return true, nil }
func (structuralEnv) ContainerProtected(string) (bool, error) { return false, nil }

// placeholders checks every ${...} in the plan. They may only appear in values.
func (v *validator) placeholders(n *yaml.Node, fields map[string]*yaml.Node, used map[string]bool) {
	if n.Kind == yaml.ScalarNode {
		for _, m := range placeholder.FindAllStringSubmatch(n.Value, -1) {
			if fields[m[1]] == nil {
				v.errf(n, "placeholder ${%s} has no matching field", m[1])
			}
			used[m[1]] = true
		}
		if strings.Contains(placeholder.ReplaceAllString(n.Value, ""), "${") {
			v.errf(n, "unfinished placeholder: write ${field_id}")
		}
		return
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && strings.Contains(c.Value, "${") {
			v.errf(c, "placeholders are not allowed in keys")
			continue
		}
		v.placeholders(c, fields, used)
	}
}

// scalar returns the text of a default or option, which may be a number.
func (v *validator) scalar(n *yaml.Node, what string) (string, bool) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!int" {
		var i int
		if n.Decode(&i) == nil {
			return strconv.Itoa(i), true
		}
	}
	return v.str(n, what)
}

// fieldSchema is how a list of fields is written.
type fieldSchema struct {
	what, idKey, types string
	rules              map[string][]string
	extra              []string // further keys
}

var (
	templateSchema = fieldSchema{what: "field", idKey: "id", types: fieldTypes, rules: fieldRules}
	paramSchema    = fieldSchema{what: "parameter", idKey: "name", types: paramTypes, rules: paramRules, extra: []string{"required"}}
)

func (v *validator) field(n *yaml.Node, num int, schema fieldSchema) (Field, bool) {
	var f Field
	what := fmt.Sprintf("%s %d", schema.what, num)
	keys := append([]string{schema.idKey, "label", "type", "default", "options", "pattern", "message", "min", "max", "min_length", "max_length"}, schema.extra...)
	m, ok := v.mapping(n, what, keys...)
	if !ok {
		return f, false
	}
	before := len(v.errors)
	if x := v.require(n, m, what, schema.idKey); x != nil {
		if s, ok := v.str(x, schema.idKey); ok {
			f.ID = s
			if !fieldIDPattern.MatchString(s) {
				v.errf(x, "%s %s %q must start with a lower-case letter and use letters, digits and _", schema.what, schema.idKey, s)
			}
		}
	}
	if x := v.require(n, m, what, "label"); x != nil {
		f.Label = v.name(x, "label")
	}
	if x := v.require(n, m, what, "type"); x != nil {
		if s, ok := v.str(x, "type"); ok {
			f.Type = s
			if schema.rules[s] == nil {
				v.errf(x, "unknown %s type %q; allowed: %s", schema.what, s, schema.types)
			}
		}
	}
	if len(v.errors) > before {
		return f, false
	}
	for _, key := range []string{"pattern", "message", "options", "min", "max", "min_length", "max_length"} {
		if x := m[key]; x != nil && !contains(schema.rules[f.Type], key) {
			v.errf(x, "%q does not apply to a %s %s", key, f.Type, schema.what)
			delete(m, key)
		}
	}
	if x := m["required"]; x != nil {
		if x.Kind != yaml.ScalarNode || x.Tag != "!!bool" || x.Decode(&f.Required) != nil {
			v.errf(x, "required must be true or false")
		}
	}
	if x := m["message"]; x != nil {
		if s, ok := v.str(x, "message"); ok {
			f.Message = s
		}
	}
	if x := m["pattern"]; x != nil {
		if s, ok := v.str(x, "pattern"); ok {
			f.Pattern = s
			// Checked on its own first, so a stray ")" cannot escape the anchors.
			_, err := regexp.Compile(s)
			var anchored *regexp.Regexp
			if err == nil {
				// This can fail too: an unfinished \Q quotes the closing anchor.
				anchored, err = regexp.Compile(`^(?:` + s + `)$`)
			}
			if err != nil || s == "" || len(s) > maxPattern {
				v.errf(x, "pattern is not a valid regular expression")
			} else {
				f.pattern = anchored
			}
		}
	}
	for _, r := range []struct {
		key string
		to  **int
		min int
	}{{"min", &f.Min, -1 << 62}, {"max", &f.Max, -1 << 62}, {"min_length", &f.MinLength, 0}, {"max_length", &f.MaxLength, 1}} {
		if x := m[r.key]; x != nil {
			if i, ok := v.integer(x, r.key); ok {
				if i < r.min {
					v.errf(x, "%s must be at least %d", r.key, r.min)
				}
				*r.to = &i
			}
		}
	}
	if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		v.errf(n, "min must not be above max")
	}
	if f.MinLength != nil && (f.MaxLength != nil && *f.MinLength > *f.MaxLength || *f.MinLength > maxValue) {
		v.errf(n, "min_length must not be above max_length or %d", maxValue)
	}
	if x := m["options"]; x != nil {
		if x.Kind != yaml.SequenceNode || len(x.Content) == 0 || len(x.Content) > maxOptions {
			v.errf(x, "options must be a list of 1 to %d values", maxOptions)
		} else {
			var options []string
			for _, item := range x.Content {
				if s, ok := v.scalar(item, "an option"); ok {
					// f.Options is still empty: options obey the other rules.
					if msg := f.check(s); msg != "" {
						v.errf(item, "option %q: %s", s, msg)
					}
					options = append(options, s)
				}
			}
			f.Options = options
		}
	}
	if x := m["default"]; x != nil {
		if s, ok := v.scalar(x, "default"); ok {
			f.Default = s
			// Only static rules: the machine is asked when a plan is made.
			if msg := f.check(f.DefaultIn(DefaultDataDir)); msg != "" {
				v.errf(x, "default %q: %s", s, msg)
			}
		}
	}
	return f, true
}

// DefaultIn is the field's default. A folder or file default without a
// leading "/" is relative to the data folder, so templates work whatever
// DATA_DIR is.
func (f Field) DefaultIn(dataDir string) string {
	if (f.Type == FieldFolder || f.Type == FieldFile) && f.Default != "" && !path.IsAbs(f.Default) &&
		!contains(strings.Split(f.Default, "/"), "..") {
		return path.Join(dataDir, f.Default)
	}
	return f.Default
}

// check applies the rules that need nothing from the machine. It returns why
// the value is refused, or "".
func (f *Field) check(s string) string {
	custom := func(msg string) string {
		if f.Message != "" {
			return f.Message
		}
		return msg
	}
	switch {
	case s == "":
		return "a value is required"
	case utf8.RuneCountInString(s) > maxValue:
		return fmt.Sprintf("must be at most %d characters", maxValue)
	case strings.IndexFunc(s, unicode.IsControl) >= 0:
		return "must not contain control characters or line breaks"
	case strings.Contains(s, "${"):
		return "must not contain ${"
	}
	switch f.Type {
	case FieldNumber:
		i, err := strconv.Atoi(s)
		switch {
		case err != nil:
			return "must be a whole number"
		case f.Min != nil && i < *f.Min:
			return custom(fmt.Sprintf("must be at least %d", *f.Min))
		case f.Max != nil && i > *f.Max:
			return custom(fmt.Sprintf("must be at most %d", *f.Max))
		}
	case FieldDrive:
		if !DriveNamePattern.MatchString(s) {
			return "is not a valid drive name"
		}
	case FieldContainer:
		if !containerPattern.MatchString(s) {
			return "is not a valid container name"
		}
	case FieldDatabase:
		if !databasePattern.MatchString(s) {
			return "is not a valid database name"
		}
	case FieldFolder, FieldFile:
		if !path.IsAbs(s) || contains(strings.Split(s, "/"), "..") {
			return fmt.Sprintf(`must be a full %s path without ".."`, f.Type)
		}
	}
	if n := len([]rune(s)); f.MinLength != nil && n < *f.MinLength {
		return custom(fmt.Sprintf("must be at least %d characters", *f.MinLength))
	} else if f.MaxLength != nil && n > *f.MaxLength {
		return custom(fmt.Sprintf("must be at most %d characters", *f.MaxLength))
	}
	if f.pattern != nil && !f.pattern.MatchString(s) {
		return custom("must match the pattern " + f.Pattern)
	}
	if len(f.Options) > 0 && !slices.Contains(f.Options, s) {
		return custom("must be one of: " + strings.Join(f.Options, ", "))
	}
	return ""
}

// checkOnMachine asks env whether the thing a value names is usable.
func checkOnMachine(f Field, s string, env Env) string {
	v := &validator{env: env}
	switch f.Type {
	case FieldDrive:
		if !env.IsTrustedDrive(s) {
			return fmt.Sprintf("drive %q is not a trusted device", s)
		}
	case FieldContainer:
		if v.container(&yaml.Node{}, s) {
			v.unprotected(&yaml.Node{}, s)
		}
	case FieldFolder, FieldFile:
		v.source(&yaml.Node{}, s, f.Type == FieldFile)
	}
	if len(v.errors) > 0 {
		return v.errors[0].Message
	}
	return ""
}

// Render checks every value and fills the template's plan with them. Values
// replace text inside single YAML values, so they can never add keys or steps.
// A field without a value takes its default.
func Render(data []byte, values map[string]string, env Env) Rendered {
	out := Rendered{Errors: []FieldError{}}
	v := &validator{}
	t, body := v.template(data)
	if len(v.errors) > 0 || body == nil {
		for _, e := range v.errors {
			msg := e.Message
			if e.Line > 0 {
				msg = fmt.Sprintf("line %d: %s", e.Line, msg)
			}
			out.Errors = append(out.Errors, FieldError{Message: "the template is not valid: " + msg})
		}
		return out
	}
	filled := map[string]string{}
	fields := map[string]Field{}
	for _, f := range t.Fields {
		fields[f.ID] = f
		s, given := values[f.ID]
		if !given {
			s = f.DefaultIn(env.DataDir())
		}
		msg := f.check(s)
		if msg == "" {
			msg = checkOnMachine(f, s, env)
		}
		if msg != "" {
			out.Errors = append(out.Errors, FieldError{Field: f.ID, Message: msg})
			continue
		}
		if f.Type == FieldNumber {
			i, _ := strconv.Atoi(s)
			s = strconv.Itoa(i)
		}
		filled[f.ID] = s
	}
	var unknown []string
	for id := range values {
		if _, ok := fields[id]; !ok {
			unknown = append(unknown, id)
		}
	}
	slices.Sort(unknown)
	for _, id := range unknown {
		out.Errors = append(out.Errors, FieldError{Message: fmt.Sprintf("the template has no field %q", id)})
	}
	if len(out.Errors) > 0 {
		return out
	}
	fill(body, fields, filled)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	err := enc.Encode(body)
	if cerr := enc.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		out.Errors = append(out.Errors, FieldError{Message: "cannot write the plan: " + err.Error()})
	case buf.Len() > MaxSize:
		out.Errors = append(out.Errors, FieldError{Message: "the plan would be too large"})
	default:
		out.YAML = buf.String()
	}
	return out
}

// fill replaces the placeholders below n. A plain value that is nothing but a
// number field stays a number; everything else becomes text, which the encoder
// quotes whenever YAML would read it differently.
func fill(n *yaml.Node, fields map[string]Field, values map[string]string) {
	if n.Kind != yaml.ScalarNode {
		for _, c := range n.Content {
			fill(c, fields, values)
		}
		return
	}
	matches := placeholder.FindAllStringSubmatch(n.Value, -1)
	if len(matches) == 0 {
		return
	}
	number := len(matches) == 1 && matches[0][0] == n.Value && n.Style == 0 && fields[matches[0][1]].Type == FieldNumber
	n.Value = placeholder.ReplaceAllStringFunc(n.Value, func(m string) string { return values[m[2:len(m)-1]] })
	n.Tag = "!!str"
	if number {
		n.Tag = "!!int"
	}
}
