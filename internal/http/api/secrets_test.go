package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedactSecretText(t *testing.T) {
	for _, value := range []string{
		`password=plain-secret`,
		`token:plain-token`,
		`{"api_key":"quoted secret value"}`,
		`Authorization: Bearer bearer-secret`,
		`{"authorization":"Bearer json-bearer-secret"}`,
		"client_secret: multi word secret\nnext line is safe",
		`{"credential":"quoted \"secret\" value"}`,
	} {
		redacted := redactSecretText(value)
		for _, secret := range []string{
			"plain-secret",
			"plain-token",
			"quoted secret value",
			"bearer-secret",
			"json-bearer-secret",
			"multi word secret",
			`quoted \"secret\" value`,
		} {
			if strings.Contains(redacted, secret) {
				t.Errorf("secret %q remained in %q", secret, redacted)
			}
		}
	}
}

func TestRedactSecretFieldsRecursively(t *testing.T) {
	value := map[string]any{
		"password": "field-secret",
		"details": []any{
			map[string]any{"credential": "nested-secret"},
			map[string]any{"message": "token=inline-secret"},
		},
	}

	encoded, err := json.Marshal(redactSecretFields(value))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"field-secret", "nested-secret", "inline-secret"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("secret %q remained in %s", secret, encoded)
		}
	}
}

func TestTaskLogsAndReportsRedactNewAndExistingSecrets(t *testing.T) {
	handler, _ := openLibraryHandler(t)
	handler.auditDir = t.TempDir()
	for _, statement := range []string{
		`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('agent', 'Agent', 'agent', '', '', '', 'fingerprint', 'approved')`,
		`INSERT INTO plays (id, name, source_type, content_yaml, content_sha256) VALUES ('play', 'play', 'local', '', '')`,
		`INSERT INTO tasks (id, play_id, status, target_type, target_id, created_by) VALUES ('task', 'play', 'succeeded', 'agent', 'agent', 'admin')`,
		`INSERT INTO task_runs (id, task_id, agent_id, status, started_at) VALUES ('run', 'task', 'agent', 'succeeded', unixepoch())`,
	} {
		if _, err := handler.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/tasks/{id}/logs", handler.appendTaskLog)
	mux.HandleFunc("GET /api/tasks/{id}/logs", handler.taskLogs)
	mux.HandleFunc("GET /api/tasks/{id}/recap", handler.taskRecap)
	mux.HandleFunc("GET /api/tasks", handler.listTasks)
	mux.HandleFunc("GET /api/tasks/{id}/report.pdf", handler.taskReportPDF)

	body := []byte(`{"run_id":"run","stream":"stdout","message":"Authorization: Bearer message-secret","context":{"password":"context-secret","nested":[{"result":"api_key=inline-context-secret"}]}}`)
	if response := serve(mux, http.MethodPost, "/api/tasks/task/logs", body); response.Code != http.StatusCreated {
		t.Fatalf("append log: %d %s", response.Code, response.Body.String())
	}

	var message, contextJSON string
	if err := handler.db.QueryRow(`SELECT message, context_json FROM task_logs WHERE task_run_id = 'run' AND sequence_no = 1`).Scan(&message, &contextJSON); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"message-secret", "context-secret", "inline-context-secret"} {
		if strings.Contains(message+contextJSON, secret) {
			t.Errorf("persisted log leaked %q: message=%q context=%s", secret, message, contextJSON)
		}
	}

	audit, err := os.ReadFile(filepath.Join(handler.auditDir, "task.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(audit), "message-secret") {
		t.Fatalf("audit log leaked the credential: %s", audit)
	}

	if _, err := handler.db.Exec(`INSERT INTO task_logs (task_run_id, sequence_no, stream, level, message, context_json) VALUES ('run', 2, 'stderr', 'error', 'Authorization: Bearer historical-secret', '{"token":"historical-context-secret","task":"password=recap-task-secret","status":"token=recap-status-secret"}')`); err != nil {
		t.Fatal(err)
	}
	logs := serve(mux, http.MethodGet, "/api/tasks/task/logs", nil)
	if logs.Code != http.StatusOK {
		t.Fatalf("read logs: %d %s", logs.Code, logs.Body.String())
	}
	report := serve(mux, http.MethodGet, "/api/tasks/task/report.pdf", nil)
	if report.Code != http.StatusOK {
		t.Fatalf("read report: %d", report.Code)
	}
	recap := serve(mux, http.MethodGet, "/api/tasks/task/recap", nil)
	if recap.Code != http.StatusOK {
		t.Fatalf("read recap: %d %s", recap.Code, recap.Body.String())
	}
	tasks := serve(mux, http.MethodGet, "/api/tasks", nil)
	if tasks.Code != http.StatusOK {
		t.Fatalf("read tasks: %d %s", tasks.Code, tasks.Body.String())
	}
	for _, output := range []string{logs.Body.String(), string(report.Body.Bytes()), recap.Body.String(), tasks.Body.String()} {
		for _, secret := range []string{"message-secret", "historical-secret", "historical-context-secret", "recap-task-secret", "recap-status-secret"} {
			if strings.Contains(output, secret) {
				t.Errorf("task output leaked %q", secret)
			}
		}
	}
}

func TestPDFWrapLineFitsPageAndPreservesContent(t *testing.T) {
	long := "https://download.docker.com/linux/debian/versions/stable/amd64/" + strings.Repeat("abcdefghij", 15)
	wrapped := pdfWrapLine(long, 90)
	if len(wrapped) < 3 {
		t.Fatalf("long URL was not wrapped: %q", wrapped)
	}
	for _, line := range wrapped {
		if utf8.RuneCountInString(line) > 90 {
			t.Errorf("wrapped line has %d characters: %q", utf8.RuneCountInString(line), line)
		}
	}
	if strings.Join(wrapped, "") != long {
		t.Fatalf("wrapping changed content: %q", strings.Join(wrapped, ""))
	}

	unicode := pdfWrapLine("Prüfung: "+strings.Repeat("ä", 86), 90)
	for _, line := range unicode {
		if utf8.RuneCountInString(line) > 90 {
			t.Errorf("unicode line has %d characters: %q", utf8.RuneCountInString(line), line)
		}
	}
}

func TestSimplePDFPreservesEmbeddedLineBreaks(t *testing.T) {
	pdf := string(simplePDF([]string{"first line\nsecond line"}))
	if !strings.Contains(pdf, "(first line) Tj") || !strings.Contains(pdf, "(second line) Tj") {
		t.Fatalf("PDF lost embedded line break: %s", pdf)
	}
}
