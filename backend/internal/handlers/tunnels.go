package handlers

import (
	"errors"
	"net/http"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (h *Handler) ListTunnels(w http.ResponseWriter, r *http.Request) {
	links, err := h.VPN.ListTunnelLinks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	flags := h.VPN.GetTunnelFeatureFlags(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"flags": flags,
		"links": links,
	})
}

func (h *Handler) GetTunnel(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	lk, err := h.VPN.GetTunnelLinkByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "tunnel link not found")
		return
	}
	writeJSON(w, http.StatusOK, lk)
}

func (h *Handler) PlanTunnel(w http.ResponseWriter, r *http.Request) {
	var req services.TunnelMutationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plan request: "+err.Error())
		return
	}
	var adminID *uuid.UUID
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.AdminID != uuid.Nil {
		id := claims.AdminID
		adminID = &id
	}
	preview, err := h.VPN.PlanTunnelChange(r.Context(), adminID, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h *Handler) ApplyTunnel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlanID           uuid.UUID `json:"plan_id"`
		ExpectedRevision int64     `json:"expected_revision"`
		IdempotencyKey   string    `json:"idempotency_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid apply request: "+err.Error())
		return
	}
	if req.PlanID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "plan_id is required")
		return
	}
	job, err := h.VPN.ApplyTunnelPlan(r.Context(), req.PlanID, req.ExpectedRevision, req.IdempotencyKey)
	if err != nil {
		if errors.Is(err, services.ErrStaleRevision) || errors.Is(err, services.ErrPlanExpired) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "tunnel_plan_applied", "tunnel_link", job.LinkID.String(), map[string]any{
		"job_id":          job.ID.String(),
		"action":          job.Action,
		"target_revision": job.TargetRevision,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID,
		"job":    job,
	})
}

func (h *Handler) TunnelStatus(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	lk, err := h.VPN.GetTunnelLinkByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "tunnel link not found")
		return
	}

	// Query live edge status when reachable, falling back gracefully to persisted health
	edge, eErr := h.VPN.GetNodeByID(r.Context(), lk.EdgeNodeID)
	liveFetched := false
	if eErr == nil && edge != nil && !edge.IsKilled {
		if statuses, serr := h.VPN.Agent.TunnelStatus(r.Context(), edge); serr == nil {
			h.VPN.IngestAgentTunnelStatuses(r.Context(), edge, statuses)
			liveFetched = true
			if refreshed, rerr := h.VPN.GetTunnelLinkByID(r.Context(), id); rerr == nil {
				lk = refreshed
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"link":         lk,
		"live_fetched": liveFetched,
	})
}

func (h *Handler) DrainTunnel(w http.ResponseWriter, r *http.Request) {
	h.enqueueTunnelLifecycleAction(w, r, "drain")
}

func (h *Handler) RollbackTunnel(w http.ResponseWriter, r *http.Request) {
	h.enqueueTunnelLifecycleAction(w, r, "rollback")
}

func (h *Handler) DeleteTunnel(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	// Reject deletion if routes still reference this link (matches DB ON DELETE RESTRICT; no implicit NULL conversion)
	var attached int
	_ = h.DB.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM node_routes WHERE link_id = $1`, id).Scan(&attached)
	if attached > 0 {
		writeError(w, http.StatusConflict, "cannot delete tunnel link while active routes still reference it; detach or switch routes first")
		return
	}
	h.enqueueTunnelLifecycleAction(w, r, "delete")
}

func (h *Handler) enqueueTunnelLifecycleAction(w http.ResponseWriter, r *http.Request, action string) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	lk, err := h.VPN.GetTunnelLinkByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "tunnel link not found")
		return
	}
	var adminID *uuid.UUID
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.AdminID != uuid.Nil {
		aid := claims.AdminID
		adminID = &aid
	}
	preview, err := h.VPN.PlanTunnelChange(r.Context(), adminID, services.TunnelMutationRequest{
		LinkID: &id,
		Action: action,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := h.VPN.ApplyTunnelPlan(r.Context(), preview.PlanID, lk.Revision, action+":"+id.String()+":"+preview.PlanID.String())
	if err != nil {
		if errors.Is(err, services.ErrStaleRevision) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "tunnel_"+action, "tunnel_link", id.String(), map[string]any{"job_id": job.ID.String()})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "job": job})
}

