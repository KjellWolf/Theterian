package playbook

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"thetherian/internal/modules"
)

// Play is one play of a playbook with its variables, tasks and handlers.
type Play struct {
	Name        string
	Vars        map[string]any
	GatherFacts bool
	Tasks       []Task
	Handlers    []Task
	Serial      []string
}

// Task is a module invocation or a block; conditions and variables of a block are inherited by its tasks.
type Task struct {
	Name         string
	Module       string
	Args         map[string]any
	When         []string
	Register     string
	Notify       []string
	Loop         any
	LoopVar      string
	IndexVar     string
	IgnoreErrors bool
	ChangedWhen  []string
	FailedWhen   []string
	Vars         map[string]any
	IsBlock      bool
	Block        []Task
	Rescue       []Task
	Always       []Task
}

var (
	playKeys        = setOf("name", "hosts", "gather_facts", "vars", "tasks", "pre_tasks", "post_tasks", "handlers", "become", "become_user", "become_method", "become_flags", "remote_user", "connection", "tags", "serial")
	taskKeys        = setOf("name", "tags", "become", "become_user", "become_method", "become_flags", "no_log", "check_mode", "diff", "collections", "when", "register", "notify", "loop", "with_items", "loop_control", "ignore_errors", "changed_when", "failed_when", "vars", "args", "block", "rescue", "always")
	unsupported     = setOf("delegate_to", "delegate_facts", "run_once", "until", "retries", "delay", "async", "poll", "environment", "throttle", "any_errors_fatal", "module_defaults", "action", "local_action", "roles", "vars_files", "vars_prompt", "strategy")
	rawModules      = setOf("command", "shell", "raw", "meta")
	keyValuePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	identifier      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	blockForbidden  = []string{"loop", "with_items", "register", "notify", "changed_when", "failed_when", "ignore_errors"}
)

// Parse reads a playbook into plays and rejects keywords, modules and references the agent cannot execute.
func Parse(content string) ([]Play, error) {
	var document any
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		return nil, fmt.Errorf("YAML ungültig: %w", err)
	}
	plays, err := buildPlays(document)
	if err != nil {
		return nil, err
	}
	handlers := map[string]bool{}
	for _, play := range plays {
		for _, handler := range play.Handlers {
			handlers[handler.Name] = true
		}
	}
	for _, play := range plays {
		if err := checkNotify(play.Tasks, handlers); err != nil {
			return nil, err
		}
	}
	return plays, nil
}

func buildPlays(document any) ([]Play, error) {
	switch root := document.(type) {
	case nil:
		return nil, errors.New("Playbook ist leer")
	case map[string]any:
		if !isPlay(root) {
			return nil, errors.New("Playbook muss eine Liste von Plays oder Tasks sein")
		}
		play, err := buildPlay(root)
		if err != nil {
			return nil, err
		}
		return []Play{play}, nil
	case []any:
		if len(root) == 0 {
			return nil, errors.New("Playbook ist leer")
		}
		plays, tasks := 0, 0
		for _, item := range root {
			if values, ok := item.(map[string]any); ok && isPlay(values) {
				plays++
			} else {
				tasks++
			}
		}
		if plays > 0 && tasks > 0 {
			return nil, errors.New("Playbook mischt Plays und Tasks")
		}
		if plays == 0 {
			play, err := buildPlay(map[string]any{"tasks": root})
			if err != nil {
				return nil, err
			}
			return []Play{play}, nil
		}
		result := make([]Play, 0, plays)
		for _, item := range root {
			play, err := buildPlay(item.(map[string]any))
			if err != nil {
				return nil, err
			}
			result = append(result, play)
		}
		return result, nil
	}
	return nil, errors.New("Playbook muss eine Liste von Plays oder Tasks sein")
}

func isPlay(values map[string]any) bool {
	for _, key := range []string{"hosts", "tasks", "pre_tasks", "post_tasks", "handlers"} {
		if _, ok := values[key]; ok {
			return true
		}
	}
	return false
}

