package modules

import (
	"errors"
	"fmt"
	"os"
)

func init() {
	register("command", commandModule{})
	register("shell", shellModule{})
	register("raw", rawModule{})
}

func commandLine(args map[string]any) ([]string, error) {
	if has(args, "argv") {
		return list(args, "argv"), nil
	}
	line := firstText(args, "_raw_params", "cmd")
	if line == "" {
		return nil, errors.New("kein Befehl angegeben")
	}
	return splitCommand(line)
}

func skipByCreates(args map[string]any) (bool, string) {
	if creates := text(args, "creates"); creates != "" {
		if _, err := os.Stat(creates); err == nil {
			return true, fmt.Sprintf("%s existiert bereits", creates)
		}
	}
	if removes := text(args, "removes"); removes != "" {
		if _, err := os.Stat(removes); err != nil {
			return true, fmt.Sprintf("%s existiert nicht", removes)
		}
	}
	return false, ""
}

type commandModule struct{}

func (commandModule) Validate(args map[string]any) error {
	if !has(args, "argv") && firstText(args, "_raw_params", "cmd") == "" {
		return errors.New("command benötigt einen Befehl (Text, cmd oder argv)")
	}
	return nil
}

func (commandModule) Run(env *Env, args map[string]any) (Result, error) {
	argv, err := commandLine(args)
	if err != nil {
		return Result{}, err
	}
	if len(argv) == 0 {
		return Result{}, errors.New("kein Befehl angegeben")
	}
	if skip, reason := skipByCreates(args); skip {
		return Result{Skipped: true, Message: reason}, nil
	}
	out, err := run(env, Command{Name: argv[0], Args: argv[1:], Dir: text(args, "chdir")})
	return finish("command", out, err, true)
}

type shellModule struct{}

func (shellModule) Validate(args map[string]any) error {
	return requireText(args, "_raw_params", "cmd")
}

func (shellModule) Run(env *Env, args map[string]any) (Result, error) {
	if skip, reason := skipByCreates(args); skip {
		return Result{Skipped: true, Message: reason}, nil
	}
	executable := text(args, "executable")
	if executable == "" {
		executable = "/bin/sh"
	}
	script := firstText(args, "_raw_params", "cmd")
	out, err := run(env, Command{Name: executable, Args: []string{"-c", script}, Dir: text(args, "chdir")})
	return finish("shell", out, err, true)
}

type rawModule struct{}

func (rawModule) Validate(args map[string]any) error {
	return requireText(args, "_raw_params")
}

func (rawModule) Run(env *Env, args map[string]any) (Result, error) {
	out, err := run(env, Command{Name: "/bin/sh", Args: []string{"-c", text(args, "_raw_params")}})
	return finish("raw", out, err, true)
}
