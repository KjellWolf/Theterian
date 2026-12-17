package modules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeRunner struct {
	available map[string]bool
	calls     []Command
	respond   func(Command) Output
}

func (f *fakeRunner) Has(program string) bool { return f.available[program] }

func (f *fakeRunner) Run(command Command) (Output, error) {
	f.calls = append(f.calls, command)
	if f.respond != nil {
		return f.respond(command), nil
	}
	return Output{}, nil
}

func runModule(t *testing.T, name string, env *Env, args map[string]any) Result {
	t.Helper()
	module, ok := Lookup(name)
	if !ok {
		t.Fatalf("module %s is not registered", name)
	}
	if err := module.Validate(args); err != nil {
		t.Fatalf("validate %s: %v", name, err)
	}
	result, err := module.Run(env, args)
	if err != nil {
		t.Fatalf("run %s: %v", name, err)
	}
	return result
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lastCommand(t *testing.T, runner *fakeRunner) string {
	t.Helper()
	if len(runner.calls) == 0 {
		t.Fatal("no command was run")
	}
	last := runner.calls[len(runner.calls)-1]
	return last.Name + " " + strings.Join(last.Args, " ")
}

func TestAssembleIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.txt"), "one\n")
	mustWrite(t, filepath.Join(dir, "b.txt"), "two\n")
	dest := filepath.Join(t.TempDir(), "out.txt")
	args := map[string]any{"src": dir, "dest": dest, "delimiter": "--"}
	if first := runModule(t, "assemble", &Env{}, args); !first.Changed {
		t.Fatal("first run should write the destination")
	}
	content, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "one\n--\ntwo\n" {
		t.Fatalf("unexpected content %q", content)
	}
	if second := runModule(t, "assemble", &Env{}, args); second.Changed {
		t.Fatal("second run should not change anything")
	}
}

func TestIncludeVarsLoadsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vars.yml")
	mustWrite(t, path, "port: 8080\nnames: [a, b]\n")
	result := runModule(t, "include_vars", &Env{}, map[string]any{"file": path})
	if result.Facts["port"] != 8080 {
		t.Fatalf("unexpected facts: %v", result.Facts)
	}
}

func TestIncludeVarsRejectsDepth(t *testing.T) {
	module, _ := Lookup("include_vars")
	if err := module.Validate(map[string]any{"file": "x.yml", "depth": 1}); err == nil {
		t.Fatal("expected depth to be rejected")
	}
}

func TestIptablesAppendsMissingRule(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"iptables": true}}
	runner.respond = func(c Command) Output {
		if c.Args[2] == "-C" {
			return Output{RC: 1}
		}
		return Output{}
	}
	args := map[string]any{"chain": "INPUT", "protocol": "tcp", "destination_port": "22", "jump": "ACCEPT"}
	if result := runModule(t, "iptables", newFakeEnv(runner), args); !result.Changed {
		t.Fatal("missing rule should be appended")
	}
	if got := lastCommand(t, runner); got != "iptables -t filter -A INPUT -p tcp --dport 22 -j ACCEPT" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestIptablesKeepsExistingRule(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"iptables": true}}
	runner.respond = func(Command) Output { return Output{RC: 0} }
	args := map[string]any{"chain": "INPUT", "jump": "DROP"}
	if result := runModule(t, "iptables", newFakeEnv(runner), args); result.Changed {
		t.Fatal("existing rule should not change")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected only the check command, got %d calls", len(runner.calls))
	}
}

func TestDpkgSelectionsUnchanged(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"dpkg": true}}
	runner.respond = func(Command) Output { return Output{Stdout: "openssh-server\tinstall\n"} }
	args := map[string]any{"name": "openssh-server", "selection": "install"}
	if result := runModule(t, "dpkg_selections", newFakeEnv(runner), args); result.Changed {
		t.Fatal("matching selection should not change")
	}
}

func TestDebconfUnchangedWhenValueMatches(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"debconf-get-selections": true}}
	runner.respond = func(Command) Output { return Output{Stdout: "tzdata\ttzdata/Areas\tselect\tEurope\n"} }
	args := map[string]any{"name": "tzdata", "question": "tzdata/Areas", "vtype": "select", "value": "Europe"}
	if result := runModule(t, "debconf", newFakeEnv(runner), args); result.Changed {
		t.Fatal("matching value should not change")
	}
}

func TestSysvinitStartsStoppedService(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"service": true}}
	runner.respond = func(c Command) Output {
		if c.Args[1] == "status" {
			return Output{RC: 3}
		}
		return Output{}
	}
	args := map[string]any{"name": "ssh", "state": "started"}
	if result := runModule(t, "sysvinit", newFakeEnv(runner), args); !result.Changed {
		t.Fatal("stopped service should be started")
	}
	if got := lastCommand(t, runner); got != "service ssh start" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestHostnameUsesHostnamectl(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"hostname": true, "hostnamectl": true}}
	runner.respond = func(c Command) Output {
		if c.Name == "hostname" && len(c.Args) == 0 {
			return Output{Stdout: "old\n"}
		}
		return Output{}
	}
	args := map[string]any{"name": "new"}
	if result := runModule(t, "hostname", newFakeEnv(runner), args); !result.Changed {
		t.Fatal("different hostname should be set")
	}
	if got := lastCommand(t, runner); got != "hostnamectl set-hostname new" {
		t.Fatalf("unexpected command: %s", got)
	}
}

func TestServiceFactsParsesSystemctl(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"systemctl": true}}
	runner.respond = func(c Command) Output {
		switch c.Args[0] {
		case "list-units":
			return Output{Stdout: "ssh.service loaded active running OpenSSH server\ncron.service loaded failed failed Cron\n"}
		case "list-unit-files":
			return Output{Stdout: "ssh.service enabled enabled\n"}
		}
		return Output{}
	}
	result := runModule(t, "service_facts", newFakeEnv(runner), nil)
	services, ok := result.Facts["services"].(map[string]any)
	if !ok {
		t.Fatalf("unexpected facts: %v", result.Facts)
	}
	ssh := services["ssh.service"].(map[string]any)
	cron := services["cron.service"].(map[string]any)
	if ssh["state"] != "running" || ssh["status"] != "enabled" {
		t.Fatalf("unexpected ssh entry: %v", ssh)
	}
	if cron["state"] != "failed" {
		t.Fatalf("unexpected cron entry: %v", cron)
	}
}

func TestDeb822StanzaContent(t *testing.T) {
	content := deb822Stanza(map[string]any{"name": "x", "uris": "https://a.example", "suites": "stable", "components": "main"})
	for _, expected := range []string{"Types: deb\n", "URIs: https://a.example\n", "Suites: stable\n", "Components: main\n"} {
		if !strings.Contains(content, expected) {
			t.Fatalf("missing %q in %q", expected, content)
		}
	}
	if strings.Contains(content, "Enabled") {
		t.Fatalf("enabled repository should not set Enabled: %q", content)
	}
}

func TestUnsupportedModulesAreRejected(t *testing.T) {
	for _, name := range []string{"fetch", "add_host", "group_by", "expect", "apt_rpm", "validate_argument_spec", "async_status"} {
		module, ok := Lookup(name)
		if !ok {
			t.Fatalf("%s should be registered to explain the rejection", name)
		}
		if err := module.Validate(nil); err == nil {
			t.Fatalf("%s should be rejected", name)
		}
		if _, err := module.Run(&Env{}, nil); err == nil {
			t.Fatalf("%s should fail at run time", name)
		}
	}
}

func newFakeEnv(runner *fakeRunner) *Env {
	return &Env{Runner: runner}
}
