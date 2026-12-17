package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"thetherian/internal/modules"
	"thetherian/internal/playbook/expr"
)

var (
	namePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	identPattern    = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	allowedFamilies = map[string]bool{"debian": true, "rhel": true, "suse": true, "generic": true}
)

// ParseModule decodes and validates a module document.
func ParseModule(content []byte) (Module, error) {
	var module Module
	if err := decodeStrict(content, &module); err != nil {
		return Module{}, err
	}
	if err := checkHeader(module.APIVersion, module.Kind, KindModule); err != nil {
		return Module{}, err
	}
	return module, validateModule(module)
}

// ParseRunbook decodes and validates a runbook document.
func ParseRunbook(content []byte) (Runbook, error) {
	var runbook Runbook
	if err := decodeStrict(content, &runbook); err != nil {
		return Runbook{}, err
	}
	if err := checkHeader(runbook.APIVersion, runbook.Kind, KindRunbook); err != nil {
		return Runbook{}, err
	}
	return runbook, validateRunbook(runbook)
}

// ParseBundle decodes and validates a bundle document with pinned module versions.
func ParseBundle(content []byte) (Bundle, error) {
	var bundle Bundle
	if err := decodeStrict(content, &bundle); err != nil {
		return Bundle{}, err
	}
	if err := checkHeader(bundle.APIVersion, bundle.Kind, KindBundle); err != nil {
		return Bundle{}, err
	}
	if err := checkHeader(bundle.Runbook.APIVersion, bundle.Runbook.Kind, KindRunbook); err != nil {
		return Bundle{}, err
	}
	if err := validateRunbook(bundle.Runbook); err != nil {
		return Bundle{}, err
	}
	seen := map[string]bool{}
	for _, module := range bundle.Modules {
		if err := checkHeader(module.APIVersion, module.Kind, KindModule); err != nil {
			return Bundle{}, err
		}
		if err := validateModule(module); err != nil {
			return Bundle{}, err
		}
		if module.Version < 1 {
			return Bundle{}, fmt.Errorf("Modul %q im Bundle braucht eine version", module.Name)
		}
		key := fmt.Sprintf("%s@%d", module.Name, module.Version)
		if seen[key] {
			return Bundle{}, fmt.Errorf("Modul %s ist im Bundle doppelt enthalten", key)
		}
		seen[key] = true
	}
	configs := map[string]bool{}
	for _, config := range bundle.Configs {
		if err := validateConfig(config.Name, config.Content); err != nil || config.Version < 1 {
			return Bundle{}, errors.New("ungültige Konfiguration im Bundle")
		}
		key := refKey(config.Name, config.Version)
		if configs[key] {
			return Bundle{}, fmt.Errorf("Konfiguration %s ist im Bundle doppelt enthalten", key)
		}
		configs[key] = true
	}
	referenced := map[string]bool{}
	err := walkCalls(bundle.Runbook.Steps, func(step *Step) error {
		if step.Module != "config-deploy" {
			return nil
		}
		name, version, err := ConfigReference(*step)
		if err != nil {
			return err
		}
		key := refKey(name, version)
		if !configs[key] {
			return fmt.Errorf("Konfiguration %s fehlt im Bundle", key)
		}
		referenced[key] = true
		return nil
	})
	if err != nil {
		return Bundle{}, err
	}
	if len(configs) != len(referenced) {
		return Bundle{}, errors.New("Bundle enthält nicht referenzierte Konfigurationen")
	}
	return bundle, nil
}

