package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"thetherian/internal/library"
	"thetherian/internal/schedule"
)

const (
	schedulerInterval   = 30 * time.Second
	defaultTimezone     = "Europe/Berlin"
	maxCalendarDays     = 366
	maxCalendarPerRule  = 500
	scheduleDateLayout  = "2006-01-02"
	scheduleLocalLayout = "2006-01-02T15:04"
)

func (h *Handler) registerLibrarySchedules(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/library/schedules", h.listLibrarySchedules)
	mux.HandleFunc("POST /api/library/schedules", h.createLibrarySchedule)
	mux.HandleFunc("GET /api/library/schedules/calendar", h.libraryScheduleCalendar)
	mux.HandleFunc("PUT /api/library/schedules/{id}/enabled", h.setLibraryScheduleEnabled)
	mux.HandleFunc("DELETE /api/library/schedules/{id}", h.deleteLibrarySchedule)
}

// librarySchedule is one row of library_schedules with its target name resolved.
type librarySchedule struct {
	ID             string `json:"id"`
	RunbookName    string `json:"runbook_name"`
	RunbookVersion int    `json:"runbook_version"`
	TargetType     string `json:"target_type"`
	TargetID       string `json:"target_id"`
	TargetName     string `json:"target_name"`
	Kind           string `json:"kind"`
	Recurrence     string `json:"recurrence"`
	RunAt          int64  `json:"run_at"`
	IntervalDays   int    `json:"interval_days"`
	Weekdays       []int  `json:"weekdays"`
	RunTime        string `json:"run_time"`
	Enabled        bool   `json:"enabled"`
	NextRunAt      int64  `json:"next_run_at"`
	LastRunAt      int64  `json:"last_run_at"`
	LastTaskID     string `json:"last_task_id"`
	LastError      string `json:"last_error"`
}

func (s librarySchedule) rule(loc *time.Location) schedule.Rule {
	return schedule.Rule{
		Kind:         s.Kind,
		RunAt:        time.Unix(s.RunAt, 0).In(loc),
		Recurrence:   s.Recurrence,
		IntervalDays: s.IntervalDays,
		Weekdays:     s.Weekdays,
		RunTime:      s.RunTime,
	}
}

const librarySchedulesSelect = `SELECT s.id, s.runbook_name, s.runbook_version, s.target_type, s.target_id, COALESCE(CASE WHEN s.target_type = 'agent' THEN (SELECT COALESCE(NULLIF(a.display_name, ''), a.hostname) FROM agents a WHERE a.id = s.target_id) ELSE (SELECT g.name FROM groups g WHERE g.id = s.target_id) END, s.target_id), s.kind, s.recurrence, s.run_at, s.interval_days, s.weekdays, s.run_time, s.enabled, s.next_run_at, s.last_run_at, s.last_task_id, s.last_error FROM library_schedules s`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLibrarySchedule(scanner rowScanner) (librarySchedule, error) {
	var item librarySchedule
	var enabled int
	var weekdays string
	if err := scanner.Scan(&item.ID, &item.RunbookName, &item.RunbookVersion, &item.TargetType, &item.TargetID, &item.TargetName, &item.Kind, &item.Recurrence, &item.RunAt, &item.IntervalDays, &weekdays, &item.RunTime, &enabled, &item.NextRunAt, &item.LastRunAt, &item.LastTaskID, &item.LastError); err != nil {
		return librarySchedule{}, err
	}
	days, err := schedule.ParseWeekdays(weekdays)
	if err != nil {
		return librarySchedule{}, err
	}
	item.Weekdays = days
	item.Enabled = enabled == 1
	return item, nil
}

func (h *Handler) loadLibrarySchedule(ctx context.Context, id string) (librarySchedule, error) {
	return scanLibrarySchedule(h.db.QueryRowContext(ctx, librarySchedulesSelect+` WHERE s.id = ?`, id))
}

