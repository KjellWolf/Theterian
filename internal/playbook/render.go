package playbook

import (
	"fmt"
	"strings"

	"thetherian/internal/playbook/expr"
)

// Templated reports whether a module argument contains a template that is only resolved at run time.
func Templated(module string, args map[string]any) bool {
	found := false
	_ = templateStrings(module, args, func(text string) error {
		if strings.Contains(text, "{{") {
			found = true
		}
		return nil
	})
	return found
}

// RenderArgs resolves template strings of module arguments; copy content is taken literally.
func RenderArgs(module string, args map[string]any, vars map[string]any) (map[string]any, error) {
	rendered := make(map[string]any, len(args))
	for key, value := range args {
		if (module == "copy" || module == "config_deploy") && key == "content" {
			rendered[key] = value
			continue
		}
		item, err := RenderValue(value, vars)
		if err != nil {
			return nil, fmt.Errorf("Parameter %q: %w", key, err)
		}
		rendered[key] = item
	}
	return rendered, nil
}

// RenderValue resolves template strings in a value and all nested values.
func RenderValue(value any, vars map[string]any) (any, error) {
	switch typed := value.(type) {
	case string:
		return expr.Render(typed, vars)
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			rendered, err := RenderValue(item, vars)
			if err != nil {
				return nil, err
			}
			result[key] = rendered
		}
		return result, nil
	case []any:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			rendered, err := RenderValue(item, vars)
			if err != nil {
				return nil, err
			}
			result = append(result, rendered)
		}
		return result, nil
	}
	return value, nil
}

// templateStrings calls check for every argument string that is rendered at run time.
func templateStrings(module string, args map[string]any, check func(string) error) error {
	for key, value := range args {
		if (module == "copy" || module == "config_deploy") && key == "content" {
			continue
		}
		if err := walkStrings(value, check); err != nil {
			return fmt.Errorf("Parameter %q: %w", key, err)
		}
	}
	return nil
}

func walkStrings(value any, check func(string) error) error {
	switch typed := value.(type) {
	case string:
		return check(typed)
	case map[string]any:
		for _, item := range typed {
			if err := walkStrings(item, check); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range typed {
			if err := walkStrings(item, check); err != nil {
				return err
			}
		}
	}
	return nil
}
