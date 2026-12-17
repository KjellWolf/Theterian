package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func seedScheduleFixtures(t *testing.T, handler *Handler, mux *http.ServeMux) {
	t.Helper()
	for _, name := range []string{"update-packages.yaml", "show-uptime.yaml", "reboot-host.yaml", "reboot-required.yaml", "patch-server.yaml"} {
		if rec := serve(mux, http.MethodPost, "/api/library/import", libraryExample(t, name)); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	_, err := handler.db.Exec(`INSERT INTO agents (id, display_name, hostname, primary_ip, agent_version, certificate_subject, certificate_fingerprint, status) VALUES ('agent-1', 'Test', 'test', '127.0.0.1', '1', 'CN=test', 'fp-1', 'approved')`)
	if err != nil {
		t.Fatal(err)
	}
}

func createTestSchedule(t *testing.T, mux *http.ServeMux, body string) string {
	t.Helper()
	rec := serve(mux, http.MethodPost, "/api/library/schedules", []byte(body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("Anlegen: status %d: %s", rec.Code, rec.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result["id"].(string)
}

func countRows(t *testing.T, handler *Handler, query string, args ...any) int {
	t.Helper()
	var count int
	if err := handler.db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestLibraryOnceScheduleRunsOnce(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	seedScheduleFixtures(t, handler, mux)

	runAt := time.Now().In(handler.location()).Add(time.Hour).Format(scheduleLocalLayout)
	id := createTestSchedule(t, mux, `{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"`+runAt+`"}`)

	handler.runDueSchedules(time.Now())
	if n := countRows(t, handler, `SELECT COUNT(*) FROM tasks`); n != 0 {
		t.Fatalf("vor Fälligkeit %d Tasks angelegt", n)
	}

	handler.runDueSchedules(time.Now().Add(2 * time.Hour))
	handler.runDueSchedules(time.Now().Add(3 * time.Hour))
	if n := countRows(t, handler, `SELECT COUNT(*) FROM tasks`); n != 1 {
		t.Fatalf("Tasks nach Fälligkeit: %d, erwartet 1", n)
	}
	if n := countRows(t, handler, `SELECT COUNT(*) FROM library_schedules WHERE id = ? AND enabled = 0 AND last_task_id <> '' AND last_error = ''`, id); n != 1 {
		t.Fatal("einmaliger Lauf wurde nicht als erledigt markiert")
	}
}

func TestLibraryRecurringScheduleCatchesUpOnce(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	seedScheduleFixtures(t, handler, mux)

	loc := handler.location()
	today := time.Now().In(loc)
	start := time.Date(today.Year(), today.Month(), today.Day()+1, 6, 30, 0, 0, loc)
	id := createTestSchedule(t, mux, `{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"recurring","recurrence":"daily","start_date":"`+start.Format(scheduleDateLayout)+`","run_time":"06:30"}`)

	var nextRun int64
	if err := handler.db.QueryRow(`SELECT next_run_at FROM library_schedules WHERE id = ?`, id).Scan(&nextRun); err != nil {
		t.Fatal(err)
	}
	if nextRun != start.Unix() {
		t.Fatalf("erster Lauf: %d, erwartet %d", nextRun, start.Unix())
	}

	// Three days of downtime: the missed runs are executed once, then the schedule continues.
	tick := start.AddDate(0, 0, 3).Add(6 * time.Hour)
	handler.runDueSchedules(tick)
	if n := countRows(t, handler, `SELECT COUNT(*) FROM tasks`); n != 1 {
		t.Fatalf("Tasks nach Ausfall: %d, erwartet 1", n)
	}
	if err := handler.db.QueryRow(`SELECT next_run_at FROM library_schedules WHERE id = ?`, id).Scan(&nextRun); err != nil {
		t.Fatal(err)
	}
	if want := start.AddDate(0, 0, 4).Unix(); nextRun != want {
		t.Fatalf("nächster Lauf: %d, erwartet %d", nextRun, want)
	}
}

func TestLibraryScheduleDisabledIsSkipped(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	seedScheduleFixtures(t, handler, mux)

	runAt := time.Now().In(handler.location()).Add(time.Hour).Format(scheduleLocalLayout)
	id := createTestSchedule(t, mux, `{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"`+runAt+`"}`)
	if rec := serve(mux, http.MethodPut, "/api/library/schedules/"+id+"/enabled", []byte(`{"enabled":false}`)); rec.Code != http.StatusOK {
		t.Fatalf("Deaktivieren: status %d: %s", rec.Code, rec.Body.String())
	}
	handler.runDueSchedules(time.Now().Add(2 * time.Hour))
	if n := countRows(t, handler, `SELECT COUNT(*) FROM tasks`); n != 0 {
		t.Fatalf("deaktivierter Zeitplan lief: %d Tasks", n)
	}
	if rec := serve(mux, http.MethodDelete, "/api/library/schedules/"+id, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("Löschen: status %d", rec.Code)
	}
	if rec := serve(mux, http.MethodDelete, "/api/library/schedules/"+id, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("zweites Löschen: status %d, erwartet 404", rec.Code)
	}
}

func TestLibraryScheduleCalendarFilter(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	seedScheduleFixtures(t, handler, mux)

	loc := handler.location()
	today := time.Now().In(loc)
	start := time.Date(today.Year(), today.Month(), today.Day()+1, 6, 30, 0, 0, loc)
	createTestSchedule(t, mux, `{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"recurring","recurrence":"daily","start_date":"`+start.Format(scheduleDateLayout)+`","run_time":"06:30"}`)
	onceAt := time.Date(today.Year(), today.Month(), today.Day()+3, 10, 0, 0, 0, loc)
	createTestSchedule(t, mux, `{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"`+onceAt.Format(scheduleLocalLayout)+`"}`)

	from := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc).Format(scheduleDateLayout)
	rec := serve(mux, http.MethodGet, "/api/library/schedules/calendar?from="+from+"&days=28", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("Kalender: status %d: %s", rec.Code, rec.Body.String())
	}
	var both struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &both); err != nil {
		t.Fatal(err)
	}
	// 27 daily runs from tomorrow until day 27, plus the one-time run on day 3.
	if len(both.Entries) != 28 {
		t.Fatalf("Einträge mit beiden Filtern: %d, erwartet 28", len(both.Entries))
	}

	rec = serve(mux, http.MethodGet, "/api/library/schedules/calendar?from="+from+"&days=28&once=0", nil)
	var recurringOnly struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &recurringOnly); err != nil {
		t.Fatal(err)
	}
	if len(recurringOnly.Entries) != 27 {
		t.Fatalf("nur wiederholend: %d Einträge, erwartet 27", len(recurringOnly.Entries))
	}
	for _, entry := range recurringOnly.Entries {
		if entry["kind"] != "recurring" {
			t.Fatalf("Einmaliger Lauf trotz Filter: %v", entry)
		}
	}

	if rec := serve(mux, http.MethodGet, "/api/library/schedules/calendar?days=0", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("ungültige Tage: status %d, erwartet 400", rec.Code)
	}
}

func TestLibraryScheduleValidation(t *testing.T) {
	handler, mux := openLibraryHandler(t)
	seedScheduleFixtures(t, handler, mux)

	past := time.Now().Add(-time.Hour).Format(scheduleLocalLayout)
	cases := map[string]struct {
		body   string
		status int
	}{
		"Zeitpunkt in der Vergangenheit": {`{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"` + past + `"}`, http.StatusBadRequest},
		"unbekanntes Ziel":               {`{"runbook":"patch-server","target_type":"agent","target_id":"unbekannt","kind":"once","run_at":"2099-01-01T10:00"}`, http.StatusNotFound},
		"unbekanntes Runbook":            {`{"runbook":"gibt-es-nicht","target_type":"agent","target_id":"agent-1","kind":"once","run_at":"2099-01-01T10:00"}`, http.StatusNotFound},
		"ungültige Art":                  {`{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"irgendwann","run_at":"2099-01-01T10:00"}`, http.StatusBadRequest},
		"ungültige Uhrzeit":              {`{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"recurring","recurrence":"daily","run_time":"6:30"}`, http.StatusBadRequest},
		"Intervall ohne Wert":            {`{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"recurring","recurrence":"every_n_days","run_time":"06:30"}`, http.StatusBadRequest},
		"Wochentag ungültig":             {`{"runbook":"patch-server","target_type":"agent","target_id":"agent-1","kind":"recurring","recurrence":"weekly","weekdays":[8],"run_time":"06:30"}`, http.StatusBadRequest},
	}
	for name, tc := range cases {
		if rec := serve(mux, http.MethodPost, "/api/library/schedules", []byte(tc.body)); rec.Code != tc.status {
			t.Fatalf("%s: status %d, erwartet %d: %s", name, rec.Code, tc.status, rec.Body.String())
		}
	}

	rec := serve(mux, http.MethodGet, "/api/library/schedules", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("Liste nach Fehlern: status %d: %s", rec.Code, rec.Body.String())
	}
}