func (h *Handler) listLibrarySchedules(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.QueryContext(request.Context(), librarySchedulesSelect+` ORDER BY s.enabled DESC, s.next_run_at, s.runbook_name`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	items := []librarySchedule{}
	for rows.Next() {
		item, err := scanLibrarySchedule(rows)
		if err != nil {
			serverError(response, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]any{"timezone": h.location().String(), "items": items})
}

func (h *Handler) createLibrarySchedule(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Runbook        string `json:"runbook"`
		RunbookVersion int    `json:"runbook_version"`
		TargetType     string `json:"target_type"`
		TargetID       string `json:"target_id"`
		Kind           string `json:"kind"`
		RunAt          string `json:"run_at"`
		StartDate      string `json:"start_date"`
		Recurrence     string `json:"recurrence"`
		IntervalDays   int    `json:"interval_days"`
		Weekdays       []int  `json:"weekdays"`
		RunTime        string `json:"run_time"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	if input.TargetID == "" || (input.TargetType != "agent" && input.TargetType != "group") {
		http.Error(response, "target_type and target_id are required", http.StatusBadRequest)
		return
	}
	if input.RunbookVersion < 0 {
		http.Error(response, "runbook_version must not be negative", http.StatusBadRequest)
		return
	}
	export, err := h.libraryStore().ExportRunbook(request.Context(), input.Runbook, input.RunbookVersion)
	if errors.Is(err, library.ErrNotFound) {
		http.Error(response, "runbook not found", http.StatusNotFound)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	if !h.targetExists(request.Context(), input.TargetType, input.TargetID) {
		http.Error(response, "target not found", http.StatusNotFound)
		return
	}
	loc := h.location()
	now := time.Now().In(loc)
	rule := schedule.Rule{Kind: input.Kind}
	switch input.Kind {
	case schedule.KindOnce:
		runAt, err := parseLocalTime(input.RunAt, loc)
		if err != nil {
			http.Error(response, "run_at ist ungültig: "+err.Error(), http.StatusBadRequest)
			return
		}
		if !runAt.After(now) {
			http.Error(response, "Der Zeitpunkt liegt in der Vergangenheit", http.StatusBadRequest)
			return
		}
		rule.RunAt = runAt
	case schedule.KindRecurring:
		startDate := strings.TrimSpace(input.StartDate)
		if startDate == "" {
			startDate = now.Format(scheduleDateLayout)
		}
		day, err := time.ParseInLocation(scheduleDateLayout, startDate, loc)
		if err != nil {
			http.Error(response, "start_date muss JJJJ-MM-TT sein", http.StatusBadRequest)
			return
		}
		hour, minute, err := schedule.ParseRunTime(input.RunTime)
		if err != nil {
			http.Error(response, err.Error(), http.StatusBadRequest)
			return
		}
		rule.RunAt = time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc)
		rule.Recurrence = input.Recurrence
		rule.RunTime = input.RunTime
		switch input.Recurrence {
		case schedule.RecurrenceDaily:
			rule.IntervalDays = 1
		case schedule.RecurrenceEveryN:
			rule.IntervalDays = input.IntervalDays
		case schedule.RecurrenceWeekly:
			rule.Weekdays = input.Weekdays
		}
	default:
		http.Error(response, "kind must be once or recurring", http.StatusBadRequest)
		return
	}
	if err := rule.Validate(); err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	next, ok := rule.Next(now)
	if !ok {
		http.Error(response, "Der Zeitplan hat keinen künftigen Lauf", http.StatusBadRequest)
		return
	}
	id := newID()
	_, err = h.db.ExecContext(request.Context(), `INSERT INTO library_schedules (id, runbook_name, runbook_version, target_type, target_id, kind, recurrence, run_at, interval_days, weekdays, run_time, enabled, next_run_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		id, export.Name, input.RunbookVersion, input.TargetType, input.TargetID, rule.Kind, rule.Recurrence, rule.RunAt.Unix(), rule.IntervalDays, schedule.FormatWeekdays(rule.Weekdays), rule.RunTime, next.Unix())
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusCreated, map[string]any{"id": id, "next_run_at": next.Unix()})
}

func (h *Handler) setLibraryScheduleEnabled(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	item, err := h.loadLibrarySchedule(request.Context(), request.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(response, "schedule not found", http.StatusNotFound)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	next := item.NextRunAt
	if input.Enabled {
		nextRun, ok := item.rule(h.location()).Next(time.Now())
		if !ok {
			http.Error(response, "Der Zeitplan hat keinen künftigen Lauf", http.StatusConflict)
			return
		}
		next = nextRun.Unix()
	}
	enabled := 0
	if input.Enabled {
		enabled = 1
	}
	if _, err := h.db.ExecContext(request.Context(), `UPDATE library_schedules SET enabled = ?, next_run_at = ? WHERE id = ?`, enabled, next, item.ID); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]any{"id": item.ID, "enabled": input.Enabled, "next_run_at": next})
}

