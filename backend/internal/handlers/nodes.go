package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	// P0-03: Redact agent tokens, REALITY private keys, and bridge secrets from list views.
	for i := range nodes {
		nodes[i].RedactSecrets()
	}
	writeJSON(w, http.StatusOK, nodes)
}

func (h *Handler) RevealNodeToken(w http.ResponseWriter, r *http.Request) {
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
	h.RecordAudit(r.Context(), "node_token_revealed", "node", id.String(), map[string]any{"name": node.Name})
	writeJSON(w, http.StatusOK, map[string]string{
		"node_id":     node.ID.String(),
		"agent_token": node.AgentToken,
	})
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
		ListenBindIP      string               `json:"listen_bind_ip"`
		AgentPort         int                  `json:"agent_port"`
		AgentToken        string               `json:"agent_token"`
		XrayPort          int                  `json:"xray_port"`
		Protocol          string               `json:"protocol"`
		ProtocolConfig    models.RealityConfig `json:"protocol_config"`
		TrafficMultiplier float64              `json:"traffic_multiplier"`
		UpstreamNodeID    *uuid.UUID           `json:"upstream_node_id"`
		AllowDirectExit   bool                 `json:"allow_direct_exit"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == "" || req.PublicIP == "" || (req.Role != "iran_edge" && req.Role != "foreign_exit") {
		writeError(w, http.StatusBadRequest, "name, public_ip, and valid role (iran_edge | foreign_exit) are required")
		return
	}
	// P0-01: Reject quarantined CFWorkerHost/CFWorkerPath
	if req.ProtocolConfig.CFWorkerHost != "" || req.ProtocolConfig.CFWorkerPath != "" {
		writeError(w, http.StatusBadRequest, "cf_worker_host is quarantined and rejected")
		return
	}
	if req.AgentPort == 0 {
		req.AgentPort = 8443
	}
	if req.XrayPort == 0 {
		req.XrayPort = 443
	}
	// P0-02/03: Reject reserved port collisions
	if err := xray.ValidateListenerPort(req.XrayPort); err != nil {
		writeError(w, http.StatusBadRequest, "xray_port invalid: "+err.Error())
		return
	}
	if req.ListenBindIP == "" {
		req.ListenBindIP = "0.0.0.0"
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
	if err := xray.ValidateRealityConfig(req.ProtocolConfig); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// P0-03: Always provision a dedicated bridge secret for foreign_exit nodes (never reuse node ID).
	bridgeSecret := ""
	if req.Role == "foreign_exit" {
		bs, err := auth.GenerateSecureToken(32)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "bridge secret gen failed")
			return
		}
		bridgeSecret = bs
		req.ProtocolConfig.BridgeUUID = bs
	}

	cfgJSON, _ := json.Marshal(req.ProtocolConfig)

	var id uuid.UUID
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO nodes (
			name, role, region, public_ip, domain, listen_bind_ip, agent_port, agent_token, bridge_secret,
			xray_port, protocol, protocol_config, traffic_multiplier, upstream_node_id, allow_direct_exit
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		RETURNING id
	`, req.Name, req.Role, req.Region, req.PublicIP, req.Domain, req.ListenBindIP, req.AgentPort, req.AgentToken, bridgeSecret,
		req.XrayPort, req.Protocol, cfgJSON, req.TrafficMultiplier, req.UpstreamNodeID, req.AllowDirectExit).Scan(&id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "node_created", "node", id.String(), map[string]any{"name": req.Name, "role": req.Role})
	node, _ := h.VPN.GetNodeByID(r.Context(), id)
	// Return agent_token once on creation so operator can configure the agent; redact private/bridge keys.
	if node != nil {
		tok := node.AgentToken
		node.RedactSecrets()
		node.AgentToken = tok
	}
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
		ListenBindIP      string           `json:"listen_bind_ip"`
		AgentPort         int              `json:"agent_port"`
		AgentToken        string           `json:"agent_token"`
		XrayPort          int              `json:"xray_port"`
		TrafficMultiplier float64          `json:"traffic_multiplier"`
		UpstreamNodeID    *uuid.UUID       `json:"upstream_node_id"`
		AllowDirectExit   *bool            `json:"allow_direct_exit"`
		IsActive          bool             `json:"is_active"`
		ProtocolConfig    *json.RawMessage `json:"protocol_config"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := xray.ValidateListenerPort(req.XrayPort); err != nil {
		writeError(w, http.StatusBadRequest, "xray_port invalid: "+err.Error())
		return
	}
	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}

	existing, err := h.VPN.GetNodeByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	listenBindIP := req.ListenBindIP
	if listenBindIP == "" {
		listenBindIP = existing.ListenBindIP
		if listenBindIP == "" {
			listenBindIP = "0.0.0.0"
		}
	}
	allowDirect := existing.AllowDirectExit
	if req.AllowDirectExit != nil {
		allowDirect = *req.AllowDirectExit
	}

	var mergedProtocolConfig json.RawMessage
	if req.ProtocolConfig != nil {
		// Preserve existing private_key and bridge_uuid if client sent redacted blanks
		var incoming models.RealityConfig
		if err := json.Unmarshal(*req.ProtocolConfig, &incoming); err != nil {
			writeError(w, http.StatusBadRequest, "invalid protocol_config JSON")
			return
		}
		if incoming.CFWorkerHost != "" || incoming.CFWorkerPath != "" {
			writeError(w, http.StatusBadRequest, "cf_worker_host is quarantined and rejected")
			return
		}
		cur := existing.ParseRealityConfig()
		if incoming.PrivateKey == "" {
			incoming.PrivateKey = cur.PrivateKey
		}
		if incoming.PublicKey == "" {
			incoming.PublicKey = cur.PublicKey
		}
		if incoming.ShortID == "" {
			incoming.ShortID = cur.ShortID
		}
		if incoming.BridgeUUID == "" {
			incoming.BridgeUUID = cur.BridgeUUID
		}
		if incoming.SNI == "" {
			incoming.SNI = cur.SNI
		}
		if incoming.Dest == "" {
			incoming.Dest = incoming.SNI + ":443"
		}
		if incoming.Fingerprint == "" {
			incoming.Fingerprint = cur.Fingerprint
		}
		if incoming.Flow == "" {
			incoming.Flow = cur.Flow
		}
		if err := xray.ValidateRealityConfig(incoming); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		mergedProtocolConfig, _ = json.Marshal(incoming)
	}

	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if req.ProtocolConfig != nil {
			_, err = tx.Exec(r.Context(), `
				UPDATE nodes
				SET name=$1, region=$2, public_ip=$3, domain=$4, listen_bind_ip=$5, agent_port=$6,
				    agent_token=CASE WHEN $7 != '' THEN $7 ELSE agent_token END,
				    xray_port=$8, traffic_multiplier=$9, upstream_node_id=$10, allow_direct_exit=$11,
				    is_active=$12, protocol_config=$13, updated_at=NOW()
				WHERE id=$14
			`, req.Name, req.Region, req.PublicIP, req.Domain, listenBindIP, req.AgentPort, req.AgentToken,
				req.XrayPort, req.TrafficMultiplier, req.UpstreamNodeID, allowDirect, req.IsActive, mergedProtocolConfig, id)
		} else {
			_, err = tx.Exec(r.Context(), `
				UPDATE nodes
				SET name=$1, region=$2, public_ip=$3, domain=$4, listen_bind_ip=$5, agent_port=$6,
				    agent_token=CASE WHEN $7 != '' THEN $7 ELSE agent_token END,
				    xray_port=$8, traffic_multiplier=$9, upstream_node_id=$10, allow_direct_exit=$11,
				    is_active=$12, updated_at=NOW()
				WHERE id=$13
			`, req.Name, req.Region, req.PublicIP, req.Domain, listenBindIP, req.AgentPort, req.AgentToken,
				req.XrayPort, req.TrafficMultiplier, req.UpstreamNodeID, allowDirect, req.IsActive, id)
		}
		if err != nil {
			return err
		}
		if req.UpstreamNodeID != nil {
			_, _ = tx.Exec(r.Context(), `
				UPDATE node_routes
				SET foreign_node_id = $1, updated_at = NOW()
				WHERE iran_node_id = $2 AND listen_port = $3
			`, *req.UpstreamNodeID, id, req.XrayPort)
		}
		return services.EnqueueSyncJobTx(r.Context(), tx, &id, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "node_updated", "node", id.String(), map[string]any{"name": req.Name, "is_active": req.IsActive})
	node, _ := h.VPN.GetNodeByID(r.Context(), id)
	if node != nil {
		node.RedactSecrets()
	}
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
	h.RecordAudit(r.Context(), "node_deleted", "node", id.String(), nil)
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
	if updated != nil {
		updated.RedactSecrets()
	}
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
	h.RecordAudit(r.Context(), "node_synced", "node", id.String(), nil)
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
	action := "node_kill_off"
	if req.Kill {
		action = "node_kill_on"
	}
	h.RecordAudit(r.Context(), action, "node", id.String(), map[string]any{"agent_err": errString(agentErr)})
	updated, _ := h.VPN.GetNodeByID(r.Context(), id)
	if updated != nil {
		updated.RedactSecrets()
	}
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
	h.RecordAudit(r.Context(), "node_xray_restarted", "node", id.String(), nil)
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

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
