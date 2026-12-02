package main

import "testing"

func TestOwnerIDs(t *testing.T) {
	for in, want := range map[string]string{"": "", "1000:1000": "1000:1000", "0:5": "0:5", "root:0": "0:0"} {
		got, err := ownerIDs(in)
		if err != nil || got != want {
			t.Errorf("ownerIDs(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"1000", ":1000", "1000:", "no-such-user-here:0", "0:no-such-group-here"} {
		if got, err := ownerIDs(in); err == nil {
			t.Errorf("ownerIDs(%q) = %q, want an error", in, got)
		}
	}
}

func TestGroupID(t *testing.T) {
	if n, err := groupID("42"); err != nil || n != 42 {
		t.Errorf("groupID(42) = %d, %v", n, err)
	}
	if n, err := groupID("root"); err != nil || n != 0 {
		t.Errorf("groupID(root) = %d, %v", n, err)
	}
}
