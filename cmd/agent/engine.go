package main

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"thetherian/internal/library"
	"thetherian/internal/modules"
	"thetherian/internal/playbook"
	"thetherian/internal/playbook/expr"
)

var errEndPlay = errors.New("end_play angefordert")

// interrupted reports whether a run stops without running rescue or always sections.
func interrupted(err error) bool {
	return errors.Is(err, errEndPlay) || errors.Is(err, errAwaitReboot)
}

const defaultMinimumUptimeBeforeReboot = 5 * 60

// engine runs the plays of one playbook and reports every step to the server.
type engine struct {
	configuration agentConfig
	task          taskCommand
	runner        modules.Runner
	facts         map[string]any
	vars          map[string]any
	handlers      []playbook.Task
	notified      map[string]bool
	rebooting     bool
	// journal holds every decision of this run in execution order and is sent with a reboot.
	journal []journalEntry
	// replay holds the journal entries that are restored after a reboot; cursor points to the next one.
	replay []journalEntry
	cursor int
	// lastAction names the most recent module call and is used as default text of End Fail.
	lastAction string
}

// outcome is the result of one task execution or of a whole loop.
type outcome struct {
	result  map[string]any
	facts   map[string]any
	changed bool
	skipped bool
	failed  bool
	control string
	err     error
	// replayed marks an outcome restored from the journal after a reboot; it is not logged again.
	replayed bool
}

func executeTask(configuration agentConfig, task taskCommand) {
	executeTaskFrom(configuration, task, nil)
}

// executeTaskFrom runs a task. A non-empty resume journal continues a run after a reboot.
func executeTaskFrom(configuration agentConfig, task taskCommand, resume []journalEntry) {
	startedAt := time.Now()
	slog.Info("task received", "task_id", task.ID, "run_id", task.RunID, "playbook", task.Name, "resume", len(resume) > 0)
	run := &engine{configuration: configuration, task: task, runner: modules.ExecRunner{}, notified: map[string]bool{}, replay: resume}
	if len(resume) > 0 {
		postTaskLog(configuration, task, "system", "info", "Playbook-Run nach Reboot fortgesetzt: "+task.Name, nil)
	} else {
		run.log("system", "info", "Playbook-Run gestartet: "+task.Name)
	}
	var err error
	if task.Format == library.FormatRunbook {
		err = run.runRunbook(task.Content)
	} else {
		err = run.runPlaybook(task.Content)
	}
	if errors.Is(err, errAwaitReboot) {
		err = awaitReboot()
	}
	payload := map[string]any{"run_id": task.RunID, "success": err == nil}
	level := "info"
	if err != nil {
		payload["error"] = err.Error()
		level = "error"
		run.log("system", "error", "Task fehlgeschlagen: "+err.Error())
		if run.rebooting {
			cancelReboot(configuration, task)
			run.rebooting = false
		}
	}
	if err == nil {
		run.rebooting = false
	}
	run.log("system", level, fmt.Sprintf("Playbook-Run beendet: success=%t dauer=%s", err == nil, time.Since(startedAt).Round(time.Millisecond)))
	slog.Info("task finished", "task_id", task.ID, "run_id", task.RunID, "success", err == nil, "duration", time.Since(startedAt).String())
	postTaskResult(configuration, task.ID, payload)
}

func (e *engine) log(stream, level, message string) {
	if e.replaying() {
		return
	}
	postTaskLog(e.configuration, e.task, stream, level, message, nil)
}

func (e *engine) logTaskOutcome(task playbook.Task, stream, level, message, status string) {
	if e.replaying() {
		return
	}
	postTaskLog(e.configuration, e.task, stream, level, message, map[string]any{"task": task.Name, "status": status})
}

func (e *engine) runPlaybook(content string) error {
	if err := playbook.Validate(content); err != nil {
		return fmt.Errorf("Playbook konnte nicht interpretiert werden: %w", err)
	}
	plays, err := playbook.Parse(content)
	if err != nil {
		return err
	}
	e.log("system", "info", fmt.Sprintf("%d Play(s) erkannt", len(plays)))
	for _, play := range plays {
		if err := e.runPlay(play); err != nil {
			return err
		}
	}
	return nil
}

