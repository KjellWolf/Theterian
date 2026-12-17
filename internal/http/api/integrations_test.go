package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"thetherian/internal/db"
)

func openIntegrationsHandler(t *testing.T) (*Handler, *http.ServeMux) {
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
	handler.registerGitHub(mux)
	handler.registerMonitoring(mux)
	return handler, mux
}

func TestGitHubSyncHandlerImportsReadOnlyBundle(t *testing.T) {
	bundle := []byte("apiVersion: thetherian/v1\nkind: Bundle\nrunbook:\n  apiVersion: thetherian/v1\n  kind: Runbook\n  name: github-demo\n  steps:\n    - module: github-module\n      version: 1\nmodules:\n  - apiVersion: thetherian/v1\n    kind: Module\n    name: github-module\n    version: 1\n    variants:\n      generic:\n        steps:\n          - module: command\n            with:\n              cmd: echo ok\n")
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case strings.Contains(request.URL.Path, "/git/trees/"):
			_ = json.NewEncoder(response).Encode(map[string]any{"tree": []map[string]string{{"path": "playbooks/demo.yaml", "type": "blob"}}})
		case strings.Contains(request.URL.Path, "/contents/"):
			_ = json.NewEncoder(response).Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(bundle)})
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()
	_, mux := openIntegrationsHandler(t)
	body := `{"repository":"owner/repo","ref":"main","api_base":"` + server.URL + `","token":"do-not-store"}`
	response := serve(mux, http.MethodPost, "/api/github/sync", []byte(body))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"completed"`) {
		t.Fatalf("sync failed: %d %s", response.Code, response.Body.String())
	}
}

func TestMonitoringHandlerSyncAndDowntime(t *testing.T) {
	_, mux := openIntegrationsHandler(t)
	resourceJSON, _ := json.Marshal([]map[string]any{{"id": "host-1", "type": "host", "facts": map[string]any{"os": "linux"}}})
	create := serve(mux, http.MethodPost, "/api/monitoring/connectors", []byte(`{"name":"mock","kind":"webhook","config":{"resources":`+string(resourceJSON)+`}}`))
	if create.Code != http.StatusCreated {
		t.Fatalf("connector create failed: %d %s", create.Code, create.Body.String())
	}
	var connector map[string]any
	if err := json.Unmarshal(create.Body.Bytes(), &connector); err != nil {
		t.Fatal(err)
	}
	id := connector["id"].(string)
	if sync := serve(mux, http.MethodPost, "/api/monitoring/connectors/"+id+"/sync", nil); sync.Code != http.StatusOK {
		t.Fatalf("sync failed: %d %s", sync.Code, sync.Body.String())
	}
	endsAt := time.Now().Add(time.Hour).Unix()
	downtime := serve(mux, http.MethodPost, "/api/monitoring/downtimes", []byte(`{"connector_id":"`+id+`","resource_id":"host-1","reason":"maintenance","ends_at":1}`))
	if downtime.Code == http.StatusCreated {
		t.Fatalf("invalid downtime payload unexpectedly accepted")
	}
	valid := serve(mux, http.MethodPost, "/api/monitoring/downtimes", []byte(`{"connector_id":"`+id+`","resource_id":"host-1","reason":"maintenance","ends_at":`+itoa(endsAt)+`}`))
	if valid.Code != http.StatusCreated {
		t.Fatalf("downtime failed: %d %s", valid.Code, valid.Body.String())
	}
}

func itoa(value int64) string { return strconv.FormatInt(value, 10) }
