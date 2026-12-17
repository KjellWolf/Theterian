package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thetherian/internal/library"
)

func TestConfigDeployLiteralContentAndLogs(t *testing.T) {
	secret := "private {{ undefined }} configuration"
	dest := filepath.Join(t.TempDir(), "example.conf")
	step := library.Step{Module: "config-deploy", With: map[string]any{"config_name": "example", "config_version": 1, "dest": dest}, Register: "result"}
	bundle := library.Bundle{APIVersion: library.APIVersion, Kind: library.KindBundle, Runbook: library.Runbook{APIVersion: library.APIVersion, Kind: library.KindRunbook, Name: "example", Steps: []library.Step{step}}, Configs: []library.Config{{Name: "example", Version: 1, Content: secret}}}
	document, err := library.MarshalBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err = library.ParseBundle(document)
	if err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		encoded, _ := json.Marshal(payload)
		logs.Write(encoded)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	e := newRunbookEngine(t, map[string]any{})
	e.configuration.ServerAddress = server.URL
	e.configuration.security = &secureAgent{client: server.Client()}
	if err := e.runSteps(bundle, bundle.Runbook.Steps, "debian"); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(dest)
	if err != nil || string(content) != secret {
		t.Fatalf("file content mismatch: %v", err)
	}
	journal, err := json.Marshal(e.journal)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(string(journal), secret) {
		t.Fatal("content leaked into logs or journal")
	}
}