func (e *engine) runPlay(play playbook.Play) error {
	name := play.Name
	if name == "" {
		name = "unbenannt"
	}
	e.log("system", "info", "Play gestartet: "+name)
	e.vars = map[string]any{
		"minimum_uptime_before_reboot": defaultMinimumUptimeBeforeReboot,
	}
	maps.Copy(e.vars, play.Vars)
	e.facts = map[string]any{"is_hypervisor": false}
	e.setVars(e.facts)
	e.handlers = play.Handlers
	e.notified = map[string]bool{}
	if play.GatherFacts {
		e.gatherFacts()
	}
	for _, tag := range e.task.Tags {
		if tag == "hypervisor" {
			e.vars["is_hypervisor"] = true
			e.facts["is_hypervisor"] = true
		}
	}
	err := e.runTasks(play.Tasks)
	if errors.Is(err, errEndPlay) {
		e.log("system", "info", "end_play: Play beendet")
		return nil
	}
	if err != nil {
		return err
	}
	return e.runHandlers()
}

func (e *engine) runTasks(tasks []playbook.Task) error {
	for _, task := range tasks {
		if err := e.runTask(task); err != nil {
			return err
		}
	}
	return nil
}

func (e *engine) runTask(task playbook.Task) error {
	if task.IsBlock {
		return e.runBlock(task)
	}
	e.log("system", "info", "Schritt: "+task.Name)
	if reason, ok := e.task.Incompatible[task.Module]; ok {
		return e.skipIncompatible(task, reason)
	}
	if task.Loop != nil {
		return e.runLoop(task)
	}
	return e.finish(task, e.execute(task, nil))
}

// skipIncompatible skips a task whose module the management server rejected for this operating system.
func (e *engine) skipIncompatible(task playbook.Task, reason string) error {
	hostname, _ := os.Hostname()
	e.log("system", "warn", fmt.Sprintf("skippe [%s] auf Host %s, Grund: nicht kompatibel mit OS (%s)", task.Name, hostname, reason))
	return e.finish(task, outcome{skipped: true, result: map[string]any{"skipped": true, "changed": false, "failed": false, "msg": "nicht kompatibel mit OS"}})
}

func (e *engine) runBlock(task playbook.Task) error {
	err := e.runTasks(task.Block)
	if err != nil && !interrupted(err) && len(task.Rescue) > 0 {
		e.log("system", "warn", "block fehlgeschlagen, rescue wird ausgeführt: "+err.Error())
		err = e.runTasks(task.Rescue)
	}
	if interrupted(err) {
		return err
	}
	if alwaysErr := e.runTasks(task.Always); err == nil {
		err = alwaysErr
	}
	return err
}

func (e *engine) runLoop(task playbook.Task) error {
	scope, err := e.scope(task, nil)
	if err != nil {
		return e.finish(task, failure(err))
	}
	value, err := playbook.RenderValue(task.Loop, scope)
	if err != nil {
		return e.finish(task, failure(err))
	}
	items, ok := value.([]any)
	if !ok {
		return e.finish(task, failure(fmt.Errorf("loop erwartet eine Liste, erhalten: %T", value)))
	}
	aggregate := outcome{skipped: len(items) == 0, failed: false}
	results := make([]any, 0, len(items))
	var firstErr error
	for index, item := range items {
		extra := map[string]any{task.LoopVar: item}
		if task.IndexVar != "" {
			extra[task.IndexVar] = index
		}
		step := e.execute(task, extra)
		if step.control == "await_reboot" {
			return errAwaitReboot
		}
		entry := map[string]any{"item": item}
		maps.Copy(entry, step.result)
		results = append(results, entry)
		aggregate.changed = aggregate.changed || step.changed
		if step.failed {
			aggregate.failed = true
			if !task.IgnoreErrors {
				firstErr = step.err
				break
			}
		}
	}
	aggregate.err = firstErr
	aggregate.result = map[string]any{"changed": aggregate.changed, "failed": aggregate.failed, "results": results, "msg": "All items completed"}
	if aggregate.failed {
		aggregate.result["msg"] = "One or more items failed"
	}
	return e.finish(task, aggregate)
}

