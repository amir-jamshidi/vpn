package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/atlasvpn/backend/internal/telegram"
)

func main() {
	modeCfg, err := telegram.LoadModeConfigFromEnv()
	if err != nil {
		slog.Error("invalid telegram bot configuration", "error", err)
		os.Exit(1)
	}
	if modeCfg.Mode == telegram.ModeDisabled {
		slog.Info("telegram bot is disabled (set TELEGRAM_BOT_ENABLED=true and TELEGRAM_BOT_MODE=support_only|sandbox|live_stars|live_card)")
		return
	}
	slog.Info("starting telegram bot", "mode", modeCfg.Mode, "sandbox_allowlist_size", len(modeCfg.SandboxAllowlist))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := telegram.Run(ctx); err != nil && ctx.Err() == nil {
		slog.Error("telegram stopped", "error", err)
		os.Exit(1)
	}
}