// ParseImport parses one or more documents separated by --- lines into a runbook and module definitions.
// An import holds at most one runbook; each module name@version may appear only once.
func ParseImport(content []byte) (Import, error) {
	var result Import
	documents := 0
	for _, document := range documentSeparator.Split(string(content), -1) {
		if isBlankDocument(document) {
			continue
		}
		part, err := parseImportDocument([]byte(document))
		if err != nil {
			return Import{}, err
		}
		if part.Runbook != nil {
			if result.Runbook != nil {
				return Import{}, errors.New("ein Import darf nur ein Runbook enthalten")
			}
			result.Runbook = part.Runbook
		}
		result.Modules = append(result.Modules, part.Modules...)
		documents++
	}
	if documents == 0 {
		return Import{}, errors.New("Dokument ist leer")
	}
	seen := map[string]bool{}
	for _, module := range result.Modules {
		key := refKey(module.Name, module.Version)
		if seen[key] {
			return Import{}, fmt.Errorf("Modul %s ist im Import doppelt enthalten", key)
		}
		seen[key] = true
	}
	return result, nil
}

var documentSeparator = regexp.MustCompile(`(?m)^---[ \t]*$`)

// SplitImport separates the runbook from the remaining module documents of an import.
// Bundles are refused, because their embedded modules would be lost in a visual edit.
func SplitImport(content []byte) (Runbook, string, error) {
	var runbook *Runbook
	rest := []string{}
	for _, document := range documentSeparator.Split(string(content), -1) {
		if isBlankDocument(document) {
			continue
		}
		var header struct {
			Kind string `yaml:"kind"`
		}
		if err := decodeLoose([]byte(document), &header); err != nil {
			return Runbook{}, "", err
		}
		switch header.Kind {
		case KindBundle:
			return Runbook{}, "", errors.New("ein Bundle kann nicht visuell bearbeitet werden")
		case KindRunbook:
			if runbook != nil {
				return Runbook{}, "", errors.New("ein Import darf nur ein Runbook enthalten")
			}
			parsed, err := ParseRunbook([]byte(document))
			if err != nil {
				return Runbook{}, "", err
			}
			runbook = &parsed
		default:
			rest = append(rest, strings.Trim(document, "\r\n"))
		}
	}
	if runbook == nil {
		return Runbook{}, "", errors.New("kein Runbook im Dokument enthalten")
	}
	return *runbook, strings.Join(rest, "\n---\n"), nil
}

// JoinImport renders a runbook followed by the remaining documents and checks the result as one import.
func JoinImport(runbook Runbook, rest string) ([]byte, error) {
	document, err := MarshalRunbook(runbook)
	if err != nil {
		return nil, err
	}
	content := strings.TrimRight(string(document), "\n") + "\n"
	if strings.TrimSpace(rest) != "" {
		content += "---\n" + strings.Trim(rest, "\r\n") + "\n"
	}
	if _, err := ParseImport([]byte(content)); err != nil {
		return nil, err
	}
	return []byte(content), nil
}

func isBlankDocument(document string) bool {
	for _, line := range strings.Split(document, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			return false
		}
	}
	return true
}

func parseImportDocument(content []byte) (Import, error) {
	var header struct {
		Kind string `yaml:"kind"`
	}
	if err := decodeLoose(content, &header); err != nil {
		return Import{}, err
	}
	switch header.Kind {
	case KindBundle:
		bundle, err := ParseBundle(content)
		if err != nil {
			return Import{}, err
		}
		if len(bundle.Configs) != 0 {
			return Import{}, errors.New("Bundles mit Konfigurationen können nicht importiert werden")
		}
		return Import{Runbook: &bundle.Runbook, Modules: bundle.Modules}, nil
	case KindRunbook:
		runbook, err := ParseRunbook(content)
		if err != nil {
			return Import{}, err
		}
		return Import{Runbook: &runbook}, nil
	case KindModule:
		module, err := ParseModule(content)
		if err != nil {
			return Import{}, err
		}
		return Import{Modules: []Module{module}}, nil
	}
	return Import{}, fmt.Errorf("kind %q ist unbekannt, erwartet Module, Runbook oder Bundle", header.Kind)
}

// MarshalModule renders a module document including its version.
func MarshalModule(module Module) ([]byte, error) {
	return marshal(module)
}

// MarshalRunbook renders a runbook document.
func MarshalRunbook(runbook Runbook) ([]byte, error) {
	return marshal(runbook)
}

