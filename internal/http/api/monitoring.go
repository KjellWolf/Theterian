package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func (h *Handler) registerMonitoring(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/monitoring/connectors", h.listMonitoringConnectors)
	mux.HandleFunc("POST /api/monitoring/connectors", h.createMonitoringConnector)
	mux.HandleFunc("DELETE /api/monitoring/connectors/{id}", h.deleteMonitoringConnector)
	mux.HandleFunc("POST /api/monitoring/connectors/{id}/sync", h.syncMonitoringConnector)
	mux.HandleFunc("GET /api/monitoring/inventory", h.listMonitoringInventory)
	mux.HandleFunc("POST /api/monitoring/downtimes", h.createMonitoringDowntime)
	mux.HandleFunc("DELETE /api/monitoring/downtimes/{id}", h.deleteMonitoringDowntime)
}

type monitoringResource struct {
	ID    string         `json:"id"`
	Type  string         `json:"type"`
	Facts map[string]any `json:"facts"`
}

type monitoringConnector struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Kind    string         `json:"kind"`
	Config  map[string]any `json:"config"`
	Enabled bool           `json:"enabled"`
}

func (h *Handler) createMonitoringConnector(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Name   string         `json:"name"`
		Kind   string         `json:"kind"`
		Config map[string]any `json:"config"`
	}
	if !decode(request, &input) || strings.TrimSpace(input.Name) == "" || (input.Kind != "webhook" && input.Kind != "prometheus") {
		http.Error(response, "name and supported kind are required", http.StatusBadRequest)
		return
	}
	if input.Config == nil {
		input.Config = map[string]any{}
	}
	config, err := json.Marshal(input.Config)
	if err != nil {
		serverError(response, err)
		return
	}
	id := newID()
	if _, err := h.db.ExecContext(request.Context(), `INSERT INTO monitoring_connectors (id, name, kind, config_json) VALUES (?, ?, ?, ?)`, id, input.Name, input.Kind, string(config)); err != nil {
		http.Error(response, "connector name already exists", http.StatusConflict)
		return
	}
	jsonResponse(response, http.StatusCreated, map[string]any{"id": id, "name": input.Name, "kind": input.Kind, "enabled": true})
}

