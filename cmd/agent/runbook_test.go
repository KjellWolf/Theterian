package main

import (
	"encoding/json"
	"strings"
	"testing"

	"thetherian/internal/library"
	"thetherian/internal/playbook/expr"
)

const branchBundle = `apiVersion: thetherian/v1
kind: Bundle
runbook:
  apiVersion: thetherian/v1
  kind: Runbook
  name: branch
  steps:
    - if: "flag == true"
      then:
        - module: then-mod
          version: 1
      else:
        - module: else-mod
          version: 1
    - module: after-mod
      version: 1
modules:
  - apiVersion: thetherian/v1
    kind: Module
    name: then-mod
    version: 1
    variants:
      generic:
        steps:
          - name: then-prim
            module: debug
            with:
              msg: then
  - apiVersion: thetherian/v1
    kind: Module
    name: else-mod
    version: 1
    variants:
      generic:
        steps:
          - name: else-prim
            module: debug
            with:
              msg: else
  - apiVersion: thetherian/v1
    kind: Module
    name: after-mod
    version: 1
    variants:
      generic:
        steps:
          - name: after-prim
            module: debug
            with:
              msg: after
`

const familyBundle = `apiVersion: thetherian/v1
kind: Bundle
runbook:
  apiVersion: thetherian/v1
  kind: Runbook
  name: family
  steps:
    - module: family-mod
      version: 1
modules:
  - apiVersion: thetherian/v1
    kind: Module
    name: family-mod
    version: 1
    variants:
      debian:
        steps:
          - name: debian-prim
            module: debug
            with:
              msg: debian
      rhel:
        steps:
          - name: rhel-prim
            module: debug
            with:
              msg: rhel
`

const rebootBundle = `apiVersion: thetherian/v1
kind: Bundle
runbook:
  apiVersion: thetherian/v1
  kind: Runbook
  name: reboot-resume
  steps:
    - if: "flag == true"
      then:
        - module: then-mod
          version: 1
      else:
        - module: else-mod
          version: 1
    - module: reboot-mod
      version: 1
    - module: after-mod
      version: 1
modules:
  - apiVersion: thetherian/v1
    kind: Module
    name: then-mod
    version: 1
    variants:
      generic:
        steps:
          - name: then-prim
            module: debug
            with:
              msg: then
  - apiVersion: thetherian/v1
    kind: Module
    name: else-mod
    version: 1
    variants:
      generic:
        steps:
          - name: else-prim
            module: debug
            with:
              msg: else
  - apiVersion: thetherian/v1
    kind: Module
    name: reboot-mod
    version: 1
    variants:
      generic:
        steps:
          - name: reboot-prim
            module: reboot
            with: {}
  - apiVersion: thetherian/v1
    kind: Module
    name: after-mod
    version: 1
    variants:
      generic:
        steps:
          - name: after-prim
            module: debug
            with:
              msg: after
`

func mustBundle(t *testing.T, content string) library.Bundle {
	t.Helper()
	bundle, err := library.ParseBundle([]byte(content))
	if err != nil {
		t.Fatalf("ParseBundle: %v", err)
	}
	return bundle
}

func newRunbookEngine(t *testing.T, vars map[string]any) *engine {
	t.Helper()
	e := newTestEngine(t)
	e.vars = vars
	e.facts = map[string]any{}
	return e
}

