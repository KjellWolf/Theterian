package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"thetherian/deploy"
	"thetherian/internal/i18n"
	"thetherian/internal/library"
	"thetherian/internal/modules"
	"thetherian/internal/notification"
	playbookpkg "thetherian/internal/playbook"
	"thetherian/internal/version"
)

var (
	secretFieldPattern = regexp.MustCompile(`(?i)^["']?(?:password|passwd|passphrase|pwd|token|secret|api[_-]?key|access[_-]?key|client[_-]?secret|private[_-]?key|credential|credentials|authorization)["']?$`)
	secretValuePattern = regexp.MustCompile(`(?i)(["']?(?:password|passwd|passphrase|pwd|token|secret|api[_-]?key|access[_-]?key|client[_-]?secret|private[_-]?key|credential|credentials|authorization)["']?\s*[=:]\s*)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^,;\r\n}\]]+)`)
	bearerValuePattern = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/-]+=*`)
)

func redactSecretText(value string) string {
	value = secretValuePattern.ReplaceAllStringFunc(value, func(match string) string {
		parts := secretValuePattern.FindStringSubmatch(match)
		secret := parts[2]
		if len(secret) >= 2 && (secret[0] == '"' || secret[0] == '\'') && secret[len(secret)-1] == secret[0] {
			return parts[1] + string(secret[0]) + "[REDACTED]" + string(secret[0])
		}
		return parts[1] + "[REDACTED]"
	})
	return bearerValuePattern.ReplaceAllString(value, "$1 [REDACTED]")
}

func redactSecretFields(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	redacted := make(map[string]any, len(value))
	for key, item := range value {
		if secretFieldPattern.MatchString(key) {
			redacted[key] = "[REDACTED]"
		} else {
			redacted[key] = redactSecretValue(item)
		}
	}
	return redacted
}

func redactSecretValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return redactSecretFields(typed)
	case []any:
		redacted := make([]any, len(typed))
		for index, item := range typed {
			redacted[index] = redactSecretValue(item)
		}
		return redacted
	case string:
		return redactSecretText(typed)
	default:
		return value
	}
}

type Handler struct {
	db              *sql.DB
	agentBinaryPath string
	serverAddress   string
	auditDir        string
	currentVersion  string
	dependencyMu    sync.RWMutex
	dependencyScan  dependencyScanState
	upgradeOrigin   string
	enrollmentPin   string
	enrollmentCA    []byte
	upgradeMu       sync.Mutex
	upgradeBinaries map[string][]byte
	dispatcher      *notification.Dispatcher
}

func New(database *sql.DB, agentBinaryPath, serverAddress, auditDir string, serverURL ...string) *Handler {
	handler := &Handler{db: database, agentBinaryPath: agentBinaryPath, serverAddress: serverAddress, auditDir: auditDir, currentVersion: ensureBuildVersion(database)}
	if len(serverURL) > 0 {
		handler.upgradeOrigin = serverURL[0]
	}
	handler.startDependencyScan()
	handler.startScheduler()
	handler.dispatcher = notification.NewDispatcher(database)
	handler.dispatcher.Start()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			handler.reapStaleTasks()
			handler.scanAgentConnectivity()
		}
	}()
	return handler
}

type agent struct {
	ID                     string   `json:"id"`
	DisplayName            string   `json:"display_name"`
	Hostname               string   `json:"hostname"`
	PrimaryIP              string   `json:"primary_ip"`
	AgentVersion           string   `json:"agent_version"`
	AgentRelease           string   `json:"agent_release"`
	AgentBuild             string   `json:"agent_build"`
	Status                 string   `json:"status"`
	CertificateFingerprint string   `json:"certificate_fingerprint"`
	LastSeenAt             *int64   `json:"last_seen_at"`
	CreatedAt              int64    `json:"created_at"`
	Offline                bool     `json:"offline"`
	Outdated               bool     `json:"outdated"`
	GroupIDs               []string `json:"group_ids"`
	Tags                   []string `json:"tags"`
}

type group struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	ParentID    *string  `json:"parent_id"`
	AgentIDs    []string `json:"agent_ids"`
}

type upgradeCommand struct {
	ID        string `json:"id"`
	ServerURL string `json:"server_url"`
	SHA256    string `json:"sha256"`
}

type taskCommand struct {
	ID           string            `json:"id"`
	RunID        string            `json:"run_id"`
	AgentID      string            `json:"agent_id"`
	Name         string            `json:"name"`
	Content      string            `json:"content"`
	Incompatible map[string]string `json:"incompatible,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Format       string            `json:"format,omitempty"`
}

type rebootCommand struct {
	TaskID string          `json:"task_id"`
	RunID  string          `json:"run_id"`
	Delay  int             `json:"post_reboot_delay"`
	Test   string          `json:"test_command,omitempty"`
	BootID string          `json:"boot_id,omitempty"`
	Task   *taskCommand    `json:"task,omitempty"`
	Resume json.RawMessage `json:"resume,omitempty"`
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/agents", h.listAgents)
	mux.HandleFunc("GET /api/tasks", h.listTasks)
	mux.HandleFunc("GET /api/tasks/{id}/runs", h.taskRuns)
	mux.HandleFunc("GET /api/tasks/{id}/recap", h.taskRecap)
	mux.HandleFunc("GET /api/tasks/{id}/logs", h.taskLogs)
	mux.HandleFunc("GET /api/tasks/{id}/report.pdf", h.taskReportPDF)
	mux.HandleFunc("POST /api/agents/{id}/approve", h.approveAgent)
	mux.HandleFunc("POST /api/agents/{id}/reject", h.rejectAgent)
	mux.HandleFunc("DELETE /api/agents/{id}", h.deleteAgent)
	mux.HandleFunc("GET /api/groups", h.listGroups)
	mux.HandleFunc("POST /api/groups", h.createGroup)
	mux.HandleFunc("DELETE /api/groups/{id}", h.deleteGroup)
	mux.HandleFunc("PUT /api/agents/{id}/groups", h.setAgentGroups)
	mux.HandleFunc("PUT /api/agents/{id}/tags", h.setAgentTags)
	mux.HandleFunc("GET /api/settings/server", h.getServerSettings)
	mux.HandleFunc("PUT /api/settings/server", h.updateServerSettings)
	h.registerNotifications(mux)
	h.registerGitHub(mux)
	h.registerMonitoring(mux)
	mux.HandleFunc("POST /api/setup", h.completeSetup)
	mux.HandleFunc("GET /api/dependencies", h.listDependencies)
	mux.HandleFunc("GET /api/deployment/install.sh", h.downloadInstallScript)
	mux.HandleFunc("GET /api/deployment/agent.conf", h.downloadAgentConfig)
	mux.HandleFunc("GET /api/deployment/agent", h.downloadAgentBinary)
	mux.HandleFunc("POST /api/upgrades", h.createUpgrade)
	mux.HandleFunc("GET /api/upgrades/current", h.currentUpgrade)
	mux.HandleFunc("GET /api/upgrades", h.listUpgrades)
	mux.HandleFunc("GET /api/upgrades/{upgradeID}", h.upgradeDetails)
	h.registerLibrary(mux)
}

