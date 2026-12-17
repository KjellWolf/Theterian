package api

import (
	"strings"
	"testing"
)

func TestRedactSecretText(t *testing.T) {
	value := `password=secret token:abc123 {"api_key":"hidden"} Authorization: Bearer abc`
	redacted := redactSecretText(value)
	if redacted == value || strings.Contains(redacted, "secret") || strings.Contains(redacted, "abc123") || strings.Contains(redacted, "hidden") {
		t.Fatalf("secrets remained in %q", redacted)
	}
}
