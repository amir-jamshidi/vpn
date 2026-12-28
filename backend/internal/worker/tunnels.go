package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/jackc/pgx/v5"
)

// Slow two-peer operations must not delay subscription revocations.
func (r *Runner) runTunnelLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if r.acquireLease(ctx, "tunnel_queue", workerLeaseTTL) {
				r.drainTunnelJobs(ctx)
			}
		}
	}
}

// drainTunnelJobs claims leased durable two-peer tunnel jobs using FOR UPDATE SKIP LOCKED,
// serializing conflicting changes per peer node, retrying with exponential backoff + jitter,
// and resuming safely after worker or agent restarts.
func (r *Runner) drainTunnelJobs(ctx context.Context) {
	pool := r.VPN.DB.Pool
	for i := 0; i < 10 && ctx.Err() == nil; i++ {
		var job models.TunnelJob
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			err := tx.QueryRow(ctx, `
				SELECT j.id, j.link_id, j.plan_id, j.idempotency_key, j.action, j.target_revision, j.state,
				       j.edge_node_id, j.exit_node_id, j.former_peer_node_id,
				       j.edge_ack_revision, j.exit_ack_revision, j.edge_status, j.exit_status,
				       j.former_peer_ack, j.attempts, j.max_attempts, j.due_at, j.last_error, j.created_at, j.updated_at
				FROM tunnel_jobs j
				WHERE j.state IN ('planned', 'prepared', 'verifying', 'draining')
				  AND j.due_at <= NOW()
				  AND (j.leased_until IS NULL OR j.leased_until < NOW())
				  AND NOT EXISTS (
				      SELECT 1 FROM tunnel_jobs other
				      WHERE other.id <> j.id
				        AND other.leased_until >= NOW()
				        AND other.state IN ('planned', 'prepared', 'verifying', 'draining')
				        AND (
				            other.edge_node_id IN (j.edge_node_id, j.exit_node_id)
				            OR other.exit_node_id IN (j.edge_node_id, j.exit_node_id)
				        )
				  )
				ORDER BY j.due_at ASC, j.created_at ASC
				FOR UPDATE SKIP LOCKED
				LIMIT 1
			`).Scan(
				&job.ID, &job.LinkID, &job.PlanID, &job.IdempotencyKey, &job.Action, &job.TargetRevision, &job.State,
				&job.EdgeNodeID, &job.ExitNodeID, &job.FormerPeerNodeID,
				&job.EdgeAckRevision, &job.ExitAckRevision, &job.EdgeStatus, &job.ExitStatus,
				&job.FormerPeerAck, &job.Attempts, &job.MaxAttempts, &job.DueAt, &job.LastError, &job.CreatedAt, &job.UpdatedAt,
			)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				UPDATE tunnel_jobs
				SET lease_owner = $2,
				    leased_until = NOW() + interval '45 seconds',
				    attempts = attempts + 1,
				    updated_at = NOW()
				WHERE id = $1
			`, job.ID, r.OwnerID)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		if err != nil {
			slog.Warn("Failed claiming tunnel_jobs", "error", err)
			return
		}

		execCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		execErr := r.VPN.ExecuteTunnelJob(execCtx, &job)
		cancel()
		if execErr == nil {
			continue
		}

		nextAttempts := job.Attempts + 1
		if nextAttempts >= job.MaxAttempts {
			_, _ = pool.Exec(ctx, `
				UPDATE tunnel_jobs
				SET state = 'failed', last_error = $2, leased_until = NULL, updated_at = NOW()
				WHERE id = $1
			`, job.ID, execErr.Error())
			_, _ = pool.Exec(ctx, `UPDATE tunnel_links SET state = 'failed', updated_at = NOW() WHERE id = $1 AND revision = $2 AND state IN ('planned', 'prepared', 'verifying')`, job.LinkID, job.TargetRevision)
			r.VPN.CreateAlert(ctx, "critical", "tunnel_job_failed", &job.EdgeNodeID,
				fmt.Sprintf("عملیات لینک تانل پس از %d تلاش ناموفق بود (%s): %s", nextAttempts, job.Action, execErr.Error()))
		} else {
			backoffSec := (1 << min(nextAttempts, 6)) * 10
			jitterSec := rand.Intn(10)
			_, _ = pool.Exec(ctx, `
				UPDATE tunnel_jobs
				SET last_error = $2,
				    due_at = NOW() + ($3 * INTERVAL '1 second'),
				    leased_until = NULL,
				    updated_at = NOW()
				WHERE id = $1
			`, job.ID, execErr.Error(), backoffSec+jitterSec)
		}
	}
}

// ValidateWebhookURL enforces HTTPS-only allowlisted destinations and blocks private/loopback/metadata SSRF.
func ValidateWebhookURL(rawURL string, allowlist []string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New("invalid webhook URL")
	}
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return errors.New("webhook URL must use HTTPS without credentials or fragments")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("private or local webhook hostnames are forbidden")
	}
	if ip := net.ParseIP(host); ip != nil && !publicWebhookIP(ip) {
		return errors.New("non-public webhook IPs are forbidden")
	}
	for _, a := range allowlist {
		if strings.EqualFold(strings.TrimSpace(a), host) {
			return nil
		}
	}
	return errors.New("webhook host is not in ALLOWED_WEBHOOK_HOSTS")
}

func publicWebhookIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	// Shared address space can expose internal services, including metadata endpoints.
	v4 := ip.To4()
	return v4 == nil || v4[0] != 100 || v4[1] < 64 || v4[1] > 127
}

func dialWebhook(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	// Dial the checked IP directly so a second lookup cannot change the destination.
	for _, ip := range ips {
		if !publicWebhookIP(ip.IP) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no public webhook address reachable")
}

// DispatchWebhookEvent delivers redacted alert notifications to enabled allowlisted HTTPS webhooks
// with bounded retries and status recording.
func (r *Runner) DispatchWebhookEvent(ctx context.Context, severity, eventType, message string) {
	rows, err := r.VPN.DB.Pool.Query(ctx, `
		SELECT id, name, url, min_severity
		FROM alert_webhooks
		WHERE enabled = TRUE
	`)
	if err != nil {
		return
	}
	defer rows.Close()

	sevRank := map[string]int{"info": 1, "warning": 2, "critical": 3}
	evRank := sevRank[severity]

	type hook struct {
		id     string
		name   string
		url    string
		minSev string
	}
	var hooks []hook
	for rows.Next() {
		var h hook
		if rows.Scan(&h.id, &h.name, &h.url, &h.minSev) == nil {
			if evRank >= sevRank[h.minSev] {
				hooks = append(hooks, h)
			}
		}
	}
	if len(hooks) == 0 {
		return
	}

	var allowlist []string
	if r.VPN.Cfg != nil {
		allowlist = r.VPN.Cfg.AllowedWebhookHosts
	}
	cli := &http.Client{Timeout: 6 * time.Second,
		Transport:     &http.Transport{DialContext: dialWebhook, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	payload, _ := json.Marshal(map[string]any{
		"source":     "atlasvpn",
		"severity":   severity,
		"event_type": eventType,
		"message":    message,
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
	})

	for _, h := range hooks {
		if err := ValidateWebhookURL(h.url, allowlist); err != nil {
			_, _ = r.VPN.DB.Pool.Exec(ctx, `UPDATE alert_webhooks SET last_error=$2, failure_count=failure_count+1, updated_at=NOW() WHERE id=$1`, h.id, err.Error())
			continue
		}
		var lastErr string
		var statusCode int
		for attempt := 0; attempt < 2; attempt++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(payload))
			if err != nil {
				lastErr = "webhook request failed"
				break
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := cli.Do(req)
			if err != nil {
				lastErr = "webhook request failed"
				continue
			}
			statusCode = resp.StatusCode
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				lastErr = ""
				break
			}
			lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		if lastErr == "" {
			_, _ = r.VPN.DB.Pool.Exec(ctx, `
				UPDATE alert_webhooks SET last_status_code=$2, last_error='', failure_count=0, last_sent_at=NOW(), updated_at=NOW() WHERE id=$1
			`, h.id, statusCode)
		} else {
			_, _ = r.VPN.DB.Pool.Exec(ctx, `
				UPDATE alert_webhooks SET last_status_code=$2, last_error=$3, failure_count=failure_count+1, updated_at=NOW() WHERE id=$1
			`, h.id, statusCode, lastErr)
		}
	}
}