func (h *Handler) listMonitoringConnectors(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.QueryContext(request.Context(), `SELECT id, name, kind, config_json, enabled FROM monitoring_connectors ORDER BY name`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	items := []monitoringConnector{}
	for rows.Next() {
		var item monitoringConnector
		var config string
		var enabled int
		if err := rows.Scan(&item.ID, &item.Name, &item.Kind, &config, &enabled); err != nil {
			serverError(response, err)
			return
		}
		_ = json.Unmarshal([]byte(config), &item.Config)
		item.Enabled = enabled == 1
		items = append(items, item)
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) deleteMonitoringConnector(response http.ResponseWriter, request *http.Request) {
	result, err := h.db.ExecContext(request.Context(), `DELETE FROM monitoring_connectors WHERE id = ?`, request.PathValue("id"))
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

func (h *Handler) syncMonitoringConnector(response http.ResponseWriter, request *http.Request) {
	var connector monitoringConnector
	var config string
	var enabled int
	err := h.db.QueryRowContext(request.Context(), `SELECT id, name, kind, config_json, enabled FROM monitoring_connectors WHERE id = ?`, request.PathValue("id")).Scan(&connector.ID, &connector.Name, &connector.Kind, &config, &enabled)
	if errorsIsNoRows(err) {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	if enabled == 0 {
		http.Error(response, "connector disabled", http.StatusConflict)
		return
	}
	_ = json.Unmarshal([]byte(config), &connector.Config)
	resources, err := monitoringResources(request.Context(), connector)
	if err != nil {
		http.Error(response, err.Error(), http.StatusBadGateway)
		return
	}
	tx, err := h.db.BeginTx(request.Context(), nil)
	if err != nil {
		serverError(response, err)
		return
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, resource := range resources {
		facts, _ := json.Marshal(resource.Facts)
		if _, err := tx.ExecContext(request.Context(), `INSERT INTO monitoring_inventory (connector_id, resource_id, resource_type, facts_json, last_seen_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(connector_id, resource_id) DO UPDATE SET resource_type = excluded.resource_type, facts_json = excluded.facts_json, last_seen_at = excluded.last_seen_at`, connector.ID, resource.ID, resource.Type, string(facts), now); err != nil {
			serverError(response, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, map[string]any{"connector_id": connector.ID, "count": len(resources), "synced_at": now})
}

func monitoringResources(ctx context.Context, connector monitoringConnector) ([]monitoringResource, error) {
	raw, ok := connector.Config["resources"].([]any)
	if connector.Kind == "webhook" && ok {
		return decodeMonitoringResources(raw)
	}
	endpoint, _ := connector.Config["url"].(string)
	if endpoint == "" {
		return nil, fmt.Errorf("connector URL is required")
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			response, requestErr := (&http.Client{Timeout: 10 * time.Second}).Do(request)
			if requestErr == nil {
				body, readErr := io.ReadAll(io.LimitReader(response.Body, 4<<20))
				response.Body.Close()
				if response.StatusCode >= 200 && response.StatusCode < 300 && readErr == nil {
					var decoded []monitoringResource
					if json.Unmarshal(body, &decoded) == nil {
						return decoded, nil
					}
					var wrapped struct {
						Resources []monitoringResource `json:"resources"`
					}
					if json.Unmarshal(body, &wrapped) == nil {
						return wrapped.Resources, nil
					}
				}
				lastErr = fmt.Errorf("monitoring endpoint returned %s", response.Status)
			} else {
				lastErr = requestErr
			}
		} else {
			lastErr = err
		}
		time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
	}
	return nil, lastErr
}

func decodeMonitoringResources(raw []any) ([]monitoringResource, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var resources []monitoringResource
	if err := json.Unmarshal(data, &resources); err != nil {
		return nil, err
	}
	for _, resource := range resources {
		if resource.ID == "" {
			return nil, fmt.Errorf("monitoring resource id is required")
		}
	}
	return resources, nil
}

func (h *Handler) listMonitoringInventory(response http.ResponseWriter, request *http.Request) {
	rows, err := h.db.QueryContext(request.Context(), `SELECT i.connector_id, i.resource_id, i.resource_type, i.facts_json, i.last_seen_at, COALESCE((SELECT MAX(d.ends_at) FROM monitoring_downtimes d WHERE d.connector_id = i.connector_id AND d.resource_id = i.resource_id AND d.ends_at > unixepoch()), 0) FROM monitoring_inventory i ORDER BY i.resource_id`)
	if err != nil {
		serverError(response, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var connectorID, resourceID, resourceType, facts string
		var seen, downtime int64
		if err := rows.Scan(&connectorID, &resourceID, &resourceType, &facts, &seen, &downtime); err != nil {
			serverError(response, err)
			return
		}
		var decoded map[string]any
		_ = json.Unmarshal([]byte(facts), &decoded)
		items = append(items, map[string]any{"connector_id": connectorID, "resource_id": resourceID, "resource_type": resourceType, "facts": decoded, "last_seen_at": seen, "downtime_until": downtime})
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) createMonitoringDowntime(response http.ResponseWriter, request *http.Request) {
	var input struct {
		ConnectorID string `json:"connector_id"`
		ResourceID  string `json:"resource_id"`
		Reason      string `json:"reason"`
		EndsAt      int64  `json:"ends_at"`
	}
	if !decode(request, &input) || input.ConnectorID == "" || input.ResourceID == "" || input.EndsAt <= time.Now().Unix() {
		http.Error(response, "connector_id, resource_id and future ends_at are required", http.StatusBadRequest)
		return
	}
	id := newID()
	if _, err := h.db.ExecContext(request.Context(), `INSERT INTO monitoring_downtimes (id, connector_id, resource_id, reason, started_at, ends_at) VALUES (?, ?, ?, ?, unixepoch(), ?)`, id, input.ConnectorID, input.ResourceID, input.Reason, input.EndsAt); err != nil {
		http.Error(response, "connector or resource not found", http.StatusBadRequest)
		return
	}
	jsonResponse(response, http.StatusCreated, map[string]any{"id": id, "ends_at": input.EndsAt})
}

func (h *Handler) deleteMonitoringDowntime(response http.ResponseWriter, request *http.Request) {
	result, err := h.db.ExecContext(request.Context(), `DELETE FROM monitoring_downtimes WHERE id = ?`, request.PathValue("id"))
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

func errorsIsNoRows(err error) bool { return err == sql.ErrNoRows }
