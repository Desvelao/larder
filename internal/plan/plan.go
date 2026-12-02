// Package plan parses and validates backup plans.
//
// Parsing is deliberately strict: the YAML tree is walked by hand so that every
// unknown key, type mismatch, duplicate key, alias or extra document is
// reported with its line number.
package plan

import (
	"path"
	"regexp"
	"strings"

	"server-backup/internal/version"
)

// Built-in step types. Any other type starts with CustomPrefix.
const (
	TypeCopy           = "copy"
	TypePostgresDump   = "postgres_dump"
	TypeMySQLDump      = "mysql_dump"
	TypeSQLiteSnapshot = "sqlite_snapshot"
	TypeVerify         = "verify"
	// Hooks quiet an application around a backup and are always undone.
	TypeContainerStop  = "container_stop"
	TypeContainerStart = "container_start"
	TypeMaintenanceOn  = "maintenance_on"
	TypeMaintenanceOff = "maintenance_off"
)

// MaintenanceApps is the fixed list of applications whose maintenance mode the
// runner can switch. The commands live in the runner; plans only name the app.
var MaintenanceApps = []string{"nextcloud"}

// ProtectedLabel marks containers that no plan may stop or change, such as the
// backup system's own.
var ProtectedLabel = version.Slug + ".protected"

// IsDump reports whether a step of this type writes a dated dump file.
func IsDump(typ string) bool {
	return typ == TypePostgresDump || typ == TypeMySQLDump || typ == TypeSQLiteSnapshot
}

// IsHook reports whether a step of this type changes a container instead of
// backing something up.
func IsHook(typ string) bool {
	return typ == TypeContainerStop || typ == TypeContainerStart || typ == TypeMaintenanceOn || typ == TypeMaintenanceOff
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// SQLiteName is the base name and extension of the snapshots of a database file.
func SQLiteName(source string) (base, ext string) {
	base = path.Base(source)
	ext = path.Ext(base)
	base = unsafeName.ReplaceAllString(strings.TrimSuffix(base, ext), "_")
	if ext == "" {
		ext = ".sqlite"
	}
	return base, ext
}

// WritesArtifact reports whether a step writes dated files with checksums.
func (s Step) WritesArtifact() bool { return IsDump(s.Type) || s.Kind == KindFile }

// ArtifactName returns the base name and extension of such a step's files,
// which are called base-YYYYMMDD-HHMMSS[-n]ext.
func ArtifactName(s Step) (base, ext string) {
	if s.Kind == KindFile {
		return s.ArtifactBase, s.ArtifactExt
	}
	if s.Type != TypeSQLiteSnapshot {
		return s.Database, ".sql.gz"
	}
	return SQLiteName(s.Source)
}

// Plan is a validated backup plan.
type Plan struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Target  Target `json:"target"`
	Checks  Checks `json:"checks"`
	Steps   []Step `json:"steps"`
	// RemindAfterDays asks the panel to remind when the plan has not completed
	// for this many days; 0 means no reminder.
	RemindAfterDays int        `json:"remind_after_days,omitempty"`
	PlugAndGo       *PlugAndGo `json:"plug_and_go,omitempty"`
}

// When a plug-and-go run ejects its drive. A run that was stopped, or cut short
// by unplugging, never ejects.
const (
	EjectOnSuccess = "on_success"
	EjectAlways    = "always"
	EjectNever     = "never"
)

// PlugAndGo starts a plan by itself when one of its drives is connected.
type PlugAndGo struct {
	Drives []string `json:"drives"`
	Eject  string   `json:"eject"`
}

// Target says which drives a plan may write to, and where.
type Target struct {
	TrustedDrives []string `json:"trusted_drives"`
	// Root is a folder on the drive, relative to its top level. "" is the top.
	Root string `json:"root"`
}

// Checks are the pre-run checks and failure policy.
type Checks struct {
	MinFreeAfter uint64 `json:"min_free_after"`
	StopOnError  bool   `json:"stop_on_error"`
}

// Step is one plan step. Only the fields of its Type are set.
type Step struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Source    string `json:"source,omitempty"`
	Dest      string `json:"dest,omitempty"`
	Container string `json:"container,omitempty"`
	// Server names a database server on the host, instead of Container.
	Server   string   `json:"server,omitempty"`
	Database string   `json:"database,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
	// KeepLast is the old key. It is recorded but never deletes anything.
	KeepLast    int        `json:"keep_last,omitempty"`
	SampleFiles int        `json:"sample_files,omitempty"`
	App         string     `json:"app,omitempty"`
	Retention   *Retention `json:"retention,omitempty"`
	// Snapshot writes a copy step into a new dated folder on every run.
	Snapshot bool `json:"snapshot,omitempty"`

	// Params are the values of a custom step, defaults included.
	Params map[string]string `json:"params,omitempty"`
	// Kind, ArtifactBase, ArtifactExt and Def come from a custom step's type.
	Kind         string    `json:"kind,omitempty"`
	ArtifactBase string    `json:"artifactBase,omitempty"`
	ArtifactExt  string    `json:"artifactExt,omitempty"`
	Def          *StepType `json:"-"`
}

// Retention says which older dumps of a step survive pruning: the newest
// KeepLast, plus the newest of each of the latest KeepMonthly months and
// KeepYearly years that have a dump.
type Retention struct {
	KeepLast    int `json:"keep_last,omitempty"`
	KeepMonthly int `json:"keep_monthly,omitempty"`
	KeepYearly  int `json:"keep_yearly,omitempty"`
}

// Issue is a validation error or warning.
type Issue struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Result is the outcome of validating one plan document.
type Result struct {
	Valid    bool    `json:"valid"`
	Errors   []Issue `json:"errors"`
	Warnings []Issue `json:"warnings"`
	// Plan holds whatever could be parsed. Only run it when Valid is true.
	Plan *Plan `json:"plan,omitempty"`
}

// Env answers the questions validation has about the machine it runs on.
type Env interface {
	// DataDir is the data folder, e.g. "/srv/data". Sources may come from it
	// and from SourceDirs.
	DataDir() string
	// SourceDirs are the other folders sources may come from (SOURCE_DIRS).
	SourceDirs() []string
	// IsTrustedDrive reports whether name is on the trusted drive list.
	IsTrustedDrive(name string) bool
	// ContainerExists reports whether a Docker container has exactly this name.
	ContainerExists(name string) (bool, error)
	// ContainerProtected reports whether an existing container carries
	// ProtectedLabel.
	ContainerProtected(name string) (bool, error)
}

// IDPattern is the file name, without ".yaml", of a plan.
var IDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
