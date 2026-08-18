// Package app owns process lifecycle: config, logging, HTTP serving, and
// graceful shutdown.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os/signal"
	"supermemory-mcp/internal/config"
	"supermemory-mcp/internal/logging"
	"supermemory-mcp/internal/mcpserver"
	"syscall"
	"time"
)

// shutdownTimeout bounds the graceful drain of in-flight requests on SIGINT/SIGTERM.
const shutdownTimeout = 10 * time.Second

func Run() error {
	cfg, err := config.Load()
	if err != nil {
		// The logger is not configured yet; fall back to slog.Default().
		slog.Error("config load failed", "error", err)
		return err
	}

	logging.Setup(cfg.Log.Level, cfg.Log.Format)

	slog.Info(
		"starting supermemory-mcp",
		"name", cfg.MCP.Name,
		"version", cfg.MCP.Version,
		"addr", cfg.HTTP.Addr,
		"env", cfg.Env,
		"log_level", cfg.Log.Level,
		"upstream", cfg.Supermemory.BaseURL,
		"auth_mode", cfg.Auth.Mode,
		"scope_mode", cfg.ScopeMode,
	)

	mux := http.NewServeMux()
	handler, err := mcpserver.NewHandler(cfg)
	if err != nil {
		return err
	}

	mux.Handle("/mcp", handler)
	// Unauthenticated liveness/readiness endpoint, keeping probes off the
	// auth surface.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	srv := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	// Trap SIGINT/SIGTERM so a rolling update drains in flight before exit.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			slog.Info("server shut down cleanly")
			return nil
		}
		slog.Error("server stopped", "error", err)
		return err
	case <-ctx.Done():
		slog.Info("shutdown signal received, draining", "timeout", shutdownTimeout)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("graceful shutdown failed", "error", err)
			return err
		}
		slog.Info("server shut down cleanly")
		return nil
	}
}
