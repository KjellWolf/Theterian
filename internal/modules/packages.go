package modules

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

const aptStamp = "/var/lib/apt/periodic/update-success-stamp"

var aptSummary = regexp.MustCompile(`(\d+) upgraded, (\d+) newly installed, (\d+) to remove`)

func init() {
	register("apt", aptModule{})
	register("dnf", rpmModule{manager: "dnf"})
	register("dnf5", rpmModule{manager: "dnf5"})
	register("yum", rpmModule{manager: "yum"})
	register("zypper", zypperModule{})
	register("package", packageModule{})
}

func requireSuccess(name string, out Output, err error) error {
	_, err = finish(name, out, err, false)
	return err
}

func packageState(args map[string]any) (string, error) {
	return choice(args, "state", "present", "present", "installed", "latest", "absent", "removed")
}

// selectPackages splits requested packages into those to install and those to remove.
func selectPackages(names []string, state string, installed func(string) bool, base func(string) string) (install, remove []string) {
	for _, name := range names {
		pkg := base(name)
		switch state {
		case "present", "installed":
			if !installed(pkg) {
				install = append(install, name)
			}
		case "latest":
			install = append(install, name)
		case "absent", "removed":
			if installed(pkg) {
				remove = append(remove, pkg)
			}
		}
	}
	return install, remove
}

func upgradeMode(args map[string]any) (string, error) {
	switch value := strings.ToLower(text(args, "upgrade")); value {
	case "", "no", "false", "off", "0":
		return "no", nil
	case "yes", "true", "on", "1", "safe":
		return "safe", nil
	case "full", "dist":
		return value, nil
	default:
		return "", fmt.Errorf("upgrade hat den ungültigen Wert %q", value)
	}
}

func aptHasWork(args map[string]any) bool {
	mode, _ := upgradeMode(args)
	cacheValid, _ := number(args, "cache_valid_time", 0)
	return len(list(args, "name")) > 0 || has(args, "deb") || boolean(args, "update_cache", false) ||
		cacheValid > 0 || mode != "no" || boolean(args, "autoremove", false) || boolean(args, "autoclean", false)
}

// aptChanged reports whether apt output describes changes to installed packages.
func aptChanged(output string) bool {
	if match := aptSummary.FindStringSubmatch(output); match != nil {
		return match[1] != "0" || match[2] != "0" || match[3] != "0"
	}
	return strings.Contains(output, "Setting up ") || strings.Contains(output, "Removing ")
}

func runApt(env *Env, args ...string) (Output, error) {
	out, err := run(env, Command{
		Name: "apt-get",
		Args: append([]string{"-y", "-q"}, args...),
		Env:  []string{"DEBIAN_FRONTEND=noninteractive"},
	})
	return out, requireSuccess("apt-get "+strings.Join(args, " "), out, err)
}

func aptInstalled(env *Env, pkg string) bool {
	out, err := run(env, Command{Name: "dpkg-query", Args: []string{"-W", "-f=${Status}", pkg}})
	return err == nil && out.RC == 0 && strings.Contains(out.Stdout, "install ok installed")
}

func aptCacheFresh(valid int) bool {
	info, err := os.Stat(aptStamp)
	return err == nil && time.Since(info.ModTime()) < time.Duration(valid)*time.Second
}

func baseName(name string) string {
	base, _, _ := strings.Cut(name, "=")
	return base
}

type aptModule struct{}

func (aptModule) Validate(args map[string]any) error {
	if _, err := packageState(args); err != nil {
		return err
	}
	if _, err := upgradeMode(args); err != nil {
		return err
	}
	if _, err := number(args, "cache_valid_time", 0); err != nil {
		return err
	}
	if !aptHasWork(args) {
		return errors.New("apt benötigt name, deb, update_cache, cache_valid_time, upgrade, autoremove oder autoclean")
	}
	return nil
}

