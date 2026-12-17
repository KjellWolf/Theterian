package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// cronDir is a variable so that tests can redirect it.
var cronDir = "/etc/cron.d"

func init() {
	register("systemd", systemdModule{})
	register("service", systemdModule{})
	register("user", userModule{})
	register("group", groupModule{})
	register("cron", cronModule{})
	register("known_hosts", knownHostsModule{})
	register("git", gitModule{})
}

// capture runs a command and returns its trimmed stdout and whether it exited with status 0.
func capture(env *Env, name string, args ...string) (string, bool) {
	out, err := run(env, Command{Name: name, Args: args})
	if err != nil || out.RC != 0 {
		return "", false
	}
	return strings.TrimSpace(out.Stdout), true
}

func hasProgram(env *Env, program string) bool {
	return env != nil && env.Runner != nil && env.Runner.Has(program)
}

func requireProgram(env *Env, program string) error {
	if !hasProgram(env, program) {
		return errors.New(program + " ist auf diesem System nicht verfügbar")
	}
	return nil
}

func nonEmptyLines(content string) []string {
	trimmed := strings.TrimRight(content, "\r\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func sameSet(a, b []string) bool {
	left := slices.Clone(a)
	right := slices.Clone(b)
	slices.Sort(left)
	slices.Sort(right)
	return slices.Equal(left, right)
}

func serviceState(args map[string]any) (string, error) {
	if text(args, "state") == "" {
		return "", nil
	}
	return choice(args, "state", "", "started", "stopped", "restarted", "reloaded")
}

func systemctlRun(env *Env, args ...string) error {
	out, err := run(env, Command{Name: "systemctl", Args: args})
	return requireSuccess("systemctl "+strings.Join(args, " "), out, err)
}

func diagnoseSystemdFailure(env *Env, name string) {
	if env == nil || env.Output == nil {
		return
	}
	env.Output("system", "[error] systemctl-Diagnose für "+name+" gestartet")
	commands := [][]string{
		{"status", name, "--no-pager", "--full"},
		{"-xeu", name, "--no-pager"},
	}
	for _, args := range commands {
		program := "systemctl"
		if args[0] == "-xeu" {
			program = "journalctl"
		}
		out, err := run(env, Command{Name: program, Args: args})
		if err != nil || out.RC != 0 {
			env.Output("system", fmt.Sprintf("[warn] Diagnosebefehl %s fehlgeschlagen: %v (rc=%d)", strings.Join(args, " "), err, out.RC))
		}
	}
}

func systemctlTest(env *Env, args ...string) bool {
	_, ok := capture(env, "systemctl", args...)
	return ok
}

type systemdModule struct{}

func (systemdModule) Validate(args map[string]any) error {
	if !boolean(args, "daemon_reload", false) && text(args, "name") == "" {
		return errors.New("systemd benötigt name oder daemon_reload")
	}
	_, err := serviceState(args)
	return err
}

func (systemdModule) Run(env *Env, args map[string]any) (Result, error) {
	if err := requireProgram(env, "systemctl"); err != nil {
		return Result{}, err
	}
	changed := false
	if boolean(args, "daemon_reload", false) {
		if err := systemctlRun(env, "daemon-reload"); err != nil {
			return Result{}, err
		}
		changed = true
	}
	name := text(args, "name")
	if name == "" {
		return Result{Changed: changed}, nil
	}
	state, err := serviceState(args)
	if err != nil {
		return Result{}, err
	}
	active := systemctlTest(env, "is-active", name)
	switch state {
	case "started":
		if !active {
			if err := systemctlRun(env, "start", name); err != nil {
				return Result{}, err
			}
			changed = true
		}
	case "stopped":
		if active {
			if err := systemctlRun(env, "stop", name); err != nil {
				return Result{}, err
			}
			changed = true
		}
	case "restarted", "reloaded":
		verb := "restart"
		if state == "reloaded" {
			verb = "reload"
		}
		if err := systemctlRun(env, verb, name); err != nil {
			diagnoseSystemdFailure(env, name)
			return Result{}, err
		}
		changed = true
	}
	if has(args, "enabled") {
		enabled := systemctlTest(env, "is-enabled", name)
		if want := boolean(args, "enabled", false); want != enabled {
			verb := "disable"
			if want {
				verb = "enable"
			}
			if err := systemctlRun(env, verb, name); err != nil {
				return Result{}, err
			}
			changed = true
		}
	}
	return Result{Changed: changed, Message: "Dienst " + name + " geprüft"}, nil
}

type passwdEntry struct {
	uid     string
	comment string
	home    string
	shell   string
}

func passwdLookup(env *Env, name string) (passwdEntry, bool) {
	out, ok := capture(env, "getent", "passwd", name)
	fields := strings.Split(out, ":")
	if !ok || len(fields) < 7 {
		return passwdEntry{}, false
	}
	return passwdEntry{uid: fields[2], comment: fields[4], home: fields[5], shell: fields[6]}, true
}

func groupLookup(env *Env, name string) (string, bool) {
	out, ok := capture(env, "getent", "group", name)
	fields := strings.Split(out, ":")
	if !ok || len(fields) < 3 {
		return "", false
	}
	return fields[2], true
}

func supplementaryGroups(env *Env, name, primary string) []string {
	out, _ := capture(env, "id", "-Gn", name)
	var groups []string
	for _, group := range strings.Fields(out) {
		if group != primary {
			groups = append(groups, group)
		}
	}
	return groups
}

func shadowHash(name string) string {
	data, exists, err := readOptional("/etc/shadow")
	if err != nil || !exists {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) > 1 && fields[0] == name {
			return fields[1]
		}
	}
	return ""
}

