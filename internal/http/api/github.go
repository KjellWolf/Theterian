package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	gh "thetherian/internal/github"
	"thetherian/internal/library"
)

func (h *Handler) registerGitHub(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/github/sync", h.githubSync)
	mux.HandleFunc("GET /api/github/sync", h.listGitHubSyncs)
	mux.HandleFunc("GET /api/github/sync/{id}", h.githubSyncStatus)
}

type githubSyncInput struct {
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Token      string `json:"token"`
	APIBase    string `json:"api_base"`
}

func (h *Handler) githubSync(response http.ResponseWriter, request *http.Request) {
	var input githubSyncInput
	if !decode(request, &input) || strings.TrimSpace(input.Repository) == "" || strings.TrimSpace(input.Ref) == "" {
		http.Error(response, "repository and ref are required", http.StatusBadRequest)
		return
	}
	id := newID()
	now := time.Now().Unix()
	if _, err := h.db.ExecContext(request.Context(), `INSERT INTO github_syncs (id, repository, git_ref, status, started_at) VALUES (?, ?, ?, 'pending', ?)`, id, input.Repository, input.Ref, now); err != nil {
		serverError(response, err)
		return
	}
	client := gh.Client{APIBase: input.APIBase, Token: input.Token}
	imported, err := client.Sync(request.Context(), input.Repository, input.Ref, func(content []byte) (string, error) {
		bundle, err := library.ParseBundle(content)
		if err != nil {
			return "", err
		}
		report, err := h.libraryStore().Import(request.Context(), content, false, true)
		if err != nil {
			return "", err
		}
		if report.Runbook == "" {
			return "", errors.New("bundle contains no runbook")
		}
		_, err = h.db.ExecContext(request.Context(), `UPDATE plays SET source_type = 'github', repository = ?, git_ref = ?, file_path = ?, updated_at = unixepoch() WHERE name = ?`, input.Repository, input.Ref, bundle.Runbook.Name+".yaml", report.Runbook)
		return report.Runbook, err
	})
	status := "completed"
	errorText := ""
	if err != nil {
		status, errorText = "failed", err.Error()
	}
	if _, updateErr := h.db.ExecContext(request.Context(), `UPDATE github_syncs SET status = ?, imported_count = ?, error = ?, finished_at = unixepoch() WHERE id = ?`, status, len(imported), errorText, id); updateErr != nil {
		serverError(response, updateErr)
		return
	}
	code := http.StatusOK
	if err != nil {
		code = http.StatusBadGateway
	}
	jsonResponse(response, code, map[string]any{"id": id, "status": status, "imported_count": len(imported), "error": errorText})
}

func (h *Handler) listGitHubSyncs(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.QueryContext(request.Context(), `SELECT id, repository, git_ref, status, imported_count, error, started_at, finished_at FROM github_syncs ORDER BY started_at DESC`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, repository, ref, status, errorText string
		var count, started int64
		var finished sql.NullInt64
		if err := rows.Scan(&id, &repository, &ref, &status, &count, &errorText, &started, &finished); err != nil {
			serverError(response, err)
			return
		}
		items = append(items, map[string]any{"id": id, "repository": repository, "ref": ref, "status": status, "imported_count": count, "error": errorText, "started_at": started, "finished_at": nullableInt(finished)})
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) githubSyncStatus(response http.ResponseWriter, request *http.Request) {
	var repository, ref, status, errorText string
	var count, started int64
	var finished sql.NullInt64
	err := h.db.QueryRowContext(request.Context(), `SELECT repository, git_ref, status, imported_count, error, started_at, finished_at FROM github_syncs WHERE id = ?`, request.PathValue("id")).Scan(&repository, &ref, &status, &count, &errorText, &started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]any{"id": request.PathValue("id"), "repository": repository, "ref": ref, "status": status, "imported_count": count, "error": errorText, "started_at": started, "finished_at": nullableInt(finished)})
}

func nullableInt(value sql.NullInt64) any {
	if value.Valid {
		return value.Int64
	}
	return nil
}
