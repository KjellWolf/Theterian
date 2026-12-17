package library

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

// ErrNotFound is returned when a module or runbook name or version does not exist.
var ErrNotFound = errors.New("nicht gefunden")

// ErrInUse is returned when a module version is referenced by a runbook version.
var ErrInUse = errors.New("wird von einem Runbook verwendet")

// ValidationError marks an import document that violates the library rules.
type ValidationError struct {
	Err error
}

func (e *ValidationError) Error() string {
	return e.Err.Error()
}

func (e *ValidationError) Unwrap() error {
	return e.Err
}

// Store persists modules and runbooks in the library tables.
type Store struct {
	db *sql.DB
}

// NewStore returns a store backed by the given database.
func NewStore(database *sql.DB) *Store {
	return &Store{db: database}
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type ModuleSummary struct {
	Name      string  `json:"name"`
	Version   int     `json:"version"`
	UpdatedAt int64   `json:"updated_at"`
	Params    []Param `json:"params"`
}

type RunbookSummary struct {
	Name      string `json:"name"`
	Version   int    `json:"version"`
	PlayID    string `json:"play_id"`
	UpdatedAt int64  `json:"updated_at"`
}

type VersionSummary struct {
	Version   int    `json:"version"`
	Digest    string `json:"content_sha256"`
	CreatedAt int64  `json:"created_at"`
}

// ModuleStatus describes what an import did with one module definition.
type ModuleStatus struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Status  string `json:"status"`
}

// ImportReport describes the outcome of an import; nothing is written unless Applied is true.
type ImportReport struct {
	DryRun         bool           `json:"dry_run"`
	Applied        bool           `json:"applied"`
	Modules        []ModuleStatus `json:"modules"`
	Runbook        string         `json:"runbook,omitempty"`
	RunbookVersion int            `json:"runbook_version,omitempty"`
	RunbookStatus  string         `json:"runbook_status,omitempty"`
	Missing        []string       `json:"missing,omitempty"`
}

// Conflict reports whether the runbook exists with different content and the import was not confirmed.
func (r ImportReport) Conflict() bool {
	return r.RunbookStatus == "conflict"
}

// RunbookExport is the bundle of one runbook version and the play row that runs it.
type RunbookExport struct {
	Name    string
	Version int
	PlayID  string
	Content []byte
}

type resolvedModule struct {
	versionID string
	version   int
	module    Module
}

type importContext struct {
	byName  map[string]resolvedModule
	byRef   map[string]resolvedModule
	missing []string
}

// Import parses a module, runbook or bundle document and stores it in one transaction.
// A runbook with an existing name and different content is reported as conflict unless confirm is set.
func (s *Store) Import(ctx context.Context, content []byte, dryRun, confirm bool) (ImportReport, error) {
	imported, err := ParseImport(content)
	if err != nil {
		return ImportReport{}, &ValidationError{Err: err}
	}
	report := ImportReport{DryRun: dryRun}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()

	importCtx := importContext{byName: map[string]resolvedModule{}, byRef: map[string]resolvedModule{}}
	for _, module := range imported.Modules {
		resolved, status, err := importModule(ctx, tx, module)
		if err != nil {
			return report, err
		}
		report.Modules = append(report.Modules, ModuleStatus{Name: module.Name, Version: resolved.version, Status: status})
		importCtx.byName[module.Name] = resolved
		importCtx.byRef[refKey(module.Name, module.Version)] = resolved
	}
	if imported.Runbook != nil {
		if err := s.importRunbook(ctx, tx, *imported.Runbook, &importCtx, confirm, &report); err != nil {
			return report, err
		}
	}
	if report.Conflict() || len(importCtx.missing) > 0 {
		report.Missing = importCtx.missing
		return report, nil
	}
	report.Missing = importCtx.missing
	if dryRun {
		return report, nil
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	report.Applied = true
	return report, nil
}

func importModule(ctx context.Context, tx *sql.Tx, module Module) (resolvedModule, string, error) {
	content, err := CanonicalModule(module)
	if err != nil {
		return resolvedModule{}, "", err
	}
	digest := Digest(content)
	var moduleID string
	status := "version_added"
	var next int
	err = tx.QueryRowContext(ctx, `SELECT id FROM library_modules WHERE name = ?`, module.Name).Scan(&moduleID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		moduleID = newID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_modules (id, name) VALUES (?, ?)`, moduleID, module.Name); err != nil {
			return resolvedModule{}, "", err
		}
		status = "created"
		next = max(module.Version, 1)
	case err != nil:
		return resolvedModule{}, "", err
	default:
		if _, err := tx.ExecContext(ctx, `UPDATE library_modules SET updated_at = updated_at WHERE id = ?`, moduleID); err != nil {
			return resolvedModule{}, "", err
		}
		var existingID string
		var existingVersion int
		err = tx.QueryRowContext(ctx, `SELECT id, version FROM library_module_versions WHERE module_id = ? AND content_sha256 = ? ORDER BY version DESC LIMIT 1`, moduleID, digest).Scan(&existingID, &existingVersion)
		if err == nil {
			module.Version = existingVersion
			return resolvedModule{versionID: existingID, version: existingVersion, module: module}, "unchanged", nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return resolvedModule{}, "", err
		}
		var maximum int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM library_module_versions WHERE module_id = ?`, moduleID).Scan(&maximum); err != nil {
			return resolvedModule{}, "", err
		}
		next = maximum + 1
		if module.Version > maximum {
			next = module.Version
		}
	}
	versionID := newID()
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_module_versions (id, module_id, version, content_yaml, content_sha256) VALUES (?, ?, ?, ?, ?)`, versionID, moduleID, next, string(content), digest); err != nil {
		return resolvedModule{}, "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_modules SET updated_at = unixepoch() WHERE id = ?`, moduleID); err != nil {
		return resolvedModule{}, "", err
	}
	module.Version = next
	return resolvedModule{versionID: versionID, version: next, module: module}, status, nil
}

