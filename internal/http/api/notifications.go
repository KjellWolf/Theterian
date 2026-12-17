package api

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"thetherian/internal/notification"
)

var notificationKinds = map[string]map[string]bool{
	"smtp":     {"username": true, "password": true},
	"webhook":  {"secret": true},
	"telegram": {"bot_token": true},
}

var notificationEvents = map[string]bool{
	notification.TaskSucceeded: true,
	notification.TaskFailed:    true,
	notification.AgentCreated:  true,
	notification.AgentOffline:  true,
	notification.AgentOnline:   true,
}

type notificationChannelInput struct {
	Name    string            `json:"name"`
	Kind    string            `json:"kind"`
	Enabled *bool             `json:"enabled"`
	Events  []string          `json:"events"`
	Config  map[string]any    `json:"config"`
	Secrets map[string]string `json:"secrets"`
}

type notificationChannelResponse struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Kind             string          `json:"kind"`
	Enabled          bool            `json:"enabled"`
	Events           []string        `json:"events"`
	Config           map[string]any  `json:"config"`
	SecretConfigured map[string]bool `json:"secret_configured"`
	CreatedAt        int64           `json:"created_at"`
	UpdatedAt        int64           `json:"updated_at"`
}

func (h *Handler) registerNotifications(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/notifications/channels", h.listNotificationChannels)
	mux.HandleFunc("POST /api/notifications/channels", h.createNotificationChannel)
	mux.HandleFunc("PUT /api/notifications/channels/{id}", h.updateNotificationChannel)
	mux.HandleFunc("DELETE /api/notifications/channels/{id}", h.deleteNotificationChannel)
}

