package notification

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

const (
	TaskSucceeded = "task.succeeded"
	TaskFailed    = "task.failed"
	AgentCreated  = "agent.created"
	AgentOffline  = "agent.offline"
	AgentOnline   = "agent.online"
)

type Event struct {
	Key           string
	Kind          string
	AggregateType string
	AggregateID   string
	Payload       any
}

// Enqueue creates one event and fans it out to enabled channels interested in its kind.
// It is intended to be called with the transaction that changes the aggregate state.
func Enqueue(tx *sql.Tx, event Event) error {
	if tx == nil || event.Key == "" || event.Kind == "" || event.AggregateType == "" || event.AggregateID == "" {
		return fmt.Errorf("invalid notification event")
	}
	payload, err := json.Marshal(event.Payload)
	if err != nil {
		return fmt.Errorf("marshal notification payload: %w", err)
	}
	eventID, err := identifier()
	if err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO notification_events (id, event_key, kind, aggregate_type, aggregate_id, payload_json) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(event_key) DO NOTHING`, eventID, event.Key, event.Kind, event.AggregateType, event.AggregateID, string(payload))
	if err != nil {
		return fmt.Errorf("insert notification event: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 {
		return err
	}
	_, err = tx.Exec(`INSERT INTO notification_deliveries (event_id, channel_id)
		SELECT ?, channel.id FROM notification_channels channel
		JOIN json_each(channel.config_json, '$.events') event ON event.value = ?
		WHERE channel.enabled = 1`, eventID, event.Kind)
	if err != nil {
		return fmt.Errorf("fan out notification event: %w", err)
	}
	return nil
}

func identifier() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate notification id: %w", err)
	}
	return hex.EncodeToString(bytes), nil
}
