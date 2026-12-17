package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSQLiteBackupRestoreAndMigrations(t *testing.T) {
	root := t.TempDir()
	originalPath := filepath.Join(root, "original", "thetherian.db")
	original, err := Open(originalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(context.Background(), original, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	if _, err := original.Exec(`INSERT INTO settings (key, value) VALUES ('backup-check', 'ok')`); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(root, "backup.db")
	if _, err := original.Exec(`VACUUM INTO '` + backupPath + `'`); err != nil {
		t.Fatal(err)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}

	restored, err := Open(filepath.Join(root, "restored", "thetherian.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.Exec(`ATTACH DATABASE '` + backupPath + `' AS source; CREATE TABLE schema_migrations AS SELECT * FROM source.schema_migrations; CREATE TABLE settings AS SELECT * FROM source.settings; DETACH DATABASE source`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(context.Background(), restored, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	var value string
	if err := restored.QueryRow(`SELECT value FROM settings WHERE key = 'backup-check'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "ok" {
		t.Fatalf("restored value = %q", value)
	}
}
