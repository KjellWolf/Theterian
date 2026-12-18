package library

import (
	"context"
	"strings"
	"testing"
)

func TestSeedImportsModulesOnce(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()

	created, err := store.Seed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if created != 10 {
		t.Fatalf("nine seed modules and one runbook expected, got %d", created)
	}
	runbooks, err := store.ListRunbooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runbooks) != 1 || runbooks[0].Name != "update-host" {
		t.Fatalf("seed runbook missing: %+v", runbooks)
	}
	export, err := store.ExportRunbook(ctx, "update-host", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(export.Content), "reboot_check.changed") {
		t.Fatalf("example runbook has no guided condition: %s", export.Content)
	}
	for _, name := range []string{"update-packages", "packages-install", "packages-remove", "reboot-host", "reboot-required", "service-state", "directory-present", "file-content", "time-sync"} {
		exists, err := store.moduleExists(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("Modul %s fehlt nach dem Seed", name)
		}
	}

	again, err := store.Seed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Fatalf("zweiter Seed darf nichts anlegen, erhalten %d", again)
	}
}

func TestSeedContentUsesEnglish(t *testing.T) {
	entries, err := seedFiles.ReadDir("seed")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		content, err := seedFiles.ReadFile("seed/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, german := range []string{"description: Stellt", "description: Schreibt", "description: Installiert", "description: Aktualisiert", "description: Prüft", "description: Setzt", "name: Paket", "name: Host ", "name: Neustart"} {
			if strings.Contains(string(content), german) {
				t.Errorf("%s contains non-English seed text %q", entry.Name(), german)
			}
		}
	}
}

func TestSeedUpgradeAddsAllMissingItemsToExistingLibrary(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	if _, err := store.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		DELETE FROM library_runbooks WHERE name = 'update-host';
		DELETE FROM plays WHERE name = 'runbook/update-host';
		DELETE FROM library_modules WHERE name IN ('directory-present', 'file-content');
		UPDATE settings SET value = '1' WHERE key = ?`, seedSettingKey); err != nil {
		t.Fatal(err)
	}

	created, err := store.Seed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if created != 3 {
		t.Fatalf("seed upgrade created %d items, want two modules and one runbook", created)
	}
	for _, name := range []string{"directory-present", "file-content"} {
		exists, err := store.moduleExists(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("seed upgrade did not add module %s", name)
		}
	}
	runbookExists, err := store.runbookExists(ctx, "update-host")
	if err != nil {
		t.Fatal(err)
	}
	if !runbookExists {
		t.Fatal("seed upgrade did not add update-host")
	}
}

func TestSeedPackageModulesDeclareListParam(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	if _, err := store.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	modules, err := store.ListModules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, module := range modules {
		if module.Name != "packages-install" && module.Name != "packages-remove" {
			continue
		}
		if len(module.Params) != 1 || module.Params[0].Name != "package" || module.Params[0].Type != ParamList {
			t.Fatalf("Modul %s: Listenparameter package erwartet, erhalten %+v", module.Name, module.Params)
		}
	}
}
