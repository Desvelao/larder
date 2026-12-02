package plan

import "testing"

func TestCheckDataDir(t *testing.T) {
	for _, dir := range []string{DefaultDataDir, "/data", "/mnt/my files"} {
		if err := CheckDataDir(dir); err != nil {
			t.Errorf("%q: %v", dir, err)
		}
	}
	for _, dir := range []string{"", "/", "data", "./data", "/data/", "//data", "/srv/../data", "/srv/./data"} {
		if CheckDataDir(dir) == nil {
			t.Errorf("%q was accepted", dir)
		}
	}
}

func TestParseSourceDirs(t *testing.T) {
	for in, want := range map[string]int{"": 0, " , ": 0, "/mnt/media": 1, "/mnt/media, /home/me/photos,": 2} {
		got, err := ParseSourceDirs(in)
		if err != nil || len(got) != want {
			t.Errorf("%q: %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"/", "media", "/mnt/../etc", "/mnt/media/", "/mnt/media,/mnt/media"} {
		if _, err := ParseSourceDirs(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}
