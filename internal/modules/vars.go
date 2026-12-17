package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

func init() {
	register("include_vars", includeVarsModule{})
}

var varFileExtensions = map[string]bool{".yml": true, ".yaml": true, ".json": true}

func includeVarsPath(args map[string]any) string {
	return firstText(args, "file", "dir", "_raw_params")
}

// loadVarFile parses one YAML or JSON variable file.
func loadVarFile(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var values map[string]any
	if err := yaml.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return values, nil
}

type includeVarsModule struct{}

func (includeVarsModule) Validate(args map[string]any) error {
	if includeVarsPath(args) == "" {
		return errors.New("include_vars benötigt file, dir oder einen Pfad")
	}
	if has(args, "depth") {
		return errors.New("include_vars: depth wird nicht unterstützt")
	}
	if pattern := text(args, "files_matching"); pattern != "" {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("files_matching ist ungültig: %w", err)
		}
	}
	return nil
}

// Run loads variables from a file or from the top level of a directory into facts.
func (includeVarsModule) Run(_ *Env, args map[string]any) (Result, error) {
	path := includeVarsPath(args)
	info, err := os.Stat(path)
	if err != nil {
		return Result{}, err
	}
	vars := map[string]any{}
	if !info.IsDir() {
		if vars, err = loadVarFile(path); err != nil {
			return Result{}, err
		}
	} else {
		var filter *regexp.Regexp
		if pattern := text(args, "files_matching"); pattern != "" {
			if filter, err = regexp.Compile(pattern); err != nil {
				return Result{}, err
			}
		}
		ignored := list(args, "ignore_files")
		entries, err := os.ReadDir(path)
		if err != nil {
			return Result{}, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !varFileExtensions[strings.ToLower(filepath.Ext(name))] || oneOf(name, ignored...) {
				continue
			}
			if filter != nil && !filter.MatchString(name) {
				continue
			}
			loaded, err := loadVarFile(filepath.Join(path, name))
			if err != nil {
				return Result{}, err
			}
			for key, value := range loaded {
				vars[key] = value
			}
		}
	}
	facts := vars
	if name := text(args, "name"); name != "" {
		facts = map[string]any{name: vars}
	}
	return Result{Facts: facts, Message: fmt.Sprintf("%d Variablen geladen", len(vars))}, nil
}