// MarshalBundle renders a bundle document.
func MarshalBundle(bundle Bundle) ([]byte, error) {
	return marshal(bundle)
}

// CanonicalModule renders the version-independent content that is stored and hashed for a module version.
func CanonicalModule(module Module) ([]byte, error) {
	module.Version = 0
	return marshal(module)
}

// Digest returns the SHA-256 hex digest of canonical content.
func Digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func marshal(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("YAML erzeugen: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("YAML erzeugen: %w", err)
	}
	return buffer.Bytes(), nil
}

func decodeStrict(content []byte, target any) error {
	if len(bytes.TrimSpace(content)) == 0 {
		return errors.New("Dokument ist leer")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("Dokument ist leer")
		}
		return fmt.Errorf("YAML ungültig: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("YAML ungültig: %w", err)
		}
		return errors.New("mehrere YAML-Dokumente sind hier nicht erlaubt")
	}
	return nil
}

func decodeLoose(content []byte, target any) error {
	if len(bytes.TrimSpace(content)) == 0 {
		return errors.New("Dokument ist leer")
	}
	if err := yaml.Unmarshal(content, target); err != nil {
		return fmt.Errorf("YAML ungültig: %w", err)
	}
	return nil
}

func checkHeader(apiVersion, kind, expected string) error {
	if apiVersion != APIVersion {
		return fmt.Errorf("apiVersion muss %q sein, erhalten %q", APIVersion, apiVersion)
	}
	if kind != expected {
		return fmt.Errorf("kind muss %q sein, erhalten %q", expected, kind)
	}
	return nil
}

func validateModule(module Module) error {
	if !namePattern.MatchString(module.Name) {
		return fmt.Errorf("Modulname %q ist ungültig", module.Name)
	}
	if module.Name == "config-deploy" {
		return errors.New("Modulname config-deploy ist reserviert")
	}
	if _, primitive := modules.Lookup(module.Name); primitive {
		return fmt.Errorf("Modulname %q ist für ein Primitive reserviert", module.Name)
	}
	seen := map[string]bool{}
	for _, param := range module.Params {
		if !identPattern.MatchString(param.Name) {
			return fmt.Errorf("Modul %q: Parametername %q ist ungültig", module.Name, param.Name)
		}
		if seen[param.Name] {
			return fmt.Errorf("Modul %q: Parameter %q ist doppelt", module.Name, param.Name)
		}
		seen[param.Name] = true
		if param.Required && param.Default != nil {
			return fmt.Errorf("Modul %q: Parameter %q kann nicht required und mit default sein", module.Name, param.Name)
		}
		switch param.Type {
		case "", ParamString:
		case ParamList:
			if param.Default != nil {
				if _, ok := (*param.Default).([]any); !ok {
					return fmt.Errorf("Modul %q: Listenparameter %q braucht eine Liste als default", module.Name, param.Name)
				}
			}
		default:
			return fmt.Errorf("Modul %q: Parameter %q hat den unbekannten Typ %q (erlaubt: string, list)", module.Name, param.Name, param.Type)
		}
	}
	if len(module.Variants) == 0 {
		return fmt.Errorf("Modul %q hat keine Varianten", module.Name)
	}
	keys := make([]string, 0, len(module.Variants))
	for key := range module.Variants {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !allowedFamilies[key] {
			return fmt.Errorf("Modul %q: Variante %q ist unbekannt (erlaubt: debian, rhel, suse, generic)", module.Name, key)
		}
		steps := module.Variants[key].Steps
		if len(steps) == 0 {
			return fmt.Errorf("Modul %q: Variante %q hat keine Schritte", module.Name, key)
		}
		if err := validateSteps(steps, true); err != nil {
			return fmt.Errorf("Modul %q, Variante %q: %w", module.Name, key, err)
		}
	}
	return nil
}

