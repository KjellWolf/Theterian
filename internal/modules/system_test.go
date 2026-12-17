package modules

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAptInstallsMissingPackage(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"apt-get": true, "dpkg-query": true}}
	runner.respond = func(c Command) Output {
		if c.Name == "dpkg-query" {
			return Output{RC: 1}
		}
		return Output{Stdout: "Setting up nginx (1.0) ...\n"}
	}
	args := map[string]any{"name": "nginx", "state": "present"}
	if !runModule(t, "apt", newFakeEnv(runner), args).Changed {
		t.Fatal("missing package should be installed")
	}
	if got := lastCommand(t, runner); got != "apt-get -y -q install nginx" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestAptSkipsInstalledPackage(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"apt-get": true, "dpkg-query": true}}
	runner.respond = func(Command) Output {
		return Output{Stdout: "install ok installed", RC: 0}
	}
	args := map[string]any{"name": "nginx", "state": "present"}
	if runModule(t, "apt", newFakeEnv(runner), args).Changed {
		t.Fatal("installed package should not change")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected only the status check, got %d calls", len(runner.calls))
	}
}

func TestUserCreatesAccountWithUseradd(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"useradd": true, "getent": true}}
	runner.respond = func(c Command) Output {
		if c.Name == "getent" {
			return Output{RC: 2}
		}
		return Output{}
	}
	args := map[string]any{"name": "deploy", "uid": "1500", "shell": "/bin/bash"}
	if !runModule(t, "user", newFakeEnv(runner), args).Changed {
		t.Fatal("missing user should be created")
	}
	if got := lastCommand(t, runner); got != "useradd -m -u 1500 -s /bin/bash deploy" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestRebootSucceedsWhenSystemdAlreadyHasRebootInProgress(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"systemctl": true}}
	runner.respond = func(Command) Output {
		return Output{RC: 1, Stderr: "Call to Reboot failed: Action reboot already in progress, refusing requested reboot operation."}
	}
	module, ok := Lookup("reboot")
	if !ok {
		t.Fatal("reboot module is not registered")
	}
	result, err := module.Run(newFakeEnv(runner), nil)
	if err != nil {
		t.Fatalf("already-running reboot should be idempotent: %v", err)
	}
	if !result.Changed {
		t.Fatal("reboot should report changed")
	}
}

func TestRebootSucceedsWhenSystemdTerminatesTheAgentProcess(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"systemctl": true}}
	runner.respond = func(Command) Output { return Output{RC: -1} }
	module, ok := Lookup("reboot")
	if !ok {
		t.Fatal("reboot module is not registered")
	}
	result, err := module.Run(newFakeEnv(runner), nil)
	if err != nil {
		t.Fatalf("process termination during reboot should be accepted: %v", err)
	}
	if !result.Changed {
		t.Fatal("reboot should report changed")
	}
}

func TestUserUnchangedWhenMatching(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"useradd": true, "getent": true, "id": true}}
	runner.respond = func(c Command) Output {
		switch c.Name {
		case "getent":
			return Output{Stdout: "deploy:x:1500:1500::/home/deploy:/bin/bash\n"}
		case "id":
			return Output{Stdout: "deploy\n"}
		}
		return Output{}
	}
	args := map[string]any{"name": "deploy", "uid": "1500", "shell": "/bin/bash", "home": "/home/deploy"}
	if runModule(t, "user", newFakeEnv(runner), args).Changed {
		t.Fatal("matching user should not change")
	}
	for _, call := range runner.calls {
		if call.Name == "usermod" || call.Name == "useradd" {
			t.Fatalf("unexpected modification command: %s", call.Name)
		}
	}
}