func journalNames(entries []journalEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestIfThenBranchIsTakenAndRecorded(t *testing.T) {
	bundle := mustBundle(t, branchBundle)
	e := newRunbookEngine(t, map[string]any{"flag": true})
	if err := e.runSteps(bundle, bundle.Runbook.Steps, "debian"); err != nil {
		t.Fatalf("runSteps: %v", err)
	}
	names := journalNames(e.journal)
	if !containsName(names, "then-prim") || containsName(names, "else-prim") {
		t.Fatalf("falscher Zweig ausgeführt: %v", names)
	}
	if !containsName(names, "after-prim") {
		t.Fatalf("Schritt nach dem if fehlt: %v", names)
	}
	if e.journal[0].Kind != "branch" || e.journal[0].Name != "flag == true" || !e.journal[0].Branch {
		t.Fatalf("Verzweigung nicht im Journal: %+v", e.journal[0])
	}
}

func TestIfElseBranchIsTaken(t *testing.T) {
	bundle := mustBundle(t, branchBundle)
	e := newRunbookEngine(t, map[string]any{"flag": false})
	if err := e.runSteps(bundle, bundle.Runbook.Steps, "debian"); err != nil {
		t.Fatalf("runSteps: %v", err)
	}
	names := journalNames(e.journal)
	if containsName(names, "then-prim") || !containsName(names, "else-prim") {
		t.Fatalf("falscher Zweig ausgeführt: %v", names)
	}
}

func TestVariantFollowsOperatingSystemFamily(t *testing.T) {
	bundle := mustBundle(t, familyBundle)

	debian := newRunbookEngine(t, map[string]any{})
	if err := debian.runSteps(bundle, bundle.Runbook.Steps, "Debian"); err != nil {
		t.Fatalf("runSteps debian: %v", err)
	}
	if names := journalNames(debian.journal); !containsName(names, "debian-prim") || containsName(names, "rhel-prim") {
		t.Fatalf("Debian-Variante falsch gewählt: %v", names)
	}

	rhel := newRunbookEngine(t, map[string]any{})
	if err := rhel.runSteps(bundle, bundle.Runbook.Steps, "RedHat"); err != nil {
		t.Fatalf("runSteps rhel: %v", err)
	}
	if names := journalNames(rhel.journal); !containsName(names, "rhel-prim") || containsName(names, "debian-prim") {
		t.Fatalf("RHEL-Variante falsch gewählt: %v", names)
	}
}

func TestReplayUsesRecordedDecisionsAndDoesNotRebootAgain(t *testing.T) {
	bundle := mustBundle(t, rebootBundle)
	// The live condition says true, but the recorded decision before the reboot was false.
	recorded := []journalEntry{
		{Kind: "branch", Name: "flag == true", Branch: false},
		{Kind: "exec", Name: "else-prim", Outcome: &journalOutcome{Result: map[string]any{"msg": "else"}, Changed: true}},
		{Kind: "exec", Name: "reboot-prim", Outcome: &journalOutcome{Result: map[string]any{"msg": "Reboot ausgelöst"}, Changed: true}},
	}
	e := newRunbookEngine(t, map[string]any{"flag": true})
	e.replay = recorded

	// The test server answers every request with 201. A reboot intent would be rejected,
	// so a successful run also shows that the reboot was not triggered again.
	if err := e.runSteps(bundle, bundle.Runbook.Steps, "debian"); err != nil {
		t.Fatalf("runSteps: %v", err)
	}
	if e.replaying() {
		t.Fatalf("Journal wurde nicht vollständig wiedergegeben")
	}
	names := journalNames(e.journal)
	want := []string{"flag == true", "else-prim", "reboot-prim", "after-prim"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("Journal nach Replay = %v, erwartet %v", names, want)
	}
	if containsName(names, "then-prim") {
		t.Fatalf("nicht aufgezeichneter Zweig wurde ausgeführt: %v", names)
	}
}

func TestReplayRejectsMismatchingJournal(t *testing.T) {
	bundle := mustBundle(t, rebootBundle)
	e := newRunbookEngine(t, map[string]any{"flag": true})
	e.replay = []journalEntry{{Kind: "exec", Name: "else-prim"}}
	if err := e.runSteps(bundle, bundle.Runbook.Steps, "debian"); err == nil {
		t.Fatalf("erwartet Fehler bei nicht passendem Journal")
	}
}

func TestJournalRoundTripKeepsDecisionsAndRestoredValues(t *testing.T) {
	entries := []journalEntry{
		{Kind: "branch", Name: "count == 2", Branch: true},
		{Kind: "exec", Name: "set", Outcome: &journalOutcome{Result: map[string]any{"count": 2}, Changed: true}},
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var restoredEntries []journalEntry
	if err := json.Unmarshal(raw, &restoredEntries); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !restoredEntries[0].Branch || restoredEntries[0].Name != "count == 2" {
		t.Fatalf("Verzweigung ging verloren: %+v", restoredEntries[0])
	}
	restored := restoredEntries[1].Outcome.restore()
	if !restored.replayed || !restored.changed {
		t.Fatalf("Ergebnis nicht korrekt wiederhergestellt: %+v", restored)
	}
	// JSON decodes numbers as float64. Conditions must still match the restored value.
	ok, err := expr.Condition("count == 2", map[string]any{"count": restored.result["count"]})
	if err != nil || !ok {
		t.Fatalf("Bedingung auf wiederhergestelltem Wert: ok=%t err=%v", ok, err)
	}
}

func TestRebootOutcomeIsRecordedAsCompleted(t *testing.T) {
	recorded := journalOutcomeOf(outcome{changed: true, control: "await_reboot"})
	if recorded.Control != "" {
		t.Fatalf("await_reboot darf nicht im Journal stehen, ist aber %q", recorded.Control)
	}
	if !recorded.Changed {
		t.Fatalf("Änderung des Reboots fehlt im Journal")
	}
}
