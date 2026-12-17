package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestLibraryRunbookParseAndRender(t *testing.T) {
	_, mux := openLibraryHandler(t)

	source := append([]byte{}, libraryExample(t, "patch-server.yaml")...)
	source = append(source, []byte("\n---\n")...)
	source = append(source, libraryExample(t, "update-packages.yaml")...)
	rec := serve(mux, http.MethodPost, "/api/library/runbook/parse", source)
	if rec.Code != http.StatusOK {
		t.Fatalf("parse: status %d: %s", rec.Code, rec.Body.String())
	}
	var parsed struct {
		Runbook map[string]any `json:"runbook"`
		Rest    string         `json:"rest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Runbook["name"] != "patch-server" || parsed.Runbook["kind"] != "Runbook" {
		t.Fatalf("Runbook erwartet: %+v", parsed.Runbook)
	}
	if !strings.Contains(parsed.Rest, "name: update-packages") || strings.Contains(parsed.Rest, "kind: Runbook") {
		t.Fatalf("Modul-Dokumente getrennt erwartet: %q", parsed.Rest)
	}

	body, _ := json.Marshal(map[string]any{"runbook": parsed.Runbook, "rest": parsed.Rest})
	rec = serve(mux, http.MethodPost, "/api/library/runbook/render", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("render: status %d: %s", rec.Code, rec.Body.String())
	}
	var rendered map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &rendered); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered["yaml"], "kind: Runbook") || !strings.Contains(rendered["yaml"], "name: update-packages") {
		t.Fatalf("gerenderter Import unvollständig: %s", rendered["yaml"])
	}

	invalid := []byte(`{"runbook":{"apiVersion":"thetherian/v1","kind":"Runbook","name":"","steps":[]},"rest":""}`)
	if rec := serve(mux, http.MethodPost, "/api/library/runbook/render", invalid); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ungültiges Runbook: status %d, erwartet 422", rec.Code)
	}
	bundle := []byte("apiVersion: thetherian/v1\nkind: Bundle\nrunbook:\n  apiVersion: thetherian/v1\n  kind: Runbook\n  name: x\n  steps: []\n")
	if rec := serve(mux, http.MethodPost, "/api/library/runbook/parse", bundle); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Bundle im visuellen Editor: status %d, erwartet 422", rec.Code)
	}
}

func TestLibraryRunbookExportFormat(t *testing.T) {
	_, mux := openLibraryHandler(t)
	for _, name := range []string{"update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml"} {
		serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, name))
	}
	if rec := serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, "patch-server.yaml")); rec.Code != http.StatusOK {
		t.Fatalf("Runbook-Import: status %d: %s", rec.Code, rec.Body.String())
	}

	rec := serve(mux, http.MethodGet, "/api/library/runbooks/patch-server/export?format=runbook", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("Export: status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "kind: Runbook") || strings.Contains(rec.Body.String(), "kind: Bundle") {
		t.Fatalf("reines Runbook erwartet: %s", rec.Body.String())
	}
}