func (aptModule) Run(env *Env, args map[string]any) (Result, error) {
	if env == nil || env.Runner == nil || !env.Runner.Has("apt-get") {
		return Result{}, errors.New("apt-get ist auf diesem System nicht verfügbar")
	}
	changed := false
	cacheValid, err := number(args, "cache_valid_time", 0)
	if err != nil {
		return Result{}, err
	}
	needUpdate := boolean(args, "update_cache", false)
	if cacheValid > 0 {
		needUpdate = !aptCacheFresh(cacheValid)
	}
	if needUpdate {
		if _, err := runApt(env, "update"); err != nil {
			return Result{}, err
		}
		changed = true
	}
	mode, err := upgradeMode(args)
	if err != nil {
		return Result{}, err
	}
	if mode != "no" {
		verb := "upgrade"
		if mode == "full" {
			verb = "full-upgrade"
		} else if mode == "dist" {
			verb = "dist-upgrade"
		}
		out, err := runApt(env, verb)
		if err != nil {
			return Result{}, err
		}
		changed = changed || aptChanged(out.Stdout)
	}
	if deb := text(args, "deb"); deb != "" {
		pkg, err := debPackageName(env, deb)
		if err != nil {
			return Result{}, err
		}
		if !aptInstalled(env, pkg) {
			out, err := runApt(env, "install", deb)
			if err != nil {
				return Result{}, err
			}
			changed = changed || aptChanged(out.Stdout)
		}
	}
	state, err := packageState(args)
	if err != nil {
		return Result{}, err
	}
	install, remove := selectPackages(list(args, "name"), state, func(pkg string) bool {
		return aptInstalled(env, pkg)
	}, baseName)
	if len(install) > 0 {
		installArgs := []string{"install"}
		if !boolean(args, "install_recommends", true) {
			installArgs = append(installArgs, "--no-install-recommends")
		}
		if release := text(args, "default_release"); release != "" {
			installArgs = append(installArgs, "-t", release)
		}
		out, err := runApt(env, append(installArgs, install...)...)
		if err != nil {
			return Result{}, err
		}
		changed = changed || aptChanged(out.Stdout)
	}
	if len(remove) > 0 {
		verb := "remove"
		if boolean(args, "purge", false) {
			verb = "purge"
		}
		out, err := runApt(env, append([]string{verb}, remove...)...)
		if err != nil {
			return Result{}, err
		}
		changed = changed || aptChanged(out.Stdout)
	}
	if boolean(args, "autoremove", false) {
		out, err := runApt(env, "autoremove")
		if err != nil {
			return Result{}, err
		}
		changed = changed || aptChanged(out.Stdout)
	}
	if boolean(args, "autoclean", false) {
		out, err := runApt(env, "autoclean")
		if err != nil {
			return Result{}, err
		}
		changed = changed || strings.Contains(out.Stdout, "Del ")
	}
	return Result{Changed: changed, Message: "Paketaktion abgeschlossen"}, nil
}

func debPackageName(env *Env, path string) (string, error) {
	out, err := run(env, Command{Name: "dpkg-deb", Args: []string{"--field", path, "Package"}})
	if err := requireSuccess("dpkg-deb", out, err); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Stdout), nil
}

type rpmModule struct {
	manager string
}

func (m rpmModule) Validate(args map[string]any) error {
	if _, err := packageState(args); err != nil {
		return err
	}
	if len(list(args, "name")) == 0 && !boolean(args, "update_cache", false) {
		return fmt.Errorf("%s benötigt name oder update_cache", m.manager)
	}
	return nil
}

func (m rpmModule) Run(env *Env, args map[string]any) (Result, error) {
	if env == nil || env.Runner == nil || !env.Runner.Has(m.manager) {
		return Result{}, fmt.Errorf("%s ist auf diesem System nicht verfügbar", m.manager)
	}
	if boolean(args, "update_cache", false) {
		out, err := run(env, Command{Name: m.manager, Args: []string{"makecache", "-q"}})
		if err := requireSuccess(m.manager+" makecache", out, err); err != nil {
			return Result{}, err
		}
	}
	state, err := packageState(args)
	if err != nil {
		return Result{}, err
	}
	install, remove := selectPackages(list(args, "name"), state, func(pkg string) bool {
		return rpmInstalled(env, pkg)
	}, func(name string) string {
		return name
	})
	changed := false
	if len(install) > 0 {
		out, err := m.packageCommand(env, append([]string{"install"}, install...)...)
		if err != nil {
			return Result{}, err
		}
		changed = !strings.Contains(out.Stdout, "Nothing to do")
	}
	if len(remove) > 0 {
		if _, err := m.packageCommand(env, append([]string{"remove"}, remove...)...); err != nil {
			return Result{}, err
		}
		changed = true
	}
	return Result{Changed: changed, Message: m.manager + " abgeschlossen"}, nil
}