func (s *Store) importRunbook(ctx context.Context, tx *sql.Tx, runbook Runbook, importCtx *importContext, confirm bool, report *ImportReport) error {
	runbook.APIVersion = APIVersion
	runbook.Kind = KindRunbook
	refs := map[string]bool{}
	var refIDs []string
	err := walkCalls(runbook.Steps, func(step *Step) error {
		if step.Module == "config-deploy" {
			name, version, err := ConfigReference(*step)
			if err != nil {
				return &ValidationError{Err: err}
			}
			var exists int
			err = tx.QueryRowContext(ctx, `SELECT 1 FROM library_configs c JOIN library_config_versions v ON v.config_id = c.id WHERE c.name = ? AND v.version = ?`, name, version).Scan(&exists)
			if errors.Is(err, sql.ErrNoRows) {
				importCtx.missing = append(importCtx.missing, refKey(name, version))
				return nil
			}
			return err
		}
		resolved, found, err := s.resolveCall(ctx, tx, *step, importCtx)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		if _, err := resolved.module.ResolveParams(step.With); err != nil {
			return &ValidationError{Err: err}
		}
		step.Version = resolved.version
		if !refs[resolved.versionID] {
			refs[resolved.versionID] = true
			refIDs = append(refIDs, resolved.versionID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	report.Runbook = runbook.Name
	if len(importCtx.missing) > 0 {
		return nil
	}
	content, err := MarshalRunbook(runbook)
	if err != nil {
		return err
	}
	digest := Digest(content)

	var runbookID, playID string
	err = tx.QueryRowContext(ctx, `SELECT id, play_id FROM library_runbooks WHERE name = ?`, runbook.Name).Scan(&runbookID, &playID)
	if errors.Is(err, sql.ErrNoRows) {
		runbookID = newID()
		playID = newID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO plays (id, name, source_type, content_yaml, content_sha256) VALUES (?, ?, 'local', ?, ?)`, playID, "runbook/"+runbook.Name, string(content), digest); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_runbooks (id, name, play_id) VALUES (?, ?, ?)`, runbookID, runbook.Name, playID); err != nil {
			return err
		}
		report.RunbookStatus = "created"
		report.RunbookVersion = 1
		return insertRunbookVersion(ctx, tx, runbookID, 1, content, digest, refIDs)
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_runbooks SET updated_at = updated_at WHERE id = ?`, runbookID); err != nil {
		return err
	}
	var latest int
	var latestDigest string
	if err := tx.QueryRowContext(ctx, `SELECT version, content_sha256 FROM library_runbook_versions WHERE runbook_id = ? ORDER BY version DESC LIMIT 1`, runbookID).Scan(&latest, &latestDigest); err != nil {
		return err
	}
	report.RunbookVersion = latest
	if latestDigest == digest {
		report.RunbookStatus = "unchanged"
		return nil
	}
	if !confirm {
		report.RunbookStatus = "conflict"
		return nil
	}
	report.RunbookStatus = "new_version"
	report.RunbookVersion = latest + 1
	if _, err := tx.ExecContext(ctx, `UPDATE library_runbooks SET updated_at = unixepoch() WHERE id = ?`, runbookID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE plays SET content_yaml = ?, content_sha256 = ?, updated_at = unixepoch() WHERE id = ?`, string(content), digest, playID); err != nil {
		return err
	}
	return insertRunbookVersion(ctx, tx, runbookID, latest+1, content, digest, refIDs)
}

// resolveCall finds the module version of a module call; unknown references are recorded as missing.
func (s *Store) resolveCall(ctx context.Context, tx *sql.Tx, step Step, importCtx *importContext) (resolvedModule, bool, error) {
	if step.Version == 0 {
		if resolved, ok := importCtx.byName[step.Module]; ok {
			return resolved, true, nil
		}
	} else if resolved, ok := importCtx.byRef[refKey(step.Module, step.Version)]; ok {
		return resolved, true, nil
	}
	resolved, err := loadModuleVersion(ctx, tx, step.Module, step.Version)
	if errors.Is(err, ErrNotFound) {
		importCtx.missing = append(importCtx.missing, refKey(step.Module, step.Version))
		return resolvedModule{}, false, nil
	}
	return resolved, err == nil, err
}

// loadModuleVersion loads a module version from the library; version 0 selects the current version.
func loadModuleVersion(ctx context.Context, q querier, name string, version int) (resolvedModule, error) {
	var versionID, content string
	var found int
	err := q.QueryRowContext(ctx, `SELECT v.id, v.version, v.content_yaml FROM library_modules m JOIN library_module_versions v ON v.module_id = m.id WHERE m.name = ? AND (? = 0 OR v.version = ?) ORDER BY v.version DESC LIMIT 1`, name, version, version).Scan(&versionID, &found, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return resolvedModule{}, ErrNotFound
	}
	if err != nil {
		return resolvedModule{}, err
	}
	module, err := ParseModule([]byte(content))
	if err != nil {
		return resolvedModule{}, fmt.Errorf("gespeichertes Modul %s ist ungültig: %w", refKey(name, found), err)
	}
	module.Version = found
	return resolvedModule{versionID: versionID, version: found, module: module}, nil
}

func insertRunbookVersion(ctx context.Context, tx *sql.Tx, runbookID string, version int, content []byte, digest string, refIDs []string) error {
	versionID := newID()
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_runbook_versions (id, runbook_id, version, content_yaml, content_sha256) VALUES (?, ?, ?, ?, ?)`, versionID, runbookID, version, string(content), digest); err != nil {
		return err
	}
	for _, moduleVersionID := range refIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_runbook_module_refs (runbook_id, version, module_version_id) VALUES (?, ?, ?)`, runbookID, version, moduleVersionID); err != nil {
			return err
		}
	}
	return nil
}

// ExportModule returns the YAML document of a module version; version 0 selects the current version.
func (s *Store) ExportModule(ctx context.Context, name string, version int) ([]byte, error) {
	resolved, err := loadModuleVersion(ctx, s.db, name, version)
	if err != nil {
		return nil, err
	}
	return MarshalModule(resolved.module)
}

// ExportRunbook returns the bundle of a runbook version with all referenced module versions.
func (s *Store) ExportRunbook(ctx context.Context, name string, version int) (RunbookExport, error) {
	var runbookID, playID, content string
	var found int
	err := s.db.QueryRowContext(ctx, `SELECT r.id, r.play_id, v.version, v.content_yaml FROM library_runbooks r JOIN library_runbook_versions v ON v.runbook_id = r.id WHERE r.name = ? AND (? = 0 OR v.version = ?) ORDER BY v.version DESC LIMIT 1`, name, version, version).Scan(&runbookID, &playID, &found, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return RunbookExport{}, ErrNotFound
	}
	if err != nil {
		return RunbookExport{}, err
	}
	runbook, err := ParseRunbook([]byte(content))
	if err != nil {
		return RunbookExport{}, fmt.Errorf("gespeichertes Runbook %s ist ungültig: %w", name, err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT mv.version, mv.content_yaml FROM library_runbook_module_refs ref JOIN library_module_versions mv ON mv.id = ref.module_version_id JOIN library_modules m ON m.id = mv.module_id WHERE ref.runbook_id = ? AND ref.version = ? ORDER BY m.name, mv.version`, runbookID, found)
	if err != nil {
		return RunbookExport{}, err
	}
	defer rows.Close()
	modules := []Module{}
	for rows.Next() {
		var moduleVersion int
		var moduleContent string
		if err := rows.Scan(&moduleVersion, &moduleContent); err != nil {
			return RunbookExport{}, err
		}
		module, err := ParseModule([]byte(moduleContent))
		if err != nil {
			return RunbookExport{}, fmt.Errorf("gespeichertes Modul ist ungültig: %w", err)
		}
		module.Version = moduleVersion
		modules = append(modules, module)
	}
	if err := rows.Err(); err != nil {
		return RunbookExport{}, err
	}
	if err := rows.Close(); err != nil {
		return RunbookExport{}, err
	}
	configs := []Config{}
	seenConfigs := map[string]bool{}
	err = walkCalls(runbook.Steps, func(step *Step) error {
		if step.Module != "config-deploy" {
			return nil
		}
		name, version, err := ConfigReference(*step)
		if err != nil {
			return err
		}
		key := refKey(name, version)
		if seenConfigs[key] {
			return nil
		}
		config, err := s.GetConfig(ctx, name, version)
		if err != nil {
			return fmt.Errorf("Konfiguration %s fehlt: %w", key, err)
		}
		seenConfigs[key] = true
		configs = append(configs, config)
		return nil
	})
	if err != nil {
		return RunbookExport{}, err
	}
	bundle := Bundle{APIVersion: APIVersion, Kind: KindBundle, Runbook: runbook, Modules: modules, Configs: configs}
	document, err := MarshalBundle(bundle)
	if err != nil {
		return RunbookExport{}, err
	}
	return RunbookExport{Name: name, Version: found, PlayID: playID, Content: document}, nil
}

// ListModules returns every module with its current version.
// DeleteModule removes a module with all its versions. A module that a runbook version references is kept.
func (s *Store) DeleteModule(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var moduleID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM library_modules WHERE name = ?`, name).Scan(&moduleID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var used int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM library_runbook_module_refs r JOIN library_module_versions v ON v.id = r.module_version_id WHERE v.module_id = ?`, moduleID).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return ErrInUse
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_modules WHERE id = ?`, moduleID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListModules(ctx context.Context) ([]ModuleSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.name, COALESCE(MAX(v.version), 0), m.updated_at, COALESCE((SELECT lv.content_yaml FROM library_module_versions lv WHERE lv.module_id = m.id ORDER BY lv.version DESC LIMIT 1), '') FROM library_modules m LEFT JOIN library_module_versions v ON v.module_id = m.id GROUP BY m.id ORDER BY m.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ModuleSummary{}
	for rows.Next() {
		var item ModuleSummary
		var content string
		if err := rows.Scan(&item.Name, &item.Version, &item.UpdatedAt, &content); err != nil {
			return nil, err
		}
		item.Params = []Param{}
		if module, err := ParseModule([]byte(content)); err == nil && len(module.Params) > 0 {
			item.Params = module.Params
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// ListRunbooks returns every runbook with its current version.
func (s *Store) ListRunbooks(ctx context.Context) ([]RunbookSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.name, COALESCE(MAX(v.version), 0), r.play_id, r.updated_at FROM library_runbooks r LEFT JOIN library_runbook_versions v ON v.runbook_id = r.id GROUP BY r.id ORDER BY r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []RunbookSummary{}
	for rows.Next() {
		var item RunbookSummary
		if err := rows.Scan(&item.Name, &item.Version, &item.PlayID, &item.UpdatedAt); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// ModuleVersions lists all versions of a module, newest first.
func (s *Store) ModuleVersions(ctx context.Context, name string) ([]VersionSummary, error) {
	return s.versions(ctx, `SELECT v.version, v.content_sha256, v.created_at FROM library_module_versions v JOIN library_modules m ON m.id = v.module_id WHERE m.name = ? ORDER BY v.version DESC`, name)
}

// RunbookVersions lists all versions of a runbook, newest first.
func (s *Store) RunbookVersions(ctx context.Context, name string) ([]VersionSummary, error) {
	return s.versions(ctx, `SELECT v.version, v.content_sha256, v.created_at FROM library_runbook_versions v JOIN library_runbooks r ON r.id = v.runbook_id WHERE r.name = ? ORDER BY v.version DESC`, name)
}

func (s *Store) versions(ctx context.Context, query, name string) ([]VersionSummary, error) {
	rows, err := s.db.QueryContext(ctx, query, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []VersionSummary{}
	for rows.Next() {
		var item VersionSummary
		if err := rows.Scan(&item.Version, &item.Digest, &item.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// walkCalls calls fn for every module call step, including those inside conditionals, and allows rewriting them.
func walkCalls(steps []Step, fn func(step *Step) error) error {
	for index := range steps {
		step := &steps[index]
		if step.End != "" {
			continue
		}
		if step.If != "" {
			if err := walkCalls(step.Then, fn); err != nil {
				return err
			}
			if err := walkCalls(step.Else, fn); err != nil {
				return err
			}
			continue
		}
		if err := fn(step); err != nil {
			return err
		}
	}
	return nil
}

func refKey(name string, version int) string {
	return fmt.Sprintf("%s@%d", name, version)
}

func newID() string {
	value := make([]byte, 16)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
