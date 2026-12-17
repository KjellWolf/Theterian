package modules

import (
	"os"
)

// rebootRequiredFile is written by Debian and Ubuntu when an installed update needs a restart.
var rebootRequiredFile = "/var/run/reboot-required"

func init() {
	register("reboot_required", rebootRequiredModule{})
}

// rebootRequiredModule reports changed when the host asks for a restart, so a runbook can reboot only when needed.
type rebootRequiredModule struct{}

func (rebootRequiredModule) Validate(map[string]any) error { return nil }

func (rebootRequiredModule) Run(env *Env, _ map[string]any) (Result, error) {
	if _, err := os.Stat(rebootRequiredFile); err == nil {
		return Result{Changed: true, Message: "Neustart erforderlich"}, nil
	}
	if programAvailable(env, "needs-restarting") {
		out, err := run(env, Command{Name: "needs-restarting", Args: []string{"-r"}})
		return rebootRequiredResult("needs-restarting", out, err, 1)
	}
	if programAvailable(env, "zypper") {
		out, err := run(env, Command{Name: "zypper", Args: []string{"-n", "needs-rebooting"}})
		return rebootRequiredResult("zypper needs-rebooting", out, err, 102)
	}
	return Result{Message: "Kein Neustart erforderlich"}, nil
}

// rebootRequiredResult maps the exit code that signals a pending restart to changed.
func rebootRequiredResult(name string, out Output, err error, pending int) (Result, error) {
	if err == nil && out.RC == pending {
		return Result{Changed: true, Message: "Neustart erforderlich", Data: outputData(out)}, nil
	}
	return finish(name, out, err, false)
}
