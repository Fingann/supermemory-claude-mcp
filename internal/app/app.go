// Package app owns process lifecycle: config, logging, HTTP serving, and
// graceful shutdown.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os/signal"
	"supermemory-mcp/internal/config"
	"supermemory-mcp/internal/logging"
	"supermemory-mcp/internal/mcpserver"
	"supermemory-mcp/internal/upstream"
	"syscall"
	"time"
)

// shutdownTimeout bounds the graceful drain of in-flight requests on SIGINT/SIGTERM.
const shutdownTimeout = 10 * time.Second

// probeTimeout bounds the startup upstream probe; startup should never hang
// on a slow upstream, so this is deliberately tighter than the per-call
// SUPERMEMORY_HTTP_TIMEOUT.
const probeTimeout = 5 * time.Second

// probeUpstream runs the one-shot startup health check and logs the outcome.
// Diagnostic only — the gateway serves regardless (see package upstream).
func probeUpstream(cfg config.Config) {
	res := upstream.Probe(context.Background(), cfg.Supermemory.BaseURL, cfg.Supermemory.APIKey, probeTimeout)
	switch res.Status {
	case upstream.StatusOK:
		slog.Info("upstream reachable, credentials accepted", "upstream", cfg.Supermemory.BaseURL)
	case upstream.StatusUnauthorized:
		slog.Error("upstream rejected SUPERMEMORY_API_KEY — every tool call will fail until the key is fixed",
			"upstream", cfg.Supermemory.BaseURL, "error", res.Err)
	case upstream.StatusUnreachable:
		slog.Warn("upstream unreachable at startup — serving anyway; tool calls will fail until it comes up",
			"upstream", cfg.Supermemory.BaseURL, "error", res.Err)
	case upstream.StatusUnexpected:
		slog.Warn("upstream returned an unexpected response to the startup probe",
			"upstream", cfg.Supermemory.BaseURL, "error", res.Err)
	}
}

// wellKnownPRMPath is the unsuffixed protected-resource-metadata path from
// RFC 9728. A client that derives the location itself, rather than reading it
// out of the 401's WWW-Authenticate header, will ask for exactly this.
const wellKnownPRMPath = "/.well-known/oauth-protected-resource"

// mountProtectedResourceMetadata registers the protected-resource-metadata
// document and returns the paths it mounted, for the startup log.
//
// It mounts up to two paths on purpose. MCP_RESOURCE_METADATA_URL is free-form
// operator config that is echoed verbatim in the 401's WWW-Authenticate header,
// and RFC 9728 permits a per-resource suffix
// (`/.well-known/oauth-protected-resource/mcp`); serving only the bare path
// would 404 the very URL the gateway just told the client to fetch. Serving
// only the configured path would instead break clients that derive the bare one
// themselves. The document is identical either way, so both are served.
//
// It is deliberately outside the bearer middleware: a client discovers where to
// authenticate by reading this document, so it must be readable with no token at
// all. It contains no secrets — only the resource identifier, its authorization
// servers, and the scopes to ask for. Mounted only under sso, since no other
// mode has an authorization server to point at.
func mountProtectedResourceMetadata(mux *http.ServeMux, cfg config.Config) []string {
	handler := mcpserver.ProtectedResourceMetadataHandler(cfg)
	// Config validated at load that this parses and carries a path.
	u, _ := url.Parse(cfg.Metadata.ResourceMetadataURL)

	paths := []string{u.Path}
	mux.Handle(u.Path, handler)
	if u.Path != wellKnownPRMPath {
		// Guarded because ServeMux panics on a duplicate pattern, which in the
		// common unsuffixed case would be a startup crash.
		mux.Handle(wellKnownPRMPath, handler)
		paths = append(paths, wellKnownPRMPath)
	}
	return paths
}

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

	probeUpstream(cfg)

	mux := http.NewServeMux()
	handler, err := mcpserver.NewHandler(cfg)
	if err != nil {
		return err
	}

	mux.Handle("/mcp", handler)
	if cfg.Auth.Mode == config.AuthModeSSO {
		slog.Info("serving protected-resource metadata",
			"paths", mountProtectedResourceMetadata(mux, cfg),
			"resource", cfg.Metadata.ResourceURL,
			"authorization_servers", cfg.Metadata.AuthorizationServers,
			"scopes_supported", cfg.Metadata.ScopesSupported)
	}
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
