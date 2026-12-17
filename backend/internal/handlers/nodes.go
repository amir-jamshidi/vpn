package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (h *Handler) ListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := h.VPN.ListNodes(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if nodes == nil {
		nodes = []models.Node{}
	}
	writeJSON(w, http.StatusOK, nodes)
}

func (h *Handler) GenerateRealityKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := xray.GenerateRealityKeys()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, keys)
}

func (h *Handler) CreateNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string               `json:"name"`
		Role              string               `json:"role"`
		Region            string               `json:"region"`
		PublicIP          string               `json:"public_ip"`
		Domain            string               `json:"domain"`
		AgentPort         int                  `json:"agent_port"`
		AgentToken        string               `json:"agent_token"`
		XrayPort          int                  `json:"xray_port"`
		Protocol          string               `json:"protocol"`
		ProtocolConfig    models.RealityConfig `json:"protocol_config"`
		TrafficMultiplier float64              `json:"traffic_multiplier"`
		UpstreamNodeID    *uuid.UUID           `json:"upstream_node_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == "" || req.PublicIP == "" || (req.Role != "iran_edge" && req.Role != "foreign_exit") {
		writeError(w, http.StatusBadRequest, "name, public_ip, and valid role (iran_edge | foreign_exit) are required")
		return
	}
	if req.AgentPort == 0 {
		req.AgentPort = 8443
	}
	if req.XrayPort == 0 {
		req.XrayPort = 443
	}
	if req.Protocol == "" {
		req.Protocol = "vless_reality"
	}
	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}
	if req.AgentToken == "" {
		tok, err := auth.GenerateSecureToken(24)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "token gen failed")
			return
		}
		req.AgentToken = tok
	}

	// Auto-generate Reality keys if omitted
	if req.ProtocolConfig.PrivateKey == "" || req.ProtocolConfig.PublicKey == "" {
		keys, err := xray.GenerateRealityKeys()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "reality keygen failed")
			return
		}
		req.ProtocolConfig.PrivateKey = keys.PrivateKey
		req.ProtocolConfig.PublicKey = keys.PublicKey
		if req.ProtocolConfig.ShortID == "" {
			req.ProtocolConfig.ShortID = keys.ShortID
		}
	}
	if req.ProtocolConfig.SNI == "" {
		req.ProtocolConfig.SNI = "www.microsoft.com"
	}
	if req.ProtocolConfig.Dest == "" {
		req.ProtocolConfig.Dest = req.ProtocolConfig.SNI + ":443"
	}
	if req.ProtocolConfig.Fingerprint == "" {
		req.ProtocolConfig.Fingerprint = "chrome"
	}
	if req.ProtocolConfig.Flow == "" {
		req.ProtocolConfig.Flow = "xtls-rprx-vision"
	}
	if req.Role == "foreign_exit" && req.ProtocolConfig.BridgeUUID == "" {
		req.ProtocolConfig.BridgeUUID = uuid.NewString()
	}

	cfgJSON, _ := json.Marshal(req.ProtocolConfig)

	var id uuid.UUID
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO nodes (
			name, role, region, public_ip, domain, agent_port, agent_token,
			xray_port, protocol, protocol_config, traffic_multiplier, upstream_node_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id
	`, req.Name, req.Role, req.Region, req.PublicIP, req.Domain, req.AgentPort, req.AgentToken,
		req.XrayPort, req.Protocol, cfgJSON, req.TrafficMultiplier, req.UpstreamNodeID).Scan(&id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	node, _ := h.VPN.GetNodeByID(r.Context(), id)
	writeJSON(w, http.StatusCreated, node)
}