type userModule struct{}

func (userModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	_, err := choice(args, "state", "present", "present", "absent")
	return err
}

func (userModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	name := text(args, "name")
	current, exists := passwdLookup(env, name)
	if state == "absent" {
		if err := requireProgram(env, "userdel"); err != nil {
			return Result{}, err
		}
		if !exists {
			return Result{}, nil
		}
		cmdArgs := []string{name}
		if boolean(args, "remove", false) {
			cmdArgs = []string{"-r", name}
		}
		out, err := run(env, Command{Name: "userdel", Args: cmdArgs})
		if err := requireSuccess("userdel", out, err); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Benutzer entfernt"}, nil
	}
	if err := requireProgram(env, "useradd"); err != nil {
		return Result{}, err
	}
	primary := ""
	if exists {
		primary, _ = capture(env, "id", "-gn", name)
	}
	var options []string
	if value := text(args, "uid"); value != "" && (!exists || value != current.uid) {
		options = append(options, "-u", value)
	}
	if value := text(args, "group"); value != "" && value != primary {
		options = append(options, "-g", value)
	}
	if has(args, "groups") {
		wanted := list(args, "groups")
		var supplementary []string
		if exists {
			supplementary = supplementaryGroups(env, name, primary)
		}
		if boolean(args, "append", false) {
			var missing []string
			for _, group := range wanted {
				if !slices.Contains(supplementary, group) {
					missing = append(missing, group)
				}
			}
			if len(missing) > 0 {
				if exists {
					options = append(options, "-a")
				}
				options = append(options, "-G", strings.Join(missing, ","))
			}
		} else if !sameSet(wanted, supplementary) {
			options = append(options, "-G", strings.Join(wanted, ","))
		}
	}
	if value := text(args, "shell"); value != "" && value != current.shell {
		options = append(options, "-s", value)
	}
	if value := text(args, "home"); value != "" && value != current.home {
		options = append(options, "-d", value)
	}
	if has(args, "comment") && text(args, "comment") != current.comment {
		options = append(options, "-c", text(args, "comment"))
	}
	if has(args, "password") {
		want := text(args, "password")
		if !exists || shadowHash(name) != want {
			options = append(options, "-p", want)
		}
	}
	if exists {
		if len(options) == 0 {
			return Result{}, nil
		}
		out, err := run(env, Command{Name: "usermod", Args: append(options, name)})
		if err := requireSuccess("usermod", out, err); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Benutzer geändert"}, nil
	}
	var createOptions []string
	if boolean(args, "system", false) {
		createOptions = append(createOptions, "-r")
	}
	if boolean(args, "create_home", true) {
		createOptions = append(createOptions, "-m")
	} else {
		createOptions = append(createOptions, "-M")
	}
	out, err := run(env, Command{Name: "useradd", Args: append(append(createOptions, options...), name)})
	if err := requireSuccess("useradd", out, err); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: "Benutzer angelegt"}, nil
}

type groupModule struct{}