func TestGroupCreatesWithGid(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"groupadd": true, "getent": true}}
	runner.respond = func(c Command) Output {
		if c.Name == "getent" {
			return Output{RC: 2}
		}
		return Output{}
	}
	args := map[string]any{"name": "devs", "gid": "2000"}
	if !runModule(t, "group", newFakeEnv(runner), args).Changed {
		t.Fatal("missing group should be created")
	}
	if got := lastCommand(t, runner); got != "groupadd -g 2000 devs" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestSystemdStartsStoppedUnit(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"systemctl": true}}
	runner.respond = func(c Command) Output {
		if c.Args[0] == "is-active" {
			return Output{RC: 3}
		}
		return Output{}
	}
	args := map[string]any{"name": "nginx", "state": "started"}
	if !runModule(t, "systemd", newFakeEnv(runner), args).Changed {
		t.Fatal("stopped unit should be started")
	}
	if got := lastCommand(t, runner); got != "systemctl start nginx" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestSystemdRequiresNameOrDaemonReload(t *testing.T) {
	module, _ := Lookup("systemd")
	if err := module.Validate(map[string]any{}); err == nil {
		t.Fatal("systemd without name or daemon_reload should be rejected")
	}
}

func TestSystemdRestartFailureCollectsDiagnostics(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"systemctl": true, "journalctl": true}}
	runner.respond = func(c Command) Output {
		if len(c.Args) > 0 && c.Args[0] == "is-active" {
			return Output{RC: 0}
		}
		if c.Name == "systemctl" && len(c.Args) > 0 && c.Args[0] == "restart" {
			return Output{RC: 1, Stderr: "Job for zabbix-agent2.service failed because the control process exited with error code."}
		}
		return Output{Stdout: c.Name + " diagnostic output"}
	}
	var logs []string
	env := newFakeEnv(runner)
	env.Output = func(stream, line string) { logs = append(logs, stream+":"+line) }
	module, _ := Lookup("systemd")
	if _, err := module.Run(env, map[string]any{"name": "zabbix-agent2", "state": "restarted"}); err == nil {
		t.Fatal("failed restart should return an error")
	}
	if got := len(runner.calls); got != 4 {
		t.Fatalf("expected is-active, restart, status and journalctl; got %d calls", got)
	}
	if got := runner.calls[2].Name + " " + strings.Join(runner.calls[2].Args, " "); got != "systemctl status zabbix-agent2 --no-pager --full" {
		t.Fatalf("unexpected status command: %s", got)
	}
	if got := runner.calls[3].Name + " " + strings.Join(runner.calls[3].Args, " "); got != "journalctl -xeu zabbix-agent2 --no-pager" {
		t.Fatalf("unexpected journal command: %s", got)
	}
	if len(logs) == 0 {
		t.Fatal("diagnostic output should be forwarded to the task log")
	}
}

func TestCronWritesMarkedCrontabEntry(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"crontab": true}}
	runner.respond = func(c Command) Output {
		if len(c.Args) > 0 && c.Args[0] == "-l" {
			return Output{RC: 1}
		}
		return Output{}
	}
	args := map[string]any{"name": "backup", "job": "/usr/local/bin/backup.sh", "minute": "0", "hour": "2"}
	if !runModule(t, "cron", newFakeEnv(runner), args).Changed {
		t.Fatal("new cron entry should be written")
	}
	last := runner.calls[len(runner.calls)-1]
	want := "#Ansible: backup\n0 2 * * * /usr/local/bin/backup.sh\n"
	if last.Stdin != want {
		t.Fatalf("unexpected crontab content %q", last.Stdin)
	}
}

func TestCronFileWritesIntoCronDir(t *testing.T) {
	previous := cronDir
	cronDir = t.TempDir()
	t.Cleanup(func() { cronDir = previous })
	args := map[string]any{"name": "tmp", "cron_file": "cleanup", "job": "/bin/true", "minute": "5"}
	if !runModule(t, "cron", &Env{}, args).Changed {
		t.Fatal("cron file should be written")
	}
	got := readFile(t, filepath.Join(cronDir, "cleanup"))
	if !strings.Contains(got, "#Ansible: tmp\n5 * * * * root /bin/true\n") {
		t.Fatalf("unexpected cron file %q", got)
	}
}
