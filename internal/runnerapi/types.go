// Package runnerapi is the narrow, typed API between the panel and the
// privileged runner. No request carries a command or a file path.
package runnerapi

import (
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/trust"
)

// Run states.
const (
	StatusRunning     = "running"
	StatusCompleted   = "completed"
	StatusFailed      = "failed"
	StatusStopped     = "stopped"
	StatusInterrupted = "interrupted"
)

// Step states.
const (
	StepPending = "pending"
	StepRunning = "running"
	StepDone    = "done"
	StepFailed  = "failed"
	StepSkipped = "skipped"
)

// Error and run reason codes.
const (
	CodeBadRequest     = "bad_request"
	CodeNotFound       = "not_found"
	CodeBusy           = "busy"
	CodeInvalidPlan    = "invalid_plan"
	CodeNoDrive        = "no_drive"
	CodeUntrustedDrive = "untrusted_drive"
	CodeDriveNotInPlan = "drive_not_in_plan"
	CodeReadOnly       = "read_only"
	CodeNoSpace        = "not_enough_space"
	CodeStepFailed     = "step_failed"
	CodeUnplugged      = "drive_unplugged"
	CodeStopped        = "stopped"
	// CodeShutdown: the runner was shut down or restarted during a run.
	CodeShutdown     = "runner_shutdown"
	CodeInternal     = "internal"
	CodeDriveFailing = "drive_failing"
	CodeNoHardLinks  = "no_hard_links"
	CodeNotEmpty     = "drive_not_empty"
	CodeWrongKey     = "wrong_key"
	// CodeNotRestored: a container or maintenance mode could not be put back.
	CodeNotRestored = "not_restored"
)