func buildPlay(values map[string]any) (Play, error) {
	for _, key := range sortedKeys(values) {
		if unsupported[key] {
			return Play{}, fmt.Errorf("Play-Schlüsselwort %q wird nicht unterstützt", key)
		}
		if !playKeys[key] {
			return Play{}, fmt.Errorf("Play-Schlüsselwort %q ist unbekannt", key)
		}
	}
	play := Play{Name: scalar(values["name"]), GatherFacts: true}
	var err error
	if play.Vars, err = mappingValue(values["vars"], "vars"); err != nil {
		return Play{}, err
	}
	if value, ok := values["gather_facts"]; ok {
		play.GatherFacts = flagValue(value)
	}
	if play.Serial, err = serialValue(values["serial"]); err != nil {
		return Play{}, err
	}
	for _, key := range []string{"pre_tasks", "tasks", "post_tasks"} {
		tasks, err := taskList(values[key], key)
		if err != nil {
			return Play{}, err
		}
		play.Tasks = append(play.Tasks, tasks...)
	}
	if play.Handlers, err = taskList(values["handlers"], "handlers"); err != nil {
		return Play{}, err
	}
	return play, nil
}

var errSerial = errors.New("serial muss eine positive Zahl, eine Prozentangabe wie \"30%\" oder eine Liste davon sein")

// serialValue normalizes a serial batch size, percentage or list of them.
func serialValue(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	items, isList := value.([]any)
	if !isList {
		batch, err := serialBatch(value)
		if err != nil {
			return nil, err
		}
		return []string{batch}, nil
	}
	if len(items) == 0 {
		return nil, errSerial
	}
	batches := make([]string, 0, len(items))
	for _, item := range items {
		batch, err := serialBatch(item)
		if err != nil {
			return nil, err
		}
		batches = append(batches, batch)
	}
	return batches, nil
}

func serialBatch(value any) (string, error) {
	switch typed := value.(type) {
	case int:
		if typed >= 1 {
			return strconv.Itoa(typed), nil
		}
	case string:
		text := strings.TrimSpace(typed)
		percent := strings.HasSuffix(text, "%")
		count, err := strconv.Atoi(strings.TrimSuffix(text, "%"))
		if err == nil && count >= 1 && (!percent || count <= 100) {
			return text, nil
		}
	}
	return "", errSerial
}

// SerialBatchSizes expands serial specifications into concrete batch sizes.
func SerialBatchSizes(total int, specs []string) []int {
	if total <= 0 {
		return nil
	}
	if len(specs) == 0 {
		return []int{total}
	}
	sizes := make([]int, 0, len(specs)+1)
	remaining := total
	for index := 0; remaining > 0; index++ {
		spec := specs[len(specs)-1]
		if index >= len(specs) {
			spec = specs[len(specs)-1]
		} else {
			spec = specs[index]
		}
		batch := 0
		if strings.HasSuffix(spec, "%") {
			percent, _ := strconv.Atoi(strings.TrimSuffix(spec, "%"))
			batch = (total*percent + 99) / 100
		} else {
			batch, _ = strconv.Atoi(spec)
		}
		if batch < 1 {
			batch = 1
		}
		if batch > remaining {
			batch = remaining
		}
		sizes = append(sizes, batch)
		remaining -= batch
	}
	return sizes
}

