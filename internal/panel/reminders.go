package panel

// Reminders are computed from the trusted drives, the plans and the history.
// They are only shown in the panel; nothing is sent anywhere.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

// Default days after which a drive's backup is overdue.
const (
	localLimit   = 30
	offsiteLimit = 90
)

// Reminder kinds.
const (
	remindDrive    = "drive"     // a drive's backup is overdue
	remindPlan     = "plan"      // a plan is overdue
	remindSwap     = "swap"      // the offsite copy is old: swap drives
	remindAllLocal = "all_local" // no copy is kept elsewhere
	remindReturned = "returned"  // a drive recorded offsite is connected
	remindDump     = "dump"      // a scheduled database dump failed or is overdue
)

// Reminder is something the user should do.
type Reminder struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Drive   string `json:"drive,omitempty"`
	Plan    string `json:"plan,omitempty"`
}

// driveAge is how current a drive's backup is.
type driveAge struct {
	// Limit is the days after which it is overdue; 0 means never.
	Limit      int        `json:"limitDays"`
	LastBackup *time.Time `json:"lastBackup"`
	// Days since the last backup or, without one, since it was trusted.
	Days int  `json:"days"`
	Due  bool `json:"due"`
}

type planReminder struct {
	ID, Name string
	Days     int
}

// planReminders reads which plans ask to be reminded of. Whether a plan is
// valid is the runner's business.
func (s *Server) planReminders() ([]planReminder, error) {
	files, err := filepath.Glob(filepath.Join(s.cfg.PlansDir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	var out []planReminder
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".yaml")
		info, err := os.Stat(f)
		if !plan.IDPattern.MatchString(id) || err != nil || info.Size() > plan.MaxSize {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var doc struct {
			Name string `yaml:"name"`
			Days int    `yaml:"remind_after_days"`
		}
		if yaml.Unmarshal(data, &doc) != nil || doc.Days < 1 || doc.Days > 3650 {
			continue
		}
		out = append(out, planReminder{id, doc.Name, doc.Days})
	}
	return out, nil
}

func daysBetween(from, to time.Time) int { return max(int(to.Sub(from)/(24*time.Hour)), 0) }

func plural(n int) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}

func reminders(drives []runnerapi.TrustedState, plans []planReminder, byDrive, byPlan map[string]runnerapi.Run, now time.Time) ([]Reminder, map[string]driveAge) {
	out := []Reminder{}
	ages := map[string]driveAge{}
	var local, offsite int
	for _, d := range drives {
		a := driveAge{Limit: localLimit}
		switch d.Location {
		case trust.Local:
			local++
		case trust.Offsite:
			offsite++
			a.Limit = offsiteLimit
		}
		if d.RemindAfterDays != nil {
			a.Limit = *d.RemindAfterDays
		}
		since, known := time.Time{}, false
		if run, ok := byDrive[d.UUID]; ok {
			at := run.StartedAt
			a.LastBackup, since, known = &at, at, true
		} else if added, err := time.ParseInLocation("2006-01-02", d.Added, now.Location()); err == nil {
			since, known = added, true
		}
		if known {
			a.Days = daysBetween(since, now)
		}
		a.Due = known && a.Limit > 0 && a.Days >= a.Limit
		ages[d.UUID] = a

		age := "its last backup is " + plural(a.Days) + " old"
		if a.LastBackup == nil {
			age = "it has had no backup in the " + plural(a.Days) + " since it was trusted"
		}
		away := d.Location == trust.Offsite && !d.Connected
		if d.Location == trust.Offsite && d.Connected {
			out = append(out, Reminder{Kind: remindReturned, Drive: d.Name,
				Message: fmt.Sprintf("%s is recorded as offsite but is connected. If it is back, mark it as local.", d.Name)})
		}
		switch {
		case a.Due && away:
			out = append(out, Reminder{Kind: remindSwap, Drive: d.Name,
				Message: fmt.Sprintf("Time to swap drives: %s is offsite and %s. Bring it back, back it up and take another drive away.", d.Name, age)})
		case a.Due:
			out = append(out, Reminder{Kind: remindDrive, Drive: d.Name,
				Message: fmt.Sprintf("Back up to %s: %s (limit %s).", d.Name, age, plural(a.Limit))})
		}
	}
	if local >= 2 && offsite == 0 {
		out = append(out, Reminder{Kind: remindAllLocal,
			Message: "All your backup drives are recorded as local. Take one somewhere else, then mark it as offsite."})
	}
	for _, p := range plans {
		run, ok := byPlan[p.ID]
		switch {
		case !ok:
			out = append(out, Reminder{Kind: remindPlan, Plan: p.ID, Message: fmt.Sprintf("Plan “%s” has never completed.", p.Name)})
		case daysBetween(run.StartedAt, now) >= p.Days:
			out = append(out, Reminder{Kind: remindPlan, Plan: p.ID,
				Message: fmt.Sprintf("Plan “%s” last completed %s ago (limit %s).", p.Name, plural(daysBetween(run.StartedAt, now)), plural(p.Days))})
		}
	}
	return out, ages
}

// dumpReminders reports scheduled dumps that failed, or have not succeeded for
// two of their periods.
func dumpReminders(dumps []runnerapi.DumpState, fileError string, now time.Time) []Reminder {
	var out []Reminder
	if fileError != "" {
		out = append(out, Reminder{Kind: remindDump, Message: "The database dump schedule has an error: " + fileError})
	}
	for _, d := range dumps {
		period := 24 * time.Hour
		if d.Every != "day" {
			period = 7 * 24 * time.Hour
		}
		last := d.Since
		if d.LastSuccess != nil {
			last = *d.LastSuccess
		}
		switch {
		case d.Status == runnerapi.StatusFailed:
			out = append(out, Reminder{Kind: remindDump, Message: fmt.Sprintf("The scheduled dump “%s” failed: %s", d.Name, d.Error)})
		case !last.IsZero() && now.Sub(last) > 2*period:
			out = append(out, Reminder{Kind: remindDump, Message: fmt.Sprintf("The scheduled dump “%s” is overdue.", d.Name)})
		}
	}
	return out
}
