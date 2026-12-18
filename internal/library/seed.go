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
	seedVersion    = "2"
)

// Seed imports the bundled library content once per database. Existing names are skipped.
// It returns the number of modules and runbooks created.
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
	type seedDocument struct {
		file   string
		parsed Import
	}
	documents := make([]seedDocument, 0, len(entries))
	for _, entry := range entries {
		file := path.Join("seed", entry.Name())
		content, err := seedFiles.ReadFile(file)
		if err != nil {
			return 0, err
		}
		parsed, err := ParseImport(content)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", file, err)
		}
		documents = append(documents, seedDocument{file: file, parsed: parsed})
	}

	created := 0
	// Modules must exist before runbooks resolve their references.
	for _, document := range documents {
		for _, module := range document.parsed.Modules {
			exists, err := s.moduleExists(ctx, module.Name)
			if err != nil {
				return created, err
			}
			if exists {
				continue
			}
			content, err := MarshalModule(module)
			if err != nil {
				return created, fmt.Errorf("%s: %w", document.file, err)
			}
			report, err := s.Import(ctx, content, false, false)
			if err != nil {
				return created, fmt.Errorf("%s: %w", document.file, err)
			}
			if !report.Applied {
				return created, fmt.Errorf("%s: import not applied", document.file)
			}
			created++
		}
	}
	for _, document := range documents {
		if document.parsed.Runbook == nil {
			continue
		}
		exists, err := s.runbookExists(ctx, document.parsed.Runbook.Name)
		if err != nil {
			return created, err
		}
		if exists {
			continue
		}
		content, err := MarshalRunbook(*document.parsed.Runbook)
		if err != nil {
			return created, fmt.Errorf("%s: %w", document.file, err)
		}
		report, err := s.Import(ctx, content, false, false)
		if err != nil {
			return created, fmt.Errorf("%s: %w", document.file, err)
		}
		if !report.Applied {
			return created, fmt.Errorf("%s: import not applied", document.file)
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

func (s *Store) runbookExists(ctx context.Context, name string) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM library_runbooks WHERE name = ?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}
