package library

import (
	"context"
	"strings"
	"testing"
)

const testModuleDoc = `apiVersion: thetherian/v1
kind: Module
name: demo
variants:
  generic:
    steps:
      - name: Demo
        module: fail
        with:
          msg: demo
`

const testRunbookDoc = `apiVersion: thetherian/v1
kind: Runbook
name: lauf
steps:
  - name: Demo
    module: demo
`

func TestParseImportAcceptsSeveralDocuments(t *testing.T) {
	content := "# Kommentar\n---\n" + testRunbookDoc + "---\n" + testModuleDoc
	imported, err := ParseImport([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	if imported.Runbook == nil || imported.Runbook.Name != "lauf" {
		t.Fatalf("Runbook erwartet: %+v", imported.Runbook)
	}
	if len(imported.Modules) != 1 || imported.Modules[0].Name != "demo" {
		t.Fatalf("Modul erwartet: %+v", imported.Modules)
	}
}

func TestParseImportRejectsTwoRunbooksAndDuplicates(t *testing.T) {
	if _, err := ParseImport([]byte(testRunbookDoc + "---\n" + testRunbookDoc)); err == nil {
		t.Fatal("zwei Runbooks müssen abgelehnt werden")
	}
	if _, err := ParseImport([]byte(testModuleDoc + "---\n" + testModuleDoc)); err == nil || !strings.Contains(err.Error(), "doppelt") {
		t.Fatalf("doppeltes Modul muss abgelehnt werden, erhalten %v", err)
	}
	if _, err := ParseImport([]byte("# nur ein Kommentar\n---\n")); err == nil {
		t.Fatal("leerer Import muss abgelehnt werden")
	}
}

func TestMultiDocumentImportResolvesMissingModule(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()

	report, err := store.Import(ctx, []byte(testRunbookDoc), false, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.Applied || len(report.Missing) != 1 || report.Missing[0] != "demo@0" {
		t.Fatalf("fehlendes Modul erwartet: %+v", report)
	}

	report, err = store.Import(ctx, []byte(testModuleDoc+"---\n"+testRunbookDoc), false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Applied || len(report.Missing) > 0 || report.RunbookStatus != "created" {
		t.Fatalf("Import mit Modul im selben Dokument erwartet: %+v", report)
	}
}
