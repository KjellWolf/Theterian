package modules

import "testing"

func TestZypperInstallsMissingPackage(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"zypper": true, "rpm": true}}
	runner.respond = func(c Command) Output {
		if c.Name == "rpm" {
			return Output{RC: 1}
		}
		return Output{Stdout: "Installing: nginx\n"}
	}
	if !runModule(t, "zypper", newFakeEnv(runner), map[string]any{"name": "nginx"}).Changed {
		t.Fatal("Installation muss als Änderung gemeldet werden")
	}
	if got := lastCommand(t, runner); got != "zypper --non-interactive install nginx" {
		t.Fatalf("unerwarteter Befehl: %s", got)
	}
}

func TestZypperSkipsInstalledPackage(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"zypper": true, "rpm": true}}
	runner.respond = func(Command) Output { return Output{RC: 0} }
	if runModule(t, "zypper", newFakeEnv(runner), map[string]any{"name": "nginx"}).Changed {
		t.Fatal("installiertes Paket darf nicht geändert werden")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("nur die Statusprüfung erwartet, erhalten %d Aufrufe", len(runner.calls))
	}
}

func TestZypperUpgradeUsesUpdateAndDup(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"zypper": true}}
	runner.respond = func(Command) Output { return Output{Stdout: "Nothing to do.\n"} }
	if runModule(t, "zypper", newFakeEnv(runner), map[string]any{"upgrade": "safe"}).Changed {
		t.Fatal("leeres Update darf nicht als Änderung gelten")
	}
	if got := lastCommand(t, runner); got != "zypper --non-interactive update" {
		t.Fatalf("safe muss update nutzen, erhalten: %s", got)
	}
	runModule(t, "zypper", newFakeEnv(runner), map[string]any{"upgrade": "full"})
	if got := lastCommand(t, runner); got != "zypper --non-interactive dup" {
		t.Fatalf("full muss dup nutzen, erhalten: %s", got)
	}
}

func TestTimesyncEnablesNTPOnce(t *testing.T) {
	runner := &fakeRunner{available: map[string]bool{"timedatectl": true}}
	runner.respond = func(c Command) Output {
		if len(c.Args) > 0 && c.Args[0] == "show" {
			return Output{Stdout: "no\n"}
		}
		return Output{}
	}
	if !runModule(t, "timesync", newFakeEnv(runner), map[string]any{}).Changed {
		t.Fatal("aktivierte Zeitsynchronisation muss als Änderung gelten")
	}
	if got := lastCommand(t, runner); got != "timedatectl set-ntp true" {
		t.Fatalf("unerwarteter Befehl: %s", got)
	}

	runner.calls = nil
	runner.respond = func(Command) Output { return Output{Stdout: "yes\n"} }
	if runModule(t, "timesync", newFakeEnv(runner), map[string]any{"enabled": true}).Changed {
		t.Fatal("bereits aktive Zeitsynchronisation darf nicht geändert werden")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("nur die Statusprüfung erwartet, erhalten %d Aufrufe", len(runner.calls))
	}
}
