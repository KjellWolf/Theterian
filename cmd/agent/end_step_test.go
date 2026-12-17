package main

import (
	"strings"
	"testing"

	"thetherian/internal/library"
)

func TestEndFailUsesCustomTextOrLastAction(t *testing.T) {
	custom := endFailure(library.Step{End: library.EndFail, Message: "Abbruch wegen Netz"}, "apt")
	if custom.Error() != "Abbruch wegen Netz" {
		t.Fatalf("eigener Text erwartet, erhalten %q", custom.Error())
	}
	withAction := endFailure(library.Step{End: library.EndFail}, "apt")
	if !strings.Contains(withAction.Error(), "apt") {
		t.Fatalf("letzte Aktion erwartet, erhalten %q", withAction.Error())
	}
	plain := endFailure(library.Step{End: library.EndFail}, "")
	if plain.Error() != "Runbook durch End Fail beendet" {
		t.Fatalf("Standardtext erwartet, erhalten %q", plain.Error())
	}
}
