package modules

import (
	"errors"
	"fmt"
	"strings"
)

func init() {
	register("hostname", hostnameModule{})
	register("script", scriptModule{})
	register("sysvinit", sysvinitModule{})
}

// programAvailable reports whether the runner can find a program.
func programAvailable(env *Env, program string) bool {
	return env != nil && env.Runner != nil && env.Runner.Has(program)
}

type hostnameModule struct{}

func (hostnameModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	_, err := choice(args, "use", "auto", "auto", "systemd", "generic")
	return err
}

func (hostnameModule) Run(env *Env, args map[string]any) (Result, error) {
	name := text(args, "name")
	use, err := choice(args, "use", "auto", "auto", "systemd", "generic")
	if err != nil {
		return Result{}, err
	}
	out, err := run(env, Command{Name: "hostname"})
	if _, err := finish("hostname", out, err, false); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(out.Stdout) == name {
		return Result{Message: "Hostname ist bereits " + name}, nil
	}
	useSystemd := use != "generic" && programAvailable(env, "hostnamectl")
	if use == "systemd" && !useSystemd {
		return Result{}, errors.New("hostnamectl ist auf diesem System nicht verfügbar")
	}
	if useSystemd {
		out, err := run(env, Command{Name: "hostnamectl", Args: []string{"set-hostname", name}})
		if _, err := finish("hostnamectl set-hostname", out, err, true); err != nil {
			return Result{}, err
		}
	} else {
		out, err := run(env, Command{Name: "hostname", Args: []string{name}})
		if _, err := finish("hostname "+name, out, err, true); err != nil {
			return Result{}, err
		}
		if err := writeFileAtomic("/etc/hostname", []byte(name+"\n"), 0o644, nil); err != nil {
			return Result{}, err
		}
	}
	return Result{Changed: true, Message: fmt.Sprintf("Hostname auf %s gesetzt", name), Data: map[string]any{"name": name}}, nil
}

type scriptModule struct{}

func (scriptModule) Validate(args map[string]any) error {
	if text(args, "_raw_params") == "" {
		return errors.New("script benötigt einen Skriptpfad auf dem Agent-Host")
	}
	_, err := splitCommand(text(args, "_raw_params"))
	return err
}

// Run executes a script that already exists on the agent host; controller files are not transferred.
func (scriptModule) Run(env *Env, args map[string]any) (Result, error) {
	argv, err := splitCommand(text(args, "_raw_params"))
	if err != nil {
		return Result{}, err
	}
	if len(argv) == 0 {
		return Result{}, errors.New("kein Skriptpfad angegeben")
	}
	if skip, reason := skipByCreates(args); skip {
		return Result{Skipped: true, Message: reason}, nil
	}
	if interpreter := text(args, "executable"); interpreter != "" {
		argv = append([]string{interpreter}, argv...)
	}
	out, err := run(env, Command{Name: argv[0], Args: argv[1:], Dir: text(args, "chdir")})
	result, err := finish(argv[0], out, err, true)
	result.Message = "Skript ausgeführt"
	return result, err
}

type sysvinitModule struct{}

func (sysvinitModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if has(args, "enabled") {
		return errors.New("sysvinit: enabled wird nicht unterstützt; nur state ist verfügbar")
	}
	_, err := choice(args, "state", "", "", "started", "stopped", "restarted", "reloaded")
	return err
}

func (sysvinitModule) Run(env *Env, args map[string]any) (Result, error) {
	if !programAvailable(env, "service") {
		return Result{}, errors.New("service ist auf diesem System nicht verfügbar")
	}
	name := text(args, "name")
	state, err := choice(args, "state", "", "", "started", "stopped", "restarted", "reloaded")
	if err != nil {
		return Result{}, err
	}
	if state == "" {
		return Result{Message: "Keine Aktion angegeben"}, nil
	}
	status, err := run(env, Command{Name: "service", Args: []string{name, "status"}})
	if err != nil {
		return Result{}, err
	}
	running := status.RC == 0
	switch state {
	case "started":
		if running {
			return Result{Message: name + " läuft bereits"}, nil
		}
		return sysvinitAction(env, name, "start")
	case "stopped":
		if !running {
			return Result{Message: name + " ist bereits gestoppt"}, nil
		}
		return sysvinitAction(env, name, "stop")
	case "restarted":
		return sysvinitAction(env, name, "restart")
	default:
		return sysvinitAction(env, name, "reload")
	}
}

func sysvinitAction(env *Env, name, action string) (Result, error) {
	out, err := run(env, Command{Name: "service", Args: []string{name, action}})
	return finish("service "+name+" "+action, out, err, true)
}
