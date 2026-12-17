package config

import (
	"strings"
	"testing"
)

func TestDatabaseTypeFailsClosed(t *testing.T) {
	t.Setenv("DATABASE_TYPE", "")
	if settings, err := Load(); err != nil || settings.DatabaseType != "postgres" {
		t.Fatalf("postgres must be the default: %v", err)
	}
	for _, value := range []string{"invalid"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DATABASE_TYPE", value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DATABASE_TYPE") {
				t.Fatalf("unsupported backend must fail explicitly: %v", err)
			}
		})
	}
	t.Setenv("DATABASE_TYPE", "sqlite")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_TYPE", "postgres")
	if settings, err := Load(); err != nil || settings.DatabaseType != "postgres" {
		t.Fatalf("postgres backend must be selectable: %v", err)
	}
}
