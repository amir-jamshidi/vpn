package main

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/atlasvpn/agent/internal/kernel"
)

// atlasvpn-kernel-helper is a Linux-only privileged helper strictly separated from the main node agent.
// It exposes a narrow local Unix domain socket API (chmod 0600) so the main agent never requires CAP_NET_ADMIN.
func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	sockPath := os.Getenv("KERNEL_HELPER_SOCKET")
	if sockPath == "" {
		sockPath = "/run/atlasvpn/kernel-helper.sock"
	}
	statePath := os.Getenv("KERNEL_HELPER_STATE")
	if statePath == "" {
		statePath = "/var/lib/atlasvpn/kernel-links.json"
	}

	mgr := kernel.NewManager(statePath)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/kernel/preflight", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, mgr.Preflight())
	})
	mux.HandleFunc("POST /v1/kernel/plan", func(w http.ResponseWriter, r *http.Request) {
		var req kernel.LinkRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		plan, err := mgr.ValidateAndPlan(req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, plan)
	})
	mux.HandleFunc("POST /v1/kernel/apply", func(w http.ResponseWriter, r *http.Request) {
		var req kernel.LinkRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		res, err := mgr.Apply(req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("GET /v1/kernel/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"links": mgr.Status()})
	})
	mux.HandleFunc("DELETE /v1/kernel/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := mgr.Remove(id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed", "link_id": id})
	})

	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		slog.Error("Failed binding kernel helper unix socket", "path", sockPath, "error", err)
		os.Exit(1)
	}
	_ = os.Chmod(sockPath, 0o600)

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		slog.Info("AtlasVPN Linux Kernel Helper listening", "socket", sockPath)
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("Kernel helper server error", "error", err)
			os.Exit(1)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	_ = srv.Close()
	_ = os.Remove(sockPath)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