func (groupModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if _, err := number(args, "gid", 0); err != nil {
		return err
	}
	_, err := choice(args, "state", "present", "present", "absent")
	return err
}

func (groupModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	if err := requireProgram(env, "groupadd"); err != nil {
		return Result{}, err
	}
	name := text(args, "name")
	gid, exists := groupLookup(env, name)
	if state == "absent" {
		if !exists {
			return Result{}, nil
		}
		out, err := run(env, Command{Name: "groupdel", Args: []string{name}})
		if err := requireSuccess("groupdel", out, err); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Gruppe entfernt"}, nil
	}
	if !exists {
		var options []string
		if boolean(args, "system", false) {
			options = append(options, "-r")
		}
		if has(args, "gid") {
			options = append(options, "-g", text(args, "gid"))
		}
		out, err := run(env, Command{Name: "groupadd", Args: append(options, name)})
		if err := requireSuccess("groupadd", out, err); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Gruppe angelegt"}, nil
	}
	if has(args, "gid") && text(args, "gid") != gid {
		out, err := run(env, Command{Name: "groupmod", Args: []string{"-g", text(args, "gid"), name}})
		if err := requireSuccess("groupmod", out, err); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Gruppe geändert"}, nil
	}
	return Result{}, nil
}

func cronSchedule(args map[string]any) string {
	fields := make([]string, 0, 5)
	for _, key := range []string{"minute", "hour", "day", "month", "weekday"} {
		value := text(args, key)
		if value == "" {
			value = "*"
		}
		fields = append(fields, value)
	}
	return strings.Join(fields, " ")
}

// replaceCronBlock swaps the "#Ansible: name" marker block for block; a nil block removes it.
func replaceCronBlock(lines []string, name string, block []string) ([]string, bool) {
	marker := "#Ansible: " + name
	var kept []string
	position := -1
	for i := 0; i < len(lines); i++ {
		if lines[i] == marker {
			if position < 0 {
				position = len(kept)
			}
			i++
			continue
		}
		kept = append(kept, lines[i])
	}
	if len(block) > 0 {
		if position < 0 {
			position = len(kept)
		}
		tail := slices.Clone(kept[position:])
		kept = append(append(kept[:position], block...), tail...)
	}
	return kept, !slices.Equal(kept, lines)
}

func cronTabRun(env *Env, name, user string, block []string) (Result, error) {
	if err := requireProgram(env, "crontab"); err != nil {
		return Result{}, err
	}
	listed, err := run(env, Command{Name: "crontab", Args: []string{"-l", "-u", user}})
	if err != nil {
		return Result{}, err
	}
	var existing []string
	if listed.RC == 0 {
		existing = nonEmptyLines(listed.Stdout)
	}
	kept, changed := replaceCronBlock(existing, name, block)
	if !changed {
		return Result{}, nil
	}
	content := ""
	if len(kept) > 0 {
		content = strings.Join(kept, "\n") + "\n"
	}
	out, err := run(env, Command{Name: "crontab", Args: []string{"-u", user, "-"}, Stdin: content})
	if err := requireSuccess("crontab", out, err); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: "crontab aktualisiert"}, nil
}

func cronFileRun(args map[string]any, name, file, state, entry string) (Result, error) {
	path := filepath.Join(cronDir, file)
	previous, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	if state == "absent" {
		if !exists {
			return Result{}, nil
		}
		if err := os.Remove(path); err != nil {
			return Result{}, err
		}
		return Result{Changed: true}, nil
	}
	content := []byte("#Ansible: " + name + "\n" + entry + "\n")
	if exists && string(previous) == string(content) {
		return Result{}, nil
	}
	if err := storeFile(path, previous, exists, content, args); err != nil {
		return Result{}, err
	}
	return Result{Changed: true}, nil
}

type cronModule struct{}

