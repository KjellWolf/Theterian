package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Repository directories are variables so that tests can redirect them.
var (
	aptSourcesDir = "/etc/apt/sources.list.d"
	yumReposDir   = "/etc/yum.repos.d"
)

func init() {
	register("apt_repository", aptRepositoryModule{})
	register("yum_repository", yumRepositoryModule{})
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func sanitizeFileName(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			builder.WriteRune(r)
		} else {
			builder.WriteRune('_')
		}
	}
	name := strings.Trim(builder.String(), "_")
	if name == "" {
		return "thetherian"
	}
	return name
}

func flag(args map[string]any, key string, fallback bool) string {
	if boolean(args, key, fallback) {
		return "1"
	}
	return "0"
}

// textOrList returns a scalar as text, or a list joined with commas.
func textOrList(args map[string]any, key string) string {
	items, ok := args[key].([]any)
	if !ok {
		return text(args, key)
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, strings.TrimSpace(fmt.Sprint(item)))
	}
	return strings.Join(parts, ",")
}

type aptRepositoryModule struct{}

func (aptRepositoryModule) Validate(args map[string]any) error {
	if err := requireText(args, "repo"); err != nil {
		return err
	}
	if _, err := choice(args, "state", "present", "present", "absent"); err != nil {
		return err
	}
	if strings.ContainsAny(text(args, "filename"), `/\`) {
		return errors.New("filename darf keinen Pfad enthalten")
	}
	return nil
}

func (aptRepositoryModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	fileName := text(args, "filename")
	if fileName == "" {
		fileName = sanitizeFileName(text(args, "repo"))
	}
	path := filepath.Join(aptSourcesDir, fileName+".list")
	previous, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	changed := false
	if state == "absent" {
		if exists {
			if err := os.Remove(path); err != nil {
				return Result{}, err
			}
			changed = true
		}
	} else {
		content := []byte(text(args, "repo") + "\n")
		if !exists || string(previous) != string(content) {
			if err := storeFile(path, previous, exists, content, args); err != nil {
				return Result{}, err
			}
			changed = true
		}
	}
	if changed && boolean(args, "update_cache", true) && env != nil && env.Runner != nil && env.Runner.Has("apt-get") {
		if _, err := runApt(env, "update"); err != nil {
			return Result{}, err
		}
	}
	return Result{Changed: changed}, nil
}

var yumStringKeys = []string{"baseurl", "mirrorlist", "metalink", "gpgkey", "priority", "exclude", "includepkgs", "proxy", "cost"}

var yumFlagKeys = []string{"sslverify", "skip_if_unavailable", "module_hotfixes"}

type yumRepositoryModule struct{}

func (yumRepositoryModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if strings.ContainsAny(text(args, "name"), "[]\n") {
		return errors.New("name darf keine Klammern oder Zeilenumbrüche enthalten")
	}
	if strings.ContainsAny(text(args, "file"), `/\`) {
		return errors.New("file darf keinen Pfad enthalten")
	}
	_, err := choice(args, "state", "present", "present", "absent")
	return err
}

func (yumRepositoryModule) Run(_ *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	id := text(args, "name")
	fileName := firstText(args, "file")
	if fileName == "" {
		fileName = id
	}
	path := filepath.Join(yumReposDir, fileName+".repo")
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
	values := map[string]string{
		"name":     id,
		"enabled":  flag(args, "enabled", true),
		"gpgcheck": flag(args, "gpgcheck", false),
	}
	if description := text(args, "description"); description != "" {
		values["name"] = description
	}
	for _, key := range yumStringKeys {
		if has(args, key) {
			values[key] = textOrList(args, key)
		}
	}
	for _, key := range yumFlagKeys {
		if has(args, key) {
			values[key] = flag(args, key, false)
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	fmt.Fprintf(&builder, "[%s]\n", id)
	for _, key := range keys {
		fmt.Fprintf(&builder, "%s=%s\n", key, values[key])
	}
	content := []byte(builder.String())
	if exists && string(previous) == string(content) {
		return Result{}, nil
	}
	if err := storeFile(path, previous, exists, content, args); err != nil {
		return Result{}, err
	}
	return Result{Changed: true}, nil
}