func (h *Handler) listNotificationChannels(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.QueryContext(request.Context(), `SELECT id, name, kind, enabled, config_json, created_at, updated_at FROM notification_channels ORDER BY name, id`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	result := []notificationChannelResponse{}
	for rows.Next() {
		item, err := scanNotificationChannel(rows)
		if err != nil {
			serverError(response, err)
			return
		}
		item.SecretConfigured, err = h.notificationSecretFlags(item.ID, item.Kind)
		if err != nil {
			serverError(response, err)
			return
		}
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

func (h *Handler) createNotificationChannel(response http.ResponseWriter, request *http.Request) {
	var input notificationChannelInput
	if !decode(request, &input) {
		http.Error(response, "invalid notification channel", http.StatusBadRequest)
		return
	}
	if err := validateNotificationInput(&input, false); err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := notificationID()
	if err != nil {
		serverError(response, err)
		return
	}
	config, err := notificationConfig(input)
	if err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	tx, err := h.db.BeginTx(request.Context(), nil)
	if err != nil {
		serverError(response, err)
		return
	}
	if _, err = tx.ExecContext(request.Context(), `INSERT INTO notification_channels (id, name, kind, enabled, config_json) VALUES (?, ?, ?, ?, ?)`, id, strings.TrimSpace(input.Name), input.Kind, boolInt(input.Enabled == nil || *input.Enabled), string(config)); err == nil {
		err = replaceNotificationSecrets(tx, id, input.Secrets)
	}
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if err != nil {
		serverError(response, err)
		return
	}
	h.writeNotificationChannel(response, id)
}

func (h *Handler) updateNotificationChannel(response http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	var input notificationChannelInput
	if !decode(request, &input) {
		http.Error(response, "invalid notification channel", http.StatusBadRequest)
		return
	}
	if err := validateNotificationInput(&input, true); err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	config, err := notificationConfig(input)
	if err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	tx, err := h.db.BeginTx(request.Context(), nil)
	if err == nil {
		if input.Enabled == nil {
			_, err = tx.ExecContext(request.Context(), `UPDATE notification_channels SET name = ?, kind = ?, config_json = ?, updated_at = unixepoch() WHERE id = ?`, strings.TrimSpace(input.Name), input.Kind, string(config), id)
		} else {
			_, err = tx.ExecContext(request.Context(), `UPDATE notification_channels SET name = ?, kind = ?, enabled = ?, config_json = ?, updated_at = unixepoch() WHERE id = ?`, strings.TrimSpace(input.Name), input.Kind, boolInt(*input.Enabled), string(config), id)
		}
		if err == nil && input.Secrets != nil {
			err = replaceNotificationSecrets(tx, id, input.Secrets)
		}
	}
	if err == nil {
		err = tx.Commit()
	} else if tx != nil {
		_ = tx.Rollback()
	}
	if err != nil {
		serverError(response, err)
		return
	}
	var exists int
	if err := h.db.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM notification_channels WHERE id = ?`, id).Scan(&exists); err != nil {
		serverError(response, err)
		return
	}
	if exists == 0 {
		http.NotFound(response, request)
		return
	}
	h.writeNotificationChannel(response, id)
}

func (h *Handler) deleteNotificationChannel(response http.ResponseWriter, request *http.Request) {
	result, err := h.db.ExecContext(request.Context(), `DELETE FROM notification_channels WHERE id = ?`, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		http.NotFound(response, request)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func validateNotificationInput(input *notificationChannelInput, update bool) error {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 100 {
		return fmt.Errorf("notification name is required")
	}
	if _, ok := notificationKinds[input.Kind]; !ok {
		return fmt.Errorf("unsupported notification kind")
	}
	if update && input.Kind == "" {
		return fmt.Errorf("notification kind is required")
	}
	if len(input.Events) == 0 {
		return fmt.Errorf("at least one notification event is required")
	}
	seen := map[string]bool{}
	for _, event := range input.Events {
		if !notificationEvents[event] || seen[event] {
			return fmt.Errorf("unsupported or duplicate notification event")
		}
		seen[event] = true
	}
	for key := range input.Secrets {
		if !notificationKinds[input.Kind][key] {
			return fmt.Errorf("unsupported secret for notification kind")
		}
	}
	return nil
}

func notificationConfig(input notificationChannelInput) ([]byte, error) {
	config := map[string]any{}
	for key, value := range input.Config {
		config[key] = value
	}
	config["events"] = input.Events
	return json.Marshal(config)
}

func replaceNotificationSecrets(tx *sql.Tx, channelID string, secrets map[string]string) error {
	for key, value := range secrets {
		if strings.TrimSpace(value) == "" {
			if _, err := tx.Exec(`DELETE FROM notification_secrets WHERE channel_id = ? AND secret_name = ?`, channelID, key); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`INSERT INTO notification_secrets (channel_id, secret_name, secret_value) VALUES (?, ?, ?) ON CONFLICT(channel_id, secret_name) DO UPDATE SET secret_value = excluded.secret_value, updated_at = unixepoch()`, channelID, key, value); err != nil {
			return err
		}
	}
	return nil
}

func scanNotificationChannel(scanner interface{ Scan(...any) error }) (notificationChannelResponse, error) {
	var item notificationChannelResponse
	var enabled int
	var configJSON string
	if err := scanner.Scan(&item.ID, &item.Name, &item.Kind, &enabled, &configJSON, &item.CreatedAt, &item.UpdatedAt); err != nil {
		return item, err
	}
	item.Enabled = enabled == 1
	item.Config = map[string]any{}
	if err := json.Unmarshal([]byte(configJSON), &item.Config); err != nil {
		return item, fmt.Errorf("decode notification config: %w", err)
	}
	if values, ok := item.Config["events"].([]any); ok {
		for _, value := range values {
			if event, ok := value.(string); ok {
				item.Events = append(item.Events, event)
			}
		}
	}
	delete(item.Config, "events")
	return item, nil
}

func (h *Handler) notificationSecretFlags(channelID, kind string) (map[string]bool, error) {
	flags := map[string]bool{}
	for key := range notificationKinds[kind] {
		var count int
		if err := h.db.QueryRow(`SELECT COUNT(*) FROM notification_secrets WHERE channel_id = ? AND secret_name = ? AND secret_value <> ''`, channelID, key).Scan(&count); err != nil {
			return nil, err
		}
		flags[key] = count > 0
	}
	return flags, nil
}

func (h *Handler) writeNotificationChannel(response http.ResponseWriter, id string) {
	row := h.db.QueryRow(`SELECT id, name, kind, enabled, config_json, created_at, updated_at FROM notification_channels WHERE id = ?`, id)
	item, err := scanNotificationChannel(row)
	if err == sql.ErrNoRows {
		response.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	item.SecretConfigured, err = h.notificationSecretFlags(id, item.Kind)
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, item)
}

func notificationID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate notification id: %w", err)
	}
	return hex.EncodeToString(value), nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
