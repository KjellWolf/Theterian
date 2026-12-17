package modules

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigDeployValidationAndRollback(t *testing.T) {
	for _, failure := range []string{"validator", "reload", "none"} {
		t.Run(failure, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "service.conf")
			if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{respond: func(command Command) Output {
				if failure == "validator" && command.Name == "nginx" || failure == "reload" && command.Name == "systemctl" {
					return Output{RC: 1}
				}
				return Output{}
			}}
			args := map[string]any{"dest": path, "content": "new\n", "mode": "0644", "validator": "nginx", "service": "nginx"}
			module := configDeployModule{}
			result, err := module.Run(&Env{Runner: runner}, args)
			if failure == "none" {
				if err != nil || !result.Changed {
					t.Fatalf("result=%+v err=%v", result, err)
				}
				if got := readFile(t, path); got != "new\n" {
					t.Fatalf("got %q", got)
				}
				if len(runner.calls) != 2 {
					t.Fatalf("calls: %v", runner.calls)
				}
				again, err := module.Run(&Env{Runner: runner}, args)
				if err != nil || again.Changed || len(runner.calls) != 2 {
					t.Fatalf("repeat=%+v err=%v calls=%v", again, err, runner.calls)
				}
				return
			}
			if err == nil {
				t.Fatal("expected failure")
			}
			if got := readFile(t, path); got != "old\n" {
				t.Fatalf("rollback content %q", got)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("rollback mode: %v, %v", info, err)
			}
			if failure == "validator" && len(runner.calls) != 1 {
				t.Fatalf("reload after failed validation: %v", runner.calls)
			}
		})
	}
}

func TestConfigDeployNewFileRollbackAndCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.conf")
	module := configDeployModule{}
	args := map[string]any{"dest": path, "content": "value", "validator": "sshd"}
	result, err := module.Run(&Env{Runner: &fakeRunner{}}, map[string]any{"dest": path, "content": "value", "check": true})
	if err != nil || !result.Changed {
		t.Fatalf("check: %+v %v", result, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("check wrote file: %v", err)
	}
	_, err = module.Run(&Env{Runner: &fakeRunner{respond: func(Command) Output { return Output{RC: 1} }}}, args)
	if err == nil {
		t.Fatal("expected validation failure")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("new file not removed: %v", err)
	}
}

func TestConfigDeployRejectsSymlinkAndServiceOptions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "target"), path); err != nil {
		t.Fatal(err)
	}
	module := configDeployModule{}
	if _, err := module.Run(&Env{}, map[string]any{"dest": path, "content": "x"}); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := module.Validate(map[string]any{"dest": filepath.Join(dir, "config"), "content": "x", "validator": "nginx", "service": "--help"}); err == nil {
		t.Fatal("service option accepted")
	}
}
