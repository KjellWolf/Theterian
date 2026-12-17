package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestIncompatibleTaskIsSkippedWithLogLine(t *testing.T) {
	var mu sync.Mutex
	var messages []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		messages = append(messages, body["message"])
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	e := &engine{
		configuration: agentConfig{ServerAddress: server.URL, security: &secureAgent{client: server.Client()}},
		task: taskCommand{ID: "task-1", RunID: "run-1", Name: "test", Incompatible: map[string]string{
			"fail": "Modul fail benötigt Debian, Host läuft mit Fedora 41",
		}},
		runner:   fakeRunner{},
		notified: map[string]bool{},
	}
	err := e.runPlaybook(`
- name: play
  hosts: all
  tasks:
    - name: Paketinstallation
      fail:
        msg: darf nicht laufen
`)
	if err != nil {
		t.Fatalf("incompatible task must be skipped, got error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, message := range messages {
		if strings.HasPrefix(message, "skippe [Paketinstallation] auf Host ") && strings.Contains(message, "Grund: nicht kompatibel mit OS (Modul fail benötigt Debian, Host läuft mit Fedora 41)") {
			return
		}
	}
	t.Fatalf("skip log line missing, messages: %q", messages)
}