func taskList(value any, key string) ([]Task, error) {
	if value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s muss eine Liste sein", key)
	}
	tasks := make([]Task, 0, len(items))
	for _, item := range items {
		task, err := buildTask(item)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func buildTask(item any) (Task, error) {
	values, ok := item.(map[string]any)
	if !ok {
		return Task{}, errors.New("Task muss eine Zuordnung sein")
	}
	task := Task{Name: scalar(values["name"]), LoopVar: "item", Args: map[string]any{}}
	var moduleKey string
	var moduleValue any
	for _, key := range sortedKeys(values) {
		if unsupported[key] || (strings.HasPrefix(key, "with_") && key != "with_items") {
			return Task{}, fmt.Errorf("Task %q: Schlüsselwort %q wird nicht unterstützt", task.Name, key)
		}
		if !taskKeys[key] {
			if moduleKey != "" {
				return Task{}, fmt.Errorf("Task %q enthält mehrere Module: %s und %s", task.Name, moduleKey, key)
			}
			moduleKey, moduleValue = key, values[key]
		}
	}
	if err := applyKeywords(&task, values); err != nil {
		return Task{}, fmt.Errorf("Task %q: %w", task.Name, err)
	}
	if _, isBlock := values["block"]; isBlock {
		return buildBlock(task, values, moduleKey)
	}
	for _, key := range []string{"rescue", "always"} {
		if _, ok := values[key]; ok {
			return Task{}, fmt.Errorf("Task %q: %s ist nur zusammen mit block erlaubt", task.Name, key)
		}
	}
	if moduleKey == "" {
		return Task{}, fmt.Errorf("Task %q enthält kein Modul", task.Name)
	}
	name, err := moduleName(moduleKey)
	if err != nil {
		return Task{}, fmt.Errorf("Task %q: %w", task.Name, err)
	}
	task.Module = name
	if task.Name == "" {
		task.Name = moduleKey
	}
	args, err := moduleArgs(name, moduleValue)
	if err != nil {
		return Task{}, fmt.Errorf("Task %q: %w", task.Name, err)
	}
	extra, err := mappingValue(values["args"], "args")
	if err != nil {
		return Task{}, fmt.Errorf("Task %q: %w", task.Name, err)
	}
	for key, value := range extra {
		args[key] = value
	}
	task.Args = args
	return task, nil
}

func buildBlock(task Task, values map[string]any, moduleKey string) (Task, error) {
	if moduleKey != "" {
		return Task{}, fmt.Errorf("Task %q: block darf kein Modul enthalten", task.Name)
	}
	for _, key := range blockForbidden {
		if _, ok := values[key]; ok {
			return Task{}, fmt.Errorf("Task %q: %s ist für block nicht unterstützt", task.Name, key)
		}
	}
	var err error
	task.IsBlock = true
	if task.Block, err = taskList(values["block"], "block"); err != nil {
		return Task{}, err
	}
	if task.Rescue, err = taskList(values["rescue"], "rescue"); err != nil {
		return Task{}, err
	}
	if task.Always, err = taskList(values["always"], "always"); err != nil {
		return Task{}, err
	}
	if task.Name == "" {
		task.Name = "block"
	}
	for _, group := range [][]Task{task.Block, task.Rescue, task.Always} {
		prepend(group, task.When, task.Vars)
	}
	return task, nil
}

// prepend passes the conditions and variables of a block down to all of its descendant tasks.
func prepend(tasks []Task, when []string, vars map[string]any) {
	for i := range tasks {
		tasks[i].When = append(append([]string{}, when...), tasks[i].When...)
		tasks[i].Vars = mergeVars(vars, tasks[i].Vars)
		if tasks[i].IsBlock {
			prepend(tasks[i].Block, when, vars)
			prepend(tasks[i].Rescue, when, vars)
			prepend(tasks[i].Always, when, vars)
		}
	}
}

func applyKeywords(task *Task, values map[string]any) error {
	var err error
	if value, ok := values["when"]; ok {
		if task.When, err = stringList(value); err != nil {
			return err
		}
	}
	if value, ok := values["changed_when"]; ok {
		if task.ChangedWhen, err = stringList(value); err != nil {
			return err
		}
	}
	if value, ok := values["failed_when"]; ok {
		if task.FailedWhen, err = stringList(value); err != nil {
			return err
		}
	}
	if value, ok := values["notify"]; ok {
		if task.Notify, err = stringList(value); err != nil {
			return err
		}
	}
	if value, ok := values["register"]; ok {
		task.Register = scalar(value)
		if !identifier.MatchString(task.Register) {
			return fmt.Errorf("register %q ist kein gültiger Variablenname", task.Register)
		}
	}
	if value, ok := values["ignore_errors"]; ok {
		task.IgnoreErrors = flagValue(value)
	}
	if value, ok := values["vars"]; ok {
		if task.Vars, err = mappingValue(value, "vars"); err != nil {
			return err
		}
	}
	_, hasLoop := values["loop"]
	_, hasItems := values["with_items"]
	if hasLoop && hasItems {
		return errors.New("loop und with_items dürfen nicht zusammen verwendet werden")
	}
	if hasLoop {
		task.Loop = values["loop"]
	} else if hasItems {
		task.Loop = values["with_items"]
	}
	if value, ok := values["loop_control"]; ok {
		control, err := mappingValue(value, "loop_control")
		if err != nil {
			return err
		}
		for key, setting := range control {
			switch key {
			case "loop_var":
				task.LoopVar = scalar(setting)
			case "index_var":
				task.IndexVar = scalar(setting)
			case "label":
			default:
				return fmt.Errorf("loop_control.%s wird nicht unterstützt", key)
			}
		}
	}
	if !identifier.MatchString(task.LoopVar) {
		return fmt.Errorf("loop_var %q ist kein gültiger Variablenname", task.LoopVar)
	}
	if task.IndexVar != "" && !identifier.MatchString(task.IndexVar) {
		return fmt.Errorf("index_var %q ist kein gültiger Variablenname", task.IndexVar)
	}
	return nil
}

func moduleName(key string) (string, error) {
	name := key
	switch {
	case strings.HasPrefix(key, "ansible.builtin."):
		name = strings.TrimPrefix(key, "ansible.builtin.")
	case strings.HasPrefix(key, "ansible.legacy."):
		name = strings.TrimPrefix(key, "ansible.legacy.")
	case strings.Contains(key, "."):
		return "", fmt.Errorf("Collection-Modul %q wird nicht unterstützt; nur ansible.builtin-Module sind verfügbar", key)
	}
	if _, ok := modules.Lookup(name); !ok {
		if strings.HasPrefix(name, "include") || strings.HasPrefix(name, "import") {
			return "", fmt.Errorf("%s wird nicht unterstützt; Tasks müssen direkt im Playbook stehen", name)
		}
		return "", fmt.Errorf("Modul %q wird nicht unterstützt", name)
	}
	return name, nil
}

func moduleArgs(name string, value any) (map[string]any, error) {
	switch typed := value.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return typed, nil
	case string:
		if rawModules[name] || !strings.Contains(typed, "=") {
			return map[string]any{"_raw_params": typed}, nil
		}
		return keyValues(typed), nil
	}
	return nil, errors.New("Modulargumente müssen eine Zuordnung oder Text sein")
}