// Error is an error response from the runner.
type Error struct {
	Code    string       `json:"code"`
	Message string       `json:"error"`
	Issues  []plan.Issue `json:"issues,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// DriveState is a connected USB drive.
type DriveState struct {
	drive.Drive
	// TrustedName is empty for an unknown drive. Unknown drives are never mounted.
	TrustedName string `json:"trustedName,omitempty"`
	Free        uint64 `json:"freeBytes,omitempty"`
	Total       uint64 `json:"totalBytes,omitempty"`
	Error       string `json:"error,omitempty"`
	// Health is nil while the first reading is under way.
	Health *drive.Health `json:"health,omitempty"`
}

// TrustedState is a trusted drive and whether it is connected.
type TrustedState struct {
	trust.Drive
	Connected bool `json:"connected"`
}

// Ejected is a drive that was ejected and has not been reconnected.
type Ejected struct {
	UUID  string    `json:"uuid"`
	Label string    `json:"label"`
	Name  string    `json:"name,omitempty"`
	At    time.Time `json:"at"`
}

// Status is the runner's view of the machine.
type Status struct {
	Drives  []DriveState   `json:"drives"`
	Trusted []TrustedState `json:"trusted"`
	Ejected []Ejected      `json:"ejected"`
	// Run is the active run, or else the most recent one since the runner started.
	Run *Run `json:"run"`
	// Auto is what plug-and-go is doing, or did, with connected drives.
	Auto []AutoState `json:"auto"`
	// Job is the active restore or restore test, or else the latest one.
	Job *Job `json:"job"`
	// Dumps are the scheduled database dumps, and DumpsError what is wrong with
	// their file.
	Dumps      []DumpState `json:"dumps"`
	DumpsError string      `json:"dumpsError,omitempty"`
	Errors     []string    `json:"errors"`
	// DataDir is the data folder. Plan sources may come from it and from
	// SourceDirs (SOURCE_DIRS).
	DataDir    string   `json:"dataDir"`
	SourceDirs []string `json:"sourceDirs"`
}

// RunStep is the progress of one plan step.
type RunStep struct {
	Name         string     `json:"name"`
	Type         string     `json:"type"`
	State        string     `json:"state"`
	Detail       string     `json:"detail"`
	FilesAdded   int        `json:"filesAdded"`
	FilesUpdated int        `json:"filesUpdated"`
	Bytes        uint64     `json:"bytes"`
	Error        string     `json:"error,omitempty"`
	StartedAt    *time.Time `json:"startedAt,omitempty"`
	FinishedAt   *time.Time `json:"finishedAt,omitempty"`
	// FilesDeleted counts old dumps removed by the step's retention rule.
	FilesDeleted int `json:"filesDeleted,omitempty"`
}

// Undo is a hook the runner still has to reverse.
type Undo struct {
	Type      string `json:"type"` // "container_start", "maintenance_off" or "custom_undo"
	Container string `json:"container"`
	App       string `json:"app,omitempty"`
	// A custom_undo names the step type and step, with the step's parameters as
	// JSON and the folder its scripts keep state in. Text keeps Undo comparable.
	StepType string `json:"stepType,omitempty"`
	Step     string `json:"step,omitempty"`
	Params   string `json:"params,omitempty"`
	State    string `json:"state,omitempty"`
	// Error is set once the runner has given up on it.
	Error string `json:"error,omitempty"`
}

// Run is one execution of a plan. It is also the manifest written to the drive.
type Run struct {
	ID         string `json:"id"`
	PlanID     string `json:"planId"`
	PlanName   string `json:"planName"`
	DriveName  string `json:"driveName"`
	DriveUUID  string `json:"driveUuid"`
	DriveLabel string `json:"driveLabel"`
	StartedBy  string `json:"startedBy"`
	// Trigger is "plug_and_go" for runs that started by themselves.
	Trigger string `json:"trigger,omitempty"`
	// Ejected is set once plug-and-go has ejected the drive after the run.
	Ejected    bool       `json:"ejected,omitempty"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Steps      []RunStep  `json:"steps"`
	// CurrentStep counts from 1; 0 means pre-checks.
	CurrentStep  int     `json:"currentStep"`
	CurrentFile  string  `json:"currentFile,omitempty"`
	PreChecks    string  `json:"preChecks"`
	Percent      float64 `json:"percent"`
	BytesDone    uint64  `json:"bytesDone"`
	BytesTotal   uint64  `json:"bytesTotal"`
	SpeedBps     float64 `json:"speedBps"`
	ETASeconds   int     `json:"etaSeconds"`
	FilesAdded   int     `json:"filesAdded"`
	FilesUpdated int     `json:"filesUpdated"`
	BytesCopied  uint64  `json:"bytesCopied"`
	// FilesDeleted counts old dumps removed by retention rules, the only thing
	// a run ever deletes.
	FilesDeleted int      `json:"filesDeleted"`
	FreeAfter    uint64   `json:"freeAfter"`
	DriveTotal   uint64   `json:"driveTotal"`
	Warnings     []string `json:"warnings"`
	// PendingUndo lists hooks not yet reversed. It is saved before the runner
	// acts, so a restart can finish the job.
	PendingUndo []Undo `json:"pendingUndo,omitempty"`
}

// StepEstimate is what a step would do.
type StepEstimate struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Files int    `json:"files"`
	Bytes uint64 `json:"bytes"`
	Note  string `json:"note,omitempty"`
	// Added and Updated are the files a run would add and replace. Changes
	// lists the first of them.
	Added     int      `json:"added"`
	Updated   int      `json:"updated"`
	Changes   []Change `json:"changes"`
	Truncated bool     `json:"truncated,omitempty"`
	// Removals are the old dumps the step's retention rule would delete.
	Removals []string `json:"removals,omitempty"`
}

// Change is one file a run would write.
type Change struct {
	Path   string `json:"path"`
	Action string `json:"action"` // "add" or "update"
	Bytes  uint64 `json:"bytes"`
}

// Estimate is the result of a dry run.
type Estimate struct {
	Validation   plan.Result    `json:"validation"`
	DriveName    string         `json:"driveName,omitempty"`
	DriveError   string         `json:"driveError,omitempty"`
	Free         uint64         `json:"freeBytes"`
	Total        uint64         `json:"totalBytes"`
	Needed       uint64         `json:"neededBytes"`
	MinFreeAfter uint64         `json:"minFreeAfter"`
	Fits         bool           `json:"fits"`
	Steps        []StepEstimate `json:"steps"`
}

