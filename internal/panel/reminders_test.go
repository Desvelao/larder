package panel

import (
	"os"
	"slices"
	"testing"
	"time"

	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

func TestReminders(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ago := func(days int) runnerapi.Run { return runnerapi.Run{StartedAt: now.AddDate(0, 0, -days)} }
	number := func(n int) *int { return &n }
	type d = trust.Drive
	state := func(x d, connected bool) runnerapi.TrustedState {
		if x.UUID == "" {
			x.UUID = x.Name
		}
		return runnerapi.TrustedState{Drive: x, Connected: connected}
	}
	for name, tc := range map[string]struct {
		drives []runnerapi.TrustedState
		backup map[string]runnerapi.Run
		want   []string
	}{
		"fresh":                  {[]runnerapi.TrustedState{state(d{Name: "a", Added: "2026-11-30"}, false)}, nil, nil},
		"never backed up":        {[]runnerapi.TrustedState{state(d{Name: "a", Added: "2026-10-01"}, false)}, nil, []string{"drive"}},
		"within 30 days":         {[]runnerapi.TrustedState{state(d{Name: "a"}, false)}, map[string]runnerapi.Run{"a": ago(29)}, nil},
		"local overdue":          {[]runnerapi.TrustedState{state(d{Name: "a", Location: "local"}, false)}, map[string]runnerapi.Run{"a": ago(30)}, []string{"drive"}},
		"offsite default is 90":  {[]runnerapi.TrustedState{state(d{Name: "a", Location: "offsite"}, false)}, map[string]runnerapi.Run{"a": ago(89)}, nil},
		"offsite overdue: swap":  {[]runnerapi.TrustedState{state(d{Name: "a", Location: "offsite"}, false)}, map[string]runnerapi.Run{"a": ago(90)}, []string{"swap"}},
		"own limit":              {[]runnerapi.TrustedState{state(d{Name: "a", RemindAfterDays: number(7)}, false)}, map[string]runnerapi.Run{"a": ago(8)}, []string{"drive"}},
		"never remind":           {[]runnerapi.TrustedState{state(d{Name: "a", RemindAfterDays: number(0)}, false)}, map[string]runnerapi.Run{"a": ago(800)}, nil},
		"offsite drive is here":  {[]runnerapi.TrustedState{state(d{Name: "a", Location: "offsite"}, true)}, map[string]runnerapi.Run{"a": ago(95)}, []string{"returned", "drive"}},
		"all local":              {[]runnerapi.TrustedState{state(d{Name: "a", Location: "local"}, false), state(d{Name: "b", Location: "local"}, false)}, nil, []string{"all_local"}},
		"one local, one offsite": {[]runnerapi.TrustedState{state(d{Name: "a", Location: "local"}, false), state(d{Name: "b", Location: "offsite"}, false)}, nil, nil},
		"single local drive":     {[]runnerapi.TrustedState{state(d{Name: "a", Location: "local"}, false)}, nil, nil},
	} {
		got, _ := reminders(tc.drives, nil, tc.backup, nil, now)
		var kinds []string
		for _, r := range got {
			kinds = append(kinds, r.Kind)
		}
		if !slices.Equal(kinds, tc.want) {
			t.Errorf("%s: got %v, want %v (%+v)", name, kinds, tc.want, got)
		}
	}
	plans := []planReminder{{"never", "N", 30}, {"old", "O", 7}, {"new", "F", 7}}
	got, _ := reminders(nil, plans, nil, map[string]runnerapi.Run{"old": ago(7), "new": ago(6)}, now)
	if len(got) != 2 || got[0].Plan != "never" || got[1].Plan != "old" {
		t.Errorf("%+v", got)
	}
}

func TestPlanReminders(t *testing.T) {
	r := newRig(t)
	for name, doc := range map[string]string{"a": "name: A\nremind_after_days: 14\n", "b": "name: B\n", "c": "not: [yaml", "d": "remind_after_days: -1\n"} {
		if err := os.WriteFile(r.plans+"/"+name+".yaml", []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.s.planReminders()
	if err != nil || len(got) != 1 || got[0] != (planReminder{"a", "A", 14}) {
		t.Fatalf("%v %+v", err, got)
	}
}