// execute runs one task once with the given loop variables and returns its outcome.
// While replaying after a reboot, the recorded outcome is returned and nothing is executed.
func (e *engine) execute(task playbook.Task, extra map[string]any) outcome {
	if e.replaying() {
		entry, err := e.consume("exec", task.Name)
		if err != nil {
			return failure(err)
		}
		if entry.Outcome == nil {
			return failure(fmt.Errorf("Wiederaufnahme nach Reboot nicht möglich: Ergebnis zu %q fehlt", task.Name))
		}
		return entry.Outcome.restore()
	}
	out := e.executeLive(task, extra)
	e.record(journalEntry{Kind: "exec", Name: task.Name, Outcome: journalOutcomeOf(out)})
	return out
}

func (e *engine) executeLive(task playbook.Task, extra map[string]any) outcome {
	scope, err := e.scope(task, extra)
	if err != nil {
		return failure(err)
	}
	for _, condition := range task.When {
		ok, err := expr.Condition(condition, scope)
		if err != nil {
			return failure(fmt.Errorf("Bedingung %q: %w", condition, err))
		}
		if !ok {
			return outcome{skipped: true, result: map[string]any{"skipped": true, "changed": false, "failed": false, "msg": "Bedingung nicht erfüllt"}}
		}
	}
	args, err := playbook.RenderArgs(task.Module, task.Args, scope)
	if err != nil {
		return failure(err)
	}
	module, ok := modules.Lookup(task.Module)
	if !ok {
		return failure(fmt.Errorf("Modul %q wird nicht unterstützt", task.Module))
	}
	if err := module.Validate(args); err != nil {
		return failure(err)
	}
	if task.Module == "reboot" {
		// Der Reboot gilt als erledigt, sobald er ausgelöst ist. Nach dem Neustart wird er nicht erneut ausgeführt.
		pending := journalEntry{Kind: "exec", Name: task.Name, Outcome: &journalOutcome{Result: map[string]any{"changed": true, "failed": false, "msg": "Reboot ausgelöst"}, Changed: true}}
		if err := postRebootIntent(e.configuration, e.task, args, append(slices.Clone(e.journal), pending)); err != nil {
			return failure(err)
		}
		e.logTaskOutcome(task, "system", "info", "Warte auf Reconnect nach Reboot", "waiting")
		e.rebooting = true
	}
	env := &modules.Env{
		Runner:    e.runner,
		Facts:     e.factsFunc(),
		Lookup:    func(name string) (any, bool) { value, found := scope[name]; return value, found },
		Condition: func(source string) (bool, error) { return expr.Condition(source, scope) },
		Output:    func(stream, line string) { e.log(stream, "info", line) },
	}
	res, runErr := module.Run(env, args)
	out := outcome{
		result:  map[string]any{},
		facts:   res.Facts,
		changed: res.Changed,
		skipped: res.Skipped,
		control: res.Control,
		failed:  runErr != nil,
		err:     runErr,
	}
	maps.Copy(out.result, res.Data)
	if res.Message != "" {
		out.result["msg"] = res.Message
	}
	if runErr != nil {
		out.result["msg"] = runErr.Error()
	}
	if len(task.ChangedWhen) > 0 || len(task.FailedWhen) > 0 {
		resultScope := maps.Clone(scope)
		resultScope["result"] = out.result
		if task.Register != "" {
			resultScope[task.Register] = out.result
		}
		if len(task.ChangedWhen) > 0 {
			changed, err := allTrue(task.ChangedWhen, resultScope)
			if err != nil {
				return failure(err)
			}
			out.changed = changed
		}
		if len(task.FailedWhen) > 0 {
			failed, err := allTrue(task.FailedWhen, resultScope)
			if err != nil {
				return failure(err)
			}
			out.failed = failed
			out.err = nil
			if failed {
				out.err = errors.New("failed_when erfüllt")
				if runErr != nil {
					out.err = runErr
				}
			}
		}
	}
	if task.Module == "reboot" && runErr == nil && !out.failed {
		out.control = "await_reboot"
	}
	out.result["changed"] = out.changed
	out.result["failed"] = out.failed
	return out
}

