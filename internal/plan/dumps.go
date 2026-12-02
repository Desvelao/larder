package plan

// Scheduled database dumps to the server's own disk, described in dumps.yaml.
// None are built in: without the file nothing is scheduled.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

const maxDumps = 50

// Weekdays are the values of "every" besides "day", Sunday first.
var Weekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

var clockPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// ScheduledDump is one entry of dumps.yaml.
type ScheduledDump struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Container string `json:"container,omitempty"`
	Server    string `json:"server,omitempty"`
	Database  string `json:"database,omitempty"`
	Source    string `json:"source,omitempty"`
	// Every is "day" or a weekday; At is "HH:MM" local time.
	Every     string     `json:"every"`
	At        string     `json:"at"`
	Retention *Retention `json:"retention,omitempty"`
}

// Step is the dump as a plan step, which is how the runner makes it.
func (d ScheduledDump) Step() Step {
	return Step{Name: d.Name, Type: d.Type, Container: d.Container, Server: d.Server, Database: d.Database, Source: d.Source, Retention: d.Retention}
}

// DumpsResult is the outcome of checking a dumps file.
type DumpsResult struct {
	Valid    bool    `json:"valid"`
	Errors   []Issue `json:"errors"`
	Warnings []Issue `json:"warnings"`
	// Dumps holds the entries without errors.
	Dumps []ScheduledDump `json:"dumps"`
}

var dumpKeys = map[string][]string{
	// And either container or server.
	TypePostgresDump:   {"database"},
	TypeMySQLDump:      {"database"},
	TypeSQLiteSnapshot: {"source"},
}

// ParseDumps checks a dumps file as strictly as a plan. An empty file, or an
// empty list, schedules nothing.
func ParseDumps(data []byte, env Env) DumpsResult {
	v := &validator{env: env}
	dumps := v.dumps(data)
	res := DumpsResult{Errors: v.errors, Warnings: v.warnings, Dumps: dumps, Valid: len(v.errors) == 0}
	if res.Errors == nil {
		res.Errors = []Issue{}
	}
	if res.Warnings == nil {
		res.Warnings = []Issue{}
	}
	if res.Dumps == nil {
		res.Dumps = []ScheduledDump{}
	}
	return res
}

func (v *validator) dumps(data []byte) []ScheduledDump {
	if len(data) > MaxSize {
		v.errf(nil, "the file is larger than %d KiB", MaxSize>>10)
		return nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if !errors.Is(err, io.EOF) {
			v.errors = append(v.errors, syntaxIssue(err))
		}
		return nil
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		v.errf(&extra, "the file must contain exactly one YAML document")
		return nil
	}
	if !v.noAliases(&doc) || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	top, ok := v.mapping(root, "the file", "dumps")
	if !ok {
		return nil
	}
	list := v.require(root, top, "the file", "dumps")
	if list == nil {
		return nil
	}
	if list.Kind != yaml.SequenceNode || len(list.Content) > maxDumps {
		v.errf(list, "dumps must be a list of at most %d entries", maxDumps)
		return nil
	}
	var out []ScheduledDump
	names := map[string]bool{}
	for i, item := range list.Content {
		before := len(v.errors)
		d := v.scheduledDump(item, i+1)
		if d.Name != "" && names[d.Name] {
			v.errf(item, "two dumps are named %q", d.Name)
		}
		names[d.Name] = true
		if len(v.errors) == before {
			out = append(out, d)
		}
	}
	return out
}

func (v *validator) scheduledDump(n *yaml.Node, num int) ScheduledDump {
	var d ScheduledDump
	what := fmt.Sprintf("dump %d", num)
	m, ok := v.mapping(n, what, "name", "type", "container", "server", "database", "source", "every", "at", "retention")
	if !ok {
		return d
	}
	text := func(key string) (string, *yaml.Node) {
		x := v.require(n, m, what, key)
		if x == nil {
			return "", nil
		}
		s, ok := v.str(x, key)
		if !ok {
			return "", nil
		}
		return s, x
	}
	if s, x := text("name"); x != nil {
		// The name is also the folder the dumps are kept in.
		if !IDPattern.MatchString(s) {
			v.errf(x, "name must use lower-case letters, digits and dashes")
		} else {
			d.Name = s
		}
	}
	s, x := text("type")
	if x == nil {
		return d
	}
	keys, known := dumpKeys[s]
	if !known {
		v.errf(x, "unknown type %q; allowed: postgres_dump, mysql_dump, sqlite_snapshot", s)
		return d
	}
	d.Type = s
	server := d.Type == TypePostgresDump || d.Type == TypeMySQLDump
	for _, key := range []string{"container", "server", "database", "source"} {
		if m[key] != nil && !contains(keys, key) && !(server && (key == "container" || key == "server")) {
			v.errf(m[key], "%q does not apply to %s", key, d.Type)
		}
	}
	if server {
		d.Container, d.Server = v.endpoint(n, m, what, d.Type)
	}
	for _, key := range keys {
		s, x := text(key)
		if x == nil {
			continue
		}
		switch key {
		case "database":
			d.Database = s
			if !databasePattern.MatchString(s) {
				v.errf(x, "invalid database name %q", s)
			}
		case "source":
			d.Source = s
			v.source(x, s, true)
		}
	}
	if s, x := text("every"); x != nil {
		d.Every = strings.ToLower(s)
		if d.Every != "day" && !contains(Weekdays, d.Every) {
			v.errf(x, "every must be day or a weekday such as sunday")
		}
	}
	if s, x := text("at"); x != nil {
		d.At = s
		if !clockPattern.MatchString(s) {
			v.errf(x, `at must be a time such as "03:00", in quotes`)
		}
	}
	if r := m["retention"]; r != nil {
		before := len(v.warnings)
		d.Retention = v.retention(r, Step{Name: d.Name, Dest: "dumps/" + d.Name})
		v.warnings = v.warnings[:before]
	} else {
		v.warnf(n, "%s has no retention: every dump is kept until the disk is full", what)
	}
	return d
}
