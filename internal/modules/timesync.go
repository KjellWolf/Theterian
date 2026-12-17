package modules

import (
	"errors"
	"strings"
)

func init() {
	register("timesync", timesyncModule{})
}

// timesyncModule switches systemd NTP synchronisation on or off through timedatectl.
type timesyncModule struct{}

func (timesyncModule) Validate(map[string]any) error { return nil }

func (timesyncModule) Run(env *Env, args map[string]any) (Result, error) {
	if err := requireProgram(env, "timedatectl"); err != nil {
		return Result{}, err
	}
	want := boolean(args, "enabled", true)
	current, ok := capture(env, "timedatectl", "show", "-p", "NTP", "--value")
	if !ok {
		return Result{}, errors.New("NTP-Status kann nicht gelesen werden")
	}
	if (current == "yes") == want {
		return Result{Message: "Zeitsynchronisation unverändert"}, nil
	}
	value := "false"
	if want {
		value = "true"
	}
	out, err := run(env, Command{Name: "timedatectl", Args: []string{"set-ntp", value}})
	if err := requireSuccess("timedatectl set-ntp "+value, out, err); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: "Zeitsynchronisation auf " + strings.ToLower(value) + " gesetzt"}, nil
}
