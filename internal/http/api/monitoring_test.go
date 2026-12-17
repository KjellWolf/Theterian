package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMonitoringResourcesRetriesAndDecodes(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts < 3 {
			http.Error(response, "temporary", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(response).Encode(map[string]any{"resources": []monitoringResource{{ID: "agent-1", Type: "agent", Facts: map[string]any{"os": "linux"}}}})
	}))
	defer server.Close()
	resources, err := monitoringResources(context.Background(), monitoringConnector{Kind: "prometheus", Config: map[string]any{"url": server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || len(resources) != 1 || resources[0].ID != "agent-1" {
		t.Fatalf("unexpected result: attempts=%d resources=%#v", attempts, resources)
	}
}

func TestDecodeMonitoringResourcesRequiresID(t *testing.T) {
	_, err := decodeMonitoringResources([]any{map[string]any{"type": "agent"}})
	if err == nil {
		t.Fatal("resource without ID accepted")
	}
}
