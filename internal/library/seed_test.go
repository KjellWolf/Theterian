package library

import (
	"context"
	"testing"
)

func TestSeedImportsModulesOnce(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()

	created, err := store.Seed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if created != 9 {
		t.Fatalf("neun Seed-Module erwartet, erhalten %d", created)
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
