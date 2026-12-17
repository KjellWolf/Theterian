package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxConfigBytes = 1 << 20

type Config struct {
	Name     string `yaml:"name" json:"name"`
	Version  int    `yaml:"version" json:"version"`
	Content  string `yaml:"content" json:"content"`
	Filename string `yaml:"-" json:"filename"`
}

type ConfigSummary struct {
	Name      string `json:"name"`
	Version   int    `json:"version"`
	UpdatedAt int64  `json:"updated_at"`
	Filename  string `json:"filename"`
}

func validConfigName(name string) bool {
	return validConfigLabel(name, 128)
}

func validConfigLabel(value string, limit int) bool {
	if value == "" || len(value) > limit || !utf8.ValidString(value) || strings.TrimSpace(value) != value || value == "." || value == ".." || strings.ContainsAny(value, `/\`) {
		return false
	}
	return !strings.ContainsFunc(value, unicode.IsControl)
}

func ConfigReference(step Step) (string, int, error) {
	name, ok := step.With["config_name"].(string)
	if !ok || !validConfigName(name) {
		return "", 0, errors.New("config-deploy braucht einen festen gültigen config_name")
	}
	version := 0
	switch value := step.With["config_version"].(type) {
	case int:
		version = value
	case float64:
		if value > 0 && value <= 2147483647 && math.Trunc(value) == value {
			version = int(value)
		}
	}
	if version < 1 {
		return "", 0, errors.New("config-deploy braucht eine positive feste config_version")
	}
	return name, version, nil
}

func validateConfigDeploy(step Step) error {
	if _, _, err := ConfigReference(step); err != nil {
		return err
	}
	if step.Version != 0 {
		return errors.New("config-deploy hat keine Modulversion")
	}
	dest, ok := step.With["dest"].(string)
	if !ok || dest == "" {
		return errors.New("config-deploy braucht dest")
	}
	for key, value := range step.With {
		switch key {
		case "config_name", "config_version", "dest":
		case "owner", "group", "mode", "validator", "service":
			if _, ok := value.(string); !ok {
				return fmt.Errorf("config-deploy: %s muss ein String sein", key)
			}
		default:
			return fmt.Errorf("config-deploy: unbekannter Parameter %q", key)
		}
	}
	return nil
}

func validateConfig(name, content string) error {
	if !validConfigName(name) {
		return fmt.Errorf("ungültiger Konfigurationsname")
	}
	if len(content) > MaxConfigBytes || !utf8.ValidString(content) {
		return fmt.Errorf("Konfigurationsinhalt muss UTF-8 und höchstens %d Bytes groß sein", MaxConfigBytes)
	}
	return nil
}

func (s *Store) CreateConfigVersion(ctx context.Context, name, content string) (Config, bool, error) {
	return s.CreateConfigVersionWithFilename(ctx, name, name, content)
}

func (s *Store) CreateConfigVersionWithFilename(ctx context.Context, name, filename, content string) (Config, bool, error) {
	if err := validateConfig(name, content); err != nil {
		return Config{}, false, &ValidationError{Err: err}
	}
	if !validConfigLabel(filename, 255) {
		return Config{}, false, &ValidationError{Err: errors.New("ungültiger Dateiname")}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Config{}, false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_configs (id, name) VALUES (?, ?) ON CONFLICT(name) DO NOTHING`, newID(), name); err != nil {
		return Config{}, false, err
	}
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM library_configs WHERE name = ?`, name).Scan(&id); err != nil {
		return Config{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_configs SET updated_at = updated_at WHERE id = ?`, id); err != nil {
		return Config{}, false, err
	}
	digest := Digest([]byte(content))
	var version int
	err = tx.QueryRowContext(ctx, `SELECT version FROM library_config_versions WHERE config_id = ? AND content_sha256 = ? AND filename = ?`, id, digest, filename).Scan(&version)
	created := false
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM library_config_versions WHERE config_id = ?`, id).Scan(&version); err != nil {
			return Config{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_config_versions (config_id, version, content_text, content_sha256, filename) VALUES (?, ?, ?, ?, ?)`, id, version, content, digest, filename); err != nil {
			return Config{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE library_configs SET updated_at = unixepoch() WHERE id = ?`, id); err != nil {
			return Config{}, false, err
		}
		created = true
	} else if err != nil {
		return Config{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Config{}, false, err
	}
	return Config{Name: name, Version: version, Content: content, Filename: filename}, created, nil
}

func (s *Store) GetConfig(ctx context.Context, name string, version int) (Config, error) {
	if !validConfigName(name) || version < 1 {
		return Config{}, &ValidationError{Err: errors.New("gültiger Name und positive feste Version erforderlich")}
	}
	config := Config{Name: name, Version: version}
	err := s.db.QueryRowContext(ctx, `SELECT v.content_text, v.filename FROM library_configs c JOIN library_config_versions v ON v.config_id = c.id WHERE c.name = ? AND v.version = ?`, name, version).Scan(&config.Content, &config.Filename)
	if errors.Is(err, sql.ErrNoRows) {
		return Config{}, ErrNotFound
	}
	return config, err
}

func (s *Store) ListConfigs(ctx context.Context) ([]ConfigSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.name, v.version, c.updated_at, v.filename FROM library_configs c JOIN library_config_versions v ON v.config_id = c.id WHERE v.version = (SELECT MAX(last.version) FROM library_config_versions last WHERE last.config_id = c.id) ORDER BY lower(c.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ConfigSummary{}
	for rows.Next() {
		var item ConfigSummary
		if err := rows.Scan(&item.Name, &item.Version, &item.UpdatedAt, &item.Filename); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
