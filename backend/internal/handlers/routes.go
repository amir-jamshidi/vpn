package handlers

import (
	"net/http"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	if err := xray.ValidateListenerPort(req.ListenPort); err != nil {
		writeError(w, http.StatusBadRequest, "listen_port invalid: "+err.Error())
		return
	}
	// P0-06: Keep route traffic multiplier at 1.0 until per-listener usage attribution is implemented.
	req.TrafficMultiplier = 1.0

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var id uuid.UUID
	err := pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO node_routes (name, iran_node_id, foreign_node_id, listen_port, traffic_multiplier, is_active, priority)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id
		`, req.Name, req.IranNodeID, req.ForeignNodeID, req.ListenPort, req.TrafficMultiplier, isActive, req.Priority).Scan(&id); err != nil {
			return err
		}
		iranID := req.IranNodeID
		return services.EnqueueSyncJobTx(r.Context(), tx, &iranID, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to create route (check duplicate port on Iran node): "+err.Error())
		return
	}

	h.RecordAudit(r.Context(), "route_created", "route", id.String(), map[string]any{"name": req.Name, "port": req.ListenPort})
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
	if req.ListenPort == 0 {
		req.ListenPort = existing.ListenPort
	}
	if err := xray.ValidateListenerPort(req.ListenPort); err != nil {
		writeError(w, http.StatusBadRequest, "listen_port invalid: "+err.Error())
		return
	}
	req.TrafficMultiplier = 1.0

	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			UPDATE node_routes
			SET name=$1, iran_node_id=$2, foreign_node_id=$3, listen_port=$4,
			    traffic_multiplier=$5, is_active=$6, priority=$7, updated_at=NOW()
			WHERE id=$8
		`, req.Name, req.IranNodeID, req.ForeignNodeID, req.ListenPort, req.TrafficMultiplier, req.IsActive, req.Priority, id); err != nil {
			return err
		}
		iranID := req.IranNodeID
		if err := services.EnqueueSyncJobTx(r.Context(), tx, &iranID, nil, "full_sync"); err != nil {
			return err
		}
		if existing.IranNodeID != req.IranNodeID {
			oldID := existing.IranNodeID
			return services.EnqueueSyncJobTx(r.Context(), tx, &oldID, nil, "full_sync")
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "route_updated", "route", id.String(), map[string]any{"name": req.Name, "port": req.ListenPort, "is_active": req.IsActive})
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

	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `DELETE FROM node_routes WHERE id = $1`, id); err != nil {
			return err
		}
		iranID := existing.IranNodeID
		return services.EnqueueSyncJobTx(r.Context(), tx, &iranID, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "route_deleted", "route", id.String(), map[string]any{"name": existing.Name})
	syncErr := h.VPN.SyncNodeConfig(r.Context(), existing.IranNodeID)
	resp := map[string]any{"status": "deleted", "synced": syncErr == nil}
	if syncErr != nil {
		resp["sync_warning"] = syncErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}
