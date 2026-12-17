package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCurrentUpgradeFinishesEmptyQueuedUpgrade(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	if _, err := handler.db.Exec(`INSERT INTO upgrades (id, status) VALUES ('empty-upgrade', 'queued')`); err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	handler.currentUpgrade(recorder, httptest.NewRequest(http.MethodGet, "/api/upgrades/current", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("current upgrade: status %d", recorder.Code)
	}
	var result struct {
		Status string `json:"status"`
		Total  int    `json:"total"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "finished" || result.Total != 0 {
		t.Fatalf("unexpected current upgrade: %s", recorder.Body)
	}
}
