// Package testdb provides isolated databases for backend integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"thetherian/internal/db"
)

func RejectWrites(t *testing.T, database *sql.DB, sqliteSQL, postgresSQL string) {
	t.Helper()
	query := sqliteSQL
	if os.Getenv("TEST_POSTGRES") != "" {
		query = `CREATE FUNCTION test_reject_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test failure'; END $$; ` + postgresSQL
	}
	if _, err := database.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func DropTrigger(t *testing.T, database *sql.DB, name, table string) {
	t.Helper()
	query := "DROP TRIGGER " + name
	if os.Getenv("TEST_POSTGRES") != "" {
		query += " ON " + table
	}
	if _, err := database.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// Open uses SQLite unless TEST_POSTGRES is set. PostgreSQL tests require a
// dedicated test server whose configured user is allowed to create databases.
func Open(t *testing.T, sqlitePath, migrations string) *sql.DB {
	t.Helper()
	if os.Getenv("TEST_POSTGRES") == "" {
		database, err := db.Open(sqlitePath)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = database.Close() })
		if err := db.Migrate(context.Background(), database, migrations); err != nil {
			t.Fatal(err)
		}
		return database
	}

	settings := db.PostgresConfig{
		Host: os.Getenv("POSTGRES_HOST"), Port: os.Getenv("POSTGRES_PORT"),
		Database: os.Getenv("POSTGRES_DB"), User: os.Getenv("POSTGRES_USER"),
		Password: os.Getenv("POSTGRES_PASSWORD"), SSLMode: os.Getenv("POSTGRES_SSLMODE"),
		SSLRoot: os.Getenv("POSTGRES_SSLROOTCERT"),
	}
	admin, err := db.OpenPostgres(settings)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	name := "thetherian_test_" + hex.EncodeToString(id)
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		_ = admin.Close()
	})
	settings.Database = name
	database, err := db.OpenPostgres(settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.Migrate(context.Background(), database, filepath.Join(migrations, "postgres")); err != nil {
		t.Fatal(err)
	}
	return database
}
