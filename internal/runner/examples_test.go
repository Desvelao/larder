package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// If Docker cannot be asked, the pause-container example must not claim that it
// paused or unpaused anything.
func TestPauseContainerExampleFailsWithoutDocker(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is needed")
	}
	state := t.TempDir()
	write(t, filepath.Join(state, "ours"), "")
	for _, script := range []string{"run.sh", "undo.sh"} {
		cmd := exec.Command("../../examples/step-types/pause-container/" + script)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SB_STATE_DIR=" + state, "SB_PARAM_CONTAINER=app",
			"DOCKER_SOCKET=" + filepath.Join(state, "no.sock")}
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("%s succeeded: %s", script, out)
		}
	}
}

func TestChecksumCopyExampleKeepsWhatIsOnTheDrive(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync is needed")
	}
	source, dest := t.TempDir(), t.TempDir()
	run := func() error {
		script, err := filepath.Abs("../../examples/step-types/checksum-copy/copy.sh")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(script)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "SB_PARAM_FOLDER=" + source, "SB_DEST=" + dest}
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		return err
	}
	write(t, source+"/a b.txt", "server")
	write(t, source+"/newer.txt", "server")
	write(t, dest+"/newer.txt", "drive")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(dest+"/newer.txt", later, later); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil || read(t, dest+"/a b.txt") != "server" || read(t, dest+"/newer.txt") != "drive" {
		t.Fatalf("%v", err)
	}
	// A folder on the server where the drive has a file.
	write(t, source+"/thing/inside.txt", "new")
	write(t, dest+"/thing", "keep me")
	if err := run(); err == nil || read(t, dest+"/thing") != "keep me" {
		t.Fatalf("%v", err)
	}
}