func rpmInstalled(env *Env, pkg string) bool {
	out, err := run(env, Command{Name: "rpm", Args: []string{"-q", pkg}})
	return err == nil && out.RC == 0
}

func (m rpmModule) packageCommand(env *Env, args ...string) (Output, error) {
	out, err := run(env, Command{Name: m.manager, Args: append([]string{"-y"}, args...)})
	return out, requireSuccess(m.manager+" "+strings.Join(args, " "), out, err)
}

// zypperModule manages SUSE packages; upgrade maps safe to update and full or dist to dup.
type zypperModule struct{}

func (zypperModule) Validate(args map[string]any) error {
	if _, err := packageState(args); err != nil {
		return err
	}
	mode, err := upgradeMode(args)
	if err != nil {
		return err
	}
	if len(list(args, "name")) == 0 && !boolean(args, "update_cache", false) && mode == "no" {
		return errors.New("zypper benötigt name, update_cache oder upgrade")
	}
	return nil
}

func (zypperModule) Run(env *Env, args map[string]any) (Result, error) {
	if env == nil || env.Runner == nil || !env.Runner.Has("zypper") {
		return Result{}, errors.New("zypper ist auf diesem System nicht verfügbar")
	}
	changed := false
	if boolean(args, "update_cache", false) {
		if _, err := zypperCommand(env, "refresh"); err != nil {
			return Result{}, err
		}
		changed = true
	}
	mode, err := upgradeMode(args)
	if err != nil {
		return Result{}, err
	}
	if mode != "no" {
		verb := "update"
		if mode == "full" || mode == "dist" {
			verb = "dup"
		}
		out, err := zypperCommand(env, verb)
		if err != nil {
			return Result{}, err
		}
		changed = changed || !zypperNothingToDo(out)
	}
	state, err := packageState(args)
	if err != nil {
		return Result{}, err
	}
	install, remove := selectPackages(list(args, "name"), state, func(pkg string) bool {
		return rpmInstalled(env, pkg)
	}, func(name string) string {
		return name
	})
	if len(install) > 0 {
		out, err := zypperCommand(env, append([]string{"install"}, install...)...)
		if err != nil {
			return Result{}, err
		}
		changed = changed || !zypperNothingToDo(out)
	}
	if len(remove) > 0 {
		if _, err := zypperCommand(env, append([]string{"remove"}, remove...)...); err != nil {
			return Result{}, err
		}
		changed = true
	}
	return Result{Changed: changed, Message: "zypper abgeschlossen"}, nil
}

func zypperCommand(env *Env, args ...string) (Output, error) {
	out, err := run(env, Command{
		Name: "zypper",
		Args: append([]string{"--non-interactive"}, args...),
		Env:  []string{"LC_ALL=C"},
	})
	return out, requireSuccess("zypper "+strings.Join(args, " "), out, err)
}

func zypperNothingToDo(out Output) bool {
	return strings.Contains(out.Stdout, "Nothing to do") || strings.Contains(out.Stdout, "No update candidates")
}

type packageModule struct{}

func (packageModule) Validate(args map[string]any) error {
	if len(list(args, "name")) == 0 {
		return errors.New("package benötigt den Parameter name")
	}
	if _, err := choice(args, "use", "auto", "auto", "apt", "dnf", "yum", "zypper"); err != nil {
		return err
	}
	_, err := packageState(args)
	return err
}

func (packageModule) Run(env *Env, args map[string]any) (Result, error) {
	use, err := choice(args, "use", "auto", "auto", "apt", "dnf", "yum", "zypper")
	if err != nil {
		return Result{}, err
	}
	if use == "auto" {
		use = detectPackageManager(env)
	}
	module, ok := Lookup(use)
	if !ok || use == "" {
		return Result{}, errors.New("kein unterstützter Paketmanager gefunden")
	}
	return module.Run(env, args)
}

func detectPackageManager(env *Env) string {
	if env == nil || env.Runner == nil {
		return ""
	}
	switch {
	case env.Runner.Has("apt-get"):
		return "apt"
	case env.Runner.Has("dnf"):
		return "dnf"
	case env.Runner.Has("yum"):
		return "yum"
	case env.Runner.Has("zypper"):
		return "zypper"
	}
	return ""
}
