package api

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"thetherian/internal/library"
	"thetherian/internal/modules"
)

const maxLibraryImportBytes = 4 << 20

func (h *Handler) registerLibrary(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/library/modules", h.listLibraryModules)
	mux.HandleFunc("GET /api/library/builtin-modules", h.listBuiltinModules)
	mux.HandleFunc("GET /api/library/modules/{name}/versions", h.listLibraryModuleVersions)
	mux.HandleFunc("GET /api/library/modules/{name}/export", h.exportLibraryModule)
	mux.HandleFunc("DELETE /api/library/modules/{name}", h.deleteLibraryModule)
	mux.HandleFunc("GET /api/library/runbooks", h.listLibraryRunbooks)
	mux.HandleFunc("GET /api/library/runbooks/{name}/versions", h.listLibraryRunbookVersions)
	mux.HandleFunc("GET /api/library/runbooks/{name}/export", h.exportLibraryRunbook)
	mux.HandleFunc("POST /api/library/runbooks/{name}/run", h.runLibraryRunbook)
	mux.HandleFunc("POST /api/library/import", h.importLibrary)
	mux.HandleFunc("POST /api/library/runbook/parse", h.parseLibraryRunbook)
	mux.HandleFunc("POST /api/library/runbook/render", h.renderLibraryRunbook)
	h.registerLibraryConfigs(mux)
	h.registerLibrarySchedules(mux)
}

func (h *Handler) libraryStore() *library.Store {
	return library.NewStore(h.db)
}

func (h *Handler) listBuiltinModules(response http.ResponseWriter, _ *http.Request) {
	jsonResponse(response, http.StatusOK, modules.BuiltinModules())
}

