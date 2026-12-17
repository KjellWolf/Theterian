package playbook

import (
	"errors"
	"fmt"

	"thetherian/internal/modules"
	"thetherian/internal/playbook/expr"
)

// Validate checks that every play and task can be executed by the agent.
func Validate(content string) error {
	plays, err := Parse(content)
	if err != nil {
		return err
	}
	for _, play := range plays {
		if err := validateTasks(play.Tasks); err != nil {
			return err
		}
		if err := validateTasks(play.Handlers); err != nil {
			return err
		}
	}
	return nil
}

func validateTasks(tasks []Task) error {
	for _, task := range tasks {
		if err := validateTask(task); err != nil {
			return err
		}
	}
	return nil
}

func validateTask(task Task) error {
	if task.IsBlock {
		for _, group := range [][]Task{task.Block, task.Rescue, task.Always} {
			if err := validateTasks(group); err != nil {
				return err
			}
		}
		return nil
	}
	fail := func(err error) error {
		return fmt.Errorf("Task %q: %w", task.Name, err)
	}
	module, ok := modules.Lookup(task.Module)
	if !ok {
		return fail(fmt.Errorf("Modul %q wird nicht unterstützt", task.Module))
	}
	for _, condition := range append(append(append([]string{}, task.When...), task.ChangedWhen...), task.FailedWhen...) {
		if err := expr.CheckExpression(condition); err != nil {
			return fail(fmt.Errorf("Bedingung %q ungültig: %w", condition, err))
		}
	}
	if task.Loop != nil {
		if err := checkLoop(task.Loop); err != nil {
			return fail(err)
		}
	}
	if err := templateStrings(task.Module, task.Args, expr.CheckTemplate); err != nil {
		return fail(err)
	}
	if Templated(task.Module, task.Args) {
		return nil
	}
	if err := module.Validate(task.Args); err != nil {
		return fail(err)
	}
	return nil
}

func checkLoop(loop any) error {
	if _, ok := loop.([]any); !ok {
		if _, ok := loop.(string); !ok {
			return errors.New("loop muss eine Liste oder ein Ausdruck sein")
		}
	}
	return walkStrings(loop, expr.CheckTemplate)
}
