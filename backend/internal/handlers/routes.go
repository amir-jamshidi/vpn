package handlers

import (
	"net/http"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (h *Handler) ListRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := h.VPN.ListRoutes(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if routes == nil {
		routes = []models.NodeRoute{}
	}
	writeJSON(w, http.StatusOK, routes)
}

func (h *Handler) CreateRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string    `json:"name"`
		IranNodeID        uuid.UUID `json:"iran_node_id"`
		ForeignNodeID     uuid.UUID `json:"foreign_node_id"`
		ListenPort        int       `json:"listen_port"`
		TrafficMultiplier float64   `json:"traffic_multiplier"`
		IsActive          *bool     `json:"is_active"`
		Priority          int       `json:"priority"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == "" || req.IranNodeID == uuid.Nil || req.ForeignNodeID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "name, iran_node_id, and foreign_node_id are required")
		return
	}
	if req.ListenPort < 1 || req.ListenPort > 65535 {
		writeError(w, http.StatusBadRequest, "listen_port must be between 1 and 65535")
		return
	}
	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var id uuid.UUID
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO node_routes (name, iran_node_id, foreign_node_id, listen_port, traffic_multiplier, is_active, priority)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, req.Name, req.IranNodeID, req.ForeignNodeID, req.ListenPort, req.TrafficMultiplier, isActive, req.Priority).Scan(&id)
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to create route (check duplicate port on Iran node): "+err.Error())
		return
	}

	// Best-effort live sync of Iran Edge node so the new port/tunnel goes live immediately
	syncErr := h.VPN.SyncNodeConfig(r.Context(), req.IranNodeID)
	route, _ := h.VPN.GetRouteByID(r.Context(), id)
	resp := map[string]any{"route": route, "synced": syncErr == nil}
	if syncErr != nil {
		resp["sync_warning"] = syncErr.Error()
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Handler) UpdateRoute(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid route id")
		return
	}

	existing, err := h.VPN.GetRouteByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "route not found")
		return
	}

	var req struct {
		Name              string    `json:"name"`
		IranNodeID        uuid.UUID `json:"iran_node_id"`
		ForeignNodeID     uuid.UUID `json:"foreign_node_id"`
		ListenPort        int       `json:"listen_port"`
		TrafficMultiplier float64   `json:"traffic_multiplier"`
		IsActive          bool      `json:"is_active"`
		Priority          int       `json:"priority"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Name == "" {
		req.Name = existing.Name
	}
	if req.IranNodeID == uuid.Nil {
		req.IranNodeID = existing.IranNodeID
	}
	if req.ForeignNodeID == uuid.Nil {
		req.ForeignNodeID = existing.ForeignNodeID
	}
	if req.ListenPort < 1 || req.ListenPort > 65535 {
		req.ListenPort = existing.ListenPort
	}
	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}

	_, err = h.DB.Pool.Exec(r.Context(), `
		UPDATE node_routes
		SET name=$1, iran_node_id=$2, foreign_node_id=$3, listen_port=$4,
		    traffic_multiplier=$5, is_active=$6, priority=$7, updated_at=NOW()
		WHERE id=$8
	`, req.Name, req.IranNodeID, req.ForeignNodeID, req.ListenPort, req.TrafficMultiplier, req.IsActive, req.Priority, id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Sync affected Iran node(s)
	syncErr := h.VPN.SyncNodeConfig(r.Context(), req.IranNodeID)
	if existing.IranNodeID != req.IranNodeID {
		_ = h.VPN.SyncNodeConfig(r.Context(), existing.IranNodeID)
	}

	updated, _ := h.VPN.GetRouteByID(r.Context(), id)
	resp := map[string]any{"route": updated, "synced": syncErr == nil}
	if syncErr != nil {
		resp["sync_warning"] = syncErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) DeleteRoute(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid route id")
		return
	}
	existing, err := h.VPN.GetRouteByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "route not found")
		return
	}

	if _, err := h.DB.Pool.Exec(r.Context(), `DELETE FROM node_routes WHERE id = $1`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	syncErr := h.VPN.SyncNodeConfig(r.Context(), existing.IranNodeID)
	resp := map[string]any{"status": "deleted", "synced": syncErr == nil}
	if syncErr != nil {
		resp["sync_warning"] = syncErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}