func (cronModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return err
	}
	if strings.ContainsAny(text(args, "cron_file"), `/\`) {
		return errors.New("cron_file darf keinen Pfad enthalten")
	}
	if state == "present" && text(args, "job") == "" {
		return errors.New("cron benötigt job bei state present")
	}
	return nil
}

func (cronModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	name := text(args, "name")
	user := firstText(args, "user")
	if user == "" {
		user = "root"
	}
	schedule := cronSchedule(args)
	job := text(args, "job")
	if file := text(args, "cron_file"); file != "" {
		return cronFileRun(args, name, file, state, schedule+" "+user+" "+job)
	}
	var block []string
	if state == "present" {
		block = []string{"#Ansible: " + name, schedule + " " + job}
	}
	return cronTabRun(env, name, user, block)
}

type knownHostsModule struct{}

func (knownHostsModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if boolean(args, "hash_host", false) {
		return errors.New("hash_host wird nicht unterstützt")
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return err
	}
	if state == "present" && text(args, "key") == "" {
		return errors.New("known_hosts benötigt key bei state present")
	}
	return nil
}

func isHostLine(line, host string) bool {
	fields := strings.Fields(line)
	return len(fields) > 0 && slices.Contains(strings.Split(fields[0], ","), host)
}

func (knownHostsModule) Run(_ *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	host := text(args, "name")
	key := text(args, "key")
	path := text(args, "path")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Result{}, err
		}
		path = filepath.Join(home, ".ssh", "known_hosts")
	}
	previous, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	existing := nonEmptyLines(string(previous))
	var kept []string
	for _, line := range existing {
		if isHostLine(line, host) && (state == "absent" || line != key) {
			continue
		}
		kept = append(kept, line)
	}
	if state == "present" && !slices.Contains(kept, key) {
		kept = append(kept, key)
	}
	if slices.Equal(kept, existing) {
		return Result{}, nil
	}
	content := ""
	if len(kept) > 0 {
		content = strings.Join(kept, "\n") + "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Result{}, err
	}
	if err := storeFile(path, previous, exists, []byte(content), args); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: "known_hosts aktualisiert"}, nil
}

func gitRun(env *Env, dir string, args ...string) error {
	out, err := run(env, Command{Name: "git", Args: append([]string{"-C", dir}, args...)})
	return requireSuccess("git "+strings.Join(args, " "), out, err)
}

type gitModule struct{}

func (gitModule) Validate(args map[string]any) error {
	if err := requireText(args, "repo"); err != nil {
		return err
	}
	if err := requireText(args, "dest"); err != nil {
		return err
	}
	_, err := number(args, "depth", 0)
	return err
}

func (gitModule) Run(env *Env, args map[string]any) (Result, error) {
	if err := requireProgram(env, "git"); err != nil {
		return Result{}, err
	}
	repo := text(args, "repo")
	dest := text(args, "dest")
	version := firstText(args, "version")
	if version == "" {
		version = "HEAD"
	}
	if !pathExists(filepath.Join(dest, ".git")) {
		if !boolean(args, "clone", true) {
			return Result{}, nil
		}
		cloneArgs := []string{"clone"}
		if depth, _ := number(args, "depth", 0); depth > 0 {
			cloneArgs = append(cloneArgs, "--depth", strconv.Itoa(depth))
		}
		if boolean(args, "recursive", true) {
			cloneArgs = append(cloneArgs, "--recursive")
		}
		out, err := run(env, Command{Name: "git", Args: append(cloneArgs, repo, dest)})
		if err := requireSuccess("git clone", out, err); err != nil {
			return Result{}, err
		}
		if version != "HEAD" {
			if err := gitRun(env, dest, "checkout", "-q", version); err != nil {
				return Result{}, err
			}
		}
		return Result{Changed: true, Message: "Repository geklont"}, nil
	}
	if !boolean(args, "update", true) {
		return Result{}, nil
	}
	before, _ := capture(env, "git", "-C", dest, "rev-parse", "HEAD")
	if err := gitRun(env, dest, "fetch", "--tags", "origin"); err != nil {
		return Result{}, err
	}
	checkout := []string{"checkout", "-q"}
	if boolean(args, "force", false) {
		checkout = append(checkout, "-f")
	}
	_, isBranch := capture(env, "git", "-C", dest, "rev-parse", "--verify", "-q", "origin/"+version)
	switch {
	case version == "HEAD":
		if err := gitRun(env, dest, "pull", "--ff-only", "-q"); err != nil {
			return Result{}, err
		}
	case isBranch:
		if err := gitRun(env, dest, append(checkout, "-B", version, "origin/"+version)...); err != nil {
			return Result{}, err
		}
	default:
		if err := gitRun(env, dest, append(checkout, version)...); err != nil {
			return Result{}, err
		}
	}
	after, _ := capture(env, "git", "-C", dest, "rev-parse", "HEAD")
	return Result{Changed: before != after, Message: "Repository aktualisiert"}, nil
}