func (h *Handler) TunnelAction(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	var req struct {
		Action string `json:"action"` // "start" | "stop" | "drain" | "restart" | "test"
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch req.Action {
	case "start", "stop", "drain", "restart", "test":
	default:
		writeError(w, http.StatusBadRequest, "action must be start, stop, drain, restart, or test")
		return
	}
	lk, err := h.VPN.GetTunnelLinkByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "tunnel link not found")
		return
	}
	edge, err := h.VPN.GetNodeByID(r.Context(), lk.EdgeNodeID)
	if err != nil {
		writeError(w, http.StatusNotFound, "edge node not found")
		return
	}
	var result any
	if req.Action == "start" || req.Action == "restart" {
		exit, err := h.VPN.GetNodeByID(r.Context(), lk.ExitNodeID)
		if err != nil || edge.IsKilled || !edge.IsActive || exit.IsKilled || !exit.IsActive ||
			!lk.Enabled || lk.State != "active" || lk.BudgetStoppedAt != nil || h.VPN.GetGlobalKillSwitchState(r.Context()) {
			writeError(w, http.StatusConflict, "link is not authorized to start")
			return
		}
	}
	if err := h.VPN.Agent.TunnelAction(r.Context(), edge, lk.ID.String(), req.Action, &result); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "tunnel_action_"+req.Action, "tunnel_link", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]any{"action": req.Action, "result": result})
}

func (h *Handler) TunnelLogs(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	lk, err := h.VPN.GetTunnelLinkByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "tunnel link not found")
		return
	}
	edge, err := h.VPN.GetNodeByID(r.Context(), lk.EdgeNodeID)
	if err != nil {
		writeError(w, http.StatusNotFound, "edge node not found")
		return
	}
	raw, err := h.VPN.Agent.TunnelLogs(r.Context(), edge, lk.ID.String(), r.URL.Query().Get("since"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, raw)
}

func (h *Handler) ResetTunnelBudget(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tunnel link id")
		return
	}
	tag, err := h.DB.Pool.Exec(r.Context(), `
		UPDATE tunnel_links
		SET monthly_used_bytes = 0, budget_warned_at = NULL, budget_stopped_at = NULL,
		    updated_at = NOW()
		WHERE id = $1 AND state <> 'removed'
	`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "tunnel link not found")
		return
	}
	h.RecordAudit(r.Context(), "tunnel_budget_reset", "tunnel_link", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
}

func (h *Handler) ListTunnelJobs(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, link_id, plan_id, idempotency_key, action, target_revision, state,
		       edge_node_id, exit_node_id, former_peer_node_id, edge_ack_revision, exit_ack_revision,
		       edge_status, exit_status, former_peer_ack, attempts, max_attempts, due_at, last_error, created_at, updated_at
		FROM tunnel_jobs
		ORDER BY created_at DESC
		LIMIT 100
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	jobs := []models.TunnelJob{}
	for rows.Next() {
		var j models.TunnelJob
		if rows.Scan(&j.ID, &j.LinkID, &j.PlanID, &j.IdempotencyKey, &j.Action, &j.TargetRevision, &j.State,
			&j.EdgeNodeID, &j.ExitNodeID, &j.FormerPeerNodeID, &j.EdgeAckRevision, &j.ExitAckRevision,
			&j.EdgeStatus, &j.ExitStatus, &j.FormerPeerAck, &j.Attempts, &j.MaxAttempts,
			&j.DueAt, &j.LastError, &j.CreatedAt, &j.UpdatedAt) == nil {
			jobs = append(jobs, j)
		}
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (h *Handler) RetryTunnelJob(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid job id")
		return
	}
	tag, err := h.DB.Pool.Exec(r.Context(), `
		UPDATE tunnel_jobs
		SET state = 'planned', attempts = 0, due_at = NOW(), leased_until = NULL, last_error = '', updated_at = NOW()
		WHERE id = $1 AND state = 'failed'
		  AND EXISTS (SELECT 1 FROM tunnel_links l WHERE l.id = tunnel_jobs.link_id
		              AND l.revision = tunnel_jobs.target_revision AND l.state <> 'removed')
	`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusConflict, "only a failed job for the current link revision can be retried")
		return
	}
	h.RecordAudit(r.Context(), "tunnel_job_retried", "tunnel_job", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "requeued"})
}

