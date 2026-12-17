package library

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
)

//go:embed seed/*.yaml
var seedFiles embed.FS

const (
	seedSettingKey = "library_seed_version"
	seedVersion    = "1"
)

// Seed imports the bundled module set once per database. Modules whose name already exists are skipped.
// It returns the number of module versions created.
func (s *Store) Seed(ctx context.Context) (int, error) {
	var applied string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, seedSettingKey).Scan(&applied)
	if err == nil && applied == seedVersion {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	entries, err := fs.ReadDir(seedFiles, "seed")
	if err != nil {
		return 0, err
	}
	created := 0
	for _, entry := range entries {
		file := path.Join("seed", entry.Name())
		content, err := seedFiles.ReadFile(file)
		if err != nil {
			return created, err
		}
		module, err := ParseModule(content)
		if err != nil {
			return created, fmt.Errorf("%s: %w", file, err)
		}
		exists, err := s.moduleExists(ctx, module.Name)
		if err != nil {
			return created, err
		}
		if exists {
			continue
		}
		report, err := s.Import(ctx, content, false, false)
		if err != nil {
			return created, fmt.Errorf("%s: %w", file, err)
		}
		if !report.Applied {
			return created, fmt.Errorf("%s: Import nicht angewendet", file)
		}
		created++
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, seedSettingKey, seedVersion)
	return created, err
}

func (s *Store) moduleExists(ctx context.Context, name string) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM library_modules WHERE name = ?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}
