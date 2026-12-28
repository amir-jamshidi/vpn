package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

// GetTopologyLayout returns versioned visual coordinates & viewport independently from authoritative node/link state.
func (h *Handler) GetTopologyLayout(w http.ResponseWriter, r *http.Request) {
	var layout models.TopologyLayout
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, version, nodes_json, viewport_json, updated_at
		FROM topology_layouts WHERE id = 'default'
	`).Scan(&layout.ID, &layout.Version, &layout.NodesJSON, &layout.ViewportJSON, &layout.UpdatedAt)
	if err != nil {
		layout = models.TopologyLayout{
			ID:           "default",
			Version:      1,
			NodesJSON:    json.RawMessage(`{}`),
			ViewportJSON: json.RawMessage(`{"x":0,"y":0,"zoom":1}`),
		}
	}
	writeJSON(w, http.StatusOK, layout)
}

// UpdateTopologyLayout saves visual coordinates and viewport with optimistic version concurrency control.
// Saving positions NEVER deploys infrastructure changes or mutates authoritative node/link records.
func (h *Handler) UpdateTopologyLayout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExpectedVersion int64           `json:"expected_version"`
		NodesJSON       json.RawMessage `json:"nodes_json"`
		ViewportJSON    json.RawMessage `json:"viewport_json"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid layout payload")
		return
	}
	if len(req.NodesJSON) == 0 || !json.Valid(req.NodesJSON) {
		writeError(w, http.StatusBadRequest, "nodes_json must be valid JSON")
		return
	}
	if len(req.ViewportJSON) == 0 || !json.Valid(req.ViewportJSON) {
		req.ViewportJSON = json.RawMessage(`{"x":0,"y":0,"zoom":1}`)
	}

	var adminID *uuid.UUID
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.AdminID != uuid.Nil {
		id := claims.AdminID
		adminID = &id
	}

	var updated models.TopologyLayout
	err := h.DB.Pool.QueryRow(r.Context(), `
		UPDATE topology_layouts
		SET version = version + 1,
		    nodes_json = $1,
		    viewport_json = $2,
		    updated_by = $3,
		    updated_at = NOW()
		WHERE id = 'default' AND ($4 = 0 OR version = $4)
		RETURNING id, version, nodes_json, viewport_json, updated_at
	`, req.NodesJSON, req.ViewportJSON, adminID, req.ExpectedVersion).Scan(
		&updated.ID, &updated.Version, &updated.NodesJSON, &updated.ViewportJSON, &updated.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusConflict, "layout version conflict; reload latest positions before saving")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