func (h *Handler) listAgents(response http.ResponseWriter, _ *http.Request) {
	rows, err := h.db.Query(`SELECT id, display_name, hostname, primary_ip, agent_version, CASE WHEN EXISTS (SELECT 1 FROM agent_certificates c WHERE c.agent_id = agents.id AND c.fingerprint = agents.certificate_fingerprint AND c.revoked_at IS NOT NULL) THEN 'revoked' ELSE status END, certificate_fingerprint, last_seen_at, created_at, metadata_json FROM agents ORDER BY status, display_name`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	result := []agent{}
	for rows.Next() {
		var item agent
		var reportedVersion string
		var metadataJSON string
		if err := rows.Scan(&item.ID, &item.DisplayName, &item.Hostname, &item.PrimaryIP, &reportedVersion, &item.Status, &item.CertificateFingerprint, &item.LastSeenAt, &item.CreatedAt, &metadataJSON); err != nil {
			serverError(response, err)
			return
		}
		item.AgentVersion = reportedVersion
		item.Offline = item.Status != "rejected" && item.Status != "revoked" && (item.LastSeenAt == nil || *item.LastSeenAt < time.Now().Unix()-int64(h.agentTimeoutMinutes())*60)
		if item.Offline {
			item.Status = "offline"
		}
		item.Outdated = reportedVersion != version.Full()
		item.AgentRelease, item.AgentBuild = splitAgentVersion(reportedVersion)
		if publicVersion := h.publicBuildVersion(item.AgentBuild); publicVersion != "unbekannt" {
			item.AgentRelease = publicVersion
		}
		item.AgentVersion = item.AgentRelease
		item.AgentBuild = ""
		item.Tags = agentTags(metadataJSON)
		item.GroupIDs = h.agentGroupIDs(item.ID)
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

func (h *Handler) publicBuildVersion(buildID string) string {
	if buildID == "" {
		return "unbekannt"
	}
	var publicVersion string
	if err := h.db.QueryRow(`SELECT version FROM build_versions WHERE build_id = ?`, buildID).Scan(&publicVersion); err != nil {
		return "unbekannt"
	}
	return publicVersion
}

func ensureBuildVersion(database *sql.DB) string {
	var publicVersion string
	if database.QueryRow(`SELECT version FROM build_versions WHERE build_id = ?`, version.Build).Scan(&publicVersion) == nil {
		return publicVersion
	}
	publicVersion = version.Agent
	rows, err := database.Query(`SELECT version FROM build_versions`)
	if err == nil {
		defer rows.Close()
		major, minor, patch := parseVersion(version.Agent)
		for rows.Next() {
			var candidate string
			if rows.Scan(&candidate) == nil {
				candidateMajor, candidateMinor, candidatePatch := parseVersion(candidate)
				if candidateMajor > major || candidateMajor == major && (candidateMinor > minor || candidateMinor == minor && candidatePatch >= patch) {
					patch = candidatePatch + 1
					publicVersion = fmt.Sprintf("%d.%d.%d", major, minor, patch)
				}
			}
		}
	}
	if _, err := database.Exec(`INSERT INTO build_versions (build_id, version) VALUES (?, ?)`, version.Build, publicVersion); err != nil {
		_ = database.QueryRow(`SELECT version FROM build_versions WHERE build_id = ?`, version.Build).Scan(&publicVersion)
	}
	return publicVersion
}

func parseVersion(value string) (int, int, int) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return 0, 0, 0
	}
	major, _ := strconv.Atoi(parts[0])
	minor, _ := strconv.Atoi(parts[1])
	patch, _ := strconv.Atoi(parts[2])
	return major, minor, patch
}

func agentTags(metadataJSON string) []string {
	var metadata struct {
		Tags []string `json:"tags"`
	}
	if json.Unmarshal([]byte(metadataJSON), &metadata) != nil || metadata.Tags == nil {
		return []string{}
	}
	return metadata.Tags
}

func splitAgentVersion(value string) (string, string) {
	release, build, found := strings.Cut(value, "+")
	if !found {
		return value, ""
	}
	return release, build
}

func (h *Handler) createTaskRuns(tx *sql.Tx, taskID, targetType, targetID string, plays []playbookpkg.Play) error {
	agentIDs := []string{}
	if targetType == "agent" {
		agentIDs = append(agentIDs, targetID)
	} else {
		rows, err := tx.Query(`SELECT ag.agent_id FROM agent_groups ag JOIN agents a ON a.id = ag.agent_id WHERE ag.group_id = ? AND a.status IN ('approved', 'active', 'offline') AND NOT EXISTS (SELECT 1 FROM agent_certificates c WHERE c.agent_id = a.id AND c.fingerprint = a.certificate_fingerprint AND c.revoked_at IS NOT NULL) ORDER BY ag.agent_id`, targetID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var agentID string
			if err := rows.Scan(&agentID); err != nil {
				rows.Close()
				return err
			}
			agentIDs = append(agentIDs, agentID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	if len(agentIDs) == 0 {
		return fmt.Errorf("Gruppe ohne Agents")
	}
	specs := []string{}
	if len(plays) > 0 {
		specs = plays[0].Serial
	}
	batchSizes := playbookpkg.SerialBatchSizes(len(agentIDs), specs)
	batch := 1
	index := 0
	for _, size := range batchSizes {
		for offset := 0; offset < size; offset++ {
			runID := newID()
			if _, err := tx.Exec(`INSERT INTO task_runs (id, task_id, agent_id, status, batch_no) VALUES (?, ?, ?, 'assigned', ?)`, runID, taskID, agentIDs[index], batch); err != nil {
				return err
			}
			if err := enqueueAgentOperation(tx, agentIDs[index], "task", runID, "", "queued"); err != nil {
				return err
			}
			index++
		}
		batch++
	}
	return nil
}

func enqueueAgentOperation(tx *sql.Tx, agentID, kind, taskRunID, upgradeAgentID, status string) error {
	if _, err := tx.Exec(`UPDATE agents SET updated_at = updated_at WHERE id = ?`, agentID); err != nil {
		return err
	}
	var sequence int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sequence_no), 0) + 1 FROM agent_operations WHERE agent_id = ?`, agentID).Scan(&sequence); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO agent_operations (id, agent_id, kind, task_run_id, upgrade_agent_id, status, sequence_no) VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?)`, newID(), agentID, kind, taskRunID, upgradeAgentID, status, sequence)
	return err
}

func (h *Handler) listTasks(response http.ResponseWriter, _ *http.Request) {
	h.reapStaleTasks()
	rows, err := h.db.Query(`SELECT t.id, p.name, t.status, t.target_type, t.target_id, t.created_at, COALESCE(MAX(CASE WHEN tr.started_at IS NOT NULL THEN tr.started_at ELSE tr.finished_at END), 0), COALESCE(MAX(tr.finished_at), 0), COALESCE((SELECT tr2.status FROM task_runs tr2 WHERE tr2.task_id = t.id ORDER BY COALESCE(tr2.finished_at, tr2.started_at, 0) DESC LIMIT 1), ''), COALESCE(CASE WHEN t.target_type = 'agent' THEN (SELECT COALESCE(NULLIF(a.display_name, ''), a.hostname) FROM agents a WHERE a.id = t.target_id) ELSE (SELECT g.name FROM groups g WHERE g.id = t.target_id) END, t.target_id), COALESCE((SELECT group_concat(name, ?) FROM (SELECT DISTINCT COALESCE(NULLIF(a.display_name, ''), a.hostname) AS name FROM task_runs r JOIN agents a ON a.id = r.agent_id WHERE r.task_id = t.id) task_names), ''), COALESCE((SELECT group_concat(name, ?) FROM (SELECT DISTINCT COALESCE(NULLIF(a.display_name, ''), a.hostname) AS name FROM agent_groups ag JOIN agents a ON a.id = ag.agent_id WHERE t.target_type = 'group' AND ag.group_id = t.target_id) group_names), ''), COALESCE((SELECT l.message FROM task_logs l JOIN task_runs r ON r.id = l.task_run_id WHERE r.task_id = t.id AND l.level = 'error' ORDER BY l.id DESC LIMIT 1), '') FROM tasks t JOIN plays p ON p.id = t.play_id LEFT JOIN task_runs tr ON tr.task_id = t.id GROUP BY t.id, p.name ORDER BY t.created_at DESC LIMIT 50`, "\x1f", "\x1f")
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type task struct {
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		Status        string   `json:"status"`
		TargetType    string   `json:"target_type"`
		TargetID      string   `json:"target_id"`
		CreatedAt     int64    `json:"created_at"`
		LastRunAt     int64    `json:"last_run_at"`
		FinishedAt    int64    `json:"finished_at"`
		LastRunStatus string   `json:"last_run_status"`
		TargetName    string   `json:"target_name"`
		Agents        []string `json:"agents"`
		FailureReason string   `json:"failure_reason"`
	}
	result := []task{}
	for rows.Next() {
		var item task
		var agentNames, memberNames string
		if err := rows.Scan(&item.ID, &item.Name, &item.Status, &item.TargetType, &item.TargetID, &item.CreatedAt, &item.LastRunAt, &item.FinishedAt, &item.LastRunStatus, &item.TargetName, &agentNames, &memberNames, &item.FailureReason); err != nil {
			serverError(response, err)
			return
		}
		item.Agents = splitNames(agentNames)
		if len(item.Agents) == 0 {
			item.Agents = splitNames(memberNames)
		}
		if item.Status == "failed" && item.FailureReason == "" {
			item.FailureReason = "Kein Fehlergrund vom Agent gemeldet"
		}
		item.FailureReason = redactSecretText(item.FailureReason)
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

// splitNames splits the unit-separator joined names returned by listTasks.
func splitNames(joined string) []string {
	names := []string{}
	if joined != "" {
		names = strings.Split(joined, "\x1f")
	}
	return names
}

func (h *Handler) taskLogs(response http.ResponseWriter, request *http.Request) {
	h.reapStaleTasks()
	query := `SELECT l.sequence_no, l.stream, l.level, l.message, l.created_at, l.task_run_id FROM task_logs l JOIN task_runs tr ON tr.id = l.task_run_id WHERE tr.task_id = ?`
	args := []any{request.PathValue("id")}
	if runID := request.URL.Query().Get("run_id"); runID != "" {
		query += ` AND tr.id = ?`
		args = append(args, runID)
	}
	query += ` ORDER BY l.created_at, l.sequence_no`
	rows, err := h.db.Query(query, args...)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type logEntry struct {
		Sequence  int    `json:"sequence"`
		Stream    string `json:"stream"`
		Level     string `json:"level"`
		Message   string `json:"message"`
		CreatedAt int64  `json:"created_at"`
		RunID     string `json:"run_id"`
	}
	result := []logEntry{}
	for rows.Next() {
		var item logEntry
		if err := rows.Scan(&item.Sequence, &item.Stream, &item.Level, &item.Message, &item.CreatedAt, &item.RunID); err != nil {
			serverError(response, err)
			return
		}
		item.Message = redactSecretText(item.Message)
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

func (h *Handler) taskRuns(response http.ResponseWriter, request *http.Request) {
	h.reapStaleTasks()
	rows, err := h.db.Query(`SELECT r.id, r.agent_id, COALESCE(NULLIF(a.display_name, ''), a.hostname), r.status, r.batch_no, COALESCE(r.started_at, 0), COALESCE(r.finished_at, 0), CASE WHEN a.status = 'offline' OR COALESCE(a.last_seen_at, 0) < unixepoch() - ? THEN 1 ELSE 0 END, COALESCE(op.status, ''), COALESCE(op.ready_at, 0) FROM task_runs r JOIN agents a ON a.id = r.agent_id LEFT JOIN agent_operations op ON op.task_run_id = r.id AND op.kind = 'task' AND op.status = 'grace' WHERE r.task_id = ? ORDER BY r.batch_no, a.display_name`, h.agentTimeoutMinutes()*60, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type run struct {
		ID         string `json:"run_id"`
		AgentID    string `json:"agent_id"`
		AgentName  string `json:"agent_name"`
		Status     string `json:"status"`
		Batch      int    `json:"batch_no"`
		StartedAt  int64  `json:"started_at"`
		Finished   int64  `json:"finished_at"`
		Offline    bool   `json:"offline"`
		Waiting    bool   `json:"waiting"`
		WaitReason string `json:"wait_reason,omitempty"`
		ReadyAt    int64  `json:"ready_at,omitempty"`
	}
	result := []run{}
	for rows.Next() {
		var item run
		var offline int
		var operationStatus string
		if err := rows.Scan(&item.ID, &item.AgentID, &item.AgentName, &item.Status, &item.Batch, &item.StartedAt, &item.Finished, &offline, &operationStatus, &item.ReadyAt); err != nil {
			serverError(response, err)
			return
		}
		item.Offline = offline == 1
		item.Waiting = operationStatus == "grace"
		if item.Waiting {
			item.WaitReason = "Wartet auf Reconnect nach Reboot"
			item.Status = "waiting"
		}
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

func (h *Handler) taskRecap(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.Query(`SELECT r.id, COALESCE(NULLIF(a.display_name, ''), a.hostname), COALESCE(l.context_json, '{}'), COALESCE(l.level, ''), r.status, COALESCE(op.status, ''), COALESCE(l.created_at, 0), p.content_yaml FROM task_runs r JOIN agents a ON a.id = r.agent_id JOIN tasks t ON t.id = r.task_id JOIN plays p ON p.id = t.play_id LEFT JOIN task_logs l ON l.task_run_id = r.id AND json_extract(l.context_json, '$.task') IS NOT NULL LEFT JOIN agent_operations op ON op.task_run_id = r.id AND op.kind = 'task' AND op.status = 'grace' WHERE r.task_id = ? ORDER BY a.display_name, l.created_at, l.sequence_no`, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type recapEntry struct {
		RunID     string `json:"run_id"`
		AgentName string `json:"agent_name"`
		TaskName  string `json:"task_name"`
		Status    string `json:"status"`
		CreatedAt int64  `json:"created_at"`
	}
	result := []recapEntry{}
	for rows.Next() {
		var item recapEntry
		var contextJSON, runStatus, operationStatus, level, content string
		if err := rows.Scan(&item.RunID, &item.AgentName, &contextJSON, &level, &runStatus, &operationStatus, &item.CreatedAt, &content); err != nil {
			serverError(response, err)
			return
		}
		var context struct {
			Task   string `json:"task"`
			Status string `json:"status"`
		}
		if json.Unmarshal([]byte(contextJSON), &context) != nil {
			context = struct {
				Task   string `json:"task"`
				Status string `json:"status"`
			}{}
		}
		item.TaskName = redactSecretText(context.Task)
		item.Status = redactSecretText(context.Status)
		if item.Status == "" {
			item.Status = runStatus
		}
		if operationStatus == "grace" && context.Status == "waiting" {
			item.Status = "waiting"
		}
		if item.TaskName == "" {
			item.TaskName = firstPlaybookTaskName(content)
			if item.TaskName == "" {
				item.TaskName = "Playbook wird vorbereitet"
			}
		}
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

func firstPlaybookTaskName(content string) string {
	plans, err := playbookpkg.Parse(content)
	if err != nil {
		return ""
	}
	for _, plan := range plans {
		if name := firstTaskName(plan.Tasks); name != "" {
			return name
		}
	}
	return ""
}

func firstTaskName(tasks []playbookpkg.Task) string {
	for _, task := range tasks {
		if task.Name != "" {
			return task.Name
		}
		if name := firstTaskName(task.Block); name != "" {
			return name
		}
	}
	return ""
}

func (h *Handler) appendTaskLog(response http.ResponseWriter, request *http.Request) {
	h.reapStaleTasks()
	var input struct {
		RunID   string         `json:"run_id"`
		Stream  string         `json:"stream"`
		Level   string         `json:"level"`
		Message string         `json:"message"`
		Context map[string]any `json:"context"`
	}
	if !decode(request, &input) || input.RunID == "" || input.Message == "" {
		http.Error(response, "run_id and message are required", http.StatusBadRequest)
		return
	}
	if input.Stream == "" {
		input.Stream = "system"
	}
	if input.Level == "" {
		input.Level = "info"
	}
	input.Message = redactSecretText(input.Message)
	input.Context = redactSecretFields(input.Context)
	contextJSON, _ := json.Marshal(input.Context)
	if input.Context == nil {
		contextJSON = []byte(`{}`)
	}
	if input.Stream != "stdout" && input.Stream != "stderr" && input.Stream != "system" {
		http.Error(response, "invalid stream", http.StatusBadRequest)
		return
	}
	tx, err := h.db.Begin()
	if err != nil {
		serverError(response, err)
		return
	}
	var sequence int
	err = tx.QueryRow(`SELECT COALESCE(MAX(l.sequence_no), 0) + 1 FROM task_runs r LEFT JOIN task_logs l ON l.task_run_id = r.id WHERE r.id = ? AND r.task_id = ?`, input.RunID, request.PathValue("id")).Scan(&sequence)
	if err == nil {
		var runCount int
		err = tx.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE id = ? AND task_id = ?`, input.RunID, request.PathValue("id")).Scan(&runCount)
		if runCount != 1 {
			err = fmt.Errorf("task run not found")
		}
	}
	if err == nil {
		_, err = tx.Exec(`INSERT INTO task_logs (task_run_id, sequence_no, stream, level, message, context_json) VALUES (?, ?, ?, ?, ?, ?)`, input.RunID, sequence, input.Stream, input.Level, input.Message, string(contextJSON))
	}
	if err != nil {
		_ = tx.Rollback()
		serverError(response, err)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	if err := h.writeAuditLog(request.PathValue("id"), sequence, input.Stream, input.Level, input.Message); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusCreated, map[string]int{"sequence": sequence})
}

func (h *Handler) writeAuditLog(taskID string, sequence int, stream, level, message string) error {
	if err := os.MkdirAll(h.auditDir, 0o750); err != nil {
		return err
	}
	path := filepath.Join(h.auditDir, taskID+".log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = fmt.Fprintf(file, "%d\t%s\t%s\t%s\n", sequence, stream, level, strings.ReplaceAll(message, "\n", "\\n"))
	return err
}

func (h *Handler) finishTask(response http.ResponseWriter, request *http.Request) {
	var input struct {
		RunID   string                                    `json:"run_id"`
		Success bool                                      `json:"success"`
		Error   string                                    `json:"error"`
		Logs    []struct{ Stream, Level, Message string } `json:"logs"`
	}
	if !decode(request, &input) || input.RunID == "" {
		http.Error(response, "run_id is required", http.StatusBadRequest)
		return
	}
	input.Error = redactSecretText(input.Error)
	var operationStatus string
	if err := h.db.QueryRow(`SELECT status FROM agent_operations WHERE task_run_id = ?`, input.RunID).Scan(&operationStatus); err == nil && operationStatus == "grace" {
		// Der Agent meldet das Ergebnis vor dem Neustart. Es wird zwischengespeichert und nach dem Reconnect in finishReboot abgeschlossen.
		pendingJSON, _ := json.Marshal(map[string]any{"success": input.Success, "error": input.Error, "pending": true})
		if _, err := h.db.Exec(`UPDATE task_runs SET result_json = ? WHERE id = ? AND status = 'running'`, string(pendingJSON), input.RunID); err != nil {
			serverError(response, err)
			return
		}
		jsonResponse(response, http.StatusAccepted, map[string]string{"status": "pending_reboot"})
		return
	}
	status := "succeeded"
	if !input.Success {
		status = "failed"
	}
	tx, err := h.db.Begin()
	if err != nil {
		serverError(response, err)
		return
	}
	errorSequence := 0
	if input.Error != "" {
		var sequence int
		var existing int
		if err = tx.QueryRow(`SELECT COUNT(*) FROM task_logs WHERE task_run_id = ? AND stream = 'stderr' AND level = 'error' AND message IN (?, ?)`, input.RunID, input.Error, "Task fehlgeschlagen: "+input.Error).Scan(&existing); err == nil && existing == 0 {
			if err = tx.QueryRow(`SELECT COALESCE(MAX(l.sequence_no), 0) + 1 FROM task_runs r LEFT JOIN task_logs l ON l.task_run_id = r.id WHERE r.id = ?`, input.RunID).Scan(&sequence); err == nil {
				_, err = tx.Exec(`INSERT INTO task_logs (task_run_id, sequence_no, stream, level, message) VALUES (?, ?, 'stderr', 'error', ?)`, input.RunID, sequence, input.Error)
			}
		}
		if err != nil {
			_ = tx.Rollback()
			serverError(response, err)
			return
		}
		errorSequence = sequence
	}
	resultJSON, _ := json.Marshal(map[string]any{"success": input.Success, "error": input.Error})
	_, err = tx.Exec(`UPDATE task_runs SET status = ?, finished_at = unixepoch(), result_json = ? WHERE id = ?`, status, string(resultJSON), input.RunID)
	if err == nil {
		_, err = tx.Exec(`UPDATE agent_operations SET status = ?, finished_at = unixepoch() WHERE task_run_id = ? AND status = 'running'`, status, input.RunID)
	}
	var taskID string
	if err == nil {
		err = tx.QueryRow(`SELECT task_id FROM task_runs WHERE id = ?`, input.RunID).Scan(&taskID)
	}
	if err == nil {
		err = h.refreshTaskStatus(tx, taskID)
	}
	if err != nil {
		_ = tx.Rollback()
		serverError(response, err)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	if input.Error != "" && errorSequence > 0 {
		if err := h.writeAuditLog(request.PathValue("id"), errorSequence, "stderr", "error", input.Error); err != nil {
			serverError(response, err)
			return
		}
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": status})
}

func (h *Handler) refreshTaskStatus(tx *sql.Tx, taskID string) error {
	var previousStatus string
	if err := tx.QueryRow(`SELECT status FROM tasks WHERE id = ?`, taskID).Scan(&previousStatus); err != nil {
		return err
	}
	var total, active, failed int
	if err := tx.QueryRow(`SELECT COUNT(*), SUM(CASE WHEN status IN ('assigned', 'running') THEN 1 ELSE 0 END), SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END) FROM task_runs WHERE task_id = ?`, taskID).Scan(&total, &active, &failed); err != nil {
		return err
	}
	if failed > 0 {
		message := `{"success":false,"error":"Abgebrochen: ein anderer Agent-Run ist fehlgeschlagen"}`
		if _, err := tx.Exec(`UPDATE task_runs SET status = 'failed', finished_at = unixepoch(), result_json = ? WHERE task_id = ? AND status = 'assigned'`, message, taskID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE task_run_id IN (SELECT id FROM task_runs WHERE task_id = ? AND status = 'failed') AND status = 'queued'`, taskID); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT COUNT(*), SUM(CASE WHEN status IN ('assigned', 'running') THEN 1 ELSE 0 END), SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END) FROM task_runs WHERE task_id = ?`, taskID).Scan(&total, &active, &failed); err != nil {
			return err
		}
	}
	status := "running"
	finished := any(nil)
	if total > 0 && active == 0 {
		if failed > 0 {
			status = "failed"
		} else {
			status = "succeeded"
		}
		finished = time.Now().Unix()
	}
	_, err := tx.Exec(`UPDATE tasks SET status = ?, started_at = COALESCE(started_at, (SELECT MIN(started_at) FROM task_runs WHERE task_id = ?)), finished_at = ? WHERE id = ?`, status, taskID, finished, taskID)
	if err != nil {
		return err
	}
	if finished != nil && previousStatus != status {
		var runbookName string
		var startedAt int64
		if err := tx.QueryRow(`SELECT p.name, COALESCE(t.started_at, 0) FROM tasks t JOIN plays p ON p.id = t.play_id WHERE t.id = ?`, taskID).Scan(&runbookName, &startedAt); err != nil {
			return err
		}
		type notificationVM struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Error  string `json:"error,omitempty"`
		}
		vms := []notificationVM{}
		runRows, err := tx.Query(`SELECT a.hostname, r.status, r.result_json FROM task_runs r JOIN agents a ON a.id = r.agent_id WHERE r.task_id = ? ORDER BY a.hostname`, taskID)
		if err != nil {
			return err
		}
		for runRows.Next() {
			var vm notificationVM
			var resultJSON sql.NullString
			if err := runRows.Scan(&vm.Name, &vm.Status, &resultJSON); err != nil {
				runRows.Close()
				return err
			}
			if resultJSON.Valid {
				var result struct {
					Error string `json:"error"`
				}
				if json.Unmarshal([]byte(resultJSON.String), &result) == nil {
					vm.Error = redactSecretText(result.Error)
				}
			}
			vms = append(vms, vm)
		}
		if err := runRows.Err(); err != nil {
			runRows.Close()
			return err
		}
		runRows.Close()
		if err := notification.Enqueue(tx, notification.Event{
			Key:           "task:" + taskID + ":" + status,
			Kind:          map[string]string{"succeeded": notification.TaskSucceeded, "failed": notification.TaskFailed}[status],
			AggregateType: "task",
			AggregateID:   taskID,
			Payload: map[string]any{
				"task_id":    taskID,
				"runbook":    runbookName,
				"started_at": startedAt,
				"status":     status,
				"vms":        vms,
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) taskReportPDF(response http.ResponseWriter, request *http.Request) {
	taskID := request.PathValue("id")
	var taskExists int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE id = ?`, taskID).Scan(&taskExists); err != nil {
		serverError(response, err)
		return
	}
	if taskExists != 1 {
		http.NotFound(response, request)
		return
	}
	rows, err := h.db.Query(`SELECT p.name, COALESCE(t.started_at, t.created_at), t.finished_at, COALESCE(NULLIF(a.display_name, ''), a.hostname), l.created_at, l.stream, l.level, l.message FROM task_logs l JOIN task_runs r ON r.id = l.task_run_id JOIN tasks t ON t.id = r.task_id JOIN plays p ON p.id = t.play_id JOIN agents a ON a.id = r.agent_id WHERE r.task_id = ? ORDER BY a.display_name, l.created_at, l.sequence_no`, taskID)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	var playName string
	var startedAt, finishedAt sql.NullInt64
	if err := h.db.QueryRow(`SELECT p.name, COALESCE(t.started_at, t.created_at), t.finished_at FROM tasks t JOIN plays p ON p.id = t.play_id WHERE t.id = ?`, taskID).Scan(&playName, &startedAt, &finishedAt); err != nil {
		serverError(response, err)
		return
	}
	lines := []string{"Playbook " + playName + " Run Result", "Started: " + formatPDFTime(startedAt), "Finished: " + formatPDFTime(finishedAt), ""}
	lastAgent := ""
	for rows.Next() {
		var created int64
		var agentName string
		var rowPlayName string
		var rowStarted, rowFinished sql.NullInt64
		var stream, level, message string
		if err := rows.Scan(&rowPlayName, &rowStarted, &rowFinished, &agentName, &created, &stream, &level, &message); err != nil {
			serverError(response, err)
			return
		}
		message = redactSecretText(message)
		if agentName != lastAgent {
			lines = append(lines, "Agent: "+agentName, "")
			lastAgent = agentName
		}
		lines = append(lines, fmt.Sprintf("%s [%s/%s] %s", time.Unix(created, 0).UTC().Format(time.RFC3339), stream, level, message))
	}
	pdf := simplePDF(lines)
	reportID := newID()
	path := filepath.Join(h.auditDir, reportID+".pdf")
	_ = os.MkdirAll(h.auditDir, 0o750)
	if err := os.WriteFile(path, pdf, 0o640); err != nil {
		path = ""
	}
	_, _ = h.db.Exec(`INSERT INTO pdf_reports (id, task_id, play_name_snapshot, file_path, file_size, sha256) SELECT ?, t.id, p.name, ?, ?, ? FROM tasks t JOIN plays p ON p.id = t.play_id WHERE t.id = ?`, reportID, path, len(pdf), fmt.Sprintf("%x", sha256.Sum256(pdf)), taskID)
	response.Header().Set("Content-Type", "application/pdf")
	response.Header().Set("Content-Disposition", `attachment; filename="thetherian-`+taskID+`.pdf"`)
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write(pdf)
}

func formatPDFTime(value sql.NullInt64) string {
	if !value.Valid || value.Int64 == 0 {
		return "unknown"
	}
	return time.Unix(value.Int64, 0).UTC().Format(time.RFC3339)
}

func simplePDF(lines []string) []byte {
	wrapped := make([]string, 0, len(lines))
	for _, line := range lines {
		for _, paragraph := range strings.Split(strings.ReplaceAll(line, "\r\n", "\n"), "\n") {
			wrapped = append(wrapped, pdfWrapLine(paragraph, 90)...)
		}
	}
	const linesPerPage = 52
	pageCount := (len(wrapped) + linesPerPage - 1) / linesPerPage
	if pageCount == 0 {
		pageCount = 1
	}
	fontObject := 3 + pageCount*2
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>"}
	kids := make([]string, 0, pageCount)
	for page := 0; page < pageCount; page++ {
		pageObject := 3 + page*2
		contentObject := pageObject + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObject))
		start := page * linesPerPage
		end := start + linesPerPage
		if end > len(wrapped) {
			end = len(wrapped)
		}
		content := "BT /F1 9 Tf 40 800 Td "
		for _, line := range wrapped[start:end] {
			content += "(" + pdfEscape(line) + ") Tj 0 -14 Td "
		}
		content += "ET"
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>", fontObject, contentObject),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		)
	}
	objects = append([]string{objects[0], fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pageCount)}, objects[1:]...)
	objects = append(objects, "<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>")
	result := []byte("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := []int{0}
	for index, object := range objects {
		offsets = append(offsets, len(result))
		result = append(result, []byte(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", index+1, object))...)
	}
	xref := len(result)
	result = append(result, []byte(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objects)+1))...)
	for _, offset := range offsets[1:] {
		result = append(result, []byte(fmt.Sprintf("%010d 00000 n \n", offset))...)
	}
	result = append(result, []byte(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref))...)
	return result
}

func pdfEscape(value string) string {
	value = pdfText(value)
	return strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`, "\n", " ", "\r", " ").Replace(value)
}

func pdfText(value string) string {
	return strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue", "ß", "ss", "\t", "    ").Replace(value)
}

func pdfWrapLine(line string, width int) []string {
	if width < 1 {
		return []string{pdfText(strings.ReplaceAll(strings.ReplaceAll(line, "\n", " "), "\r", " "))}
	}
	line = pdfText(strings.ReplaceAll(strings.ReplaceAll(line, "\n", " "), "\r", " "))
	if line == "" {
		return []string{""}
	}
	result := []string{}
	runes := []rune(line)
	for len(runes) > width {
		cut := width
		for index := width; index > 0; index-- {
			if runes[index] == ' ' {
				cut = index
				break
			}
		}
		result = append(result, string(runes[:cut]))
		runes = []rune(strings.TrimLeft(string(runes[cut:]), " "))
	}
	result = append(result, string(runes))
	return result
}

func (h *Handler) createAgent(response http.ResponseWriter, request *http.Request) {
	identity, ok := request.Context().Value(agentIdentityKey{}).(agentIdentity)
	if !ok {
		http.Error(response, "agent authentication required", http.StatusUnauthorized)
		return
	}
	var input struct {
		DisplayName    string   `json:"display_name"`
		Hostname       string   `json:"hostname"`
		PrimaryIP      string   `json:"primary_ip"`
		AgentVersion   string   `json:"agent_version"`
		OSFamily       string   `json:"os_family"`
		OSDistribution string   `json:"os_distribution"`
		OSVersion      string   `json:"os_version"`
		Tags           []string `json:"tags"`
	}
	if !decode(request, &input) || input.Hostname == "" {
		http.Error(response, "hostname is required", http.StatusBadRequest)
		return
	}
	if input.DisplayName == "" {
		input.DisplayName = input.Hostname
	}
	metadata := "{}"
	if input.OSFamily != "" || len(input.Tags) > 0 {
		encoded, _ := json.Marshal(map[string]any{"os_family": input.OSFamily, "os_distribution": input.OSDistribution, "os_version": input.OSVersion, "tags": input.Tags})
		metadata = string(encoded)
	}
	if len(input.Tags) == 0 {
		var existingMetadata string
		if h.db.QueryRow(`SELECT metadata_json FROM agents WHERE id = ?`, identity.id).Scan(&existingMetadata) == nil {
			var existing struct {
				Tags []string `json:"tags"`
			}
			if json.Unmarshal([]byte(existingMetadata), &existing) == nil && len(existing.Tags) > 0 {
				metadata = existingMetadata
			}
		}
	}
	_, err := h.db.Exec(`UPDATE agents SET display_name = ?, hostname = ?, primary_ip = ?, agent_version = ?, certificate_fingerprint = ?, metadata_json = CASE WHEN ? = '{}' THEN metadata_json ELSE ? END, last_seen_at = unixepoch(), updated_at = unixepoch() WHERE id = ?`, input.DisplayName, input.Hostname, input.PrimaryIP, input.AgentVersion, identity.fingerprint, metadata, metadata, identity.id)
	if err != nil {
		http.Error(response, "agent could not be registered", http.StatusConflict)
		return
	}
	result := map[string]any{"id": identity.id, "status": identity.status}
	if identity.status == "pending" {
		jsonResponse(response, http.StatusOK, result)
		return
	}
	h.completeUpgradeReconnect(identity.id, input.AgentVersion)
	if command := h.pendingReboot(identity.id); command != nil {
		result["reboot"] = command
	} else if command := h.claimUpgrade(identity.id); command != nil {
		result["upgrade"] = command
	} else if command := h.claimTask(identity.id); command != nil {
		result["task"] = command
	}
	jsonResponse(response, http.StatusOK, result)
}

func (h *Handler) pendingReboot(agentID string) *rebootCommand {
	var command rebootCommand
	var parametersJSON string
	if err := h.db.QueryRow(`SELECT t.id, r.id, op.parameters_json FROM agent_operations op JOIN task_runs r ON r.id = op.task_run_id JOIN tasks t ON t.id = r.task_id WHERE op.agent_id = ? AND op.kind = 'task' AND op.status = 'grace' AND (op.ready_at IS NULL OR op.ready_at <= unixepoch()) AND (op.reconnect_deadline IS NULL OR op.reconnect_deadline > unixepoch()) ORDER BY op.sequence_no LIMIT 1`, agentID).Scan(&command.TaskID, &command.RunID, &parametersJSON); err != nil {
		return nil
	}
	var parameters struct {
		Delay  int             `json:"post_reboot_delay"`
		Test   string          `json:"test_command"`
		BootID string          `json:"boot_id"`
		Resume json.RawMessage `json:"resume"`
	}
	if json.Unmarshal([]byte(parametersJSON), &parameters) == nil {
		command.Delay = parameters.Delay
		command.Test = parameters.Test
		command.BootID = parameters.BootID
		if hasResume(parameters.Resume) {
			// Der Agent setzt den Run nach dem Reboot fort; dafür braucht er den Task und das Journal.
			command.Resume = parameters.Resume
			command.Task = h.taskCommandForRun(agentID, command.RunID)
		}
	}
	return &command
}

// hasResume reports whether a reboot carries a replay journal.
func hasResume(resume json.RawMessage) bool {
	return len(resume) > 0 && string(resume) != "null"
}

// taskCommandForRun rebuilds the command of a run that is already running, so the agent can continue it.
func (h *Handler) taskCommandForRun(agentID, runID string) *taskCommand {
	var command taskCommand
	var metadataJSON string
	var runbook bool
	if err := h.db.QueryRow(`SELECT t.id, r.id, a.id, p.name, COALESCE(t.content_yaml, p.content_yaml), COALESCE(a.metadata_json, '{}'), EXISTS (SELECT 1 FROM library_runbooks lr WHERE lr.play_id = p.id) FROM task_runs r JOIN tasks t ON t.id = r.task_id JOIN plays p ON p.id = t.play_id JOIN agents a ON a.id = r.agent_id WHERE r.id = ? AND r.agent_id = ?`, runID, agentID).Scan(&command.ID, &command.RunID, &command.AgentID, &command.Name, &command.Content, &metadataJSON, &runbook); err != nil {
		return nil
	}
	var metadata struct {
		Tags []string `json:"tags"`
	}
	_ = json.Unmarshal([]byte(metadataJSON), &metadata)
	command.Tags = metadata.Tags
	if runbook {
		command.Format = library.FormatRunbook
	} else {
		command.Incompatible = h.incompatibleModules(agentID, command.Content)
	}
	return &command
}

func (h *Handler) startReboot(response http.ResponseWriter, request *http.Request) {
	var input struct {
		RunID           string          `json:"run_id"`
		AgentID         string          `json:"agent_id"`
		RebootTimeout   int             `json:"reboot_timeout"`
		PostRebootDelay int             `json:"post_reboot_delay"`
		TestCommand     string          `json:"test_command"`
		BootID          string          `json:"boot_id"`
		Resume          json.RawMessage `json:"resume"`
	}
	if !decode(request, &input) || input.RunID == "" {
		http.Error(response, "run_id is required", http.StatusBadRequest)
		return
	}
	identity, ok := request.Context().Value(agentIdentityKey{}).(agentIdentity)
	if !ok {
		http.Error(response, "agent authentication required", http.StatusUnauthorized)
		return
	}
	input.AgentID = identity.id
	if input.RebootTimeout < 1 {
		input.RebootTimeout = 600
	}
	if input.PostRebootDelay < 0 {
		input.PostRebootDelay = 0
	}
	parameterValues := map[string]any{"post_reboot_delay": input.PostRebootDelay, "test_command": input.TestCommand, "boot_id": input.BootID}
	if hasResume(input.Resume) {
		parameterValues["resume"] = input.Resume
	}
	parameters, _ := json.Marshal(parameterValues)
	var operationStatus string
	if err := h.db.QueryRow(`SELECT status FROM agent_operations WHERE task_run_id = ? AND agent_id = ?`, input.RunID, input.AgentID).Scan(&operationStatus); err == nil && operationStatus == "grace" {
		jsonResponse(response, http.StatusOK, map[string]string{"status": "rebooting"})
		return
	}
	result, err := h.db.Exec(`UPDATE agent_operations SET status = 'grace', reconnect_deadline = unixepoch() + ?, ready_at = unixepoch() + ?, parameters_json = ? WHERE task_run_id = ? AND agent_id = ? AND status = 'running'`, input.RebootTimeout, input.PostRebootDelay, string(parameters), input.RunID, input.AgentID)
	if err != nil {
		serverError(response, err)
		return
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		http.Error(response, "active reboot run not found", http.StatusConflict)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": "rebooting"})
}

func (h *Handler) finishReboot(response http.ResponseWriter, request *http.Request) {
	var input struct {
		RunID   string `json:"run_id"`
		AgentID string `json:"agent_id"`
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if !decode(request, &input) || input.RunID == "" {
		http.Error(response, "run_id is required", http.StatusBadRequest)
		return
	}
	input.Error = redactSecretText(input.Error)
	identity, ok := request.Context().Value(agentIdentityKey{}).(agentIdentity)
	if !ok {
		http.Error(response, "agent authentication required", http.StatusUnauthorized)
		return
	}
	input.AgentID = identity.id
	status := "running"
	if !input.Success {
		status = "failed"
	}
	// Ein Run mit Journal wird nach dem Reboot fortgesetzt und bleibt daher offen.
	resumable := false
	if input.Success {
		var parametersJSON string
		if err := h.db.QueryRow(`SELECT parameters_json FROM agent_operations WHERE task_run_id = ? AND agent_id = ? AND status = 'grace'`, input.RunID, input.AgentID).Scan(&parametersJSON); err == nil {
			var parameters struct {
				Resume json.RawMessage `json:"resume"`
			}
			resumable = json.Unmarshal([]byte(parametersJSON), &parameters) == nil && hasResume(parameters.Resume)
		}
	}
	tx, err := h.db.Begin()
	if err == nil {
		if input.Success {
			_, err = tx.Exec(`UPDATE agent_operations SET status = 'running', reconnect_deadline = NULL, ready_at = NULL, parameters_json = '{}' WHERE task_run_id = ? AND agent_id = ? AND status = 'grace'`, input.RunID, input.AgentID)
		} else {
			_, err = tx.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE task_run_id = ? AND agent_id = ? AND status = 'grace'`, input.RunID, input.AgentID)
		}
	}
	if err == nil {
		if !input.Success {
			resultJSON, _ := json.Marshal(map[string]any{"success": false, "error": input.Error})
			_, err = tx.Exec(`UPDATE task_runs SET status = 'failed', finished_at = unixepoch(), result_json = ? WHERE id = ? AND agent_id = ?`, string(resultJSON), input.RunID, input.AgentID)
		} else if !resumable {
			err = completePendingRun(tx, input.RunID)
		}
	}
	var taskID string
	if err == nil {
		err = tx.QueryRow(`SELECT task_id FROM task_runs WHERE id = ?`, input.RunID).Scan(&taskID)
	}
	if err == nil {
		err = h.refreshTaskStatus(tx, taskID)
	}
	if err != nil {
		_ = tx.Rollback()
		serverError(response, err)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": status})
}

// completePendingRun finalizes a run after its reboot was verified successfully.
func completePendingRun(tx *sql.Tx, runID string) error {
	var stored sql.NullString
	err := tx.QueryRow(`SELECT result_json FROM task_runs WHERE id = ? AND status = 'running'`, runID).Scan(&stored)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var pending struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
		Pending bool   `json:"pending"`
	}
	if stored.Valid {
		_ = json.Unmarshal([]byte(stored.String), &pending)
	}
	if !pending.Pending {
		// The agent's result report can be lost while the host reboots; the verified reboot ends the run.
		pending.Success = true
	}
	status := "succeeded"
	if !pending.Success {
		status = "failed"
	}
	resultJSON, _ := json.Marshal(map[string]any{"success": pending.Success, "error": pending.Error})
	if _, err := tx.Exec(`UPDATE task_runs SET status = ?, finished_at = unixepoch(), result_json = ? WHERE id = ?`, status, string(resultJSON), runID); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE agent_operations SET status = ?, finished_at = unixepoch() WHERE task_run_id = ? AND status = 'running'`, status, runID)
	return err
}

func (h *Handler) cancelReboot(response http.ResponseWriter, request *http.Request) {
	var input struct {
		RunID   string `json:"run_id"`
		AgentID string `json:"agent_id"`
	}
	if !decode(request, &input) || input.RunID == "" {
		http.Error(response, "run_id is required", http.StatusBadRequest)
		return
	}
	identity, ok := request.Context().Value(agentIdentityKey{}).(agentIdentity)
	if !ok {
		http.Error(response, "agent authentication required", http.StatusUnauthorized)
		return
	}
	input.AgentID = identity.id
	result, err := h.db.Exec(`UPDATE agent_operations SET status = 'running', reconnect_deadline = NULL, ready_at = NULL, parameters_json = '{}' WHERE task_run_id = ? AND agent_id = ? AND status = 'grace'`, input.RunID, input.AgentID)
	if err != nil {
		serverError(response, err)
		return
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		http.Error(response, "reboot grace run not found", http.StatusConflict)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (h *Handler) completeUpgradeReconnect(agentID, agentVersion string) {
	if agentVersion != version.Full() {
		return
	}
	transaction, err := h.db.Begin()
	if err != nil {
		return
	}
	var upgradeID string
	err = transaction.QueryRow(`SELECT ua.upgrade_id FROM agent_operations op JOIN upgrade_agents ua ON ua.id = op.upgrade_agent_id WHERE op.agent_id = ? AND op.kind = 'upgrade' AND op.status = 'grace' AND (op.ready_at IS NULL OR op.ready_at <= unixepoch()) ORDER BY op.sequence_no LIMIT 1`, agentID).Scan(&upgradeID)
	if err == nil {
		_, err = transaction.Exec(`UPDATE agent_operations SET status = 'succeeded', finished_at = unixepoch() WHERE agent_id = ? AND kind = 'upgrade' AND status = 'grace'`, agentID)
	}
	if err == nil {
		_, err = transaction.Exec(`UPDATE upgrade_agents SET status = 'finished', finished_at = unixepoch() WHERE upgrade_id = ? AND agent_id = ? AND status = 'running'`, upgradeID, agentID)
	}
	if err == nil {
		_, err = transaction.Exec(`UPDATE upgrades SET status = CASE WHEN EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = ? AND status = 'error') THEN 'error' WHEN EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = ? AND status IN ('queued', 'running')) THEN 'running' ELSE 'finished' END, updated_at = unixepoch() WHERE id = ?`, upgradeID, upgradeID, upgradeID)
	}
	if err != nil || transaction.Commit() != nil {
		_ = transaction.Rollback()
	}
}

func (h *Handler) claimTask(agentID string) *taskCommand {
	tx, err := h.db.Begin()
	if err != nil {
		return nil
	}
	queuedRows, err := tx.Query(`SELECT t.id, t.target_type, t.target_id, COALESCE(t.content_yaml, p.content_yaml), EXISTS (SELECT 1 FROM library_runbooks lr WHERE lr.play_id = p.id) FROM tasks t JOIN plays p ON p.id = t.play_id WHERE t.status = 'queued' AND NOT EXISTS (SELECT 1 FROM task_runs r WHERE r.task_id = t.id)`)
	if err != nil {
		_ = tx.Rollback()
		return nil
	}
	type queuedTask struct {
		id, targetType, targetID, content string
		runbook                           bool
	}
	queued := []queuedTask{}
	for queuedRows.Next() {
		var item queuedTask
		if queuedRows.Scan(&item.id, &item.targetType, &item.targetID, &item.content, &item.runbook) != nil {
			queuedRows.Close()
			_ = tx.Rollback()
			return nil
		}
		queued = append(queued, item)
	}
	queuedRows.Close()
	for _, item := range queued {
		if _, err := tx.Exec(`UPDATE tasks SET status = status WHERE id = ?`, item.id); err != nil {
			_ = tx.Rollback()
			return nil
		}
		var existing int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, item.id).Scan(&existing); err != nil {
			_ = tx.Rollback()
			return nil
		}
		if existing != 0 {
			continue
		}
		var plays []playbookpkg.Play
		if !item.runbook {
			parsed, parseErr := playbookpkg.Parse(item.content)
			if parseErr != nil {
				continue
			}
			plays = parsed
		}
		if h.createTaskRuns(tx, item.id, item.targetType, item.targetID, plays) != nil {
			continue
		}
	}
	var command taskCommand
	var runID string
	var operationID string
	var metadataJSON string
	var runbook bool
	err = tx.QueryRow(`SELECT op.id, r.id, t.id, a.id, p.name, COALESCE(t.content_yaml, p.content_yaml), COALESCE(a.metadata_json, '{}'), EXISTS (SELECT 1 FROM library_runbooks lr WHERE lr.play_id = p.id) FROM agent_operations op JOIN task_runs r ON r.id = op.task_run_id JOIN tasks t ON t.id = r.task_id JOIN plays p ON p.id = t.play_id JOIN agents a ON a.id = r.agent_id WHERE op.kind = 'task' AND op.status = 'queued' AND r.status = 'assigned' AND t.status IN ('queued', 'running') AND p.enabled = 1 AND r.agent_id = ? AND NOT EXISTS (SELECT 1 FROM agent_operations prior_op WHERE prior_op.agent_id = op.agent_id AND prior_op.sequence_no < op.sequence_no AND prior_op.status IN ('queued', 'running', 'grace')) AND NOT EXISTS (SELECT 1 FROM task_runs prior WHERE prior.task_id = r.task_id AND prior.batch_no < r.batch_no AND prior.status IN ('assigned', 'running')) ORDER BY op.sequence_no LIMIT 1`, agentID).Scan(&operationID, &runID, &command.ID, &command.AgentID, &command.Name, &command.Content, &metadataJSON, &runbook)
	if err != nil {
		_ = tx.Rollback()
		return nil
	}
	command.RunID = newID()
	command.RunID = runID
	var metadata struct {
		Tags []string `json:"tags"`
	}
	_ = json.Unmarshal([]byte(metadataJSON), &metadata)
	command.Tags = metadata.Tags
	result, err := tx.Exec(`UPDATE agent_operations SET status = 'running', started_at = unixepoch() WHERE id = ? AND status = 'queued'`, operationID)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed != 1 {
			_ = tx.Rollback()
			return nil
		}
	}
	if err == nil {
		_, err = tx.Exec(`UPDATE task_runs SET status = 'running', started_at = unixepoch() WHERE id = ? AND status = 'assigned'`, command.RunID)
	}
	if err == nil {
		_, err = tx.Exec(`UPDATE tasks SET status = 'running', started_at = COALESCE(started_at, unixepoch()) WHERE id = ?`, command.ID)
	}
	if err != nil || tx.Commit() != nil {
		_ = tx.Rollback()
		return nil
	}
	if runbook {
		command.Format = library.FormatRunbook
	} else {
		command.Incompatible = h.incompatibleModules(agentID, command.Content)
	}
	return &command
}

// incompatibleModules returns the modules of a playbook that cannot run on the agent's operating system.
func (h *Handler) incompatibleModules(agentID, content string) map[string]string {
	var metadataJSON string
	if err := h.db.QueryRow(`SELECT metadata_json FROM agents WHERE id = ?`, agentID).Scan(&metadataJSON); err != nil {
		return nil
	}
	var osInfo struct {
		Family       string `json:"os_family"`
		Distribution string `json:"os_distribution"`
		Version      string `json:"os_version"`
	}
	if json.Unmarshal([]byte(metadataJSON), &osInfo) != nil || osInfo.Family == "" {
		return nil
	}
	plays, err := playbookpkg.Parse(content)
	if err != nil {
		return nil
	}
	osName := strings.TrimSpace(osInfo.Distribution + " " + osInfo.Version)
	return modules.Incompatible(playbookpkg.Modules(plays), osInfo.Family, osName)
}

func (h *Handler) createUpgrade(response http.ResponseWriter, _ *http.Request) {
	_, _ = h.db.Exec(`UPDATE upgrades SET status = 'finished', updated_at = unixepoch() WHERE status IN ('queued', 'running') AND NOT EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = upgrades.id)`)
	var activeCount int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM upgrades WHERE status IN ('queued', 'running')`).Scan(&activeCount); err == nil && activeCount > 0 {
		http.Error(response, "Ein Upgradeauftrag läuft bereits", http.StatusConflict)
		return
	}
	upgradeID := newID()
	tx, err := h.db.Begin()
	if err != nil {
		serverError(response, err)
		return
	}
	if _, err = tx.Exec(`INSERT INTO upgrades (id, status) VALUES (?, 'queued')`, upgradeID); err == nil {
		rows, queryErr := tx.Query(`SELECT a.id FROM agents a WHERE a.status IN ('approved', 'active', 'offline') AND NOT EXISTS (SELECT 1 FROM agent_certificates c WHERE c.agent_id = a.id AND c.fingerprint = a.certificate_fingerprint AND c.revoked_at IS NOT NULL)`)
		if queryErr == nil {
			var agentIDs []string
			for rows.Next() {
				var agentID string
				if err = rows.Scan(&agentID); err != nil {
					break
				}
				agentIDs = append(agentIDs, agentID)
			}
			if err == nil {
				err = rows.Err()
			}
			_ = rows.Close()
			for _, agentID := range agentIDs {
				if err != nil {
					break
				}
				upgradeAgentID := newID()
				if _, err = tx.Exec(`INSERT INTO upgrade_agents (id, upgrade_id, agent_id, status) VALUES (?, ?, ?, 'queued')`, upgradeAgentID, upgradeID, agentID); err == nil {
					err = enqueueAgentOperation(tx, agentID, "upgrade", "", upgradeAgentID, "queued")
				}
			}
		} else {
			err = queryErr
		}
	}
	if err != nil {
		_ = tx.Rollback()
		serverError(response, err)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	var targetCount int
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ?`, upgradeID).Scan(&targetCount)
	if targetCount == 0 {
		_, _ = h.db.Exec(`UPDATE upgrades SET status = 'finished', updated_at = unixepoch() WHERE id = ?`, upgradeID)
	}
	jsonResponse(response, http.StatusCreated, map[string]any{"id": upgradeID, "status": "queued", "total": targetCount})
}

func (h *Handler) claimUpgrade(agentID string) *upgradeCommand {
	address := h.upgradeOrigin
	if address == "" {
		if configured, present := os.LookupEnv("AGENT_PUBLIC_ORIGIN"); present {
			address = configured
			if address == "" {
				return nil
			}
		}
	}
	if address == "" {
		var configured string
		err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'server_address'`).Scan(&configured)
		if err == sql.ErrNoRows {
			configured = h.serverAddress
		} else if err != nil {
			return nil
		}
		if !validServerAddress(configured) || strings.TrimSpace(configured) != configured {
			return nil
		}
		port := "44323"
		if listener := os.Getenv("AGENT_CONNECTION_ADDR"); listener != "" {
			_, port, err = net.SplitHostPort(listener)
			if err != nil {
				return nil
			}
			portNumber, parseErr := strconv.Atoi(port)
			if parseErr != nil || portNumber < 1 || portNumber > 65535 {
				return nil
			}
		}
		address = "https://" + net.JoinHostPort(configured, port)
	}
	origin, err := url.Parse(address)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || origin.Opaque != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") || strings.Contains(origin.Host, "%") {
		return nil
	}
	h.upgradeMu.Lock()
	defer h.upgradeMu.Unlock()
	transaction, err := h.db.Begin()
	if err != nil {
		return nil
	}
	var command upgradeCommand
	var operationID string
	err = transaction.QueryRow(`SELECT op.id, ua.id, ua.upgrade_id FROM agent_operations op JOIN upgrade_agents ua ON ua.id = op.upgrade_agent_id WHERE op.agent_id = ? AND op.kind = 'upgrade' AND op.status = 'queued' AND ua.status = 'queued' AND NOT EXISTS (SELECT 1 FROM agent_operations prior_op WHERE prior_op.agent_id = op.agent_id AND prior_op.sequence_no < op.sequence_no AND prior_op.status IN ('queued', 'running', 'grace')) ORDER BY op.sequence_no LIMIT 1`, agentID).Scan(&operationID, &command.ID, &command.ServerURL)
	if err != nil {
		_ = transaction.Rollback()
		return nil
	}
	upgradeID := command.ServerURL
	binary, err := h.readAgentBinary()
	if err != nil {
		_ = transaction.Rollback()
		return nil
	}
	digest := sha256.Sum256(binary)
	command.SHA256 = hex.EncodeToString(digest[:])
	command.ServerURL = "https://" + origin.Host
	result, err := transaction.Exec(`UPDATE agent_operations SET status = 'running', started_at = unixepoch() WHERE id = ? AND status = 'queued'`, operationID)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed != 1 {
			_ = transaction.Rollback()
			return nil
		}
	}
	if err == nil {
		_, err = transaction.Exec(`UPDATE upgrade_agents SET status = 'running', started_at = unixepoch() WHERE id = ? AND status = 'queued'`, command.ID)
	}
	if err == nil {
		_, err = transaction.Exec(`UPDATE upgrades SET status = 'running', updated_at = unixepoch() WHERE id = ?`, upgradeID)
	}
	if err != nil || transaction.Commit() != nil {
		_ = transaction.Rollback()
		return nil
	}
	if h.upgradeBinaries == nil {
		h.upgradeBinaries = make(map[string][]byte)
	}
	for _, existing := range h.upgradeBinaries {
		if bytes.Equal(existing, binary) {
			binary = existing
			break
		}
	}
	h.upgradeBinaries[agentID] = binary
	command.ID = upgradeID
	return &command
}

