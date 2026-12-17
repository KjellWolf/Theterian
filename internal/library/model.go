// Package library manages YAML module definitions and runbooks that compose the agent's primitive modules.
package library

import (
	"fmt"
	"strings"
)

const (
	APIVersion = "thetherian/v1"

	KindModule  = "Module"
	KindRunbook = "Runbook"
	KindBundle  = "Bundle"

	// FormatRunbook marks task content that is a runbook bundle and not an Ansible-like playbook.
	FormatRunbook = "runbook"

	familyGeneric = "generic"
)

// Module is a reusable, versioned composition of primitive modules for one or more operating system families.
type Module struct {
	APIVersion  string             `yaml:"apiVersion"`
	Kind        string             `yaml:"kind"`
	Name        string             `yaml:"name"`
	Version     int                `yaml:"version,omitempty"`
	Description string             `yaml:"description,omitempty"`
	Params      []Param            `yaml:"params,omitempty"`
	Variants    map[string]Variant `yaml:"variants"`
}

// Parameter types. A string parameter takes one value, a list parameter takes several values (for example package names).
const (
	ParamString = "string"
	ParamList   = "list"
)

// Param declares an argument of a module; Default is nil when the parameter has no default.
// Type is optional and defaults to ParamString.
type Param struct {
	Name        string `yaml:"name" json:"name"`
	Type        string `yaml:"type,omitempty" json:"type,omitempty"`
	Required    bool   `yaml:"required,omitempty" json:"required,omitempty"`
	Default     *any   `yaml:"default,omitempty" json:"default,omitempty"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// Variant holds the primitive steps used for one operating system family.
type Variant struct {
	Steps []Step `yaml:"steps"`
}

// End kinds for an end step. Normal and success stop the runbook without error, fail stops it as failed.
const (
	EndNormal  = "normal"
	EndSuccess = "success"
	EndFail    = "fail"
)

// Step is either a primitive or module call (Module set), a conditional (If set with Then and Else), or an end (End set).
type Step struct {
	Name     string         `yaml:"name,omitempty" json:"name,omitempty"`
	Module   string         `yaml:"module,omitempty" json:"module,omitempty"`
	Version  int            `yaml:"version,omitempty" json:"version,omitempty"`
	With     map[string]any `yaml:"with,omitempty" json:"with,omitempty"`
	Register string         `yaml:"register,omitempty" json:"register,omitempty"`
	If       string         `yaml:"if,omitempty" json:"if,omitempty"`
	Then     []Step         `yaml:"then,omitempty" json:"then,omitempty"`
	Else     []Step         `yaml:"else,omitempty" json:"else,omitempty"`
	End      string         `yaml:"end,omitempty" json:"end,omitempty"`
	Message  string         `yaml:"message,omitempty" json:"message,omitempty"`
}

// Runbook is an ordered list of module calls and conditionals.
type Runbook struct {
	APIVersion  string `yaml:"apiVersion" json:"apiVersion"`
	Kind        string `yaml:"kind" json:"kind"`
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Steps       []Step `yaml:"steps" json:"steps"`
}

// Bundle is the export format of a runbook together with all module versions it references.
type Bundle struct {
	APIVersion string   `yaml:"apiVersion"`
	Kind       string   `yaml:"kind"`
	Runbook    Runbook  `yaml:"runbook"`
	Modules    []Module `yaml:"modules,omitempty"`
	Configs    []Config `yaml:"configs,omitempty"`
}

// Import is the content of an import document after parsing; Runbook is nil for a single module.
type Import struct {
	Runbook *Runbook
	Modules []Module
}

// FamilyKey maps the agent's os_family fact to a variant key.
func FamilyKey(osFamily string) string {
	switch strings.ToLower(osFamily) {
	case "debian":
		return "debian"
	case "redhat":
		return "rhel"
	case "suse":
		return "suse"
	}
	return familyGeneric
}

// VariantFor returns the variant for an operating system family, falling back to the generic variant.
func (m Module) VariantFor(osFamily string) (Variant, error) {
	if variant, ok := m.Variants[FamilyKey(osFamily)]; ok {
		return variant, nil
	}
	if variant, ok := m.Variants[familyGeneric]; ok {
		return variant, nil
	}
	return Variant{}, fmt.Errorf("Modul %q hat keine Variante für OS-Familie %q", m.Name, osFamily)
}

// ResolveParams applies defaults to the rendered arguments of a module call and rejects unknown or missing ones.
func (m Module) ResolveParams(with map[string]any) (map[string]any, error) {
	declared := make(map[string]Param, len(m.Params))
	for _, param := range m.Params {
		declared[param.Name] = param
	}
	for key := range with {
		if _, ok := declared[key]; !ok {
			return nil, fmt.Errorf("Modul %q kennt keinen Parameter %q", m.Name, key)
		}
	}
	resolved := make(map[string]any, len(m.Params))
	for _, param := range m.Params {
		if value, ok := with[param.Name]; ok {
			resolved[param.Name] = value
			continue
		}
		if param.Default != nil {
			resolved[param.Name] = *param.Default
			continue
		}
		if param.Required {
			return nil, fmt.Errorf("Modul %q: Parameter %q fehlt", m.Name, param.Name)
		}
	}
	return resolved, nil
}

// FindModule returns the pinned module definition with the given name and version from a bundle.
func (b Bundle) FindModule(name string, version int) (Module, bool) {
	for _, module := range b.Modules {
		if module.Name == name && module.Version == version {
			return module, true
		}
	}
	return Module{}, false
}

func (b Bundle) FindConfig(name string, version int) (Config, bool) {
	for _, config := range b.Configs {
		if config.Name == name && config.Version == version {
			return config, true
		}
	}
	return Config{}, false
}
