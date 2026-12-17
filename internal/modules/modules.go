package modules

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// Module is a native implementation of one ansible.builtin module.
type Module interface {
	Validate(args map[string]any) error
	Run(env *Env, args map[string]any) (Result, error)
}

// Env carries the runtime services a module may use.
type Env struct {
	Runner    Runner
	Facts     func() map[string]any
	Lookup    func(name string) (any, bool)
	Condition func(source string) (bool, error)
	Output    func(stream, line string)
}

// Result describes the outcome of one module run.
type Result struct {
	Changed bool
	Skipped bool
	Message string
	Data    map[string]any
	Facts   map[string]any
	Control string
}

// Command is a program invocation requested by a module.
type Command struct {
	Name   string
	Args   []string
	Dir    string
	Env    []string
	Stdin  string
	OnLine func(stream, line string)
}

// Output is the captured result of a finished command.
type Output struct {
	Stdout string
	Stderr string
	RC     int
}

// Runner starts programs; a returned error means the program could not run at all.
type Runner interface {
	Run(command Command) (Output, error)
	Has(program string) bool
}

var registry = map[string]Module{}

var aliases = map[string]string{"gather_facts": "setup", "systemd_service": "systemd"}

func register(name string, module Module) {
	registry[name] = module
}

type BuiltinInfo struct {
	Name      string `json:"name"`
	Supported bool   `json:"supported"`
}

func BuiltinModules() []BuiltinInfo {
	items := make([]BuiltinInfo, 0, len(registry))
	for name, module := range registry {
		_, unsupported := module.(unsupportedModule)
		items = append(items, BuiltinInfo{Name: name, Supported: !unsupported})
	}
	sort.Slice(items, func(first, second int) bool { return items[first].Name < items[second].Name })
	return items
}

// Lookup returns the implementation for a builtin module name or alias.
func Lookup(name string) (Module, bool) {
	if target, ok := aliases[name]; ok {
		name = target
	}
	module, ok := registry[name]
	return module, ok
}

// ExecRunner runs programs on the local host.
type ExecRunner struct{}

// Has reports whether a program is available in PATH.
func (ExecRunner) Has(program string) bool {
	_, err := exec.LookPath(program)
	return err == nil
}

// Run executes a command and streams its lines to OnLine while collecting output.
func (ExecRunner) Run(command Command) (Output, error) {
	cmd := exec.Command(command.Name, command.Args...)
	cmd.Dir = command.Dir
	cmd.Env = append(os.Environ(), command.Env...)
	if command.Stdin != "" {
		cmd.Stdin = strings.NewReader(command.Stdin)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Output{RC: -1}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Output{RC: -1}, err
	}
	if err := cmd.Start(); err != nil {
		return Output{RC: -1}, err
	}
	var outBuffer, errBuffer strings.Builder
	var workers sync.WaitGroup
	collect := func(stream string, reader io.Reader, buffer *strings.Builder) {
		defer workers.Done()
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			buffer.WriteString(scanner.Text() + "\n")
			if command.OnLine != nil {
				command.OnLine(stream, scanner.Text())
			}
		}
	}
	workers.Add(2)
	go collect("stdout", stdout, &outBuffer)
	go collect("stderr", stderr, &errBuffer)
	workers.Wait()
	output := Output{Stdout: outBuffer.String(), Stderr: errBuffer.String()}
	if waitErr := cmd.Wait(); waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			output.RC = exitErr.ExitCode()
			return output, nil
		}
		return output, waitErr
	}
	return output, nil
}

func raw(args map[string]any, key string) string {
	value, ok := args[key]
	if !ok || value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func text(args map[string]any, key string) string {
	return strings.TrimSpace(raw(args, key))
}

func has(args map[string]any, key string) bool {
	value, ok := args[key]
	return ok && value != nil
}

func firstText(args map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := text(args, key); value != "" {
			return value
		}
	}
	return ""
}

func requireText(args map[string]any, keys ...string) error {
	if firstText(args, keys...) != "" {
		return nil
	}
	return fmt.Errorf("Parameter %s fehlt", strings.Join(keys, " oder "))
}

func boolean(args map[string]any, key string, fallback bool) bool {
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	if typed, ok := value.(bool); ok {
		return typed
	}
	switch strings.ToLower(strings.TrimSpace(fmt.Sprint(value))) {
	case "yes", "true", "on", "1", "y":
		return true
	case "no", "false", "off", "0", "n":
		return false
	}
	return fallback
}

func number(args map[string]any, key string, fallback int) (int, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return fallback, nil
	}
	if typed, ok := value.(int); ok {
		return typed, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
	if err != nil {
		return 0, fmt.Errorf("Parameter %s muss eine Zahl sein", key)
	}
	return parsed, nil
}

func list(args map[string]any, key string) []string {
	value, ok := args[key]
	if !ok || value == nil {
		return nil
	}
	if items, ok := value.([]any); ok {
		result := make([]string, 0, len(items))
		for _, item := range items {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				result = append(result, s)
			}
		}
		return result
	}
	return strings.FieldsFunc(fmt.Sprint(value), func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
}

func choice(args map[string]any, key, fallback string, allowed ...string) (string, error) {
	value := text(args, key)
	if value == "" {
		value = fallback
	}
	for _, option := range allowed {
		if value == option {
			return value, nil
		}
	}
	return "", fmt.Errorf("Parameter %s hat den ungültigen Wert %q", key, value)
}

func fileMode(args map[string]any) (os.FileMode, bool, error) {
	if !has(args, "mode") {
		return 0, false, nil
	}
	value := text(args, "mode")
	parsed, err := strconv.ParseUint(value, 8, 32)
	if err != nil {
		return 0, false, fmt.Errorf("mode %q ist keine Oktalzahl", value)
	}
	return os.FileMode(parsed) & 0o777, true, nil
}

func splitCommand(line string) ([]string, error) {
	var args []string
	var current strings.Builder
	var quote rune
	hasToken := false
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			hasToken = true
		case unicode.IsSpace(r):
			if hasToken {
				args = append(args, current.String())
				current.Reset()
				hasToken = false
			}
		default:
			current.WriteRune(r)
			hasToken = true
		}
	}
	if quote != 0 {
		return nil, errors.New("Anführungszeichen sind nicht geschlossen")
	}
	if hasToken {
		args = append(args, current.String())
	}
	return args, nil
}

func run(env *Env, command Command) (Output, error) {
	if env == nil || env.Runner == nil {
		return Output{}, errors.New("kein Runner verfügbar")
	}
	if command.OnLine == nil {
		command.OnLine = env.Output
	}
	return env.Runner.Run(command)
}

func finish(name string, out Output, err error, changed bool) (Result, error) {
	result := Result{Changed: changed, Data: outputData(out)}
	if err != nil {
		return result, fmt.Errorf("%s: %w", name, err)
	}
	if out.RC != 0 {
		return result, fmt.Errorf("%s beendet mit rc=%d: %s", name, out.RC, strings.TrimSpace(out.Stderr))
	}
	return result, nil
}

func outputData(out Output) map[string]any {
	stdout := strings.TrimRight(out.Stdout, "\r\n")
	stderr := strings.TrimRight(out.Stderr, "\r\n")
	return map[string]any{
		"rc":           out.RC,
		"stdout":       stdout,
		"stdout_lines": outputLines(stdout),
		"stderr":       stderr,
		"stderr_lines": outputLines(stderr),
	}
}

func outputLines(value string) []any {
	result := []any{}
	if value == "" {
		return result
	}
	for _, line := range strings.Split(value, "\n") {
		result = append(result, line)
	}
	return result
}