func (h *Handler) finishUpgrade(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	status := "finished"
	errorText := ""
	if !input.Success {
		status = "error"
		errorText = strings.TrimSpace(input.Error)
		if errorText == "" {
			errorText = "Unbekannter Fehler beim Agentenupdate"
		}
	}
	if input.Success {
		_, err := h.db.Exec(`UPDATE agent_operations SET status = 'grace', reconnect_deadline = unixepoch() + 600 WHERE upgrade_agent_id IN (SELECT id FROM upgrade_agents WHERE upgrade_id = ? AND agent_id = ?) AND status = 'running'`, request.PathValue("upgradeID"), request.PathValue("agentID"))
		if err != nil {
			serverError(response, err)
			return
		}
		h.upgradeMu.Lock()
		delete(h.upgradeBinaries, request.PathValue("agentID"))
		h.upgradeMu.Unlock()
		_, _ = h.db.Exec(`UPDATE upgrades SET status = 'running', updated_at = unixepoch() WHERE id = ?`, request.PathValue("upgradeID"))
		jsonResponse(response, http.StatusOK, map[string]string{"status": "awaiting_reconnect"})
		return
	}
	_, err := h.db.Exec(`UPDATE upgrade_agents SET status = ?, error = ?, finished_at = unixepoch() WHERE upgrade_id = ? AND agent_id = ?`, status, errorText, request.PathValue("upgradeID"), request.PathValue("agentID"))
	if err != nil {
		serverError(response, err)
		return
	}
	h.upgradeMu.Lock()
	delete(h.upgradeBinaries, request.PathValue("agentID"))
	h.upgradeMu.Unlock()
	_, _ = h.db.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE upgrade_agent_id IN (SELECT id FROM upgrade_agents WHERE upgrade_id = ? AND agent_id = ?) AND status IN ('running', 'grace')`, request.PathValue("upgradeID"), request.PathValue("agentID"))
	_, _ = h.db.Exec(`UPDATE upgrades SET status = CASE WHEN EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = ? AND status = 'error') THEN 'error' WHEN EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = ? AND status IN ('queued', 'running')) THEN 'running' ELSE 'finished' END, updated_at = unixepoch() WHERE id = ?`, request.PathValue("upgradeID"), request.PathValue("upgradeID"), request.PathValue("upgradeID"))
	jsonResponse(response, http.StatusOK, map[string]string{"status": status})
}

func (h *Handler) currentUpgrade(response http.ResponseWriter, _ *http.Request) {
	_, _ = h.db.Exec(`UPDATE upgrades SET status = 'finished', updated_at = unixepoch() WHERE status IN ('queued', 'running') AND NOT EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = upgrades.id)`)
	var upgradeID, status string
	if err := h.db.QueryRow(`SELECT id, status FROM upgrades ORDER BY created_at DESC LIMIT 1`).Scan(&upgradeID, &status); err != nil {
		jsonResponse(response, http.StatusOK, map[string]any{"status": "idle", "total": 0, "finished": 0, "errors": []any{}})
		return
	}
	var total, queued, running, reconnecting, finished int
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ?`, upgradeID).Scan(&total)
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ? AND status = 'queued'`, upgradeID).Scan(&queued)
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ? AND status = 'finished'`, upgradeID).Scan(&finished)
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ? AND status = 'running'`, upgradeID).Scan(&running)
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents ua JOIN agent_operations op ON op.upgrade_agent_id = ua.id WHERE ua.upgrade_id = ? AND op.status = 'grace'`, upgradeID).Scan(&reconnecting)
	rows, _ := h.db.Query(`SELECT a.hostname, ua.error FROM upgrade_agents ua JOIN agents a ON a.id = ua.agent_id WHERE ua.upgrade_id = ? AND ua.status = 'error'`, upgradeID)
	type upgradeError struct {
		Hostname string `json:"hostname"`
		Error    string `json:"error"`
	}
	upgradeErrors := []upgradeError{}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var item upgradeError
			if rows.Scan(&item.Hostname, &item.Error) == nil {
				upgradeErrors = append(upgradeErrors, item)
			}
		}
	}
	jsonResponse(response, http.StatusOK, map[string]any{"id": upgradeID, "status": status, "total": total, "queued": queued, "running": running, "reconnecting": reconnecting, "finished": finished, "errors": upgradeErrors, "error_count": len(upgradeErrors)})
}

