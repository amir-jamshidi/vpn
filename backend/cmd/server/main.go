package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/atlasvpn/backend/internal/agentclient"
	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/handlers"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/atlasvpn/backend/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		slog.Error("Configuration validation failed", "env", cfg.Environment, "error", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	db, err := database.Connect(ctx, cfg)
	if err != nil {
		slog.Error("Database connection failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	migrationsDir := os.Getenv("MIGRATIONS_DIR")
	if migrationsDir == "" {
		migrationsDir = "./migrations"
	}
	// Serialized via PostgreSQL advisory lock before launching workers.
	if err := db.RunMigrations(ctx, migrationsDir); err != nil {
		slog.Error("Migrations failed", "error", err)
		os.Exit(1)
	}
	if cfg.AdminPassword != "" {
		if err := db.EnsureDefaultAdmin(ctx, cfg.AdminUsername, cfg.AdminPassword); err != nil {
			slog.Error("Failed ensuring default admin", "error", err)
			os.Exit(1)
		}
	}

	agentCli, err := agentclient.New(cfg)
	if err != nil {
		slog.Error("Failed initializing agent client", "error", err)
		os.Exit(1)
	}

	authMgr := auth.NewManager(cfg.JWTSecret, cfg.JWTExpiry).WithCookieSecure(cfg.CookieSecure)
	vpnSvc := services.NewVPNService(db, agentCli, cfg)
	h := handlers.New(db, authMgr, vpnSvc)
	// Enforce real-time active status, role, token_version, session revocation, and CSRF on every request (P0-03).
	authMgr.WithValidator(h.ValidateAdminSession)

	if cfg.EnableWorkerLoops {
		runner := worker.NewRunner(vpnSvc, cfg.HealthCheckInterval, cfg.TrafficPollInterval)
		runner.Start(ctx)
	}

	subRateLimiter := handlers.NewRateLimiter(cfg.RateLimitSubPerMin, time.Minute)

	r := chi.NewRouter()
	// P0-02: Redacting route-template request logger (NEVER logs raw URIs or bearer tokens).
	r.Use(handlers.RedactingRequestLogger(slog.Default()))
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.CORSOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", auth.CSRFHeader},
		ExposedHeaders:   []string{"Link", "Subscription-Userinfo", "Profile-Title", "Retry-After"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// Health probe for Docker/Caddy
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Public Subscription Endpoint (v2ray Base64, Mihomo YAML, or browser redirect)
	r.With(handlers.SecretPathHeaders, subRateLimiter.Middleware(cfg.TrustedProxies)).
		Get("/sub/{token}", h.PublicSubEndpoint)

	r.Route("/api/v1", func(r chi.Router) {
		// Public endpoints (no admin auth required)
		r.Post("/auth/login", h.Login)
		r.Post("/fleet/enroll", h.RedeemFleetEnrollment)
		r.With(handlers.SecretPathHeaders, subRateLimiter.Middleware(cfg.TrustedProxies)).
			Get("/public/sub/{token}", h.PublicSubJSON)

		// Protected Admin API (every request re-validates live DB session, active flag, role, and CSRF)
		r.Group(func(r chi.Router) {
			r.Use(authMgr.Middleware)
			r.Use(handlers.SecretPathHeaders)

			r.Get("/auth/me", h.Me)
			r.Post("/auth/logout", h.Logout)
			r.Post("/auth/logout-all", h.LogoutAll)
			r.Post("/auth/change-password", h.ChangePassword)
			r.Post("/auth/mfa/setup", h.SetupMFA)
			r.Post("/auth/mfa/enable", h.EnableMFA)
			r.Post("/auth/mfa/disable", h.DisableMFA)

			r.Get("/dashboard/stats", h.DashboardStats)
			r.Get("/dashboard/traffic-chart", h.DashboardTrafficChart)

			// Operational customer management (admin + superadmin)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRoles("superadmin", "admin"))

				r.Get("/users", h.ListUsers)
				r.Post("/users", h.CreateUser)
				r.Delete("/users/{id}", h.DeleteUser)

				r.Get("/plans", h.ListPlans)
				r.Post("/plans", h.CreatePlan)
				r.Delete("/plans/{id}", h.DeletePlan)

				r.Get("/subscriptions", h.ListSubscriptions)
				r.Post("/subscriptions", h.CreateSubscription)
				r.Post("/subscriptions/bulk-extend", h.BulkExtendSubscriptions)
				r.Post("/subscriptions/time-freeze", h.SetTimeFreeze)
				r.Put("/subscriptions/{id}", h.UpdateSubscription)
				r.Delete("/subscriptions/{id}", h.DeleteSubscription)
				r.Post("/subscriptions/{id}/toggle", h.ToggleSubscription)
				r.Post("/subscriptions/{id}/reset-traffic", h.ResetSubscriptionTraffic)
				r.Post("/subscriptions/{id}/extend", h.ExtendSubscription)
				r.Post("/subscriptions/{id}/revoke-token", h.RevokeSubscriptionToken)
				r.Get("/subscriptions/{id}/profiles", h.ListSubscriptionProfiles)
				r.Post("/subscriptions/{id}/profiles", h.CreateSubscriptionProfile)
				r.Delete("/subscriptions/{id}/profiles/{profileId}", h.RevokeSubscriptionProfile)
			})

			// Superadmin-only privileged infrastructure, secrets, Telegram, and audit endpoints (P0-03)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRoles("superadmin"))

				r.Get("/telegram", h.TelegramConsole)
				r.Post("/telegram", h.TelegramConsole)
				r.Get("/telegram/receipt/{id}", h.TelegramReceipt)

				r.Get("/settings", h.GetSettings)
				r.Put("/settings", h.UpdateSettings)
				r.Post("/emergency/kill-all", h.EmergencyKillAll)
				r.Post("/emergency/restore-all", h.EmergencyRestoreAll)
				r.Get("/system/backup", h.DownloadBackup)
				r.Get("/system/sync-queue", h.ListSyncJobs)
				r.Post("/system/sync-queue/{id}/retry", h.RetrySyncJob)
				r.Get("/system/audit-logs", h.ListAuditLogs)

				r.Get("/nodes", h.ListNodes)
				r.Post("/nodes", h.CreateNode)
				r.Post("/nodes/generate-keys", h.GenerateRealityKeys)
				r.Post("/nodes/{id}/reveal-token", h.RevealNodeToken)
				r.Put("/nodes/{id}", h.UpdateNode)
				r.Delete("/nodes/{id}", h.DeleteNode)
				r.Post("/nodes/{id}/check", h.TriggerNodeHealthCheck)
				r.Post("/nodes/{id}/sync", h.SyncNode)
				r.Post("/nodes/{id}/kill", h.NodeKillSwitch)
				r.Post("/nodes/{id}/restart", h.RestartNodeXray)
				r.Get("/nodes/{id}/health-logs", h.NodeHealthLogs)

				r.Get("/routes", h.ListRoutes)
				r.Post("/routes", h.CreateRoute)
				r.Put("/routes/{id}", h.UpdateRoute)
				r.Delete("/routes/{id}", h.DeleteRoute)

				// Tunnel links, two-peer orchestration, multi-exit route policy groups
				r.Get("/tunnels", h.ListTunnels)
				r.Post("/tunnels/plan", h.PlanTunnel)
				r.Post("/tunnels/apply", h.ApplyTunnel)
				r.Get("/tunnels/jobs", h.ListTunnelJobs)
				r.Post("/tunnels/jobs/{id}/retry", h.RetryTunnelJob)
				r.Get("/tunnels/{id}", h.GetTunnel)
				r.Get("/tunnels/{id}/status", h.TunnelStatus)
				r.Post("/tunnels/{id}/drain", h.DrainTunnel)
				r.Post("/tunnels/{id}/rollback", h.RollbackTunnel)
				r.Delete("/tunnels/{id}", h.DeleteTunnel)
				r.Post("/tunnels/{id}/action", h.TunnelAction)
				r.Get("/tunnels/{id}/logs", h.TunnelLogs)
				r.Post("/tunnels/{id}/budget-reset", h.ResetTunnelBudget)

				r.Get("/tunnel-groups", h.ListTunnelGroups)
				r.Post("/tunnel-groups", h.CreateTunnelGroup)
				r.Delete("/tunnel-groups/{id}", h.DeleteTunnelGroup)

				// Visual topology versioned layout (strictly separate from live state)
				r.Get("/topology/layout", h.GetTopologyLayout)
				r.Put("/topology/layout", h.UpdateTopologyLayout)

				// Fleet controller: enrollment grants, resumable install/update/readdress jobs, benchmarks, releases
				r.Get("/fleet/grants", h.ListFleetGrants)
				r.Post("/fleet/grants", h.CreateFleetGrant)
				r.Delete("/fleet/grants/{id}", h.RevokeFleetGrant)
				r.Get("/fleet/jobs", h.ListFleetJobs)
				r.Post("/fleet/jobs", h.CreateFleetJob)
				r.Post("/fleet/jobs/{id}/cancel", h.CancelFleetJob)
				r.Get("/fleet/benchmarks", h.ListBenchmarks)
				r.Post("/fleet/benchmarks", h.RunNodeBenchmark)
				r.Get("/fleet/releases", h.CheckReleases)

				// Operations diagnostics, scoped repairs, webhooks, E2E probe evidence, certificates
				r.Get("/diagnostics/report", h.GetDiagnosticsReport)
				r.Post("/diagnostics/repair", h.ApplyDiagnosticRepair)
				r.Post("/diagnostics/e2e-report", h.IngestE2EProbeResult)
				r.Get("/diagnostics/webhooks", h.ListWebhooks)
				r.Post("/diagnostics/webhooks", h.CreateWebhook)
				r.Delete("/diagnostics/webhooks/{id}", h.DeleteWebhook)
				r.Get("/settings/certs", h.GetCertStatus)

				r.Post("/subscriptions/{id}/reveal", h.RevealSubscriptionCredentials)
			})
		})
	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		slog.Info("AtlasVPN Control Plane listening", "port", cfg.Port, "env", cfg.Environment)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTP server error", "error", err)
			os.Exit(1)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	slog.Info("Shutting down Control Plane...")
	cancel()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	_ = srv.Shutdown(shutCtx)
}
