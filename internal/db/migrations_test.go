package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationPrefixesAreUnique(t *testing.T) {
	entries, err := os.ReadDir("../../migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	seen := map[string]string{}
	for _, entry := range entries {
		prefix, _, found := strings.Cut(entry.Name(), "_")
		if !found || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		if other, exists := seen[prefix]; exists {
			t.Fatalf("migration prefix %s used by %s and %s", prefix, other, entry.Name())
		}
		seen[prefix] = entry.Name()
	}
}

func TestConfigFilenameMigrationPreservesVersions(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, name := range []string{"015_library_configs.sql"} {
		contents, err := os.ReadFile(filepath.Join("../../migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(string(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.Exec(`INSERT INTO library_configs (id, name) VALUES ('config', 'old.conf'); INSERT INTO library_config_versions (config_id, version, content_text, content_sha256, created_at) VALUES ('config', 1, 'original', 'digest', 123)`); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile("../../migrations/016_config_filenames.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(contents)); err != nil {
		t.Fatal(err)
	}
	var filename, content string
	var createdAt int
	if err := database.QueryRow(`SELECT filename, content_text, created_at FROM library_config_versions WHERE config_id = 'config' AND version = 1`).Scan(&filename, &content, &createdAt); err != nil {
		t.Fatal(err)
	}
	if filename != "old.conf" || content != "original" || createdAt != 123 {
		t.Fatalf("migration lost data: %q %q %d", filename, content, createdAt)
	}
	if _, err := database.Exec(`INSERT INTO library_config_versions (config_id, version, content_text, content_sha256, filename) VALUES ('config', 2, 'original', 'digest', 'different.conf')`); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationsCreateDefaultAgentGroup(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(context.Background(), database, "../../migrations"); err != nil {
		t.Fatal(err)
	}

	var id, name string
	if err := database.QueryRow(`SELECT id, name FROM groups WHERE name = 'Default'`).Scan(&id, &name); err != nil {
		t.Fatal(err)
	}
	if id == "" || name != "Default" {
		t.Fatalf("default group = %q, %q", id, name)
	}

	contents, err := os.ReadFile("../../migrations/024_default_agent_group.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(contents)); err != nil {
		t.Fatalf("default group migration is not idempotent: %v", err)
	}
}