func (h *Handler) listLibraryModules(response http.ResponseWriter, request *http.Request) {
	items, err := h.libraryStore().ListModules(request.Context())
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) listLibraryModuleVersions(response http.ResponseWriter, request *http.Request) {
	items, err := h.libraryStore().ModuleVersions(request.Context(), request.PathValue("name"))
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) exportLibraryModule(response http.ResponseWriter, request *http.Request) {
	version, ok := versionParam(response, request)
	if !ok {
		return
	}
	name := request.PathValue("name")
	content, err := h.libraryStore().ExportModule(request.Context(), name, version)
	if errors.Is(err, library.ErrNotFound) {
		http.Error(response, "module not found", http.StatusNotFound)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	writeYAMLDocument(response, name, content)
}

func (h *Handler) deleteLibraryModule(response http.ResponseWriter, request *http.Request) {
	err := h.libraryStore().DeleteModule(request.Context(), request.PathValue("name"))
	if errors.Is(err, library.ErrNotFound) {
		http.Error(response, "module not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, library.ErrInUse) {
		http.Error(response, "module is used by a runbook", http.StatusConflict)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listLibraryRunbooks(response http.ResponseWriter, request *http.Request) {
	items, err := h.libraryStore().ListRunbooks(request.Context())
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) listLibraryRunbookVersions(response http.ResponseWriter, request *http.Request) {
	items, err := h.libraryStore().RunbookVersions(request.Context(), request.PathValue("name"))
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) exportLibraryRunbook(response http.ResponseWriter, request *http.Request) {
	version, ok := versionParam(response, request)
	if !ok {
		return
	}
	name := request.PathValue("name")
	export, err := h.libraryStore().ExportRunbook(request.Context(), name, version)
	if errors.Is(err, library.ErrNotFound) {
		http.Error(response, "runbook not found", http.StatusNotFound)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	if request.URL.Query().Get("format") == "runbook" {
		bundle, err := library.ParseBundle(export.Content)
		if err != nil {
			serverError(response, err)
			return
		}
		content, err := library.MarshalRunbook(bundle.Runbook)
		if err != nil {
			serverError(response, err)
			return
		}
		writeYAMLDocument(response, name, content)
		return
	}
	writeYAMLDocument(response, name, export.Content)
}

// parseLibraryRunbook splits an import text into its runbook and the remaining module documents.
func (h *Handler) parseLibraryRunbook(response http.ResponseWriter, request *http.Request) {
	content, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxLibraryImportBytes))
	if err != nil {
		http.Error(response, "YAML konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	runbook, rest, err := library.SplitImport(content)
	if err != nil {
		http.Error(response, "Runbook ungültig: "+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]any{"runbook": runbook, "rest": rest})
}

// renderLibraryRunbook turns an edited runbook back into import text and validates the result.
func (h *Handler) renderLibraryRunbook(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Runbook library.Runbook `json:"runbook"`
		Rest    string          `json:"rest"`
	}
	if !decode(request, &input) {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	content, err := library.JoinImport(input.Runbook, input.Rest)
	if err != nil {
		http.Error(response, "Runbook ungültig: "+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]string{"yaml": string(content)})
}

func (h *Handler) importLibrary(response http.ResponseWriter, request *http.Request) {
	content, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxLibraryImportBytes))
	if err != nil {
		http.Error(response, "YAML konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	dryRun := boolParam(request, "dry_run")
	confirm := boolParam(request, "confirm")
	report, err := h.libraryStore().Import(request.Context(), content, dryRun, confirm)
	var validation *library.ValidationError
	if errors.As(err, &validation) {
		http.Error(response, "Import ungültig: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	status := http.StatusOK
	switch {
	case report.Conflict():
		status = http.StatusConflict
	case len(report.Missing) > 0:
		status = http.StatusUnprocessableEntity
	}
	jsonResponse(response, status, report)
}

func (h *Handler) runLibraryRunbook(response http.ResponseWriter, request *http.Request) {
	var input struct {
		TargetType string `json:"target_type"`
		TargetID   string `json:"target_id"`
		Version    int    `json:"version"`
	}
	if !decode(request, &input) || (input.TargetType != "agent" && input.TargetType != "group") || input.TargetID == "" {
		http.Error(response, "target_type and target_id are required", http.StatusBadRequest)
		return
	}
	export, err := h.libraryStore().ExportRunbook(request.Context(), request.PathValue("name"), input.Version)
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
	taskID, runCount, err := h.createLibraryTask(request.Context(), export, input.TargetType, input.TargetID)
	if err != nil {
		http.Error(response, "task could not be created", http.StatusBadRequest)
		return
	}
	jsonResponse(response, http.StatusCreated, map[string]any{"id": taskID, "status": "queued", "target_type": input.TargetType, "target_id": input.TargetID, "run_count": runCount, "runbook": export.Name, "runbook_version": export.Version})
}

// createLibraryTask queues one run of a runbook version for an agent or group. Manual and scheduled runs both use it.
func (h *Handler) createLibraryTask(ctx context.Context, export library.RunbookExport, targetType, targetID string) (string, int, error) {
	taskID := newID()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	if _, err = tx.Exec(`INSERT INTO tasks (id, play_id, play_version, content_yaml, status, target_type, target_id, created_by) VALUES (?, ?, (SELECT COALESCE(MAX(version), 1) FROM play_versions WHERE play_id = ?), ?, 'queued', ?, ?, 'web')`, taskID, export.PlayID, export.PlayID, string(export.Content), targetType, targetID); err == nil {
		err = h.createTaskRuns(tx, taskID, targetType, targetID, nil)
	}
	if err != nil {
		_ = tx.Rollback()
		return "", 0, err
	}
	if err = tx.Commit(); err != nil {
		return "", 0, err
	}
	var runCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_runs WHERE task_id = ?`, taskID).Scan(&runCount); err != nil {
		return "", 0, err
	}
	return taskID, runCount, nil
}

func (h *Handler) targetExists(ctx context.Context, targetType, targetID string) bool {
	var count int
	query := `SELECT COUNT(*) FROM groups WHERE id = ?`
	if targetType == "agent" {
		query = `SELECT COUNT(*) FROM agents a WHERE a.id = ? AND a.status IN ('approved', 'active', 'offline') AND NOT EXISTS (SELECT 1 FROM agent_certificates c WHERE c.agent_id = a.id AND c.fingerprint = a.certificate_fingerprint AND c.revoked_at IS NOT NULL)`
	}
	if err := h.db.QueryRowContext(ctx, query, targetID).Scan(&count); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return count == 1
}

func versionParam(response http.ResponseWriter, request *http.Request) (int, bool) {
	raw := strings.TrimSpace(request.URL.Query().Get("version"))
	if raw == "" {
		return 0, true
	}
	version, err := strconv.Atoi(raw)
	if err != nil || version < 1 {
		http.Error(response, "version muss eine positive Zahl sein", http.StatusBadRequest)
		return 0, false
	}
	return version, true
}

func boolParam(request *http.Request, name string) bool {
	value := request.URL.Query().Get(name)
	return value == "1" || value == "true"
}

func writeYAMLDocument(response http.ResponseWriter, name string, content []byte) {
	response.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	response.Header().Set("Content-Disposition", `attachment; filename="`+name+`.yaml"`)
	_, _ = response.Write(content)
}