// Requests.
type (
	TrustRequest struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
		// AcceptRisk trusts a drive that reports it is failing.
		AcceptRisk bool `json:"acceptRisk,omitempty"`
	}
	// RestoreRequest names entries on a trusted drive, relative to its top.
	// They are copied into a new folder under restored/, nowhere else.
	RestoreRequest struct {
		UUID      string   `json:"uuid"`
		Paths     []string `json:"paths"`
		StartedBy string   `json:"startedBy,omitempty"`
	}
	RestoreTestRequest struct {
		UUID        string `json:"uuid"`
		Plan        string `json:"plan"`
		SampleFiles int    `json:"sampleFiles"`
		StartedBy   string `json:"startedBy,omitempty"`
	}
	NameRequest struct {
		Name    string `json:"name"`
		NewName string `json:"newName,omitempty"`
	}
	ValidateRequest struct {
		YAML string `json:"yaml"`
	}
	RenderRequest struct {
		Template string            `json:"template"`
		Values   map[string]string `json:"values"`
	}
	// RenderResult is a plan made from a template and, if one could be made,
	// its validation.
	RenderResult struct {
		plan.Rendered
		Validation *plan.Result `json:"validation,omitempty"`
	}
	FormatRequest struct {
		ID string `json:"id"`
		// Confirm is the drive's size and label, typed by the administrator.
		Confirm string `json:"confirm"`
		Name    string `json:"name"`
	}
	TrustEncryptedRequest struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
		Key  string `json:"key"`
		Mode string `json:"mode"` // "stored" or "typed"
	}
	UnlockRequest struct {
		UUID string `json:"uuid"`
		Key  string `json:"key"`
	}
	// DriveConfig is the trusted drive list and the stored keys.
	DriveConfig struct {
		Drives []trust.Drive     `json:"drives"`
		Keys   map[string]string `json:"keys"`
	}
	ImportDrivesRequest struct {
		Config DriveConfig `json:"config"`
		Apply  bool        `json:"apply"`
	}
	DumpRequest struct {
		Name string `json:"name"`
	}
	PlanRequest struct {
		Plan      string `json:"plan"`
		Drive     string `json:"drive,omitempty"`
		StartedBy string `json:"startedBy,omitempty"`
	}
	// DriveSettings replaces a trusted drive's location and reminder.
	DriveSettings struct {
		Name            string `json:"name"`
		Location        string `json:"location"`
		RemindAfterDays *int   `json:"remindAfterDays"`
	}
	EjectRequest struct {
		UUID string `json:"uuid"`
	}
	LogChunk struct {
		Text   string `json:"text"`
		Offset int64  `json:"offset"`
	}
)

// Job kinds.
const (
	JobRestore     = "restore"
	JobRestoreTest = "restore_test"
)

// Job results of a restore test.
const (
	ResultPassed = "passed"
	ResultFailed = "failed"
)

// JobItem is one thing a job restored or tested.
type JobItem struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"` // "files", "database" or "file" (custom step output)
	Passed bool   `json:"passed"`
	// Skipped marks a step the restore test does not check.
	Skipped bool   `json:"skipped,omitempty"`
	Detail  string `json:"detail"`
}

// Job is a restore or a restore test.
type Job struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"` // like Run.Status
	Result     string     `json:"result,omitempty"`
	DriveName  string     `json:"driveName"`
	DriveUUID  string     `json:"driveUuid"`
	PlanID     string     `json:"planId,omitempty"`
	StartedBy  string     `json:"startedBy"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Error      string     `json:"error,omitempty"`
	// Target is the folder restored files were copied to.
	Target      string    `json:"target,omitempty"`
	Requested   []string  `json:"requested,omitempty"`
	Percent     float64   `json:"percent"`
	CurrentFile string    `json:"currentFile,omitempty"`
	Files       int       `json:"files"`
	Bytes       uint64    `json:"bytes"`
	Items       []JobItem `json:"items"`
}

// Entry is a file or folder on a drive.
type Entry struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"` // "folder", "file" or "other"
	Size     uint64    `json:"size"`
	Modified time.Time `json:"modified"`
}

