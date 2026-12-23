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
	if err := db.RunMigrations(ctx, migrationsDir); err != nil {
		slog.Error("Migrations failed", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureDefaultAdmin(ctx, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		slog.Error("Failed ensuring default admin", "error", err)
		os.Exit(1)
	}

	agentCli, err := agentclient.New(cfg)
	if err != nil {
		slog.Error("Failed initializing agent client", "error", err)
		os.Exit(1)
	}

	authMgr := auth.NewManager(cfg.JWTSecret, cfg.JWTExpiry)
	vpnSvc := services.NewVPNService(db, agentCli, cfg)
	h := handlers.New(db, authMgr, vpnSvc)

	// Start background workers (Health Check + Traffic Poller / Multiplier / Auto-Expire)
	runner := worker.NewRunner(vpnSvc, cfg.HealthCheckInterval, cfg.TrafficPollInterval)
	runner.Start(ctx)

	r := chi.NewRouter()
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.CORSOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		ExposedHeaders:   []string{"Link", "Subscription-Userinfo", "Profile-Title"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// Health probe for Docker/Caddy
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Public Subscription Endpoint (smart v2rayTun + browser redirect)
	r.Get("/sub/{token}", h.PublicSubEndpoint)

	r.Route("/api/v1", func(r chi.Router) {
		// Public endpoints (no auth required)
		r.Post("/auth/login", h.Login)
		r.Get("/public/sub/{token}", h.PublicSubJSON)

		// Protected Admin API
		r.Group(func(r chi.Router) {
			r.Use(authMgr.Middleware)

			r.Get("/auth/me", h.Me)
			r.Get("/telegram", h.TelegramConsole)
			r.Post("/telegram", h.TelegramConsole)
			r.Get("/telegram/receipt/{id}", h.TelegramReceipt)
			r.Post("/auth/change-password", h.ChangePassword)

			r.Get("/dashboard/stats", h.DashboardStats)
			r.Get("/dashboard/traffic-chart", h.DashboardTrafficChart)

			// Settings & Global Emergency Kill Switch
			r.Get("/settings", h.GetSettings)
			r.Put("/settings", h.UpdateSettings)
			r.Post("/emergency/kill-all", h.EmergencyKillAll)
			r.Post("/emergency/restore-all", h.EmergencyRestoreAll)
			r.Get("/system/backup", h.DownloadBackup)

			// Nodes (Iran Edge & Foreign Exit servers)
			r.Get("/nodes", h.ListNodes)
			r.Post("/nodes", h.CreateNode)
			r.Post("/nodes/generate-keys", h.GenerateRealityKeys)
			r.Put("/nodes/{id}", h.UpdateNode)
			r.Delete("/nodes/{id}", h.DeleteNode)
			r.Post("/nodes/{id}/check", h.TriggerNodeHealthCheck)
			r.Post("/nodes/{id}/sync", h.SyncNode)
			r.Post("/nodes/{id}/kill", h.NodeKillSwitch)
			r.Post("/nodes/{id}/restart", h.RestartNodeXray)
			r.Get("/nodes/{id}/health-logs", h.NodeHealthLogs)

			// Multi-Route Tunnels (1 Iran Edge -> N Foreign Exits)
			r.Get("/routes", h.ListRoutes)
			r.Post("/routes", h.CreateRoute)
			r.Put("/routes/{id}", h.UpdateRoute)
			r.Delete("/routes/{id}", h.DeleteRoute)

			// Users (ready for Telegram Bot & Wallet)
			r.Get("/users", h.ListUsers)
			r.Post("/users", h.CreateUser)
			r.Delete("/users/{id}", h.DeleteUser)

			// Plans
			r.Get("/plans", h.ListPlans)
			r.Post("/plans", h.CreatePlan)
			r.Delete("/plans/{id}", h.DeletePlan)

			// Subscriptions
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
		})
	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		slog.Info("AtlasVPN Control Plane listening", "port", cfg.Port)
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