func (h *Handler) listUpgrades(response http.ResponseWriter, _ *http.Request) {
	rows, err := h.db.Query(`SELECT id, status, created_at, updated_at FROM upgrades ORDER BY created_at DESC LIMIT 25`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type historyItem struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Created  int64  `json:"created_at"`
		Updated  int64  `json:"updated_at"`
		Total    int    `json:"total"`
		Finished int    `json:"finished"`
		Errors   int    `json:"errors"`
	}
	history := []historyItem{}
	for rows.Next() {
		var item historyItem
		if err := rows.Scan(&item.ID, &item.Status, &item.Created, &item.Updated); err != nil {
			serverError(response, err)
			return
		}
		_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ?`, item.ID).Scan(&item.Total)
		_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ? AND status = 'finished'`, item.ID).Scan(&item.Finished)
		_ = h.db.QueryRow(`SELECT COUNT(*) FROM upgrade_agents WHERE upgrade_id = ? AND status = 'error'`, item.ID).Scan(&item.Errors)
		history = append(history, item)
	}
	jsonResponse(response, http.StatusOK, history)
}

func (h *Handler) upgradeDetails(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.Query(`SELECT a.hostname, a.primary_ip, CASE WHEN op.status = 'grace' THEN 'grace' ELSE ua.status END, ua.error, ua.started_at, ua.finished_at FROM upgrade_agents ua JOIN agents a ON a.id = ua.agent_id LEFT JOIN agent_operations op ON op.upgrade_agent_id = ua.id WHERE ua.upgrade_id = ? ORDER BY a.hostname`, request.PathValue("upgradeID"))
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	type detail struct {
		Hostname  string `json:"hostname"`
		PrimaryIP string `json:"primary_ip"`
		Status    string `json:"status"`
		Error     string `json:"error"`
		Started   *int64 `json:"started_at"`
		Finished  *int64 `json:"finished_at"`
	}
	details := []detail{}
	for rows.Next() {
		var item detail
		if err := rows.Scan(&item.Hostname, &item.PrimaryIP, &item.Status, &item.Error, &item.Started, &item.Finished); err != nil {
			serverError(response, err)
			return
		}
		details = append(details, item)
	}
	jsonResponse(response, http.StatusOK, details)
}

