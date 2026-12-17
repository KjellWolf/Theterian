package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"thetherian/internal/library"
)

const configTaskRunbook = `apiVersion: thetherian/v1
kind: Runbook
name: config-task
steps:
  - if: flag == true
    then:
      - module: config-deploy
        with: {config_name: example, config_version: 1, dest: /etc/example}
    else:
      - module: config-deploy
        with: {config_name: example, config_version: 2, dest: /etc/example}
`

func TestConfigAPI(t *testing.T) {
	_, mux := openLibraryHandler(t)
	for _, test := range []struct {
		body            string
		status, version int
	}{
		{`{"content":"one"}`, 201, 1}, {`{"content":"one"}`, 200, 1}, {`{"content":"two"}`, 201, 2}, {`{"content":"one"}`, 200, 1},
	} {
		rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", []byte(test.body))
		var config library.Config
		if rec.Code != test.status || json.Unmarshal(rec.Body.Bytes(), &config) != nil || config.Version != test.version {
			t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
		}
	}
	for _, target := range []string{"/api/library/configs/example/versions/0", "/api/library/configs/example/versions/latest"} {
		if rec := serve(mux, http.MethodGet, target, nil); rec.Code != 400 {
			t.Fatalf("%s: %d", target, rec.Code)
		}
	}
	if rec := serve(mux, http.MethodGet, "/api/library/configs/example/versions/9", nil); rec.Code != 404 {
		t.Fatalf("missing: %d", rec.Code)
	}
	if rec := serve(mux, http.MethodGet, "/api/library/configs/example/versions/1", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"content":"one"`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serve(mux, http.MethodGet, "/api/library/configs", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":2`) || strings.Contains(rec.Body.String(), "content") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{}`, `{"content":null}`, `{"content":"x","unknown":true}`, `{"content":"x"} {}`} {
		if rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", []byte(body)); rec.Code != 400 {
			t.Fatalf("bad input %q: %d", body, rec.Code)
		}
	}
	oversized := []byte(`{"content":"` + strings.Repeat("x", library.MaxConfigBytes+1) + `"}`)
	if rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", oversized); rec.Code != 400 {
		t.Fatalf("oversized content: %d", rec.Code)
	}
	oversized = []byte(strings.Repeat(" ", 6*library.MaxConfigBytes+4097))
	if rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", oversized); rec.Code != 413 {
		t.Fatalf("oversized request: %d", rec.Code)
	}
}

func TestConfigAPIDisplayNameAndFilename(t *testing.T) {
	_, mux := openLibraryHandler(t)
	for _, name := range []string{"NextcloudAIO-Docker", "Other-Docker"} {
		rec := serve(mux, http.MethodPost, "/api/library/configs/"+name+"/versions", []byte(`{"filename":"docker-compose.yml","content":"services:"}`))
		if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"filename":"docker-compose.yml"`) {
			t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
		}
	}
	for _, name := range []string{"NextcloudAIO-Docker", "Other-Docker"} {
		rec := serve(mux, http.MethodGet, "/api/library/configs/"+name+"/versions/1", nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"filename":"docker-compose.yml"`) {
			t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestConfigDirectAndScheduledTasks(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	for _, value := range []string{"one", "two"} {
		rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", []byte(`{"content":"`+value+`"}`))
		if rec.Code != 201 {
			t.Fatal(rec.Body.String())
		}
	}
	if rec := serve(mux, http.MethodPost, "/api/library/import", []byte(configTaskRunbook)); rec.Code != 200 {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('agent-1', 'Test', 'test', '127.0.0.1', '1', 'CN=test', 'fp-1', 'approved')`); err != nil {
		t.Fatal(err)
	}
	rec := serve(mux, http.MethodPost, "/api/library/runbooks/config-task/run", []byte(`{"target_type":"agent","target_id":"agent-1"}`))
	if rec.Code != 201 {
		t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
	}
	runAt := time.Now().In(handler.location()).Add(time.Hour).Format(scheduleLocalLayout)
	id := createTestSchedule(t, mux, `{"runbook":"config-task","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"`+runAt+`"}`)
	if rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", []byte(`{"content":"three"}`)); rec.Code != 201 {
		t.Fatal(rec.Body.String())
	}
	handler.runDueSchedules(time.Now().Add(2 * time.Hour))
	if n := countRows(t, handler, `SELECT COUNT(*) FROM library_schedules WHERE id = ? AND last_task_id <> '' AND last_error = ''`, id); n != 1 {
		t.Fatal("scheduled task failed")
	}
	rows, err := handler.db.Query(`SELECT content_yaml FROM tasks`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatal(err)
		}
		bundle, err := library.ParseBundle([]byte(content))
		if err != nil || len(bundle.Configs) != 2 || bundle.Configs[0].Content != "one" || bundle.Configs[1].Content != "two" {
			t.Fatalf("bundle: %+v %v", bundle.Configs, err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("tasks: %d", count)
	}
}

func TestScheduledConfigMissingDoesNotCreateTask(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	for _, value := range []string{"one", "two"} {
		if rec := serve(mux, http.MethodPost, "/api/library/configs/example/versions", []byte(`{"content":"`+value+`"}`)); rec.Code != 201 {
			t.Fatal(rec.Body.String())
		}
	}
	if rec := serve(mux, http.MethodPost, "/api/library/import", []byte(configTaskRunbook)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if _, err := handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('agent-1', 'Test', 'test', '127.0.0.1', '1', 'CN=test', 'fp-1', 'approved')`); err != nil {
		t.Fatal(err)
	}
	runAt := time.Now().In(handler.location()).Add(time.Hour).Format(scheduleLocalLayout)
	id := createTestSchedule(t, mux, `{"runbook":"config-task","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"`+runAt+`"}`)
	if _, err := handler.db.Exec(`DELETE FROM library_config_versions WHERE version = 2`); err != nil {
		t.Fatal(err)
	}
	handler.runDueSchedules(time.Now().Add(2 * time.Hour))
	if n := countRows(t, handler, `SELECT COUNT(*) FROM tasks`); n != 0 {
		t.Fatalf("created %d incomplete tasks", n)
	}
	if n := countRows(t, handler, `SELECT COUNT(*) FROM library_schedules WHERE id = ? AND last_error <> '' AND last_task_id = ''`, id); n != 1 {
		t.Fatal("missing configuration was not recorded as a schedule failure")
	}
}
