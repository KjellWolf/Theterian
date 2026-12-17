package library

import (
	"strings"
	"testing"
)

const endRunbookHeader = "apiVersion: thetherian/v1\nkind: Runbook\nname: ende\nsteps:\n"

func TestParseAcceptsEndSteps(t *testing.T) {
	cases := map[string]string{
		"normal":            "  - end: normal\n",
		"success":           "  - end: success\n",
		"fail with message": "  - end: fail\n    message: Abbruch\n",
		"fail without text": "  - end: fail\n",
		"end inside branch": "  - if: \"true\"\n    then:\n      - end: fail\n    else:\n      - end: normal\n",
	}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseImport([]byte(endRunbookHeader + steps)); err != nil {
				t.Fatalf("Dokument abgelehnt: %v", err)
			}
		})
	}
}

func TestParseRejectsInvalidEndSteps(t *testing.T) {
	cases := map[string]string{
		"unknown kind":       "  - end: stop\n",
		"message on normal":  "  - end: normal\n    message: text\n",
		"message on success": "  - end: success\n    message: text\n",
		"end with module":    "  - end: normal\n    module: command\n",
		"end with name":      "  - end: fail\n    name: x\n",
		"message on if step": "  - if: \"true\"\n    message: text\n    then:\n      - end: normal\n",
		"message on module":  "  - module: command\n    message: text\n",
	}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseImport([]byte(endRunbookHeader + steps)); err == nil {
				t.Fatal("Fehler erwartet, Dokument wurde akzeptiert")
			}
		})
	}
}

func TestParseRejectsEndInModuleVariant(t *testing.T) {
	const variant = "apiVersion: thetherian/v1\nkind: Module\nname: custom\nvariants:\n  generic:\n    steps:\n      - end: normal\n"
	if _, err := ParseImport([]byte(variant)); err == nil || !strings.Contains(err.Error(), "end") {
		t.Fatalf("end in Modul-Variante muss abgelehnt werden, Fehler: %v", err)
	}
}
