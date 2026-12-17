package modules

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
)

var pipNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)

func init() {
	register("pip", pipModule{})
}

type pipModule struct{}

func (pipModule) Validate(args map[string]any) error {
	if len(list(args, "name")) == 0 && text(args, "requirements") == "" {
		return errors.New("pip benötigt name oder requirements")
	}
	_, err := choice(args, "state", "present", "present", "absent", "latest", "forcereinstall")
	return err
}

func (pipModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent", "latest", "forcereinstall")
	if err != nil {
		return Result{}, err
	}
	changed := false
	venv := text(args, "virtualenv")
	if venv != "" && !pathExists(venv) {
		out, err := run(env, Command{Name: "python3", Args: []string{"-m", "venv", venv}})
		if err := requireSuccess("python3 -m venv", out, err); err != nil {
			return Result{}, err
		}
		changed = true
	}
	tool, err := pipExecutable(env, args)
	if err != nil {
		return Result{}, err
	}
	extra := strings.Fields(text(args, "extra_args"))
	if requirements := text(args, "requirements"); requirements != "" {
		out, err := run(env, Command{Name: tool, Args: append([]string{"install", "-r", requirements}, extra...)})
		if err := requireSuccess(tool+" install -r", out, err); err != nil {
			return Result{}, err
		}
		changed = changed || strings.Contains(out.Stdout, "Successfully installed")
	}
	names := list(args, "name")
	if state == "absent" {
		var present []string
		for _, spec := range names {
			pkg, _ := splitPipSpec(spec)
			if _, ok := pipVersion(env, tool, pkg); ok {
				present = append(present, pkg)
			}
		}
		if len(present) > 0 {
			out, err := run(env, Command{Name: tool, Args: append([]string{"uninstall", "-y"}, present...)})
			if err := requireSuccess(tool+" uninstall", out, err); err != nil {
				return Result{}, err
			}
			changed = changed || strings.Contains(out.Stdout, "Successfully uninstalled")
		}
		return Result{Changed: changed, Message: "pip-Pakete entfernt"}, nil
	}
	var toInstall []string
	for _, spec := range names {
		pkg, wanted := splitPipSpec(spec)
		installed, ok := pipVersion(env, tool, pkg)
		if state == "latest" || state == "forcereinstall" || !ok || (wanted != "" && installed != wanted) {
			toInstall = append(toInstall, spec)
		}
	}
	if len(toInstall) > 0 {
		installArgs := []string{"install"}
		if state == "latest" {
			installArgs = append(installArgs, "-U")
		}
		if state == "forcereinstall" {
			installArgs = append(installArgs, "--force-reinstall")
		}
		out, err := run(env, Command{Name: tool, Args: append(append(installArgs, toInstall...), extra...)})
		if err := requireSuccess(tool+" install", out, err); err != nil {
			return Result{}, err
		}
		changed = changed || strings.Contains(out.Stdout, "Successfully installed")
	}
	return Result{Changed: changed, Message: "pip abgeschlossen"}, nil
}

func pipExecutable(env *Env, args map[string]any) (string, error) {
	if executable := text(args, "executable"); executable != "" {
		return executable, nil
	}
	if venv := text(args, "virtualenv"); venv != "" {
		return filepath.Join(venv, "bin", "pip"), nil
	}
	if env == nil || env.Runner == nil {
		return "", errors.New("kein Runner verfügbar")
	}
	for _, candidate := range []string{"pip3", "pip"} {
		if env.Runner.Has(candidate) {
			return candidate, nil
		}
	}
	return "", errors.New("pip ist auf diesem System nicht verfügbar")
}

// splitPipSpec separates a requirement such as "name==1.2" into package name and pinned version.
func splitPipSpec(spec string) (string, string) {
	pkg := pipNamePattern.FindString(spec)
	if _, version, found := strings.Cut(spec, "=="); found {
		return pkg, strings.TrimSpace(version)
	}
	return pkg, ""
}

func pipVersion(env *Env, tool, pkg string) (string, bool) {
	out, err := run(env, Command{Name: tool, Args: []string{"show", pkg}})
	if err != nil || out.RC != 0 {
		return "", false
	}
	for _, line := range strings.Split(out.Stdout, "\n") {
		if version, ok := strings.CutPrefix(line, "Version: "); ok {
			return strings.TrimSpace(version), true
		}
	}
	return "", true
}
