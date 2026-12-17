package modules

import (
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func init() {
	register("debug", debugModule{})
	register("assert", assertModule{})
	register("fail", failModule{})
	register("set_fact", setFactModule{})
	register("pause", pauseModule{})
	register("ping", pingModule{})
	register("setup", setupModule{})
	register("meta", metaModule{})
	register("set_stats", setStatsModule{})
	register("wait_for_connection", waitForConnectionModule{})
	register("wait_for", waitForModule{})
	register("reboot", rebootModule{})
	register("getent", getentModule{})
}

type debugModule struct{}

func (debugModule) Validate(map[string]any) error { return nil }

func (debugModule) Run(env *Env, args map[string]any) (Result, error) {
	if has(args, "var") {
		name := text(args, "var")
		value, ok := lookupVar(env, name)
		if !ok {
			return Result{Message: fmt.Sprintf("%s ist nicht definiert", name)}, nil
		}
		return Result{Message: fmt.Sprintf("%s = %v", name, value), Data: map[string]any{name: value}}, nil
	}
	message := "Hello world!"
	if has(args, "msg") {
		message = raw(args, "msg")
	}
	return Result{Message: message, Data: map[string]any{"msg": message}}, nil
}

func lookupVar(env *Env, name string) (any, bool) {
	if env == nil || env.Lookup == nil {
		return nil, false
	}
	return env.Lookup(name)
}

type assertModule struct{}

func (assertModule) Validate(args map[string]any) error {
	if !has(args, "that") {
		return errors.New("assert benötigt den Parameter that")
	}
	return nil
}

func (assertModule) Run(env *Env, args map[string]any) (Result, error) {
	for _, condition := range expressions(args, "that") {
		if env == nil || env.Condition == nil {
			return Result{}, errors.New("Bedingungen können nicht ausgewertet werden")
		}
		ok, err := env.Condition(condition)
		if err != nil {
			return Result{}, fmt.Errorf("Bedingung %q: %w", condition, err)
		}
		if !ok {
			message := firstText(args, "fail_msg", "msg")
			if message == "" {
				message = "Assertion failed: " + condition
			}
			return Result{}, errors.New(message)
		}
	}
	return Result{Message: "Alle Bedingungen sind erfüllt"}, nil
}

func expressions(args map[string]any, key string) []string {
	value, ok := args[key]
	if !ok || value == nil {
		return nil
	}
	if items, ok := value.([]any); ok {
		result := make([]string, 0, len(items))
		for _, item := range items {
			result = append(result, fmt.Sprint(item))
		}
		return result
	}
	return []string{fmt.Sprint(value)}
}

type failModule struct{}

func (failModule) Validate(map[string]any) error { return nil }

func (failModule) Run(_ *Env, args map[string]any) (Result, error) {
	message := firstText(args, "msg")
	if message == "" {
		message = "Failed as requested from task"
	}
	return Result{}, errors.New(message)
}

type setFactModule struct{}

func (setFactModule) Validate(args map[string]any) error {
	if len(factNames(args)) == 0 {
		return errors.New("set_fact benötigt mindestens eine Variable")
	}
	return nil
}

func (setFactModule) Run(_ *Env, args map[string]any) (Result, error) {
	facts := map[string]any{}
	for _, name := range factNames(args) {
		facts[name] = args[name]
	}
	return Result{Facts: facts, Message: fmt.Sprintf("%d Variablen gesetzt", len(facts))}, nil
}

func factNames(args map[string]any) []string {
	var names []string
	for key := range args {
		if key != "cacheable" && key != "_raw_params" {
			names = append(names, key)
		}
	}
	return names
}

type pauseModule struct{}

func (pauseModule) Validate(args map[string]any) error {
	if !has(args, "seconds") && !has(args, "minutes") {
		return errors.New("pause benötigt seconds oder minutes; interaktive Pausen werden nicht unterstützt")
	}
	return nil
}

func (pauseModule) Run(_ *Env, args map[string]any) (Result, error) {
	seconds, err := number(args, "seconds", 0)
	if err != nil {
		return Result{}, err
	}
	minutes, err := number(args, "minutes", 0)
	if err != nil {
		return Result{}, err
	}
	total := seconds + minutes*60
	time.Sleep(time.Duration(total) * time.Second)
	return Result{Message: fmt.Sprintf("Pause von %d Sekunden beendet", total)}, nil
}

type pingModule struct{}

func (pingModule) Validate(map[string]any) error { return nil }

func (pingModule) Run(_ *Env, args map[string]any) (Result, error) {
	data := "pong"
	if has(args, "data") {
		data = raw(args, "data")
		if data == "crash" {
			return Result{}, errors.New("crash angefordert")
		}
	}
	return Result{Data: map[string]any{"ping": data}}, nil
}

type setupModule struct{}

func (setupModule) Validate(map[string]any) error { return nil }

func (setupModule) Run(env *Env, _ map[string]any) (Result, error) {
	facts := map[string]any{}
	if env != nil && env.Facts != nil {
		facts = env.Facts()
	}
	return Result{Facts: facts, Message: "Facts gesammelt"}, nil
}

type metaModule struct{}

var metaActions = map[string]bool{
	"flush_handlers": true, "end_play": true, "clear_facts": true, "clear_host_errors": true, "noop": true,
}

func (metaModule) Validate(args map[string]any) error {
	action := text(args, "_raw_params")
	if !metaActions[action] {
		return fmt.Errorf("meta-Aktion %q wird nicht unterstützt", action)
	}
	return nil
}

func (metaModule) Run(_ *Env, args map[string]any) (Result, error) {
	return Result{Control: text(args, "_raw_params")}, nil
}

type setStatsModule struct{}

func (setStatsModule) Validate(args map[string]any) error {
	if !has(args, "data") {
		return errors.New("set_stats benötigt den Parameter data")
	}
	return nil
}

func (setStatsModule) Run(_ *Env, args map[string]any) (Result, error) {
	return Result{Data: map[string]any{"stats": args["data"]}, Message: "Statistik gesetzt"}, nil
}

type waitForConnectionModule struct{}

func (waitForConnectionModule) Validate(map[string]any) error { return nil }

func (waitForConnectionModule) Run(*Env, map[string]any) (Result, error) {
	return Result{Message: "Verbindung besteht"}, nil
}

type waitForModule struct{}

func (waitForModule) Validate(args map[string]any) error {
	if _, err := choice(args, "state", "started", "started", "stopped", "present", "absent", "drained"); err != nil {
		return err
	}
	if pattern := text(args, "search_regex"); pattern != "" {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("search_regex ist ungültig: %w", err)
		}
	}
	return nil
}