func (h *Handler) UpdateNode(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}

	var req struct {
		Name              string           `json:"name"`
		Region            string           `json:"region"`
		PublicIP          string           `json:"public_ip"`
		Domain            string           `json:"domain"`
		AgentPort         int              `json:"agent_port"`
		AgentToken        string           `json:"agent_token"`
		XrayPort          int              `json:"xray_port"`
		TrafficMultiplier float64          `json:"traffic_multiplier"`
		UpstreamNodeID    *uuid.UUID       `json:"upstream_node_id"`
		IsActive          bool             `json:"is_active"`
		ProtocolConfig    *json.RawMessage `json:"protocol_config"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}

	if req.ProtocolConfig != nil {
		_, err = h.DB.Pool.Exec(r.Context(), `
			UPDATE nodes
			SET name=$1, region=$2, public_ip=$3, domain=$4, agent_port=$5,
			    agent_token=CASE WHEN $6 != '' THEN $6 ELSE agent_token END,
			    xray_port=$7, traffic_multiplier=$8, upstream_node_id=$9, is_active=$10,
			    protocol_config=$11, updated_at=NOW()
			WHERE id=$12
		`, req.Name, req.Region, req.PublicIP, req.Domain, req.AgentPort, req.AgentToken,
			req.XrayPort, req.TrafficMultiplier, req.UpstreamNodeID, req.IsActive, *req.ProtocolConfig, id)
	} else {
		_, err = h.DB.Pool.Exec(r.Context(), `
			UPDATE nodes
			SET name=$1, region=$2, public_ip=$3, domain=$4, agent_port=$5,
			    agent_token=CASE WHEN $6 != '' THEN $6 ELSE agent_token END,
			    xray_port=$7, traffic_multiplier=$8, upstream_node_id=$9, is_active=$10,
			    updated_at=NOW()
			WHERE id=$11
		`, req.Name, req.Region, req.PublicIP, req.Domain, req.AgentPort, req.AgentToken,
			req.XrayPort, req.TrafficMultiplier, req.UpstreamNodeID, req.IsActive, id)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Keep primary route in sync if Iran Edge's default upstream_node_id was changed via Edit Node
	if req.UpstreamNodeID != nil {
		_, _ = h.DB.Pool.Exec(r.Context(), `
			UPDATE node_routes
			SET foreign_node_id = $1, updated_at = NOW()
			WHERE iran_node_id = $2 AND listen_port = $3
		`, *req.UpstreamNodeID, id, req.XrayPort)
	}

	node, _ := h.VPN.GetNodeByID(r.Context(), id)
	writeJSON(w, http.StatusOK, node)
}

func (h *Handler) DeleteNode(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	_, err = h.DB.Pool.Exec(r.Context(), `DELETE FROM nodes WHERE id = $1`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) TriggerNodeHealthCheck(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	node, err := h.VPN.GetNodeByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	checkErr := h.VPN.CheckNodeHealth(r.Context(), node)
	if node.Role == "iran_edge" && checkErr == nil {
		h.VPN.ProbeIranRoutes(r.Context(), node)
	}
	updated, _ := h.VPN.GetNodeByID(r.Context(), id)
	resp := map[string]any{"node": updated}
	if checkErr != nil {
		resp["error"] = checkErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) SyncNode(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	if err := h.VPN.SyncNodeConfig(r.Context(), id); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "synced"})
}

func (h *Handler) NodeKillSwitch(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var req struct {
		Kill bool `json:"kill"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	agentErr := h.VPN.SetNodeKillSwitch(r.Context(), id, req.Kill)
	updated, _ := h.VPN.GetNodeByID(r.Context(), id)
	resp := map[string]any{"node": updated}
	if agentErr != nil {
		resp["warning"] = agentErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) RestartNodeXray(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	node, err := h.VPN.GetNodeByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	if err := h.VPN.Agent.RestartXray(r.Context(), node); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restarted"})
}

func (h *Handler) NodeHealthLogs(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, node_id, status, latency_ms, tunnel_ok, cpu_percent, ram_percent, error_message, checked_at
		FROM node_health_logs WHERE node_id = $1 ORDER BY checked_at DESC LIMIT 50
	`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var logs []models.NodeHealthLog
	for rows.Next() {
		var l models.NodeHealthLog
		if rows.Scan(&l.ID, &l.NodeID, &l.Status, &l.LatencyMs, &l.TunnelOK, &l.CPUPercent, &l.RAMPercent, &l.ErrorMessage, &l.CheckedAt) == nil {
			logs = append(logs, l)
		}
	}
	if logs == nil {
		logs = []models.NodeHealthLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}
