package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestNotificationChannelCRUDMasksSecrets(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	handler.registerNotifications(mux)
	body := []byte(`{"name":"Operations webhook","kind":"webhook","events":["task.failed","agent.offline"],"config":{"url":"https://example.com/hooks"},"secrets":{"secret":"do-not-return"}}`)
	created := serve(mux, http.MethodPost, "/api/notifications/channels", body)
	if created.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	var channel notificationChannelResponse
	if err := json.Unmarshal(created.Body.Bytes(), &channel); err != nil {
		t.Fatal(err)
	}
	if !channel.SecretConfigured["secret"] || channel.Config["url"] != "https://example.com/hooks" {
		t.Fatalf("unexpected created channel: %+v", channel)
	}
	if containsSecret(created.Body.String()) {
		t.Fatal("create response contains secret")
	}
	listed := serve(mux, http.MethodGet, "/api/notifications/channels", nil)
	if listed.Code != http.StatusOK || containsSecret(listed.Body.String()) {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	deleted := serve(mux, http.MethodDelete, "/api/notifications/channels/"+channel.ID, nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d", deleted.Code)
	}
}

func containsSecret(value string) bool {
	return len(value) > 0 && value != "do-not-return" && stringContains(value, "do-not-return")
}

func stringContains(value, part string) bool {
	for index := 0; index+len(part) <= len(value); index++ {
		if value[index:index+len(part)] == part {
			return true
		}
	}
	return false
}