func (waitForModule) Run(_ *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "started", "started", "stopped", "present", "absent", "drained")
	if err != nil {
		return Result{}, err
	}
	port, err := number(args, "port", 0)
	if err != nil {
		return Result{}, err
	}
	timeout, err := number(args, "timeout", 300)
	if err != nil {
		return Result{}, err
	}
	pause, err := number(args, "sleep", 1)
	if err != nil {
		return Result{}, err
	}
	host := firstText(args, "host")
	if host == "" {
		host = "127.0.0.1"
	}
	path := text(args, "path")
	pattern := text(args, "search_regex")
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for {
		if waitConditionMet(state, host, port, path, pattern) {
			return Result{Message: "Bedingung erfüllt"}, nil
		}
		if time.Now().After(deadline) {
			return Result{}, fmt.Errorf("Zeitüberschreitung nach %d Sekunden", timeout)
		}
		time.Sleep(time.Duration(pause) * time.Second)
	}
}

func waitConditionMet(state, host string, port int, path, pattern string) bool {
	if path != "" {
		wantPresent := state == "started" || state == "present"
		_, err := os.Stat(path)
		present := err == nil
		if present && pattern != "" {
			data, readErr := os.ReadFile(path)
			matched, _ := regexp.MatchString(pattern, string(data))
			present = readErr == nil && matched
		}
		return present == wantPresent
	}
	if port == 0 {
		return true
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 3*time.Second)
	if err == nil {
		conn.Close()
	}
	return (err == nil) == (state == "started")
}

type rebootModule struct{}

func (rebootModule) Validate(map[string]any) error { return nil }

func (rebootModule) Run(env *Env, _ map[string]any) (Result, error) {
	if env == nil || env.Runner == nil || !env.Runner.Has("systemctl") {
		return Result{}, errors.New("reboot benötigt systemctl")
	}
	out, err := run(env, Command{Name: "systemctl", Args: []string{"reboot"}})
	if err == nil && out.RC != 0 && strings.Contains(strings.ToLower(out.Stderr), "action reboot already in progress") {
		out.RC = 0
	}
	if err == nil && out.RC == -1 {
		out.RC = 0
	}
	return finish("reboot", out, err, true)
}

type getentModule struct{}

func (getentModule) Validate(args map[string]any) error {
	return requireText(args, "database")
}

func (getentModule) Run(env *Env, args map[string]any) (Result, error) {
	database := text(args, "database")
	commandArgs := []string{database}
	if key := text(args, "key"); key != "" {
		commandArgs = append(commandArgs, key)
	}
	out, err := run(env, Command{Name: "getent", Args: commandArgs})
	if err != nil {
		return Result{}, err
	}
	entries := map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.Stdout), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, ":")
		values := make([]any, 0, len(fields))
		for _, field := range fields {
			values = append(values, field)
		}
		entries[fields[0]] = values
	}
	result := Result{Facts: map[string]any{"getent_" + database: entries}, Data: outputData(out)}
	if out.RC != 0 && boolean(args, "fail_key", true) {
		return result, fmt.Errorf("getent %s: Eintrag nicht gefunden (rc=%d)", database, out.RC)
	}
	return result, nil
}
