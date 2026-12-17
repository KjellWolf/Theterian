package notification

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"thetherian/internal/db"
)

func TestDiscordWebhookPayloadUsesContent(t *testing.T) {
	payload := discordWebhookPayload(`{"runbook":"patch-server","started_at":1794268041,"status":"succeeded","vms":[{"name":"vm-01","status":"succeeded"}]}`)
	if !strings.Contains(payload, `"content"`) || !strings.Contains(payload, "Runbook: patch-server") || !strings.Contains(payload, "VMs: vm-01") || !strings.Contains(payload, "Status: Success") {
		t.Fatalf("Discord payload = %s", payload)
	}
	if strings.Contains(payload, "Reason:") {
		t.Fatalf("success payload contains a reason: %s", payload)
	}
	failed := discordWebhookPayload(`{"runbook":"patch-server","started_at":1794268041,"status":"failed","vms":[{"name":"vm-01","status":"failed","error":"package update failed"}]}`)
	if !strings.Contains(failed, "Status: Failed") || !strings.Contains(failed, "Reason: vm-01: package update failed") {
		t.Fatalf("failed Discord payload = %s", failed)
	}
}

func TestDispatcherRequeuesFailedDelivery(t *testing.T) {
	database := openTestDB(t)
	if _, err := database.Exec(`INSERT INTO notification_channels (id, name, kind, config_json) VALUES ('channel-1', 'Test', 'webhook', '{"events":["task.succeeded"],"url":"https://127.0.0.1/hooks"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO notification_events (id, event_key, kind, aggregate_type, aggregate_id, payload_json) VALUES ('event-1', 'task:1:succeeded', 'task.succeeded', 'task', 'task-1', '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO notification_deliveries (event_id, channel_id, status, lease_until, last_error) VALUES ('event-1', 'channel-1', 'sending', NULL, 'old failure')`); err != nil {
		t.Fatal(err)
	}
	dispatcher := NewDispatcher(database)
	dispatcher.ProcessOnce(context.Background())
	var status string
	if err := database.QueryRow(`SELECT status FROM notification_deliveries WHERE event_id = 'event-1'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == "sending" {
		t.Fatal("delivery remained stuck in sending")
	}
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background(), database, "../../migrations"); err != nil {
		database.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func TestEnqueueFansOutOnce(t *testing.T) {
	database := openTestDB(t)
	_, err := database.Exec(`INSERT INTO notification_channels (id, name, kind, config_json) VALUES ('channel-1', 'Test', 'webhook', '{"events":["task.succeeded"]}')`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := database.Begin()
	if err != nil {
		t.Fatal(err)
	}
	event := Event{Key: "task:1:succeeded", Kind: TaskSucceeded, AggregateType: "task", AggregateID: "task-1", Payload: map[string]string{"status": "succeeded"}}
	if err := Enqueue(tx, event); err != nil {
		t.Fatal(err)
	}
	if err := Enqueue(tx, event); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var events, deliveries int
	if err := database.QueryRow(`SELECT COUNT(*) FROM notification_events`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM notification_deliveries`).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if events != 1 || deliveries != 1 {
		t.Fatalf("events=%d deliveries=%d, want one each", events, deliveries)
	}
}

func TestEnqueueDoesNotFanOutUnsubscribedChannel(t *testing.T) {
	database := openTestDB(t)
	_, err := database.Exec(`INSERT INTO notification_channels (id, name, kind, config_json) VALUES ('channel-1', 'Test', 'webhook', '{"events":["agent.offline"]}')`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := database.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := Enqueue(tx, Event{Key: "task:1:failed", Kind: TaskFailed, AggregateType: "task", AggregateID: "task-1", Payload: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var deliveries int
	if err := database.QueryRow(`SELECT COUNT(*) FROM notification_deliveries`).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if deliveries != 0 {
		t.Fatalf("deliveries=%d, want zero", deliveries)
	}
}
