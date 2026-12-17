package db

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckLegacyLocation(t *testing.T) {
	root := t.TempDir()
	current := filepath.Join(root, "sqlite", "database.db")
	legacy := filepath.Join(root, "database.db")
	if err := CheckLegacyLocation(current, legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckLegacyLocation(current, legacy); err == nil {
		t.Fatal("existing legacy database must not be hidden")
	}
	if err := CheckLegacyLocation(legacy, legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(current), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(current, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckLegacyLocation(current, legacy); err != nil {
		t.Fatal(err)
	}
}
