package panel

import (
	"fmt"
	"testing"

	"server-backup/internal/runnerapi"
)

func TestRunsArePaged(t *testing.T) {
	r := newRig(t)
	var runs []runnerapi.Run
	for i := range 5 {
		runs = append(runs, runnerapi.Run{ID: fmt.Sprintf("2026010%d-000000-abcdef", i+1)})
	}
	if err := r.s.store.SaveRuns(runs); err != nil {
		t.Fatal(err)
	}
	ids := func(before string, limit int) string {
		list, err := r.s.store.RunsBefore(before, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out string
		for _, x := range list {
			out += x.ID[7:8]
		}
		return out
	}
	if got := ids("", 2); got != "54" {
		t.Errorf("newest: %s", got)
	}
	if got := ids("20260104-000000-abcdef", 2); got != "32" {
		t.Errorf("older: %s", got)
	}
	if got := ids("20260101-000000-abcdef", 2); got != "" {
		t.Errorf("past the end: %s", got)
	}
}