func (h *Handler) deleteLibrarySchedule(response http.ResponseWriter, request *http.Request) {
	result, err := h.db.ExecContext(request.Context(), `DELETE FROM library_schedules WHERE id = ?`, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		http.Error(response, "schedule not found", http.StatusNotFound)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

// libraryScheduleCalendar lists the runs of enabled schedules between from and from+days in server time.
func (h *Handler) libraryScheduleCalendar(response http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	loc := h.location()
	start := time.Now().In(loc)
	if raw := strings.TrimSpace(query.Get("from")); raw != "" {
		parsed, err := time.ParseInLocation(scheduleDateLayout, raw, loc)
		if err != nil {
			http.Error(response, "from muss JJJJ-MM-TT sein", http.StatusBadRequest)
			return
		}
		start = parsed
	}
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	days := 28
	if raw := strings.TrimSpace(query.Get("days")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxCalendarDays {
			http.Error(response, "days muss zwischen 1 und 366 liegen", http.StatusBadRequest)
			return
		}
		days = parsed
	}
	includeOnce := boolParamDefault(query.Get("once"))
	includeRecurring := boolParamDefault(query.Get("recurring"))
	end := start.AddDate(0, 0, days)

	rows, err := h.db.QueryContext(request.Context(), librarySchedulesSelect+` WHERE s.enabled = 1`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type calendarEntry struct {
		ScheduleID  string `json:"schedule_id"`
		Kind        string `json:"kind"`
		Recurrence  string `json:"recurrence"`
		RunbookName string `json:"runbook_name"`
		TargetName  string `json:"target_name"`
		At          int64  `json:"at"`
	}
	entries := []calendarEntry{}
	for rows.Next() {
		item, err := scanLibrarySchedule(rows)
		if err != nil {
			serverError(response, err)
			return
		}
		if (item.Kind == schedule.KindOnce && !includeOnce) || (item.Kind == schedule.KindRecurring && !includeRecurring) {
			continue
		}
		for _, at := range item.rule(loc).Occurrences(start, end, maxCalendarPerRule) {
			entries = append(entries, calendarEntry{ScheduleID: item.ID, Kind: item.Kind, Recurrence: item.Recurrence, RunbookName: item.RunbookName, TargetName: item.TargetName, At: at.Unix()})
		}
	}
	if err := rows.Err(); err != nil {
		serverError(response, err)
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].At < entries[j].At })
	jsonResponse(response, http.StatusOK, map[string]any{"timezone": loc.String(), "from": start.Unix(), "to": end.Unix(), "entries": entries})
}

// runDueSchedules queues a task for every enabled schedule whose run is due. A missed run is executed once, not once per missed slot.
func (h *Handler) runDueSchedules(now time.Time) {
	rows, err := h.db.Query(librarySchedulesSelect+` WHERE s.enabled = 1 AND s.next_run_at <= ? ORDER BY s.next_run_at`, now.Unix())
	if err != nil {
		slog.Error("schedule lookup failed", "error", err)
		return
	}
	due := []librarySchedule{}
	for rows.Next() {
		item, err := scanLibrarySchedule(rows)
		if err != nil {
			slog.Error("schedule scan failed", "error", err)
			continue
		}
		due = append(due, item)
	}
	_ = rows.Close()
	for _, item := range due {
		h.runSchedule(item, now)
	}
}

func (h *Handler) runSchedule(item librarySchedule, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rule := item.rule(h.location())
	export, err := h.libraryStore().ExportRunbook(ctx, item.RunbookName, item.RunbookVersion)
	if err != nil {
		h.finishSchedule(item, rule, now, "", err)
		return
	}
	if !h.targetExists(ctx, item.TargetType, item.TargetID) {
		h.finishSchedule(item, rule, now, "", errors.New("Ziel existiert nicht mehr"))
		return
	}
	taskID, _, err := h.createLibraryTask(ctx, export, item.TargetType, item.TargetID)
	h.finishSchedule(item, rule, now, taskID, err)
}

// finishSchedule stores the outcome of a due run and computes the next run. A failed one-time schedule is disabled.
func (h *Handler) finishSchedule(item librarySchedule, rule schedule.Rule, now time.Time, taskID string, runErr error) {
	message := ""
	if runErr != nil {
		message = runErr.Error()
		slog.Error("scheduled run failed", "schedule", item.ID, "runbook", item.RunbookName, "error", runErr)
	}
	next, ok := rule.Next(now)
	enabled := 1
	nextUnix := int64(0)
	if ok {
		nextUnix = next.Unix()
	}
	if item.Kind == schedule.KindOnce || !ok {
		enabled = 0
	}
	lastRun := item.LastRunAt
	if runErr == nil {
		lastRun = now.Unix()
	}
	if _, err := h.db.Exec(`UPDATE library_schedules SET enabled = ?, next_run_at = ?, last_run_at = ?, last_task_id = CASE WHEN ? = '' THEN last_task_id ELSE ? END, last_error = ? WHERE id = ?`, enabled, nextUnix, lastRun, taskID, taskID, message, item.ID); err != nil {
		slog.Error("schedule update failed", "schedule", item.ID, "error", err)
	}
}

func (h *Handler) startScheduler() {
	go func() {
		h.runDueSchedules(time.Now())
		ticker := time.NewTicker(schedulerInterval)
		defer ticker.Stop()
		for now := range ticker.C {
			h.runDueSchedules(now)
		}
	}()
}

func parseLocalTime(value string, loc *time.Location) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed, nil
	}
	return time.ParseInLocation(scheduleLocalLayout, trimmed, loc)
}

// location returns the configured server time zone, or the default when none is stored or the stored name is invalid.
func (h *Handler) location() *time.Location {
	var value string
	if err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'timezone'`).Scan(&value); err == nil {
		if loc, err := loadTimezone(value); err == nil {
			return loc
		}
	}
	loc, err := loadTimezone(defaultTimezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// loadTimezone resolves an IANA zone name. "Local" is rejected because it depends on the host.
func loadTimezone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errors.New("timezone is not available")
	}
	return time.LoadLocation(name)
}

func boolParamDefault(value string) bool {
	return value == "" || value == "1" || value == "true"
}
