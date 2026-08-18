// Package mcpserver wires the MCP server: tool registration over the scoped
// client factory, the streamable HTTP transport, and the inbound bearer-token
// middleware.
package mcpserver

import (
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
	tools.Register(server, tools.Deps{Upstream: factory, Shared: cfg.SharedTags})
	slog.Info("registered supermemory tools", "shared_tags", len(cfg.SharedTags))

	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server }, nil,
	)

	// Entra seam: swapping the static dev verifier for Entra ID means
	// replacing only this constructor with an OIDC-discovery-based
	// auth.TokenVerifier (oid claim -> TokenInfo.UserID; see driftlock-mcp's
	// newTokenVerifier) and serving a /.well-known/oauth-protected-resource
	// route in app.Run. Nothing downstream changes.
	verifier := smauth.NewStaticVerifier(cfg.Auth.TokenToUser)

	middleware := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{})
	return middleware(handler), nil
}