func (e *engine) finish(task playbook.Task, out outcome) error {
	if out.failed && out.err == nil {
		out.err = errors.New("Task fehlgeschlagen")
	}
	if out.facts != nil && !out.failed {
		e.setVars(out.facts)
		if e.facts == nil {
			e.facts = map[string]any{}
		}
		maps.Copy(e.facts, out.facts)
		e.vars["ansible_facts"] = canonicalFacts(e.facts)
	}
	if task.Register != "" {
		e.vars[task.Register] = out.result
	}
	if out.changed && !out.skipped {
		for _, name := range task.Notify {
			e.notified[name] = true
		}
	}
	if !out.replayed {
		e.logOutcome(task, out)
	}
	switch out.control {
	case "await_reboot":
		return errAwaitReboot
	case "flush_handlers":
		if err := e.runHandlers(); err != nil {
			return err
		}
	case "end_play":
		return errEndPlay
	}
	if !out.failed {
		return nil
	}
	if task.IgnoreErrors {
		e.log("system", "warn", "ignore_errors aktiviert: Playbook wird fortgesetzt")
		return nil
	}
	return out.err
}

func (e *engine) logOutcome(task playbook.Task, out outcome) {
	status, level := "ok", "info"
	switch {
	case out.skipped:
		status = "übersprungen"
	case out.failed:
		status, level = "fehlgeschlagen", "error"
	case out.changed:
		status = "geändert"
	}
	message := "Ergebnis: " + status
	if msg, ok := out.result["msg"].(string); ok && msg != "" && (out.failed || out.skipped) {
		message += ": " + msg
	}
	e.logTaskOutcome(task, "system", level, message, status)
}

func (e *engine) runHandlers() error {
	for _, handler := range e.handlers {
		if !e.notified[handler.Name] {
			continue
		}
		delete(e.notified, handler.Name)
		if err := e.runTask(handler); err != nil {
			return err
		}
	}
	return nil
}

// scope combines play variables, task variables and extra variables such as loop items.
func (e *engine) scope(task playbook.Task, extra map[string]any) (map[string]any, error) {
	scope := make(map[string]any, len(e.vars))
	maps.Copy(scope, e.vars)
	if len(task.Vars) > 0 {
		rendered, err := playbook.RenderValue(task.Vars, scope)
		if err != nil {
			return nil, fmt.Errorf("vars: %w", err)
		}
		maps.Copy(scope, rendered.(map[string]any))
	}
	maps.Copy(scope, extra)
	return scope, nil
}

func (e *engine) setVars(values map[string]any) {
	maps.Copy(e.vars, values)
}

func (e *engine) gatherFacts() {
	e.facts = collectFacts(e.runner)
	e.setVars(e.facts)
	e.vars["ansible_facts"] = canonicalFacts(e.facts)
}

func canonicalFacts(facts map[string]any) map[string]any {
	canonical := make(map[string]any, len(facts))
	for name, value := range facts {
		if !strings.HasPrefix(name, "ansible_") {
			canonical[name] = value
		}
	}
	return canonical
}

func (e *engine) factsFunc() func() map[string]any {
	return func() map[string]any {
		if e.facts == nil {
			e.gatherFacts()
		}
		return e.facts
	}
}

func failure(err error) outcome {
	return outcome{failed: true, err: err, result: map[string]any{"failed": true, "msg": err.Error()}}
}

func allTrue(conditions []string, scope map[string]any) (bool, error) {
	for _, condition := range conditions {
		ok, err := expr.Condition(condition, scope)
		if err != nil {
			return false, fmt.Errorf("Bedingung %q: %w", condition, err)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}
