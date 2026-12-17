package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestConfigVersioning(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	for _, test := range []struct {
		content string
		version int
		created bool
	}{
		{"first", 1, true}, {"first", 1, false}, {"second", 2, true}, {"first", 1, false},
	} {
		config, created, err := store.CreateConfigVersion(ctx, "example.conf", test.content)
		if err != nil || config.Version != test.version || created != test.created {
			t.Fatalf("version=%d created=%t err=%v", config.Version, created, err)
		}
	}
	config, err := store.GetConfig(ctx, "example.conf", 1)
	if err != nil || config.Content != "first" {
		t.Fatalf("get: %+v %v", config, err)
	}
	if _, err := store.GetConfig(ctx, "example.conf", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	for _, input := range []struct{ name, content string }{{"../bad", "x"}, {"ok", string([]byte{0xff})}, {"ok", strings.Repeat("x", MaxConfigBytes+1)}} {
		if _, _, err := store.CreateConfigVersion(ctx, input.name, input.content); err == nil {
			t.Fatalf("invalid input accepted")
		}
	}
	if _, err := store.GetConfig(ctx, "example.conf", 0); err == nil {
		t.Fatal("version zero accepted")
	}
}

func TestConfigDisplayNamesAndVersionedFilenames(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	for _, name := range []string{"NextcloudAIO-Docker", "Andere Nextcloud"} {
		config, created, err := store.CreateConfigVersionWithFilename(ctx, name, "docker-compose.yml", "services:\n")
		if err != nil || !created || config.Filename != "docker-compose.yml" || config.Version != 1 {
			t.Fatalf("create %s: %+v %v %v", name, config, created, err)
		}
	}
	updated, created, err := store.CreateConfigVersionWithFilename(ctx, "NextcloudAIO-Docker", "compose.yaml", "services:\n")
	if err != nil || !created || updated.Version != 2 {
		t.Fatalf("new filename: %+v %v %v", updated, created, err)
	}
	old, err := store.GetConfig(ctx, "NextcloudAIO-Docker", 1)
	if err != nil || old.Filename != "docker-compose.yml" {
		t.Fatalf("old version: %+v %v", old, err)
	}
	again, created, err := store.CreateConfigVersionWithFilename(ctx, "NextcloudAIO-Docker", "docker-compose.yml", "services:\n")
	if err != nil || created || again.Version != 1 {
		t.Fatalf("repeat: %+v %v %v", again, created, err)
	}
	for _, filename := range []string{"../bad", "a/b", "a\\b", "", "."} {
		if _, _, err := store.CreateConfigVersionWithFilename(ctx, "NextcloudAIO-Docker", filename, "text"); err == nil {
			t.Fatalf("accepted filename %q", filename)
		}
	}
	list, err := store.ListConfigs(ctx)
	if err != nil || len(list) != 2 || list[1].Filename != "compose.yaml" {
		t.Fatalf("list: %+v %v", list, err)
	}
}

const configRunbook = `apiVersion: thetherian/v1
kind: Runbook
name: config-test
steps:
  - if: flag == true
    then:
      - module: config-deploy
        with: {config_name: example.conf, config_version: 1, dest: /etc/example}
      - module: config-deploy
        with: {config_name: example.conf, config_version: 1, dest: /etc/another}
    else:
      - if: flag == false
        then:
          - module: config-deploy
            with: {config_name: example.conf, config_version: 2, dest: /etc/example}
`

func TestConfigBundlePinningAndParsing(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	for _, content := range []string{"first {{ untouched }}", "second", "third"} {
		if _, _, err := store.CreateConfigVersion(ctx, "example.conf", content); err != nil {
			t.Fatal(err)
		}
	}
	report, err := store.Import(ctx, []byte(configRunbook), false, false)
	if err != nil || !report.Applied {
		t.Fatalf("import: %+v %v", report, err)
	}
	export, err := store.ExportRunbook(ctx, "config-test", 1)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := ParseBundle(export.Content)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Configs) != 2 || bundle.Configs[0].Version != 1 || bundle.Configs[0].Content != "first {{ untouched }}" || bundle.Configs[1].Version != 2 {
		t.Fatalf("wrong configs: %+v", bundle.Configs)
	}
	for _, mutated := range []func(*Bundle){
		func(b *Bundle) { b.Configs = b.Configs[:1] },
		func(b *Bundle) { b.Configs = append(b.Configs, b.Configs[0]) },
		func(b *Bundle) { b.Configs = append(b.Configs, Config{Name: "unused", Version: 1}) },
	} {
		copyBundle := bundle
		copyBundle.Configs = append([]Config(nil), bundle.Configs...)
		mutated(&copyBundle)
		data, err := MarshalBundle(copyBundle)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseBundle(data); err == nil {
			t.Fatal("invalid bundle accepted")
		}
	}
	if _, err := store.Import(ctx, export.Content, false, false); err == nil {
		t.Fatal("bundle import silently discarded configs")
	}
	if _, err := ParseBundle(append(export.Content, []byte("---\nkind: Runbook\n")...)); err == nil {
		t.Fatal("multiple documents accepted")
	}
}

func TestConfigReferenceValidation(t *testing.T) {
	for _, replacement := range []string{"config_version: 0", "config_version: -1", "config_version: latest", "config_version: 1.5", "config_version: '{{ v }}'", "config_version: 999"} {
		store := openStore(t)
		if _, _, err := store.CreateConfigVersion(context.Background(), "example.conf", "first"); err != nil {
			t.Fatal(err)
		}
		doc := strings.Replace(configRunbook, "config_version: 1", replacement, 1)
		report, err := store.Import(context.Background(), []byte(doc), false, false)
		if err == nil && (report.Applied || len(report.Missing) == 0) {
			t.Fatalf("accepted %s: %+v", replacement, report)
		}
	}
}

func TestPostgresConcurrentDistinctConfigVersions(t *testing.T) {
	if os.Getenv("TEST_POSTGRES") == "" {
		t.Skip("requires PostgreSQL")
	}
	store := openStore(t)
	if _, _, err := store.CreateConfigVersion(context.Background(), "parallel", "initial"); err != nil {
		t.Fatal(err)
	}
	const workers = 12
	var wait sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			_, _, err := store.CreateConfigVersion(context.Background(), "parallel", fmt.Sprintf("content-%d", i))
			errs <- err
		}(i)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	var versions int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM library_config_versions`).Scan(&versions); err != nil || versions != workers+1 {
		t.Fatalf("versions=%d, err=%v", versions, err)
	}
}

func TestConcurrentConfigVersionCreation(t *testing.T) {
	store := openStore(t)
	var wait sync.WaitGroup
	errorsFound := make(chan error, 12)
	for index := 0; index < 12; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			config, _, err := store.CreateConfigVersion(context.Background(), "concurrent", "same")
			if err == nil && config.Version != 1 {
				err = errors.New("unexpected version")
			}

			if err != nil {
				errorsFound <- err
			}
		}()
	}
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Error(err)
	}
}
