package main

import (
	"context"
	"github.com/atlasvpn/backend/internal/telegram"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if os.Getenv("TELEGRAM_BOT_ENABLED") != "true" {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := telegram.Run(ctx); err != nil && ctx.Err() == nil {
		slog.Error("telegram stopped", "error", err)
		os.Exit(1)
	}
}