func validateRunbook(runbook Runbook) error {
	if !namePattern.MatchString(runbook.Name) {
		return fmt.Errorf("Runbook-Name %q ist ungültig", runbook.Name)
	}
	if len(runbook.Steps) == 0 {
		return fmt.Errorf("Runbook %q hat keine Schritte", runbook.Name)
	}
	if err := validateSteps(runbook.Steps, false); err != nil {
		return fmt.Errorf("Runbook %q: %w", runbook.Name, err)
	}
	return nil
}

// validateSteps checks step shape; primitives selects primitive calls (variants) instead of module calls (runbooks).
func validateSteps(steps []Step, primitives bool) error {
	for index, step := range steps {
		position := fmt.Sprintf("Schritt %d", index+1)
		if step.End != "" {
			if primitives {
				return fmt.Errorf("%s: end ist nur im Runbook erlaubt", position)
			}
			if step.If != "" || step.Module != "" || step.Version != 0 || step.Register != "" || len(step.With) > 0 || step.Name != "" || len(step.Then) > 0 || len(step.Else) > 0 {
				return fmt.Errorf("%s: end darf nur end und message haben", position)
			}
			switch step.End {
			case EndNormal, EndSuccess:
				if step.Message != "" {
					return fmt.Errorf("%s: message ist nur bei end fail erlaubt", position)
				}
			case EndFail:
			default:
				return fmt.Errorf("%s: end %q ist ungültig (normal, success oder fail)", position, step.End)
			}
			continue
		}
		if step.Message != "" {
			return fmt.Errorf("%s: message ist nur bei end fail erlaubt", position)
		}
		if step.If != "" {
			if step.Module != "" || step.Version != 0 || step.Register != "" || len(step.With) > 0 {
				return fmt.Errorf("%s: if darf kein module, version, register oder with haben", position)
			}
			if len(step.Then) == 0 && len(step.Else) == 0 {
				return fmt.Errorf("%s: if braucht then oder else", position)
			}
			if err := expr.CheckExpression(step.If); err != nil {
				return fmt.Errorf("%s: Bedingung %q: %w", position, step.If, err)
			}
			if err := validateSteps(step.Then, primitives); err != nil {
				return err
			}
			if err := validateSteps(step.Else, primitives); err != nil {
				return err
			}
			continue
		}
		if len(step.Then) > 0 || len(step.Else) > 0 {
			return fmt.Errorf("%s: then und else sind nur mit if erlaubt", position)
		}
		if step.Module == "" {
			return fmt.Errorf("%s: module oder if ist erforderlich", position)
		}
		if step.Register != "" && !identPattern.MatchString(step.Register) {
			return fmt.Errorf("%s: register %q ist ungültig", position, step.Register)
		}
		if primitives {
			if _, ok := modules.Lookup(step.Module); !ok {
				return fmt.Errorf("%s: Primitive %q wird nicht unterstützt", position, step.Module)
			}
			if step.Version != 0 {
				return fmt.Errorf("%s: Primitive haben keine version", position)
			}
		} else {
			if !namePattern.MatchString(step.Module) {
				return fmt.Errorf("%s: Modulname %q ist ungültig", position, step.Module)
			}
			if step.Version < 0 {
				return fmt.Errorf("%s: version darf nicht negativ sein", position)
			}
			if step.Module == "config-deploy" {
				if err := validateConfigDeploy(step); err != nil {
					return fmt.Errorf("%s: %w", position, err)
				}
			}
		}
		for key, value := range step.With {
			if step.Module == "copy" && key == "content" {
				continue
			}
			if err := checkTemplates(value); err != nil {
				return fmt.Errorf("%s: Parameter %q: %w", position, key, err)
			}
		}
	}
	return nil
}

func checkTemplates(value any) error {
	switch typed := value.(type) {
	case string:
		return expr.CheckTemplate(typed)
	case map[string]any:
		for _, item := range typed {
			if err := checkTemplates(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range typed {
			if err := checkTemplates(item); err != nil {
				return err
			}
		}
	}
	return nil
}
