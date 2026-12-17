package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thetherian/internal/db"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.Migrate(context.Background(), database, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	return NewStore(database)
}

func readExample(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("../../examples/library", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func importExamples(t *testing.T, store *Store, names ...string) {
	t.Helper()
	for _, name := range names {
		report, err := store.Import(context.Background(), readExample(t, name), false, false)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !report.Applied || len(report.Missing) > 0 {
			t.Fatalf("%s nicht übernommen: %+v", name, report)
		}
	}
}

func TestImportModuleVersioning(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	content := readExample(t, "show-uptime.yaml")

	report, err := store.Import(ctx, content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Modules[0].Status; got != "created" || report.Modules[0].Version != 1 {
		t.Fatalf("erster Import: %+v", report.Modules)
	}

	report, err = store.Import(ctx, content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Modules[0].Status; got != "unchanged" || report.Modules[0].Version != 1 {
		t.Fatalf("identischer Import: %+v", report.Modules)
	}

	changed := []byte(strings.Replace(string(content), "cmd: uptime", "cmd: uptime -p", 1))
	report, err = store.Import(ctx, changed, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Modules[0].Status; got != "version_added" || report.Modules[0].Version != 2 {
		t.Fatalf("geänderter Import: %+v", report.Modules)
	}

	versions, err := store.ModuleVersions(ctx, "show-uptime")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Fatalf("zwei Versionen erwartet, erhalten %d", len(versions))
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	report, err := store.Import(ctx, readExample(t, "show-uptime.yaml"), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.Applied || !report.DryRun {
		t.Fatalf("Dry-Run meldet Anwendung: %+v", report)
	}
	modules, err := store.ListModules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(modules) != 0 {
		t.Fatalf("Dry-Run hat Module geschrieben: %+v", modules)
	}
}

func TestRunbookConflictAndConfirm(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	importExamples(t, store, "update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml")
	runbook := readExample(t, "patch-server.yaml")

	report, err := store.Import(ctx, runbook, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.RunbookStatus != "created" || report.RunbookVersion != 1 {
		t.Fatalf("erster Runbook-Import: %+v", report)
	}

	report, err = store.Import(ctx, runbook, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.RunbookStatus != "unchanged" {
		t.Fatalf("identisches Runbook: %+v", report)
	}

	changed := []byte(strings.Replace(string(runbook), "upgrade_mode: safe", "upgrade_mode: full", 1))
	report, err = store.Import(ctx, changed, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Conflict() || report.Applied {
		t.Fatalf("Konflikt erwartet ohne confirm: %+v", report)
	}

	report, err = store.Import(ctx, changed, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if report.RunbookStatus != "new_version" || report.RunbookVersion != 2 || !report.Applied {
		t.Fatalf("neue Version erwartet mit confirm: %+v", report)
	}

	runbooks, err := store.ListRunbooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runbooks) != 1 || runbooks[0].Version != 2 {
		t.Fatalf("Runbook-Liste: %+v", runbooks)
	}
}

func TestMissingModuleBlocksRunbook(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	importExamples(t, store, "update-packages.yaml")

	report, err := store.Import(ctx, readExample(t, "patch-server.yaml"), false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Missing) == 0 || report.Applied {
		t.Fatalf("fehlende Module nicht gemeldet: %+v", report)
	}
	runbooks, err := store.ListRunbooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runbooks) != 0 {
		t.Fatalf("Runbook trotz fehlender Module gespeichert: %+v", runbooks)
	}
}

func TestBundleExportImportRoundTrip(t *testing.T) {
	source := openStore(t)
	ctx := context.Background()
	importExamples(t, source, "update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml", "patch-server.yaml")

	export, err := source.ExportRunbook(ctx, "patch-server", 0)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := ParseBundle(export.Content)
	if err != nil {
		t.Fatalf("Export ist kein gültiges Bundle: %v", err)
	}
	if len(bundle.Modules) != 4 {
		t.Fatalf("vier gebundene Module erwartet, erhalten %d", len(bundle.Modules))
	}

	target := openStore(t)
	report, err := target.Import(ctx, export.Content, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Applied || len(report.Missing) > 0 {
		t.Fatalf("Bundle-Import fehlgeschlagen: %+v", report)
	}
	again, err := target.ExportRunbook(ctx, "patch-server", 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(again.Content) != string(export.Content) {
		t.Fatalf("Export nach Import nicht identisch:\n%s\n---\n%s", export.Content, again.Content)
	}
}

func TestExportNotFound(t *testing.T) {
	store := openStore(t)
	if _, err := store.ExportRunbook(context.Background(), "gibt-es-nicht", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ErrNotFound erwartet, erhalten %v", err)
	}
	if _, err := store.ExportModule(context.Background(), "gibt-es-nicht", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ErrNotFound erwartet, erhalten %v", err)
	}
}

func TestInvalidImportIsValidationError(t *testing.T) {
	store := openStore(t)
	content := []byte("apiVersion: thetherian/v1\nkind: Module\nname: kaputt\nbogus: 1\nvariants:\n  generic:\n    steps:\n      - module: command\n")
	_, err := store.Import(context.Background(), content, false, false)
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("ValidationError erwartet, erhalten %v", err)
	}
}
