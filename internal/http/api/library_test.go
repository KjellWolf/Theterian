package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thetherian/internal/db"
)

func openLibraryHandler(t *testing.T) (*Handler, *http.ServeMux) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.Migrate(context.Background(), database, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	handler := &Handler{db: database}
	mux := http.NewServeMux()
	handler.registerLibrary(mux)
	return handler, mux
}

func libraryExample(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("../../../examples/library", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func serve(mux *http.ServeMux, method, target string, body []byte) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	return recorder
}

func TestLibraryImportStatusCodes(t *testing.T) {
	_, mux := openLibraryHandler(t)

	if rec := serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, "patch-server.yaml")); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Runbook ohne Module: status %d, erwartet 422", rec.Code)
	}
	if rec := serve(mux, http.MethodPost, "/api/library/import", []byte("kind: Module\nname: kaputt\nbogus: 1\n")); rec.Code != http.StatusBadRequest {
		t.Fatalf("ungültiges YAML: status %d, erwartet 400", rec.Code)
	}

	for _, name := range []string{"update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml"} {
		if rec := serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, name)); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, "patch-server.yaml")); rec.Code != http.StatusOK {
		t.Fatalf("Runbook: status %d: %s", rec.Code, rec.Body.String())
	}

	changed := []byte(strings.Replace(string(libraryExample(t, "patch-server.yaml")), "upgrade_mode: safe", "upgrade_mode: full", 1))
	if rec := serve(mux, http.MethodPost, "/api/library/import", changed); rec.Code != http.StatusConflict {
		t.Fatalf("Konflikt: status %d, erwartet 409", rec.Code)
	}
	if rec := serve(mux, http.MethodPost, "/api/library/import?confirm=true", changed); rec.Code != http.StatusOK {
		t.Fatalf("Bestätigung: status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestLibraryExportAndList(t *testing.T) {
	_, mux := openLibraryHandler(t)
	serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, "update-packages.yaml"))

	rec := serve(mux, http.MethodGet, "/api/library/modules", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("Liste: status %d", rec.Code)
	}
	var modules []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &modules); err != nil || len(modules) != 1 {
		t.Fatalf("Module-Liste ungültig: %v %s", err, rec.Body.String())
	}

	if rec := serve(mux, http.MethodGet, "/api/library/modules/update-packages/export", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "name: update-packages") {
		t.Fatalf("Export: status %d: %s", rec.Code, rec.Body.String())
	}
	if rec := serve(mux, http.MethodGet, "/api/library/modules/gibt-es-nicht/export", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("fehlender Export: status %d, erwartet 404", rec.Code)
	}
	if rec := serve(mux, http.MethodGet, "/api/library/modules/update-packages/export?version=abc", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("ungültige Version: status %d, erwartet 400", rec.Code)
	}
}

func TestLibraryRunbookCreatesTaskRuns(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	for _, name := range []string{"update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml", "patch-server.yaml"} {
		serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, name))
	}
	_, err := handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('agent-1', 'Test', 'test', '127.0.0.1', '1', 'CN=test', 'fp-1', 'approved')`)
	if err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"target_type":"agent","target_id":"agent-1"}`)
	rec := serve(mux, http.MethodPost, "/api/library/runbooks/patch-server/run", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("Ausführung: status %d: %s", rec.Code, rec.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["run_count"].(float64) != 1 || result["runbook_version"].(float64) != 1 {
		t.Fatalf("unerwartete Antwort: %v", result)
	}

	var content string
	if err := handler.db.QueryRow(`SELECT content_yaml FROM tasks WHERE id = ?`, result["id"]).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "module: update-packages") {
		t.Fatalf("Task-Inhalt enthält kein gebundenes Runbook: %s", content)
	}

	if rec := serve(mux, http.MethodPost, "/api/library/runbooks/patch-server/run", []byte(`{"target_type":"agent","target_id":"unbekannt"}`)); rec.Code != http.StatusNotFound {
		t.Fatalf("unbekanntes Ziel: status %d, erwartet 404", rec.Code)
	}
}

func TestLibraryModuleDelete(t *testing.T) {
	_, mux := openLibraryHandler(t)
	for _, name := range []string{"update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml", "patch-server.yaml"} {
		serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, name))
	}

	if rec := serve(mux, http.MethodDelete, "/api/library/modules/update-packages", nil); rec.Code != http.StatusConflict {
		t.Fatalf("verwendetes Modul: status %d, erwartet 409", rec.Code)
	}
	if rec := serve(mux, http.MethodDelete, "/api/library/modules/gibt-es-nicht", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("fehlendes Modul: status %d, erwartet 404", rec.Code)
	}

	unused := []byte("apiVersion: thetherian/v1\nkind: Module\nname: loeschbar\nvariants:\n  generic:\n    steps:\n      - name: hinweis\n        module: debug\n        with:\n          msg: test\n")
	if rec := serve(mux, http.MethodPost, "/api/library/import", unused); rec.Code != http.StatusOK {
		t.Fatalf("Import: status %d: %s", rec.Code, rec.Body.String())
	}
	if rec := serve(mux, http.MethodDelete, "/api/library/modules/loeschbar", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("Löschen: status %d: %s", rec.Code, rec.Body.String())
	}
	if rec := serve(mux, http.MethodGet, "/api/library/modules/loeschbar/export", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("gelöschtes Modul ist noch vorhanden: status %d", rec.Code)
	}
}