func (h *Handler) approveAgent(response http.ResponseWriter, request *http.Request) {
	h.setAgentStatus(response, request, "approved")
}
func (h *Handler) rejectAgent(response http.ResponseWriter, request *http.Request) {
	h.setAgentStatus(response, request, "rejected")
}

func (h *Handler) setAgentStatus(response http.ResponseWriter, request *http.Request, status string) {
	tx, err := h.db.BeginTx(request.Context(), nil)
	if err != nil {
		serverError(response, err)
		return
	}
	defer tx.Rollback()
	query := `UPDATE agents SET status = ?, approved_at = CASE WHEN ? = 'approved' THEN unixepoch() ELSE approved_at END, updated_at = unixepoch() WHERE id = ? AND status = 'pending'`
	result, err := tx.ExecContext(request.Context(), query, status, status, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	changed, _ := result.RowsAffected()
	if changed == 0 {
		http.Error(response, "pending agent not found", http.StatusNotFound)
		return
	}
	if status == "rejected" {
		if _, err = tx.ExecContext(request.Context(), `UPDATE agent_certificates SET revoked_at = unixepoch() WHERE agent_id = ? AND revoked_at IS NULL`, request.PathValue("id")); err != nil {
			serverError(response, err)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": status})
}

func (h *Handler) deleteAgent(response http.ResponseWriter, request *http.Request) {
	tx, err := h.db.Begin()
	if err != nil {
		serverError(response, err)
		return
	}
	if _, err = tx.Exec(`DELETE FROM task_runs WHERE agent_id = ?`, request.PathValue("id")); err != nil {
		_ = tx.Rollback()
		serverError(response, err)
		return
	}
	result, err := tx.Exec(`DELETE FROM agents WHERE id = ?`, request.PathValue("id"))
	if err != nil {
		_ = tx.Rollback()
		serverError(response, err)
		return
	}
	changed, _ := result.RowsAffected()
	if changed == 0 {
		_ = tx.Rollback()
		http.NotFound(response, request)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	h.upgradeMu.Lock()
	delete(h.upgradeBinaries, request.PathValue("id"))
	h.upgradeMu.Unlock()
	response.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listGroups(response http.ResponseWriter, _ *http.Request) {
	rows, err := h.db.Query(`SELECT id, name, description, parent_id FROM groups ORDER BY name`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	result := []group{}
	for rows.Next() {
		var item group
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.ParentID); err != nil {
			serverError(response, err)
			return
		}
		item.AgentIDs = h.groupAgentIDs(item.ID)
		result = append(result, item)
	}
	jsonResponse(response, http.StatusOK, result)
}

func (h *Handler) agentGroupIDs(agentID string) []string {
	return h.relatedIDs(`SELECT group_id FROM agent_groups WHERE agent_id = ?`, agentID)
}

func (h *Handler) groupAgentIDs(groupID string) []string {
	return h.relatedIDs(`SELECT agent_id FROM agent_groups WHERE group_id = ?`, groupID)
}

func (h *Handler) relatedIDs(query, value string) []string {
	rows, err := h.db.Query(query, value)
	if err != nil {
		return []string{}
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (h *Handler) createGroup(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		ParentID    string `json:"parent_id"`
	}
	if !decode(request, &input) || strings.TrimSpace(input.Name) == "" {
		http.Error(response, "name is required", http.StatusBadRequest)
		return
	}
	_, err := h.db.Exec(`INSERT INTO groups (id, name, description, parent_id) VALUES (?, ?, ?, NULLIF(?, ''))`, newID(), strings.TrimSpace(input.Name), input.Description, input.ParentID)
	if err != nil {
		http.Error(response, "group could not be created", http.StatusConflict)
		return
	}
	jsonResponse(response, http.StatusCreated, map[string]string{"status": "created"})
}

func (h *Handler) readAgentBinary() ([]byte, error) {
	if h.agentBinaryPath == "" {
		return nil, fmt.Errorf("agent binary is not configured")
	}
	file, err := os.Open(h.agentBinaryPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<20 {
		return nil, fmt.Errorf("invalid agent binary")
	}
	binary, err := io.ReadAll(io.LimitReader(file, 256<<20+1))
	if err != nil || len(binary) == 0 || len(binary) > 256<<20 {
		return nil, fmt.Errorf("invalid agent binary")
	}
	return binary, nil
}

func (h *Handler) downloadAgentBinary(response http.ResponseWriter, request *http.Request) {
	var binary []byte
	if identity, ok := request.Context().Value(agentIdentityKey{}).(agentIdentity); ok {
		h.upgradeMu.Lock()
		var running int
		err := h.db.QueryRowContext(request.Context(), `SELECT 1 FROM agent_operations WHERE agent_id = ? AND kind = 'upgrade' AND status = 'running' LIMIT 1`, identity.id).Scan(&running)
		if err == nil {
			binary = h.upgradeBinaries[identity.id]
			if binary == nil {
				h.upgradeMu.Unlock()
				http.Error(response, "upgrade binary is not available", http.StatusServiceUnavailable)
				return
			}
		} else if err != sql.ErrNoRows {
			h.upgradeMu.Unlock()
			serverError(response, err)
			return
		}
		h.upgradeMu.Unlock()
	}
	if binary == nil {
		var err error
		binary, err = h.readAgentBinary()
		if err != nil {
			http.Error(response, "agent binary is not available", http.StatusServiceUnavailable)
			return
		}
	}
	response.Header().Set("Content-Type", "application/octet-stream")
	response.Header().Set("Content-Disposition", `attachment; filename="thetherian-agent"`)
	response.Header().Set("Cache-Control", "no-store")
	http.ServeContent(response, request, "thetherian-agent", time.Time{}, bytes.NewReader(binary))
}

func (h *Handler) getServerSettings(response http.ResponseWriter, request *http.Request) {
	address := h.configuredServerAddress()
	agentOrigin, agentErr := h.publicAgentOrigin()
	enrollmentOrigin, enrollmentErr := h.publicOrigin("ENROLLMENT_PUBLIC_ORIGIN", "AGENT_DEPLOY_ADDR", "44322")
	if agentErr != nil || enrollmentErr != nil {
		agentOrigin, enrollmentOrigin = "", ""
	}
	jsonResponse(response, http.StatusOK, map[string]string{
		"server_address":           address,
		"agent_public_origin":      agentOrigin,
		"enrollment_public_origin": enrollmentOrigin,
		"agent_timeout_minutes":    strconv.Itoa(h.agentTimeoutMinutes()),
		"task_timeout_minutes":     strconv.Itoa(h.taskTimeoutMinutes()),
		"cve_scan_interval_hours":  strconv.Itoa(h.cveScanIntervalHours()),
		"language":                 h.languageCode(request),
		"timezone":                 h.location().String(),
		"setup_completed":          strconv.FormatBool(h.setupCompleted()),
	})
}

func validatedPublicOrigin(value string) (string, error) {
	origin, err := url.Parse(value)
	if err != nil || origin.Scheme != "https" || origin.User != nil || origin.Opaque != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || strings.Contains(value, "#") || origin.RawPath != "" || (origin.Path != "" && origin.Path != "/") || strings.ContainsAny(origin.Host, "%\\") {
		return "", fmt.Errorf("invalid public origin")
	}
	host := origin.Hostname()
	if !validServerAddress(host) || strings.TrimSpace(host) != host || strings.HasSuffix(origin.Host, ":") || (strings.Contains(host, ":") != strings.HasPrefix(origin.Host, "[")) {
		return "", fmt.Errorf("invalid public origin host")
	}
	port := origin.Port()
	if port != "" {
		number, parseErr := strconv.Atoi(port)
		if parseErr != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("invalid public origin port")
		}
		origin.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		origin.Host = "[" + host + "]"
	} else {
		origin.Host = host
	}
	origin.Path = ""
	origin.RawPath = ""
	return origin.String(), nil
}

func (h *Handler) publicOrigin(originEnv, listenerEnv, defaultPort string) (string, error) {
	if value, present := os.LookupEnv(originEnv); present {
		return validatedPublicOrigin(value)
	}
	var stored string
	if err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'server_address'`).Scan(&stored); err != nil && err != sql.ErrNoRows {
		return "", err
	} else if err == nil && (!validServerAddress(stored) || strings.TrimSpace(stored) != stored) {
		return "", fmt.Errorf("invalid configured server address")
	}
	host := h.configuredServerAddress()
	if !validServerAddress(host) || strings.TrimSpace(host) != host {
		return "", fmt.Errorf("invalid configured server address")
	}
	port := defaultPort
	if listener := os.Getenv(listenerEnv); listener != "" {
		var err error
		_, port, err = net.SplitHostPort(listener)
		if err != nil {
			return "", err
		}
	}
	return validatedPublicOrigin((&url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)}).String())
}

func (h *Handler) publicAgentOrigin() (string, error) {
	if h.upgradeOrigin != "" {
		return validatedPublicOrigin(h.upgradeOrigin)
	}
	return h.publicOrigin("AGENT_PUBLIC_ORIGIN", "AGENT_CONNECTION_ADDR", "44323")
}

// setupCompleted reports whether the first-run setup has been confirmed.
func (h *Handler) setupCompleted() bool {
	var value string
	err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'setup_completed'`).Scan(&value)
	return err == nil && value == "1"
}

// completeSetup stores the first-run values and marks the setup as completed.
func (h *Handler) completeSetup(response http.ResponseWriter, request *http.Request) {
	var input struct {
		ServerAddress string `json:"server_address"`
		Language      string `json:"language"`
		Timezone      string `json:"timezone"`
	}
	validRequest := decode(request, &input)
	tx, err := h.db.BeginTx(request.Context(), nil)
	if err != nil {
		serverError(response, err)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(request.Context(), `INSERT INTO settings (key, value, updated_at) VALUES ('setup_completed', '1', unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at WHERE settings.value != '1'`)
	if err != nil {
		serverError(response, err)
		return
	}
	changed, err := result.RowsAffected()
	if err != nil {
		serverError(response, err)
		return
	}
	if changed == 0 {
		http.Error(response, "setup already completed", http.StatusConflict)
		return
	}
	if !validRequest {
		http.Error(response, "invalid setup request", http.StatusBadRequest)
		return
	}
	address := strings.TrimSpace(input.ServerAddress)
	if !validServerAddress(address) {
		http.Error(response, "server_address must be an IP address or FQDN without scheme or path", http.StatusBadRequest)
		return
	}
	catalog, err := i18n.Default()
	if err != nil {
		serverError(response, err)
		return
	}
	language := strings.TrimSpace(input.Language)
	if !catalog.Has(language) {
		http.Error(response, "language is not available", http.StatusBadRequest)
		return
	}
	timezone := strings.TrimSpace(input.Timezone)
	if _, err := loadTimezone(timezone); err != nil {
		http.Error(response, "timezone is not available", http.StatusBadRequest)
		return
	}
	values := map[string]string{"server_address": address, "language": language, "timezone": timezone}
	for key, value := range values {
		if _, err = tx.ExecContext(request.Context(), `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value); err != nil {
			serverError(response, err)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"status": "completed"})
}

// languageCode returns the configured UI language, or the default when none is stored.
func (h *Handler) languageCode(request *http.Request) string {
	catalog, err := i18n.Default()
	if err != nil {
		return i18n.DefaultCode
	}
	return catalog.Translator(i18n.Stored(request.Context(), h.db)).Code()
}

func (h *Handler) updateServerSettings(response http.ResponseWriter, request *http.Request) {
	var input struct {
		ServerAddress        string `json:"server_address"`
		AgentTimeoutMinutes  int    `json:"agent_timeout_minutes"`
		TaskTimeoutMinutes   int    `json:"task_timeout_minutes"`
		CVEScanIntervalHours int    `json:"cve_scan_interval_hours"`
		Language             string `json:"language"`
		Timezone             string `json:"timezone"`
	}
	if !decode(request, &input) || !validServerAddress(input.ServerAddress) || input.AgentTimeoutMinutes < 1 || input.AgentTimeoutMinutes > 10080 || input.TaskTimeoutMinutes < 1 || input.TaskTimeoutMinutes > 10080 || input.CVEScanIntervalHours < 0 || input.CVEScanIntervalHours > 8760 {
		http.Error(response, "server_address must be an IP address or FQDN without scheme or path", http.StatusBadRequest)
		return
	}
	if input.CVEScanIntervalHours == 0 {
		input.CVEScanIntervalHours = h.cveScanIntervalHours()
	}
	catalog, err := i18n.Default()
	if err != nil {
		serverError(response, err)
		return
	}
	language := strings.TrimSpace(input.Language)
	if language == "" {
		language = catalog.Translator(i18n.Stored(request.Context(), h.db)).Code()
	}
	if !catalog.Has(language) {
		http.Error(response, "language is not available", http.StatusBadRequest)
		return
	}
	timezone := strings.TrimSpace(input.Timezone)
	if timezone == "" {
		timezone = h.location().String()
	}
	if _, err := loadTimezone(timezone); err != nil {
		http.Error(response, "timezone is not available", http.StatusBadRequest)
		return
	}
	address := strings.TrimSpace(input.ServerAddress)
	if _, err := h.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('server_address', ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, address); err != nil {
		serverError(response, err)
		return
	}
	if _, err := h.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('agent_timeout_minutes', ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, strconv.Itoa(input.AgentTimeoutMinutes)); err != nil {
		serverError(response, err)
		return
	}
	if _, err := h.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('task_timeout_minutes', ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, strconv.Itoa(input.TaskTimeoutMinutes)); err != nil {
		serverError(response, err)
		return
	}
	if _, err := h.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('cve_scan_interval_hours', ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, strconv.Itoa(input.CVEScanIntervalHours)); err != nil {
		serverError(response, err)
		return
	}
	if _, err := h.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('language', ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, language); err != nil {
		serverError(response, err)
		return
	}
	if _, err := h.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('timezone', ?, unixepoch()) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, timezone); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"server_address": address, "agent_timeout_minutes": strconv.Itoa(input.AgentTimeoutMinutes), "task_timeout_minutes": strconv.Itoa(input.TaskTimeoutMinutes), "cve_scan_interval_hours": strconv.Itoa(input.CVEScanIntervalHours), "language": language, "timezone": timezone})
}

func (h *Handler) agentTimeoutMinutes() int {
	var value string
	if err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'agent_timeout_minutes'`).Scan(&value); err == nil {
		if minutes, err := strconv.Atoi(value); err == nil && minutes > 0 {
			return minutes
		}
	}
	return 15
}

func (h *Handler) taskTimeoutMinutes() int {
	var value string
	if err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'task_timeout_minutes'`).Scan(&value); err == nil {
		if minutes, err := strconv.Atoi(value); err == nil && minutes > 0 {
			return minutes
		}
	}
	return 60
}

func (h *Handler) cveScanIntervalHours() int {
	var value string
	if err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'cve_scan_interval_hours'`).Scan(&value); err == nil {
		if hours, err := strconv.Atoi(value); err == nil && hours > 0 {
			return hours
		}
	}
	return 24
}

func (h *Handler) reapStaleTasks() {
	cutoff := time.Now().Unix() - int64(h.taskTimeoutMinutes())*60
	rows, err := h.db.Query(`SELECT tr.id, tr.task_id, tr.started_at FROM task_runs tr WHERE tr.status = 'running' AND NOT EXISTS (SELECT 1 FROM agent_operations op WHERE op.task_run_id = tr.id AND op.status = 'grace') AND COALESCE((SELECT MAX(l.created_at) FROM task_logs l WHERE l.task_run_id = tr.id), tr.started_at, 0) < ?`, cutoff)
	if err != nil {
		slog.Error("reaper: stale run query failed", "error", err)
		return
	}
	for rows.Next() {
		var runID, taskID string
		var startedAt int64
		if err := rows.Scan(&runID, &taskID, &startedAt); err != nil {
			slog.Error("reaper: scan stale run failed", "error", err)
			continue
		}
		message := fmt.Sprintf("Task automatisch fehlgeschlagen: seit mehr als %d Minuten keine Aktivität (letzter Laufstart %s)", h.taskTimeoutMinutes(), time.Unix(startedAt, 0).UTC().Format(time.RFC3339))
		tx, txErr := h.db.Begin()
		if txErr != nil {
			slog.Error("reaper: begin failed", "run_id", runID, "error", txErr)
			continue
		}
		if txErr == nil {
			_, txErr = tx.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE task_run_id = ? AND status IN ('queued', 'running', 'grace')`, runID)
		}
		var sequence int
		if txErr = tx.QueryRow(`SELECT COALESCE(MAX(sequence_no), 0) + 1 FROM task_logs WHERE task_run_id = ?`, runID).Scan(&sequence); txErr == nil {
			_, txErr = tx.Exec(`INSERT INTO task_logs (task_run_id, sequence_no, stream, level, message) VALUES (?, ?, 'system', 'error', ?)`, runID, sequence, message)
		}
		if txErr == nil {
			_, txErr = tx.Exec(`UPDATE task_runs SET status = 'failed', finished_at = unixepoch(), result_json = ? WHERE id = ? AND status = 'running'`, fmt.Sprintf(`{"success":false,"error":%q}`, message), runID)
		}
		if txErr == nil {
			_, txErr = tx.Exec(`UPDATE task_runs SET status = 'failed', finished_at = unixepoch(), result_json = ? WHERE task_id = ? AND status = 'assigned'`, fmt.Sprintf(`{"success":false,"error":%q}`, "Abgebrochen: ein Agent-Run ist wegen Timeout fehlgeschlagen"), taskID)
		}
		if txErr == nil {
			_, txErr = tx.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE task_run_id IN (SELECT id FROM task_runs WHERE task_id = ? AND status = 'failed') AND status IN ('queued', 'running')`, taskID)
		}
		if txErr == nil {
			txErr = h.refreshTaskStatus(tx, taskID)
		}
		if txErr == nil {
			txErr = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		if txErr != nil {
			slog.Error("reaper: failing stale run rolled back", "run_id", runID, "error", txErr)
			continue
		}
		_ = h.writeAuditLog(taskID, sequence, "system", "error", message)
	}
	_ = rows.Close()
	orphanRows, err := h.db.Query(`SELECT DISTINCT task_id FROM task_runs WHERE status = 'failed' AND task_id IN (SELECT task_id FROM task_runs WHERE status = 'assigned')`)
	if err == nil {
		for orphanRows.Next() {
			var taskID string
			if orphanRows.Scan(&taskID) != nil {
				continue
			}
			transaction, txErr := h.db.Begin()
			if txErr == nil {
				txErr = h.refreshTaskStatus(transaction, taskID)
			}
			if txErr == nil {
				txErr = transaction.Commit()
			} else if transaction != nil {
				_ = transaction.Rollback()
			}
		}
		_ = orphanRows.Close()
	}
	_, _ = h.db.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE id IN (SELECT op.id FROM agent_operations op JOIN task_runs tr ON tr.id = op.task_run_id WHERE op.kind = 'task' AND op.status IN ('queued', 'running') AND tr.status = 'failed')`)
	upgradeCutoff := time.Now().Unix() - int64(h.taskTimeoutMinutes())*60
	queuedUpgradeRows, err := h.db.Query(`SELECT op.id, ua.id, ua.upgrade_id FROM agent_operations op JOIN upgrade_agents ua ON ua.id = op.upgrade_agent_id WHERE op.kind = 'upgrade' AND op.status = 'queued' AND ua.status = 'queued' AND op.created_at < ?`, upgradeCutoff)
	if err == nil {
		var staleUpgrades [][3]string
		for queuedUpgradeRows.Next() {
			var item [3]string
			if queuedUpgradeRows.Scan(&item[0], &item[1], &item[2]) == nil {
				staleUpgrades = append(staleUpgrades, item)
			}
		}
		_ = queuedUpgradeRows.Close()
		for _, item := range staleUpgrades {
			_, _ = h.db.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE id = ? AND status = 'queued'`, item[0])
			_, _ = h.db.Exec(`UPDATE upgrade_agents SET status = 'error', error = 'Upgrade wartet zu lange auf die Agenten-Queue', finished_at = unixepoch() WHERE id = ? AND status = 'queued'`, item[1])
			_, _ = h.db.Exec(`UPDATE upgrades SET status = CASE WHEN EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = ? AND status = 'error') THEN 'error' WHEN EXISTS (SELECT 1 FROM upgrade_agents WHERE upgrade_id = ? AND status IN ('queued', 'running')) THEN 'running' ELSE 'finished' END, updated_at = unixepoch() WHERE id = ?`, item[2], item[2], item[2])
		}
	}
	graceRows, err := h.db.Query(`SELECT op.id, op.upgrade_agent_id, ua.upgrade_id, ua.agent_id FROM agent_operations op JOIN upgrade_agents ua ON ua.id = op.upgrade_agent_id WHERE op.kind = 'upgrade' AND op.status = 'grace' AND op.reconnect_deadline IS NOT NULL AND op.reconnect_deadline < unixepoch()`)
	if err != nil {
		slog.Error("reaper: upgrade grace query failed", "error", err)
		return
	}
	defer graceRows.Close()
	for graceRows.Next() {
		var operationID, upgradeAgentID, upgradeID, agentID string
		if graceRows.Scan(&operationID, &upgradeAgentID, &upgradeID, &agentID) != nil {
			continue
		}
		_, _ = h.db.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE id = ? AND status = 'grace'`, operationID)
		_, _ = h.db.Exec(`UPDATE upgrade_agents SET status = 'error', error = 'Agent hat sich nach dem Update nicht erneut registriert', finished_at = unixepoch() WHERE id = ? AND status = 'running'`, upgradeAgentID)
		_, _ = h.db.Exec(`UPDATE upgrades SET status = 'error', updated_at = unixepoch() WHERE id = ?`, upgradeID)
		_ = agentID
	}
	rebootRows, err := h.db.Query(`SELECT op.id, op.task_run_id, op.agent_id FROM agent_operations op WHERE op.kind = 'task' AND op.status = 'grace' AND op.reconnect_deadline IS NOT NULL AND op.reconnect_deadline < unixepoch()`)
	if err != nil {
		slog.Error("reaper: reboot grace query failed", "error", err)
		return
	}
	defer rebootRows.Close()
	for rebootRows.Next() {
		var operationID, runID, agentID string
		if rebootRows.Scan(&operationID, &runID, &agentID) != nil {
			continue
		}
		_, _ = h.db.Exec(`UPDATE agent_operations SET status = 'failed', finished_at = unixepoch() WHERE id = ? AND status = 'grace'`, operationID)
		_, _ = h.db.Exec(`UPDATE task_runs SET status = 'failed', finished_at = unixepoch(), result_json = ? WHERE id = ? AND agent_id = ? AND status = 'running'`, `{"success":false,"error":"Agent hat sich nach dem Reboot nicht erneut bereit gemeldet"}`, runID, agentID)
		transaction, txErr := h.db.Begin()
		if txErr == nil {
			var taskID string
			if txErr = transaction.QueryRow(`SELECT task_id FROM task_runs WHERE id = ?`, runID).Scan(&taskID); txErr == nil {
				txErr = h.refreshTaskStatus(transaction, taskID)
			}
			if txErr == nil {
				txErr = transaction.Commit()
			} else {
				_ = transaction.Rollback()
			}
		}
	}
}

func (h *Handler) scanAgentConnectivity() {
	cutoff := time.Now().Unix() - int64(h.agentTimeoutMinutes())*60
	rows, err := h.db.Query(`SELECT id, display_name, hostname, status, last_seen_at FROM agents WHERE status IN ('approved', 'active', 'offline')`)
	if err != nil {
		slog.Error("agent connectivity scan failed", "error", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, displayName, hostname, status string
		var lastSeen *int64
		if err := rows.Scan(&id, &displayName, &hostname, &status, &lastSeen); err != nil {
			slog.Error("agent connectivity scan row failed", "error", err)
			continue
		}
		if (lastSeen == nil || *lastSeen < cutoff) && status != "offline" {
			h.updateAgentConnectivity(id, "offline", notification.AgentOffline, displayName, hostname)
		} else if lastSeen != nil && *lastSeen >= cutoff && status == "offline" {
			h.updateAgentConnectivity(id, "approved", notification.AgentOnline, displayName, hostname)
		}
	}
}

func (h *Handler) updateAgentConnectivity(id, status, eventKind, displayName, hostname string) {
	tx, err := h.db.Begin()
	if err != nil {
		slog.Error("agent connectivity transaction failed", "agent_id", id, "error", err)
		return
	}
	result, err := tx.Exec(`UPDATE agents SET status = ?, updated_at = unixepoch() WHERE id = ? AND status <> ?`, status, id, status)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed == 1 {
			err = notification.Enqueue(tx, notification.Event{
				Key:           "agent:" + id + ":" + eventKind,
				Kind:          eventKind,
				AggregateType: "agent",
				AggregateID:   id,
				Payload: map[string]any{
					"agent_id":     id,
					"display_name": displayName,
					"hostname":     hostname,
					"status":       status,
				},
			})
		}
	}
	if err != nil {
		_ = tx.Rollback()
		slog.Error("agent connectivity update failed", "agent_id", id, "error", err)
		return
	}
	if err := tx.Commit(); err != nil {
		slog.Error("agent connectivity commit failed", "agent_id", id, "error", err)
	}
}

func (h *Handler) downloadInstallScript(response http.ResponseWriter, request *http.Request) {
	download("text/x-shellscript", "install.sh", deploy.InstallScript)(response, request)
}

func (h *Handler) installScript(response http.ResponseWriter, request *http.Request, encodedSecret string) {
	secret, err := base64.RawURLEncoding.DecodeString(encodedSecret)
	if err != nil || len(secret) != 32 || base64.RawURLEncoding.EncodeToString(secret) != encodedSecret {
		http.NotFound(response, request)
		return
	}
	hash := sha256.Sum256(secret)
	var id string
	var tokenHash []byte
	var expires, downloads, maxDownloads int64
	var status string
	err = h.db.QueryRowContext(request.Context(), `SELECT id, token_hash, expires_at, download_count, max_downloads, status FROM agent_installs WHERE secret_hash = ?`, hash[:]).Scan(&id, &tokenHash, &expires, &downloads, &maxDownloads, &status)
	if err == sql.ErrNoRows {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	if status != "active" || expires <= time.Now().Unix() || downloads >= maxDownloads {
		http.Error(response, "installation link is no longer active", http.StatusGone)
		return
	}
	agentOrigin, agentErr := h.publicAgentOrigin()
	enrollmentOrigin, enrollmentErr := h.publicOrigin("ENROLLMENT_PUBLIC_ORIGIN", "AGENT_DEPLOY_ADDR", "44322")
	if agentErr != nil || enrollmentErr != nil {
		http.Error(response, "enrollment origins are not configured", http.StatusServiceUnavailable)
		return
	}
	binary, err := h.readAgentBinary()
	if err != nil {
		http.Error(response, "agent binary is not available", http.StatusServiceUnavailable)
		return
	}
	binaryDigest := sha256.Sum256(binary)
	installerDigest := sha256.Sum256([]byte(deploy.InstallScript))
	secretToken := encodedSecret
	if _, err := h.db.ExecContext(request.Context(), `UPDATE agent_installs SET download_count = download_count + 1, downloaded_at = COALESCE(downloaded_at, unixepoch()), first_ip = CASE WHEN first_ip = '' THEN ? ELSE first_ip END, first_user_agent = CASE WHEN first_user_agent = '' THEN ? ELSE first_user_agent END, status = CASE WHEN download_count + 1 >= max_downloads THEN 'used' ELSE status END WHERE id = ? AND status = 'active' AND expires_at > unixepoch() AND download_count < max_downloads`, request.RemoteAddr, request.UserAgent(), id); err != nil {
		serverError(response, err)
		return
	}
	content := renderInstallScript(secretToken, agentOrigin, enrollmentOrigin, h.enrollmentPin, sha256Hex(h.enrollmentCA), hex.EncodeToString(binaryDigest[:]), hex.EncodeToString(installerDigest[:]))
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Referrer-Policy", "no-referrer")
	response.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	response.Header().Set("Content-Disposition", `attachment; filename="thetherian-install.sh"`)
	_, _ = response.Write([]byte(content))
}

func renderInstallScript(token, agentOrigin, enrollmentOrigin, pin, caDigest, binaryDigest, installerDigest string) string {
	return fmt.Sprintf(`#!/bin/sh
set -eu
umask 077
command -v curl >/dev/null 2>&1 || { echo "curl is required." >&2; exit 1; }
curl --disable --help all | grep -q -- --pinnedpubkey || { echo "curl SPKI pinning is required." >&2; exit 1; }
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT
pin='%s'
curl --disable --silent --show-error --proto '=https' --noproxy '*' --insecure --pinnedpubkey "$pin" --output "$workdir/ca.pem" '%s/api/enrollment/ca'
printf '%%s  %%s\n' '%s' "$workdir/ca.pem" | sha256sum -c -
curl --disable --silent --show-error --proto '=https' --noproxy '*' --cacert "$workdir/ca.pem" --pinnedpubkey "$pin" --output "$workdir/install.sh" '%s/api/deployment/install.sh'
printf '%%s  %%s\n' '%s' "$workdir/install.sh" | sha256sum -c -
chmod 700 "$workdir/install.sh"
printf '%%s\n' '%s' | sudo -n env THETHERIAN_SERVER_URL='%s' THETHERIAN_ENROLLMENT_URL='%s' THETHERIAN_UPGRADE_URL='%s' THETHERIAN_SERVER_CA_FILE="$workdir/ca.pem" THETHERIAN_SERVER_SPKI_PIN="$pin" THETHERIAN_AGENT_SHA256='%s' sh "$workdir/install.sh"
`, shellQuote(pin), enrollmentOrigin, caDigest, enrollmentOrigin, installerDigest, token, agentOrigin, enrollmentOrigin, agentOrigin, binaryDigest)
}

func sha256Hex(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

func shellQuote(value string) string {
	return strings.ReplaceAll(value, "'", "'\\''")
}

func (h *Handler) downloadAgentConfig(response http.ResponseWriter, request *http.Request) {
	content := strings.ReplaceAll(agentConfig, "__THETHERIAN_SERVER_ADDRESS__", h.configuredServerAddress())
	download("text/plain", "thetherian-agent.conf", content)(response, request)
}

func (h *Handler) configuredServerAddress() string {
	var address string
	if err := h.db.QueryRow(`SELECT value FROM settings WHERE key = 'server_address'`).Scan(&address); err == nil && validServerAddress(address) {
		return address
	}
	return h.serverAddress
}

func requestScheme(request *http.Request) string {
	if request.TLS != nil {
		return "https"
	}
	return "http"
}

func validServerAddress(value string) bool {
	value = strings.TrimSpace(value)
	if net.ParseIP(value) != nil {
		return true
	}
	if value == "" || strings.ContainsAny(value, "/ :\t\r\n") {
		return false
	}
	if len(value) > 253 || strings.HasPrefix(value, ".") || strings.HasSuffix(value, ".") {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, character := range label {
			if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') && character != '-' {
				return false
			}
		}
	}
	return true
}

func (h *Handler) deleteGroup(response http.ResponseWriter, request *http.Request) {
	result, err := h.db.Exec(`DELETE FROM groups WHERE id = ?`, request.PathValue("id"))
	if err != nil {
		serverError(response, err)
		return
	}
	changed, _ := result.RowsAffected()
	if changed == 0 {
		http.NotFound(response, request)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (h *Handler) setAgentGroups(response http.ResponseWriter, request *http.Request) {
	var input struct {
		GroupIDs []string `json:"group_ids"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	tx, err := h.db.Begin()
	if err != nil {
		serverError(response, err)
		return
	}
	if _, err = tx.Exec(`DELETE FROM agent_groups WHERE agent_id = ?`, request.PathValue("id")); err == nil {
		for _, groupID := range input.GroupIDs {
			if _, err = tx.Exec(`INSERT INTO agent_groups (agent_id, group_id) VALUES (?, ?)`, request.PathValue("id"), groupID); err != nil {
				break
			}
		}
	}
	if err != nil {
		_ = tx.Rollback()
		http.Error(response, "groups could not be assigned", http.StatusBadRequest)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (h *Handler) setAgentTags(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Tags []string `json:"tags"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	unique := map[string]bool{}
	tags := []string{}
	for _, tag := range input.Tags {
		tag = strings.TrimSpace(tag)
		if tag != "" && !unique[tag] {
			unique[tag] = true
			tags = append(tags, tag)
		}
	}
	var metadataJSON string
	if err := h.db.QueryRow(`SELECT metadata_json FROM agents WHERE id = ?`, request.PathValue("id")).Scan(&metadataJSON); err != nil {
		http.NotFound(response, request)
		return
	}
	metadata := map[string]any{}
	_ = json.Unmarshal([]byte(metadataJSON), &metadata)
	metadata["tags"] = tags
	encoded, _ := json.Marshal(metadata)
	if _, err := h.db.Exec(`UPDATE agents SET metadata_json = ?, updated_at = unixepoch() WHERE id = ?`, string(encoded), request.PathValue("id")); err != nil {
		serverError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func download(contentType, filename, content string) http.HandlerFunc {
	return func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", contentType)
		response.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		_, _ = response.Write([]byte(content))
	}
}

const agentConfig = `server_address=__THETHERIAN_SERVER_ADDRESS__
deployment_port=44322
connection_port=44323
poll_interval_minutes=1
certificate_directory=/var/lib/thetherian/certs
# tags=hypervisor
`

func decode(request *http.Request, target any) bool {
	return json.NewDecoder(request.Body).Decode(target) == nil
}
func jsonResponse(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(value)
}
func serverError(response http.ResponseWriter, err error) {
	http.Error(response, "internal server error", http.StatusInternalServerError)
	_ = err
}
func newID() string {
	value := make([]byte, 16)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
