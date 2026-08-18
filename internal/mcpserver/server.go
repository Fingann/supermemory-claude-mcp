// Package mcpserver wires the MCP server: tool registration over the scoped
// client factory, the streamable HTTP transport, and the inbound bearer-token
// middleware.
package mcpserver

import (
	"fmt"
	"log/slog"
	"net/http"
	"supermemory-mcp/internal/config"
	"supermemory-mcp/internal/scoped"
	"supermemory-mcp/internal/tools"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	smauth "supermemory-mcp/internal/auth"
)

func NewHandler(cfg config.Config) (http.Handler, error) {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    cfg.MCP.Name,
		Version: cfg.MCP.Version,
	}, &mcp.ServerOptions{
		Instructions: tools.ServerInstructions(cfg.ScopeMode),
		Logger:       slog.Default(),
	})

	// One timeout-bearing HTTP client for all upstream calls: an unbounded
	// outbound call is a latent hang.
	httpClient := &http.Client{Timeout: cfg.Supermemory.HTTPTimeout}
	factory, err := scoped.NewFactory(cfg.Supermemory.BaseURL, cfg.Supermemory.APIKey, httpClient)
	if err != nil {
		return nil, err
	}
	tools.Register(server, tools.Deps{
		Upstream: factory,
		Shared:   cfg.SharedTags,
		Mode:     cfg.ScopeMode,
	})
	slog.Info("registered supermemory tools", "scope_mode", cfg.ScopeMode, "shared_tags", len(cfg.SharedTags))

	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server }, nil,
	)

	switch cfg.Auth.Mode {
	case config.AuthModeAPI:
		// Entra seam: swapping the static dev verifier for Entra ID means
		// replacing only this constructor with an OIDC-discovery-based
		// auth.TokenVerifier (oid claim -> TokenInfo.UserID; see driftlock-mcp's
		// newTokenVerifier) and serving a /.well-known/oauth-protected-resource
		// route in app.Run. AUTH_MODE=sso lands as a third case here; nothing
		// downstream changes.
		verifier := smauth.NewStaticVerifier(cfg.Auth.TokenToUser)
		middleware := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{})
		return middleware(handler), nil
	case config.AuthModeNone:
		slog.Warn("authentication is DISABLED (AUTH_MODE=none): /mcp accepts unauthenticated requests — do not expose beyond a trusted network")
		return handler, nil
	default:
		// Not dead code: no exhaustiveness linter runs here, so a mode added to
		// config without a case would otherwise serve the bare handler.
		return nil, fmt.Errorf("unsupported AUTH_MODE %q", cfg.Auth.Mode)
	}
}
