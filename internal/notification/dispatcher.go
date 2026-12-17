package notification

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxAttempts = 5
	leaseTime   = 2 * time.Minute
)

type Dispatcher struct {
	db     *sql.DB
	client *http.Client
	stop   chan struct{}
	done   chan struct{}
}

func NewDispatcher(database *sql.DB) *Dispatcher {
	return &Dispatcher{
		db: database,
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
}

func (dispatcher *Dispatcher) Start() {
	go func() {
		dispatcher.ProcessOnce(context.Background())
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		defer close(dispatcher.done)
		for {
			select {
			case <-ticker.C:
				dispatcher.ProcessOnce(context.Background())
			case <-dispatcher.stop:
				return
			}
		}
	}()
}

func (dispatcher *Dispatcher) Stop() {
	select {
	case <-dispatcher.stop:
	default:
		close(dispatcher.stop)
	}
	<-dispatcher.done
}

func (dispatcher *Dispatcher) ProcessOnce(ctx context.Context) {
	_, _ = dispatcher.db.ExecContext(ctx, `UPDATE notification_deliveries SET status = 'pending', lease_until = NULL WHERE status = 'sending' AND (lease_until IS NULL OR lease_until < unixepoch())`)
	var eventID, channelID, kind, configJSON, payloadJSON string
	var attempts int
	tx, err := dispatcher.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	row := tx.QueryRowContext(ctx, `SELECT d.event_id, d.channel_id, c.kind, c.config_json, e.payload_json, d.attempts
		FROM notification_deliveries d JOIN notification_channels c ON c.id = d.channel_id
		JOIN notification_events e ON e.id = d.event_id
		WHERE d.status = 'pending' AND d.next_attempt_at <= unixepoch() AND c.enabled = 1
		ORDER BY d.next_attempt_at, e.occurred_at LIMIT 1`)
	err = row.Scan(&eventID, &channelID, &kind, &configJSON, &payloadJSON, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return
	}
	if err != nil {
		_ = tx.Rollback()
		return
	}
	result, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET status = 'sending', attempts = attempts + 1, lease_until = unixepoch() + ? WHERE event_id = ? AND channel_id = ? AND status = 'pending'`, int(leaseTime.Seconds()), eventID, channelID)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed != 1 {
			_ = tx.Rollback()
			return
		}
	}
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if err != nil {
		return
	}
	secrets := dispatcher.loadSecrets(ctx, channelID)
	err = dispatcher.deliver(ctx, kind, configJSON, secrets, payloadJSON)
	if err == nil {
		_, _ = dispatcher.db.ExecContext(ctx, `UPDATE notification_deliveries SET status = 'delivered', delivered_at = unixepoch(), lease_until = NULL WHERE event_id = ? AND channel_id = ?`, eventID, channelID)
		return
	}
	attempts++
	status := "pending"
	if attempts >= maxAttempts {
		status = "failed"
	}
	next := time.Now().Add(time.Duration(attempts*attempts) * time.Minute).Unix()
	_, _ = dispatcher.db.ExecContext(ctx, `UPDATE notification_deliveries SET status = ?, next_attempt_at = ?, lease_until = NULL, last_error = ? WHERE event_id = ? AND channel_id = ?`, status, next, safeError(err), eventID, channelID)
}

func (dispatcher *Dispatcher) loadSecrets(ctx context.Context, channelID string) map[string]string {
	secrets := map[string]string{}
	rows, err := dispatcher.db.QueryContext(ctx, `SELECT secret_name, secret_value FROM notification_secrets WHERE channel_id = ?`, channelID)
	if err != nil {
		return secrets
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if rows.Scan(&key, &value) == nil {
			secrets[key] = value
		}
	}
	return secrets
}

func (dispatcher *Dispatcher) deliver(ctx context.Context, kind, configJSON string, secrets map[string]string, payloadJSON string) error {
	var config map[string]any
	if err := json.Unmarshal([]byte(configJSON), &config); err != nil {
		return err
	}
	switch kind {
	case "webhook":
		return dispatcher.deliverWebhook(ctx, config, secrets, payloadJSON)
	case "telegram":
		return dispatcher.deliverTelegram(ctx, config, secrets, payloadJSON)
	case "smtp":
		return deliverSMTP(config, secrets, payloadJSON)
	default:
		return fmt.Errorf("unsupported notification kind")
	}
}

func (dispatcher *Dispatcher) deliverWebhook(ctx context.Context, config map[string]any, secrets map[string]string, payload string) error {
	endpoint, _ := config["url"].(string)
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("webhook URL must be an HTTPS URL without credentials, query, or fragment")
	}
	if err := rejectPrivateHost(parsed.Hostname()); err != nil {
		return err
	}
	requestPayload := payload
	if isDiscordWebhook(parsed) {
		requestPayload = discordWebhookPayload(payload)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), strings.NewReader(requestPayload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if secret := secrets["secret"]; secret != "" {
		request.Header.Set("X-Thetherian-Webhook-Secret", secret)
	}
	response, err := dispatcher.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", response.StatusCode)
	}
	return nil
}

func isDiscordWebhook(endpoint *url.URL) bool {
	host := strings.ToLower(endpoint.Hostname())
	return host == "discord.com" || host == "discordapp.com"
}

func discordWebhookPayload(payload string) string {
	var data struct {
		Runbook   string `json:"runbook"`
		StartedAt int64  `json:"started_at"`
		Status    string `json:"status"`
		VMs       []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"vms"`
	}
	if err := json.Unmarshal([]byte(payload), &data); err != nil || data.Runbook == "" {
		return discordContentPayload("Thetherian notification\n" + payload)
	}
	vmNames := make([]string, 0, len(data.VMs))
	reasons := []string{}
	for _, vm := range data.VMs {
		if vm.Name != "" {
			vmNames = append(vmNames, vm.Name)
		}
		if data.Status == "failed" && vm.Error != "" {
			reasons = append(reasons, vm.Name+": "+vm.Error)
		}
	}
	status := "Success"
	if data.Status == "failed" {
		status = "Failed"
	}
	lines := []string{
		"Runbook: " + data.Runbook,
		"Execution start: " + time.Unix(data.StartedAt, 0).UTC().Format(time.RFC3339),
		"VMs: " + strings.Join(vmNames, ", "),
		"Status: " + status,
	}
	if data.Status == "failed" {
		reason := strings.Join(reasons, "; ")
		if reason == "" {
			reason = "One or more VMs failed."
		}
		lines = append(lines, "Reason: "+reason)
	}
	return discordContentPayload(strings.Join(lines, "\n"))
}