// Listing is the content of one folder on a drive.
type Listing struct {
	Path      string  `json:"path"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated,omitempty"`
}

// TriggerPlugAndGo marks a run started by connecting a drive.
const TriggerPlugAndGo = "plug_and_go"

// Plug-and-go states.
const (
	AutoWaiting  = "waiting"  // for the current operation to finish
	AutoRunning  = "running"  // the backup is under way
	AutoEjected  = "ejected"  // finished and ejected: safe to unplug
	AutoFinished = "finished" // succeeded; the plan keeps the drive connected
	AutoFailed   = "failed"   // the backup or the eject failed
	AutoSkipped  = "skipped"  // nothing was started, see Message
)

// AutoState is what plug-and-go did with one connected drive.
type AutoState struct {
	UUID      string    `json:"uuid"`
	DriveName string    `json:"driveName"`
	PlanID    string    `json:"planId,omitempty"`
	PlanName  string    `json:"planName,omitempty"`
	State     string    `json:"state"`
	Message   string    `json:"message"`
	RunID     string    `json:"runId,omitempty"`
	At        time.Time `json:"at"`
}

// DumpState is a scheduled database dump and how it last went.
type DumpState struct {
	plan.ScheduledDump
	// Status is "", "running", "completed" or "failed".
	Status      string     `json:"status"`
	LastRun     *time.Time `json:"lastRun,omitempty"`
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	Since       time.Time  `json:"since"`
	NextRun     time.Time  `json:"nextRun"`
	Error       string     `json:"error,omitempty"`
	File        string     `json:"file,omitempty"`
	Size        uint64     `json:"size,omitempty"`
	Log         []string   `json:"log,omitempty"`
}

// Dumps is the dump schedule.
type Dumps struct {
	Dumps  []DumpState  `json:"dumps"`
	Errors []plan.Issue `json:"errors"`
}

// Disk is the space on one of the server's file systems.
type Disk struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Total uint64 `json:"totalBytes"`
	Free  uint64 `json:"freeBytes"`
	Error string `json:"error,omitempty"`
}

// ContainerState is a container as Docker describes it.
type ContainerState struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
}

// Health is the state of the server itself.
type Health struct {
	Disks []Disk `json:"disks"`
	// DumpDir is where scheduled dumps are written, for the page to name.
	DumpDir         string           `json:"dumpDir"`
	Containers      []ContainerState `json:"containers"`
	ContainersError string           `json:"containersError,omitempty"`
	// DatabaseServers are the servers on the host that plans may dump. Their
	// sockets and credentials are never included.
	DatabaseServers      []DatabaseServerState `json:"databaseServers"`
	DatabaseServersError string                `json:"databaseServersError,omitempty"`
}

// DatabaseServerState is a database server on the host, as the health page
// shows it.
type DatabaseServerState struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Error says why its socket cannot be reached; empty when it can.
	Error string `json:"error,omitempty"`
}

// Candidate is a drive shown on the formatting screen.
type Candidate struct {
	drive.Candidate
	// Confirm is what has to be typed to format it.
	Confirm string `json:"confirm"`
}

// Formatted is a newly encrypted drive. Key is its recovery key.
type Formatted struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
	Key  string `json:"key"`
}

// What an import does with one item.
const (
	ImportAdd     = "add"
	ImportReplace = "replace"
	ImportSame    = "same"
	ImportSkip    = "skip"
)

// ImportItem is one line of an import report.
type ImportItem struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`
}

// StepTypes are the installed custom step types. Scripts are never included.
type StepTypes struct {
	Types  []plan.StepType      `json:"types"`
	Errors []plan.StepTypeError `json:"errors"`
	// Network says whether scripts can reach a network.
	Network bool `json:"network"`
	// Dir is where step types are installed.
	Dir string `json:"dir"`
}
