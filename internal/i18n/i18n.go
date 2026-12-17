// Package i18n loads the UI language files and resolves translations.
//
// Each language is one file in the locales folder named after its code, for
// example de_DE.locale. The file contains a display name, a BCP 47 tag used for
// date formatting and the messages. en_US is the default and must contain every
// key. Missing keys in other languages fall back to English. To add a language,
// copy en_US.locale, translate the values and rebuild the server.
package i18n

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed locales/*.locale
var localeFiles embed.FS

// DefaultCode is the language used when none is configured or a configured one is unknown.
const DefaultCode = "en_US"

// SettingKey is the settings table key that stores the selected language code.
const SettingKey = "language"

var codePattern = regexp.MustCompile(`^[a-z]{2,3}_[A-Z]{2}$`)

// Language is one parsed locale file.
type Language struct {
	Code     string            `yaml:"-" json:"code"`
	Name     string            `yaml:"name" json:"name"`
	Tag      string            `yaml:"tag" json:"tag"`
	Messages map[string]string `yaml:"messages" json:"-"`
}

// Catalog holds all languages that were found in the locale folder.
type Catalog struct {
	languages map[string]Language
	codes     []string
}

var (
	defaultOnce    sync.Once
	defaultCatalog *Catalog
	defaultErr     error
)

// Default returns the catalog built from the embedded locale files. It is loaded once.
func Default() (*Catalog, error) {
	defaultOnce.Do(func() {
		defaultCatalog, defaultErr = Load()
	})
	return defaultCatalog, defaultErr
}

// Load parses the embedded locale files.
func Load() (*Catalog, error) {
	return loadFS(localeFiles, "locales")
}

func loadFS(files fs.FS, dir string) (*Catalog, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, fmt.Errorf("read locales: %w", err)
	}
	catalog := &Catalog{languages: map[string]Language{}}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || path.Ext(name) != ".locale" {
			continue
		}
		code := strings.TrimSuffix(name, ".locale")
		if !codePattern.MatchString(code) {
			return nil, fmt.Errorf("locale file %s: name must look like de_DE.locale", name)
		}
		data, err := fs.ReadFile(files, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read locale %s: %w", code, err)
		}
		var language Language
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		if err := decoder.Decode(&language); err != nil {
			return nil, fmt.Errorf("locale %s: %w", code, err)
		}
		if language.Name == "" || language.Tag == "" {
			return nil, fmt.Errorf("locale %s: name and tag are required", code)
		}
		if len(language.Messages) == 0 {
			return nil, fmt.Errorf("locale %s: messages are required", code)
		}
		language.Code = code
		catalog.languages[code] = language
		catalog.codes = append(catalog.codes, code)
	}
	if _, ok := catalog.languages[DefaultCode]; !ok {
		return nil, fmt.Errorf("locale %s is missing", DefaultCode)
	}
	sort.Slice(catalog.codes, func(i, j int) bool {
		if catalog.codes[i] == DefaultCode || catalog.codes[j] == DefaultCode {
			return catalog.codes[i] == DefaultCode
		}
		return catalog.languages[catalog.codes[i]].Name < catalog.languages[catalog.codes[j]].Name
	})
	return catalog, nil
}

// Languages returns all available languages, the default language first.
func (c *Catalog) Languages() []Language {
	result := make([]Language, 0, len(c.codes))
	for _, code := range c.codes {
		result = append(result, c.languages[code])
	}
	return result
}

// Has reports whether a language code exists in the catalog.
func (c *Catalog) Has(code string) bool {
	_, ok := c.languages[code]
	return ok
}

// Translator returns the translator for a language code. Unknown codes use the default language.
func (c *Catalog) Translator(code string) Translator {
	language, ok := c.languages[code]
	if !ok {
		language = c.languages[DefaultCode]
	}
	return Translator{language: language, fallback: c.languages[DefaultCode].Messages}
}

// Translator resolves message keys for one language.
type Translator struct {
	language Language
	fallback map[string]string
}

// T returns the message for key. Missing keys fall back to English, then to the key itself.
func (t Translator) T(key string) string {
	if value := t.language.Messages[key]; value != "" {
		return value
	}
	if value := t.fallback[key]; value != "" {
		return value
	}
	return key
}

// Code returns the language code of this translator.
func (t Translator) Code() string {
	return t.language.Code
}

// Tag returns the BCP 47 tag, for example de-DE, used for date formatting.
func (t Translator) Tag() string {
	return t.language.Tag
}

// Messages returns all messages with English fallback, for use in the browser.
func (t Translator) Messages() map[string]string {
	merged := make(map[string]string, len(t.fallback))
	for key, value := range t.fallback {
		merged[key] = value
	}
	for key, value := range t.language.Messages {
		if value != "" {
			merged[key] = value
		}
	}
	return merged
}

// Stored returns the language code saved in the settings table, or an empty string.
func Stored(ctx context.Context, database *sql.DB) string {
	if database == nil {
		return ""
	}
	var value string
	if err := database.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, SettingKey).Scan(&value); err != nil {
		return ""
	}
	return value
}
