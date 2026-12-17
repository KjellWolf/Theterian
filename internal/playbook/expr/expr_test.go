package expr

import "testing"

func TestConditionComparesVariables(t *testing.T) {
	vars := map[string]any{"name": "web", "count": 3}
	cases := map[string]bool{
		"name == 'web'":                true,
		"name != 'db'":                 true,
		"count > 2":                    true,
		"count <= 2":                   false,
		"name == 'web' and count == 3": true,
		"name == 'db' or count == 3":   true,
		"not (count == 3)":             false,
		"name in ['web', 'db']":        true,
		"name is defined":              true,
		"missing is defined":           false,
		"missing is undefined":         true,
	}
	for source, want := range cases {
		got, err := Condition(source, vars)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		if got != want {
			t.Fatalf("%s: got %v, want %v", source, got, want)
		}
	}
}

func TestUndefinedVariableIsAnError(t *testing.T) {
	if _, err := Condition("missing == 'x'", map[string]any{}); err == nil {
		t.Fatal("undefined variable should be rejected")
	}
}

func TestFiltersApplyToValues(t *testing.T) {
	vars := map[string]any{"name": "web"}
	got, err := Evaluate("name | upper", vars)
	if err != nil || got != "WEB" {
		t.Fatalf("upper: got %v, %v", got, err)
	}
	got, err = Evaluate("missing | default('fallback')", vars)
	if err != nil || got != "fallback" {
		t.Fatalf("default: got %v, %v", got, err)
	}
	vars["ansible_facts"] = map[string]any{"uptime_seconds": "42"}
	got, err = Evaluate("ansible_facts.uptime_seconds | int", vars)
	if err != nil || got != 42 {
		t.Fatalf("nested int: got %v (%T), %v", got, got, err)
	}
}

func TestRenderKeepsSinglePlaceholderType(t *testing.T) {
	vars := map[string]any{"name": "web", "count": 3}
	got, err := Render("http://{{ name }}:{{ count }}", vars)
	if err != nil || got != "http://web:3" {
		t.Fatalf("mixed template: got %v, %v", got, err)
	}
	got, err = Render("{{ count }}", vars)
	if err != nil || got != 3 {
		t.Fatalf("single placeholder: got %v, %v", got, err)
	}
	got, err = Render("plain text", vars)
	if err != nil || got != "plain text" {
		t.Fatalf("no placeholder: got %v, %v", got, err)
	}
}

func TestSyntaxChecks(t *testing.T) {
	if err := CheckExpression("(name == 'web'"); err == nil {
		t.Fatal("unclosed parenthesis should be rejected")
	}
	if err := CheckExpression("name == 'web'"); err != nil {
		t.Fatalf("valid expression rejected: %v", err)
	}
	if err := CheckTemplate("{{ name"); err == nil {
		t.Fatal("unclosed placeholder should be rejected")
	}
	if err := CheckTemplate("{% if name %}x{% endif %}"); err == nil {
		t.Fatal("jinja blocks should be rejected")
	}
	if err := CheckTemplate("{{ name }}"); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
}
