package modules

import (
	"path/filepath"
	"testing"
)

// useRebootMarker points the module at a marker path that the test controls.
func useRebootMarker(t *testing.T, path string) {
	t.Helper()
	previous := rebootRequiredFile
	rebootRequiredFile = path
	t.Cleanup(func() { rebootRequiredFile = previous })
}

func TestRebootRequiredFromMarkerFile(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "reboot-required")
	mustWrite(t, marker, "*** System restart required ***\n")
	useRebootMarker(t, marker)

	runner := &fakeRunner{available: map[string]bool{}}
	if !runModule(t, "reboot_required", newFakeEnv(runner), nil).Changed {
		t.Fatal("marker file should request a reboot")
	}
}

func TestRebootNotRequiredWithoutSignal(t *testing.T) {
	useRebootMarker(t, filepath.Join(t.TempDir(), "missing"))

	runner := &fakeRunner{available: map[string]bool{}}
	if runModule(t, "reboot_required", newFakeEnv(runner), nil).Changed {
		t.Fatal("host without marker or checker should not reboot")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("no checker is available, got %d calls", len(runner.calls))
	}
}

func TestRebootRequiredFromNeedsRestartingExitCode(t *testing.T) {
	useRebootMarker(t, filepath.Join(t.TempDir(), "missing"))

	runner := &fakeRunner{available: map[string]bool{"needs-restarting": true}}
	runner.respond = func(Command) Output { return Output{RC: 1} }
	if !runModule(t, "reboot_required", newFakeEnv(runner), nil).Changed {
		t.Fatal("rc 1 should request a reboot")
	}
	if got := lastCommand(t, runner); got != "needs-restarting -r" {
		t.Fatalf("unexpected command: %s", got)
	}

	runner.respond = func(Command) Output { return Output{RC: 0} }
	if runModule(t, "reboot_required", newFakeEnv(runner), nil).Changed {
		t.Fatal("rc 0 should not request a reboot")
	}
}

func TestRebootRequiredFromZypperExitCode(t *testing.T) {
	useRebootMarker(t, filepath.Join(t.TempDir(), "missing"))

	runner := &fakeRunner{available: map[string]bool{"zypper": true}}
	runner.respond = func(Command) Output { return Output{RC: 102} }
	if !runModule(t, "reboot_required", newFakeEnv(runner), nil).Changed {
		t.Fatal("zypper rc 102 should request a reboot")
	}
	if got := lastCommand(t, runner); got != "zypper -n needs-rebooting" {
		t.Fatalf("unexpected command: %s", got)
	}
}
