package services

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/atlasvpn/backend/internal/agentclient"
	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestVerifyTunnelRevision(t *testing.T) {
	client, err := agentclient.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode                   string
		forward, reverse, want bool
	}{
		{"forward", false, true, false}, {"reverse", true, false, false},
		{"automatic", false, true, false}, {"automatic", true, true, true}, {"reverse", false, true, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			lk := &models.TunnelLink{ID: uuid.New(), Revision: 4, Mode: tc.mode}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Revision int64     `json:"revision"`
					LinkID   uuid.UUID `json:"link_id"`
					Action   string    `json:"action"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Revision != lk.Revision || body.LinkID != lk.ID || body.Action != "test" {
					t.Error("verification must identify the exact staged revision")
				}
				_ = json.NewEncoder(w).Encode(map[string]models.TunnelDirectionHealth{
					"forward": {Direction: "forward", Healthy: tc.forward, LiveCarriers: 1},
					"reverse": {Direction: "reverse", Healthy: tc.reverse, LiveCarriers: 1},
				})
			}))
			defer srv.Close()
			edge := &models.Node{PublicIP: "127.0.0.1", AgentPort: srv.Listener.Addr().(*net.TCPAddr).Port}
			svc := NewVPNService(nil, client, nil)
			timeout := 2 * time.Second
			if !tc.want {
				timeout = 150 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			if err := svc.verifyTunnelRevision(ctx, edge, lk); (err == nil) != tc.want {
				t.Fatalf("want verified=%t, got %v", tc.want, err)
			}
		})
	}
}

func TestTunnelLifecyclePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("REQUIRE_DB_TESTS") == "true" {
			t.Fatal("TEST_DATABASE_URL required")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	schema := "tunnels_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := &database.DB{Pool: pool}
	if err = db.RunMigrations(ctx, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	svc := NewVPNService(db, nil, &config.Config{EnableTunnelLinks: true})
	node := func(role, ip string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO nodes (name,role,public_ip,agent_token,capabilities_json)
 VALUES ($1,$1,$2,'test','{"tunnel_engine":true,"supported_modes":["forward"],"supported_transports":["tls"]}') RETURNING id`, role, ip).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	edge, exit := node("iran_edge", "203.0.113.1"), node("foreign_exit", "198.51.100.1")
	req := TunnelMutationRequest{Name: "test", Mode: "forward", EdgeNodeID: edge, ExitNodeID: exit, Enabled: true,
		LoopbackPort: 18101, BudgetResetDay: 12, MonthlyBudgetBytes: 10000,
		Endpoints: []models.TunnelEndpoint{{Direction: "forward", Transport: "tls", PeerAddress: "198.51.100.1", Port: 19443}}}
	apply := func(req TunnelMutationRequest) *models.TunnelJob {
		t.Helper()
		plan, err := svc.PlanTunnelChange(ctx, nil, req)
		if err != nil {
			t.Fatal(err)
		}
		job, err := svc.ApplyTunnelPlan(ctx, plan.PlanID, plan.BaseRevision, "")
		if err != nil {
			t.Fatal(err)
		}
		again, err := svc.ApplyTunnelPlan(ctx, plan.PlanID, plan.BaseRevision, "")
		if err != nil || again.ID != job.ID {
			t.Fatalf("non-idempotent apply: %v", err)
		}
		return job
	}
	created := apply(req)
	if err := svc.checkActivation(ctx, created); err != nil {
		t.Fatal(err)
	}
	if err := svc.finishTunnelJob(ctx, created, "active", "active"); err != nil {
		t.Fatal(err)
	}
	id := created.LinkID
	sample := func(nodeID uuid.UUID, rev, value int64) {
		svc.IngestAgentTunnelStatuses(ctx, &models.Node{ID: nodeID, Role: "iran_edge"}, []agentclient.AgentTunnelStatus{
			{LinkID: id.String(), State: "active", Revision: rev, BytesSent: value, CounterEpoch: "epoch-one"},
		})
	}
	sample(edge, 1, 100)
	sample(edge, 1, 100)
	sample(edge, 1, 60)
	sample(edge, 1, 125)
	sample(edge, 2, 1000)
	sample(uuid.New(), 1, 999)
	measured, err := svc.GetTunnelLinkByID(ctx, id)
	if err != nil || measured.MonthlyUsedBytes != 125 {
		t.Fatalf("expected 125 bytes after duplicate, stale and wrong-peer polls: %+v %v", measured, err)
	}
	var route uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO node_routes(name,iran_node_id,foreign_node_id,listen_port,link_id) VALUES('probe',$1,$2,30211,$3) RETURNING id`, edge, exit, id).Scan(&route); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rev           int64
		direction, ip string
	}{
		{0, "forward", "198.51.100.1"}, {2, "forward", "198.51.100.1"}, {1, "reverse", "198.51.100.1"}, {1, "forward", "203.0.113.1"},
	} {
		if err := svc.RecordSyntheticProbe(ctx, route, true, 20, tc.rev, tc.direction, tc.ip); !errors.Is(err, ErrStaleProbe) {
			t.Fatalf("invalid evidence %+v: %v", tc, err)
		}
	}
	if err := svc.RecordSyntheticProbe(ctx, route, false, 0, 1, "forward", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordRouteProbeResultWithEvidence(ctx, route, true, 10, false, 0, ""); err != nil {
		t.Fatal(err)
	}
	var healthy bool
	if err := pool.QueryRow(ctx, "SELECT last_e2e_ok FROM node_routes WHERE id=$1", route).Scan(&healthy); err != nil || healthy {
		t.Fatalf("TCP erased failed E2E verdict: %v", err)
	}
	if err := svc.RecordSyntheticProbe(ctx, route, true, 20, 1, "forward", "198.51.100.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PlanTunnelChange(ctx, nil, TunnelMutationRequest{LinkID: &id, Action: "delete"}); err == nil {
		t.Fatal("delete accepted attached route")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM node_routes WHERE id=$1", route); err != nil {
		t.Fatal(err)
	}
	update := req
	update.LinkID = &id
	if _, err := svc.PlanTunnelChange(ctx, nil, update); err == nil || !strings.Contains(err.Error(), "unused ports") {
		t.Fatalf("expected staging conflict, got %v", err)
	}
	drain := apply(TunnelMutationRequest{LinkID: &id, Action: "drain"})
	if err := svc.ExecuteTunnelJob(ctx, created); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale job: %v", err)
	}
	if err := svc.finishTunnelJob(ctx, drain, "draining", "removed"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.GetTunnelJobByIdempotencyKey(ctx, drain.IdempotencyKey)
	if err != nil || done.State != "removed" {
		t.Fatalf("drain should not be leased again: %v", err)
	}
	rollback := apply(TunnelMutationRequest{LinkID: &id, Action: "rollback"})
	if err := svc.finishTunnelJob(ctx, rollback, "active", "active"); err != nil {
		t.Fatal(err)
	}
	lk, err := svc.GetTunnelLinkByID(ctx, id)
	if err != nil || !lk.Enabled || lk.BudgetResetDay != 12 || lk.MonthlyBudgetBytes != 10000 || len(lk.Endpoints) != 1 {
		t.Fatalf("lost settings: %+v, %v", lk, err)
	}
	// A stale poll and an explicit stop must not turn into a repair job.
	empty := []agentclient.AgentTunnelStatus{}
	if err := svc.checkTunnelInventory(ctx, edge, time.Unix(1, 0), empty); err != nil {
		t.Fatal(err)
	}
	if err := svc.checkTunnelInventory(ctx, edge, time.Now().Add(time.Second), []agentclient.AgentTunnelStatus{{LinkID: id.String(), Revision: lk.Revision, State: "stopped"}}); err != nil {
		t.Fatal(err)
	}
	current, err := svc.GetTunnelLinkByID(ctx, id)
	if err != nil || current.State != "active" {
		t.Fatalf("incorrectly marked missing: %+v %v", current, err)
	}
	if err := svc.checkTunnelInventory(ctx, exit, time.Now().Add(time.Second), empty); err != nil {
		t.Fatal(err)
	}
	missing, err := svc.GetTunnelLinkByID(ctx, id)
	if err != nil || missing.State != "failed" {
		t.Fatalf("lost revision still active: %+v %v", missing, err)
	}
	retry, err := svc.GetTunnelJobByIdempotencyKey(ctx, rollback.IdempotencyKey)
	if err != nil || retry.State != "failed" {
		t.Fatalf("missing revision cannot be retried: %+v %v", retry, err)
	}
	deleted := apply(TunnelMutationRequest{LinkID: &id, Action: "delete"})
	if err := svc.finishTunnelJob(ctx, deleted, "removed", "removed"); err != nil {
		t.Fatal(err)
	}
	if links, err := svc.ListTunnelLinks(ctx); err != nil || len(links) != 0 {
		t.Fatalf("removed links still visible: %+v %v", links, err)
	}
	if next := apply(req); next.LinkID == id {
		t.Fatal("replacement must have a fresh ID")
	}
}