func discordContentPayload(content string) string {
	if len([]rune(content)) > 2000 {
		content = string([]rune(content)[:2000])
	}
	result, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		return `{"content":"Thetherian notification"}`
	}
	return string(result)
}

func (dispatcher *Dispatcher) deliverTelegram(ctx context.Context, config map[string]any, secrets map[string]string, payload string) error {
	chatID, _ := config["chat_id"].(string)
	if chatID == "" || secrets["bot_token"] == "" {
		return fmt.Errorf("telegram chat_id and bot_token are required")
	}
	message := payload
	if len(message) > 3900 {
		message = message[:3900]
	}
	body := strings.NewReader(`{"chat_id":` + strconv.Quote(chatID) + `,"text":` + strconv.Quote(message) + `}`)
	endpoint := "https://api.telegram.org/bot" + url.PathEscape(secrets["bot_token"]) + "/sendMessage"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := dispatcher.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("telegram returned HTTP %d", response.StatusCode)
	}
	return nil
}

func deliverSMTP(config map[string]any, secrets map[string]string, payload string) error {
	host, _ := config["host"].(string)
	port, _ := config["port"].(float64)
	from, _ := config["from"].(string)
	to, _ := config["to"].(string)
	if host == "" || port == 0 || from == "" || to == "" {
		return fmt.Errorf("smtp host, port, from, and to are required")
	}
	address := net.JoinHostPort(host, strconv.Itoa(int(port)))
	connection, err := tls.Dial("tcp", address, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	client, err := smtp.NewClient(connection, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if username := secrets["username"]; username != "" {
		if err := client.Auth(smtp.PlainAuth("", username, secrets["password"], host)); err != nil {
			return err
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: Thetherian notification\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", from, to, payload)
	if closeErr := writer.Close(); err == nil {
		err = closeErr
	}
	return err
}

func rejectPrivateHost(host string) error {
	addresses, err := net.LookupIP(host)
	if err != nil {
		return err
	}
	for _, address := range addresses {
		if address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() || address.IsUnspecified() {
			return fmt.Errorf("webhook target resolves to a private or local address")
		}
	}
	return nil
}

func safeError(err error) string {
	message := err.Error()
	if len(message) > 500 {
		message = message[:500]
	}
	return message
}
