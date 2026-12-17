package modules

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func init() {
	register("assemble", assembleModule{})
}

type assembleModule struct{}

func (assembleModule) Validate(args map[string]any) error {
	if err := requireText(args, "src"); err != nil {
		return err
	}
	if err := requireText(args, "dest"); err != nil {
		return err
	}
	if pattern := text(args, "regexp"); pattern != "" {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("regexp ist ungültig: %w", err)
		}
	}
	return nil
}

// Run concatenates the files of src in name order and writes the result to dest when it differs.
func (assembleModule) Run(_ *Env, args map[string]any) (Result, error) {
	src, dest := text(args, "src"), text(args, "dest")
	entries, err := os.ReadDir(src)
	if err != nil {
		return Result{}, err
	}
	var filter *regexp.Regexp
	if pattern := text(args, "regexp"); pattern != "" {
		if filter, err = regexp.Compile(pattern); err != nil {
			return Result{}, err
		}
	}
	ignoreHidden := boolean(args, "ignore_hidden", false)
	delimiter := strings.ReplaceAll(raw(args, "delimiter"), `\n`, "\n")
	var content []byte
	count := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || (ignoreHidden && strings.HasPrefix(name, ".")) {
			continue
		}
		if filter != nil && !filter.MatchString(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return Result{}, err
		}
		if count > 0 && delimiter != "" {
			content = append(content, delimiter...)
			if !strings.HasSuffix(delimiter, "\n") {
				content = append(content, '\n')
			}
		}
		content = append(content, data...)
		count++
	}
	previous, exists, err := readOptional(dest)
	if err != nil {
		return Result{}, err
	}
	changed := false
	if !exists || string(previous) != string(content) {
		if err := storeFile(dest, previous, exists, content, args); err != nil {
			return Result{}, err
		}
		changed = true
	}
	ownership, err := applyOwnership(dest, args)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: changed || ownership, Message: fmt.Sprintf("%d Fragmente zusammengefügt", count)}, nil
}
