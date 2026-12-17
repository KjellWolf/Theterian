package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAgentWithoutHeartbeatIsOffline(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	if _, err := handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('never-seen', 'Never seen', 'host', '', '', 'subject', 'fingerprint', 'approved')`); err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	handler.listAgents(recorder, httptest.NewRequest("GET", "/api/agents", nil))
	if recorder.Code != 200 {
		t.Fatalf("list agents: status %d", recorder.Code)
	}
	var agents []struct {
		ID      string `json:"id"`
		Status  string `json:"status"`
		Offline bool   `json:"offline"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &agents); err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].ID != "never-seen" || agents[0].Status != "offline" || !agents[0].Offline {
		t.Fatalf("unexpected agent state: %s", recorder.Body)
	}

	handler.scanAgentConnectivity()
	var status string
	if err := handler.db.QueryRow(`SELECT status FROM agents WHERE id = 'never-seen'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "offline" {
		t.Fatalf("connectivity scan status = %q, want offline", status)
	}
}

func TestStaleAgentIsOffline(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	stale := time.Now().Add(-time.Hour).Unix()
	if _, err := handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status, last_seen_at) VALUES ('stale', 'Stale', 'host', '', '', 'subject', 'stale-fingerprint', 'approved', ?)`, stale); err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	handler.listAgents(recorder, httptest.NewRequest("GET", "/api/agents", nil))
	var agents []struct {
		Status  string `json:"status"`
		Offline bool   `json:"offline"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &agents); err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].Status != "offline" || !agents[0].Offline {
		t.Fatalf("unexpected stale agent state: %s", recorder.Body)
	}
}