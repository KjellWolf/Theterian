package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamplesParse(t *testing.T) {
	files, err := filepath.Glob("../../examples/library/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("keine Beispiele gefunden")
	}
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseImport(content); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}

func TestParseRejectsInvalidDocuments(t *testing.T) {
	const header = "apiVersion: thetherian/v1\nkind: Module\nname: custom\n"
	cases := map[string]string{
		"empty":                 "",
		"unknown kind":          "apiVersion: thetherian/v1\nkind: Playbook\nname: x\n",
		"wrong api version":     "apiVersion: v2\nkind: Module\nname: custom\n",
		"unknown field":         header + "bogus: 1\nvariants:\n  generic:\n    steps:\n      - module: command\n",
		"reserved module name":  "apiVersion: thetherian/v1\nkind: Module\nname: apt\nvariants:\n  generic:\n    steps:\n      - module: command\n",
		"unknown primitive":     header + "variants:\n  generic:\n    steps:\n      - module: nicht_vorhanden\n",
		"unknown variant key":   header + "variants:\n  windows:\n    steps:\n      - module: command\n",
		"empty variant":         header + "variants:\n  generic:\n    steps: []\n",
		"invalid if expression": header + "variants:\n  generic:\n    steps:\n      - if: \"a ==\"\n        then:\n          - module: command\n",
		"if without branch":     header + "variants:\n  generic:\n    steps:\n      - if: \"true\"\n",
		"if with module":        header + "variants:\n  generic:\n    steps:\n      - if: \"true\"\n        module: command\n        then:\n          - module: command\n",
		"duplicate parameter":   header + "params:\n  - name: a\n  - name: a\nvariants:\n  generic:\n    steps:\n      - module: command\n",
		"required with default": header + "params:\n  - name: a\n    required: true\n    default: x\nvariants:\n  generic:\n    steps:\n      - module: command\n",
		"unknown param type":    header + "params:\n  - name: a\n    type: zahl\nvariants:\n  generic:\n    steps:\n      - module: command\n",
		"list default not list": header + "params:\n  - name: a\n    type: list\n    default: x\nvariants:\n  generic:\n    steps:\n      - module: command\n",
		"invalid register":      header + "variants:\n  generic:\n    steps:\n      - module: command\n        register: Ungültig-Name\n",
		"invalid template":      header + "variants:\n  generic:\n    steps:\n      - module: command\n        with:\n          cmd: \"{{ unclosed\"\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseImport([]byte(content)); err == nil {
				t.Fatal("Fehler erwartet, Dokument wurde akzeptiert")
			}
		})
	}
}

func TestMarshalRoundTripIsStable(t *testing.T) {
	content, err := os.ReadFile("../../examples/library/patch-server.yaml")
	if err != nil {
		t.Fatal(err)
	}
	runbook, err := ParseRunbook(content)
	if err != nil {
		t.Fatal(err)
	}
	first, err := MarshalRunbook(runbook)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseRunbook(first)
	if err != nil {
		t.Fatalf("kanonisches YAML nicht lesbar: %v", err)
	}
	second, err := MarshalRunbook(again)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("Marshal nicht stabil:\n%s\n---\n%s", first, second)
	}
}

func TestVariantAndParamResolution(t *testing.T) {
	module := Module{
		Name: "demo",
		Params: []Param{
			{Name: "mode", Default: anyPtr("safe")},
			{Name: "target", Required: true},
		},
		Variants: map[string]Variant{
			"debian":  {Steps: []Step{{Module: "apt"}}},
			"generic": {Steps: []Step{{Module: "command"}}},
		},
	}
	if key := FamilyKey("Debian"); key != "debian" {
		t.Fatalf("FamilyKey(Debian) = %q", key)
	}
	if key := FamilyKey("Arch"); key != "generic" {
		t.Fatalf("FamilyKey(Arch) = %q", key)
	}
	variant, err := module.VariantFor("Arch")
	if err != nil || variant.Steps[0].Module != "command" {
		t.Fatalf("generische Variante erwartet, erhalten %+v, %v", variant, err)
	}
	if _, err := (Module{Name: "x", Variants: map[string]Variant{"debian": {}}}).VariantFor("RedHat"); err == nil {
		t.Fatal("Fehler erwartet ohne passende Variante")
	}

	resolved, err := module.ResolveParams(map[string]any{"target": "web"})
	if err != nil {
		t.Fatal(err)
	}
	if resolved["mode"] != "safe" || resolved["target"] != "web" {
		t.Fatalf("Defaults nicht übernommen: %v", resolved)
	}
	if _, err := module.ResolveParams(map[string]any{"mode": "full"}); err == nil || !strings.Contains(err.Error(), "target") {
		t.Fatalf("fehlender Pflichtparameter nicht erkannt: %v", err)
	}
	if _, err := module.ResolveParams(map[string]any{"target": "web", "unknown": 1}); err == nil {
		t.Fatal("unbekannter Parameter nicht erkannt")
	}
}

func anyPtr(value any) *any {
	return &value
}