// keyValues parses `key=value` pairs; any other form is kept as free-form text.
func keyValues(line string) map[string]any {
	result := map[string]any{}
	for _, field := range strings.Fields(line) {
		if !keyValuePattern.MatchString(field) {
			return map[string]any{"_raw_params": line}
		}
		key, value, _ := strings.Cut(field, "=")
		result[key] = strings.Trim(value, `"'`)
	}
	return result
}

func checkNotify(tasks []Task, handlers map[string]bool) error {
	for _, task := range tasks {
		if task.IsBlock {
			for _, group := range [][]Task{task.Block, task.Rescue, task.Always} {
				if err := checkNotify(group, handlers); err != nil {
					return err
				}
			}
			continue
		}
		for _, name := range task.Notify {
			if !handlers[name] {
				return fmt.Errorf("Task %q benachrichtigt den unbekannten Handler %q", task.Name, name)
			}
		}
	}
	return nil
}

func setOf(values ...string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func mappingValue(value any, key string) (map[string]any, error) {
	if value == nil {
		return map[string]any{}, nil
	}
	mapping, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s muss eine Zuordnung sein", key)
	}
	return mapping, nil
}

func mergeVars(base, override map[string]any) map[string]any {
	result := make(map[string]any, len(base)+len(override))
	for key, value := range base {
		result[key] = value
	}
	for key, value := range override {
		result[key] = value
	}
	return result
}

func stringList(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return []string{scalar(value)}, nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, scalar(item))
	}
	return result, nil
}

func scalar(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func flagValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "yes", "on", "y", "1":
			return true
		}
	case int:
		return typed != 0
	}
	return false
}
