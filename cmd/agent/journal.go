package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"thetherian/internal/playbook/expr"
)

// rebootAwaitTimeout limits how long a run waits for the agent to be stopped by a reboot.
const rebootAwaitTimeout = 10 * time.Minute

// errAwaitReboot stops a run after a reboot was triggered. The remaining steps run after the reconnect.
var errAwaitReboot = errors.New("warte auf Reboot")

// shutdownSignal receives SIGINT and SIGTERM. main registers it before the first registration.
var shutdownSignal = make(chan os.Signal, 1)

// journalEntry records one decision of a run in execution order. After a reboot the journal is replayed
// instead of evaluating conditions again, so the run continues where it stopped.
type journalEntry struct {
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Branch  bool            `json:"branch,omitempty"`
	Outcome *journalOutcome `json:"outcome,omitempty"`
}

// journalOutcome is the recorded result of one task execution.
type journalOutcome struct {
	Result  map[string]any `json:"result,omitempty"`
	Facts   map[string]any `json:"facts,omitempty"`
	Changed bool           `json:"changed,omitempty"`
	Skipped bool           `json:"skipped,omitempty"`
	Failed  bool           `json:"failed,omitempty"`
	Control string         `json:"control,omitempty"`
	Error   string         `json:"error,omitempty"`
}

func journalOutcomeOf(out outcome) *journalOutcome {
	recorded := &journalOutcome{
		Result:  out.result,
		Facts:   out.facts,
		Changed: out.changed,
		Skipped: out.skipped,
		Failed:  out.failed,
		Control: out.control,
	}
	// The reboot itself is recorded as completed, so a replay never triggers it again.
	if out.control == "await_reboot" {
		recorded.Control = ""
	}
	if out.err != nil {
		recorded.Error = out.err.Error()
	}
	return recorded
}

func (o *journalOutcome) restore() outcome {
	out := outcome{
		result:   o.Result,
		facts:    o.Facts,
		changed:  o.Changed,
		skipped:  o.Skipped,
		failed:   o.Failed,
		control:  o.Control,
		replayed: true,
	}
	if out.result == nil {
		out.result = map[string]any{}
	}
	if o.Error != "" {
		out.err = errors.New(o.Error)
	}
	return out
}

// replaying reports whether the run is still restoring decisions recorded before the reboot.
func (e *engine) replaying() bool {
	return e.cursor < len(e.replay)
}

// consume returns the next recorded entry while replaying. The entry must match the current position.
func (e *engine) consume(kind, name string) (journalEntry, error) {
	entry := e.replay[e.cursor]
	if entry.Kind != kind || entry.Name != name {
		return journalEntry{}, fmt.Errorf("Wiederaufnahme nach Reboot nicht m\u00f6glich: erwartet %s %q, gespeichert ist %s %q", kind, name, entry.Kind, entry.Name)
	}
	e.cursor++
	e.journal = append(e.journal, entry)
	return entry, nil
}

func (e *engine) record(entry journalEntry) {
	e.journal = append(e.journal, entry)
}

// branch evaluates an if-condition. While replaying, the decision recorded before the reboot is used.
func (e *engine) branch(condition string, scope map[string]any) (bool, error) {
	if e.replaying() {
		entry, err := e.consume("branch", condition)
		return entry.Branch, err
	}
	ok, err := expr.Condition(condition, scope)
	if err != nil {
		return false, fmt.Errorf("Bedingung %q: %w", condition, err)
	}
	e.record(journalEntry{Kind: "branch", Name: condition, Branch: ok})
	return ok, nil
}

// awaitReboot blocks after a reboot was triggered. The agent is normally stopped here by the shutdown.
// Without a stop the run fails after rebootAwaitTimeout.
func awaitReboot() error {
	select {
	case <-shutdownSignal:
		slog.Info("agent stopped while waiting for reboot")
		os.Exit(0)
	case <-time.After(rebootAwaitTimeout):
	}
	return errors.New("nach dem Reboot-Auftrag wurde der Agent nicht neu gestartet")
}
