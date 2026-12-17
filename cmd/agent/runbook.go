package main

import (
	"errors"
	"fmt"

	"thetherian/internal/library"
	"thetherian/internal/playbook"
)

// moduleRun collects the primitive results of one module call.
type moduleRun struct {
	changed bool
	results []map[string]any
}

// runRunbook executes a runbook bundle. Each module call is expanded into the primitives of the agent's OS family.
func (e *engine) runRunbook(content string) error {
	bundle, err := library.ParseBundle([]byte(content))
	if err != nil {
		return errors.New("Runbook-Bundle konnte nicht interpretiert werden")
	}
	e.log("system", "info", fmt.Sprintf("Runbook %q mit %d Schritt(en) gestartet", bundle.Runbook.Name, len(bundle.Runbook.Steps)))
	e.vars = map[string]any{
		"minimum_uptime_before_reboot": defaultMinimumUptimeBeforeReboot,
	}
	e.facts = map[string]any{"is_hypervisor": false}
	e.setVars(e.facts)
	e.notified = map[string]bool{}
	e.gatherFacts()
	for _, tag := range e.task.Tags {
		if tag == "hypervisor" {
			e.vars["is_hypervisor"] = true
			e.facts["is_hypervisor"] = true
		}
	}
	osFamily, _ := e.facts["os_family"].(string)
	err = e.runSteps(bundle, bundle.Runbook.Steps, osFamily)
	if errors.Is(err, errEndPlay) {
		e.log("system", "info", "end_play: Runbook beendet")
		return nil
	}
	return err
}

func (e *engine) runSteps(bundle library.Bundle, steps []library.Step, osFamily string) error {
	for _, step := range steps {
		if step.End != "" {
			return e.runEnd(step)
		}
		if step.If != "" {
			if err := e.runConditional(bundle, step, osFamily); err != nil {
				return err
			}
			continue
		}
		if err := e.runModuleCall(bundle, step, osFamily); err != nil {
			return err
		}
	}
	return nil
}

// runEnd stops the runbook. End Fail returns an error with the custom text or the last action; the other kinds stop without error.
func (e *engine) runEnd(step library.Step) error {
	if step.End == library.EndFail {
		err := endFailure(step, e.lastAction)
		e.log("system", "error", err.Error())
		return err
	}
	e.log("system", "info", fmt.Sprintf("End %s erreicht", step.End))
	return errEndPlay
}

// endFailure builds the error of an End Fail step. The custom text wins, otherwise the last action is named.
func endFailure(step library.Step, lastAction string) error {
	if step.Message != "" {
		return errors.New(step.Message)
	}
	if lastAction != "" {
		return fmt.Errorf("Runbook durch End Fail beendet (letzte Aktion: %s)", lastAction)
	}
	return errors.New("Runbook durch End Fail beendet")
}

func (e *engine) runConditional(bundle library.Bundle, step library.Step, osFamily string) error {
	scope, err := e.scope(playbook.Task{}, nil)
	if err != nil {
		return err
	}
	ok, err := e.branch(step.If, scope)
	if err != nil {
		return err
	}
	e.log("system", "info", fmt.Sprintf("Bedingung %q ergibt %t", step.If, ok))
	branch := step.Else
	if ok {
		branch = step.Then
	}
	return e.runSteps(bundle, branch, osFamily)
}

func (e *engine) runModuleCall(bundle library.Bundle, step library.Step, osFamily string) error {
	if step.Module == "config-deploy" {
		name, version, err := library.ConfigReference(step)
		if err != nil {
			return err
		}
		config, ok := bundle.FindConfig(name, version)
		if !ok {
			return fmt.Errorf("Konfiguration %s v%d fehlt im Bundle", name, version)
		}
		args := make(map[string]any, len(step.With))
		for key, value := range step.With {
			if key != "config_name" && key != "config_version" {
				args[key] = value
			}
		}
		args["content"] = config.Content
		label := step.Name
		if label == "" {
			label = step.Module
		}
		e.lastAction = label
		task := playbook.Task{Name: label, Module: "config_deploy", Args: args, Register: step.Register}
		return e.finish(task, e.execute(task, nil))
	}
	scope, err := e.scope(playbook.Task{}, nil)
	if err != nil {
		return err
	}
	with, err := renderWith(step.With, scope)
	if err != nil {
		return fmt.Errorf("Modul %s: %w", step.Module, err)
	}
	definition, ok := bundle.FindModule(step.Module, step.Version)
	if !ok {
		return fmt.Errorf("Modul %s v%d fehlt im Runbook", step.Module, step.Version)
	}
	params, err := definition.ResolveParams(with)
	if err != nil {
		return err
	}
	variant, err := definition.VariantFor(osFamily)
	if err != nil {
		return err
	}
	label := step.Name
	if label == "" {
		label = step.Module
	}
	e.lastAction = label
	e.log("system", "info", fmt.Sprintf("Modul %q gestartet (v%d)", label, step.Version))
	run := &moduleRun{}
	if err := e.runPrimitives(variant.Steps, params, run); err != nil {
		return err
	}
	if step.Register != "" {
		e.vars[step.Register] = map[string]any{"changed": run.changed, "failed": false, "results": run.results, "msg": "Modul abgeschlossen"}
	}
	return nil
}

// runPrimitives executes the steps of a module variant with the module parameters as additional variables.
func (e *engine) runPrimitives(steps []library.Step, params map[string]any, run *moduleRun) error {
	for _, step := range steps {
		if step.If != "" {
			scope, err := e.scope(playbook.Task{}, params)
			if err != nil {
				return err
			}
			ok, err := e.branch(step.If, scope)
			if err != nil {
				return err
			}
			branch := step.Else
			if ok {
				branch = step.Then
			}
			if err := e.runPrimitives(branch, params, run); err != nil {
				return err
			}
			continue
		}
		task := playbook.Task{Name: step.Name, Module: step.Module, Args: step.With, Register: step.Register}
		out := e.execute(task, params)
		if out.changed && !out.skipped {
			run.changed = true
		}
		run.results = append(run.results, out.result)
		if err := e.finish(task, out); err != nil {
			return err
		}
	}
	return nil
}

func renderWith(with map[string]any, scope map[string]any) (map[string]any, error) {
	if len(with) == 0 {
		return map[string]any{}, nil
	}
	rendered, err := playbook.RenderValue(with, scope)
	if err != nil {
		return nil, err
	}
	values, ok := rendered.(map[string]any)
	if !ok {
		return nil, errors.New("with ist ungültig")
	}
	return values, nil
}