func (h *Handler) ListTunnelGroups(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, name, edge_node_id, listen_port, policy, is_active, created_at, updated_at
		FROM tunnel_route_groups ORDER BY created_at ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	groups := []models.TunnelRouteGroup{}
	idx := map[uuid.UUID]int{}
	for rows.Next() {
		var g models.TunnelRouteGroup
		if rows.Scan(&g.ID, &g.Name, &g.EdgeNodeID, &g.ListenPort, &g.Policy, &g.IsActive, &g.CreatedAt, &g.UpdatedAt) == nil {
			g.Members = []models.TunnelRouteGroupMember{}
			idx[g.ID] = len(groups)
			groups = append(groups, g)
		}
	}
	if mrows, merr := h.DB.Pool.Query(r.Context(), `
		SELECT m.id, m.group_id, m.link_id, m.exit_node_id, COALESCE(n.name, ''), COALESCE(n.region, ''),
		       m.weight, m.priority, m.is_spare, m.is_active
		FROM tunnel_route_group_members m
		LEFT JOIN nodes n ON n.id = m.exit_node_id
		ORDER BY m.priority ASC
	`); merr == nil {
		for mrows.Next() {
			var m models.TunnelRouteGroupMember
			if mrows.Scan(&m.ID, &m.GroupID, &m.LinkID, &m.ExitNodeID, &m.ExitNodeName, &m.ExitRegion,
				&m.Weight, &m.Priority, &m.IsSpare, &m.IsActive) == nil {
				if i, ok := idx[m.GroupID]; ok {
					groups[i].Members = append(groups[i].Members, m)
				}
			}
		}
		mrows.Close()
	}
	writeJSON(w, http.StatusOK, groups)
}

func (h *Handler) CreateTunnelGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string                          `json:"name"`
		EdgeNodeID uuid.UUID                       `json:"edge_node_id"`
		ListenPort int                             `json:"listen_port"`
		Policy     string                          `json:"policy"` // pinned | failover | weighted
		Members    []models.TunnelRouteGroupMember `json:"members"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Name == "" || req.EdgeNodeID == uuid.Nil || len(req.Members) == 0 {
		writeError(w, http.StatusBadRequest, "name, edge_node_id, and at least one member are required")
		return
	}
	if err := xray.ValidateListenerPort(req.ListenPort); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Policy == "" {
		req.Policy = "pinned"
	}

	var id uuid.UUID
	err := pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO tunnel_route_groups (name, edge_node_id, listen_port, policy)
			VALUES ($1,$2,$3,$4) RETURNING id
		`, req.Name, req.EdgeNodeID, req.ListenPort, req.Policy).Scan(&id); err != nil {
			return err
		}
		for _, m := range req.Members {
			if m.Weight <= 0 {
				m.Weight = 100
			}
			if _, err := tx.Exec(r.Context(), `
				INSERT INTO tunnel_route_group_members (group_id, link_id, exit_node_id, weight, priority, is_spare, is_active)
				VALUES ($1,$2,$3,$4,$5,$6,TRUE)
			`, id, m.LinkID, m.ExitNodeID, m.Weight, m.Priority, m.IsSpare); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "tunnel_group_created", "tunnel_group", id.String(), map[string]any{"name": req.Name, "policy": req.Policy})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "status": "created"})
}

func (h *Handler) DeleteTunnelGroup(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid group id")
		return
	}
	if _, err := h.DB.Pool.Exec(r.Context(), `DELETE FROM tunnel_route_groups WHERE id = $1`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "tunnel_group_deleted", "tunnel_group", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
