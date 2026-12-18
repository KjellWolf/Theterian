package db

import (
	"context"
	"database/sql"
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

func TestMigrationRestoresAgentsAfterInstallRevocation(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(context.Background(), database, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('affected', 'Affected', 'affected', '', '', '', 'affected-fingerprint', 'approved')`,
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('rejected', 'Rejected', 'rejected', '', '', '', 'rejected-fingerprint', 'rejected')`,
		`INSERT INTO agent_certificates (fingerprint, agent_id, expires_at, revoked_at) VALUES ('affected-fingerprint', 'affected', unixepoch() + 3600, unixepoch())`,
		`INSERT INTO agent_certificates (fingerprint, agent_id, expires_at, revoked_at) VALUES ('rejected-fingerprint', 'rejected', unixepoch() + 3600, unixepoch())`,
		`INSERT INTO enrollment_tokens (token_hash, expires_at) VALUES (X'01', unixepoch() + 3600), (X'02', unixepoch() + 3600)`,
		`INSERT INTO agent_installs (id, secret_hash, token_hash, agent_id, status, expires_at) VALUES ('affected-install', X'11', X'01', 'affected', 'revoked', unixepoch() + 3600)`,
		`INSERT INTO agent_installs (id, secret_hash, token_hash, agent_id, status, expires_at) VALUES ('rejected-install', X'12', X'02', 'rejected', 'revoked', unixepoch() + 3600)`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	contents, err := os.ReadFile("../../migrations/025_restore_install_revoked_agents.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(contents)); err != nil {
		t.Fatal(err)
	}
	var affected, rejected sql.NullInt64
	if err := database.QueryRow(`SELECT revoked_at FROM agent_certificates WHERE fingerprint = 'affected-fingerprint'`).Scan(&affected); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT revoked_at FROM agent_certificates WHERE fingerprint = 'rejected-fingerprint'`).Scan(&rejected); err != nil {
		t.Fatal(err)
	}
	if affected.Valid || !rejected.Valid {
		t.Fatalf("migration restored incorrect certificates: affected=%v rejected=%v", affected, rejected)
	}
}

func TestMigrationRecreatesMissingAgentCertificates(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(context.Background(), database, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('missing', 'Missing', 'missing', '', '', '', 'missing-fingerprint', 'approved')`,
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('rejected', 'Rejected', 'rejected', '', '', '', 'rejected-fingerprint', 'rejected')`,
		`INSERT INTO enrollment_tokens (token_hash, expires_at) VALUES (X'21', unixepoch() + 3600), (X'22', unixepoch() + 3600)`,
		`INSERT INTO agent_installs (id, secret_hash, token_hash, agent_id, status, expires_at) VALUES ('missing-install', X'31', X'21', 'missing', 'revoked', unixepoch() + 3600)`,
		`INSERT INTO agent_installs (id, secret_hash, token_hash, agent_id, status, expires_at) VALUES ('rejected-install', X'32', X'22', 'rejected', 'revoked', unixepoch() + 3600)`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	contents, err := os.ReadFile("../../migrations/026_recreate_missing_agent_certificates.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(contents)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM agent_certificates WHERE fingerprint = 'missing-fingerprint' AND agent_id = 'missing' AND revoked_at IS NULL`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("missing certificate recreated %d times, want 1", count)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM agent_certificates WHERE fingerprint = 'rejected-fingerprint'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("migration recreated a rejected agent certificate")
	}

	if _, err := database.Exec(string(contents)); err != nil {
		t.Fatalf("missing certificate migration is not idempotent: %v", err)
	}
}

func TestMigrationClearsSyntheticAgentVersions(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(context.Background(), database, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO build_versions (build_id, version) VALUES ('old-build', '1.0.99')`); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile("../../migrations/027_clear_synthetic_agent_versions.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(string(contents)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM build_versions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("synthetic versions remain: %d", count)
	}
}
