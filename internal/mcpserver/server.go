// Package mcpserver wires the MCP server: tool registration over the scoped
// client factory, the streamable HTTP transport, and the inbound bearer-token
// middleware.
package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"supermemory-mcp/internal/config"
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/scoped"
	"supermemory-mcp/internal/tools"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	smauth "supermemory-mcp/internal/auth"
)

const (
	// providerBootTimeout bounds the OIDC discovery fetch made while building the
	// token verifier: an unreachable identity provider must fail startup, not
	// hang it.
	providerBootTimeout = 10 * time.Second
	// sessionTimeout reclaims MCP sessions whose client went away without
	// closing them. It is deliberately measured in hours, not minutes: in go-sdk
	// v1.6.1 the idle timer is paused and reset ONLY by POST requests
	// (streamable.go:541 guards on http.MethodPost), so an open standalone SSE
	// stream does not hold a session alive — the SDK carries a TODO about exactly
	// that and tells clients to send keepalive pings, which we cannot assume they
	// do. At minute scale the timer therefore reclaims *live* sessions: an
	// interactive session idle while its user reads code or goes to lunch gets
	// Close()d, its stream torn down, and the next tool call POSTs a session ID
	// the server has forgotten. Recovery then depends entirely on the client
	// re-initializing.
	//
	// The goal is only to stop ABANDONED sessions accumulating, which a bound
	// this side of "overnight" achieves without touching anything in use. Revisit
	// if the SDK starts pausing the timer for SSE streams.
	sessionTimeout = 12 * time.Hour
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
		func(*http.Request) *mcp.Server { return server },
		// Without a session timeout, an abandoned client session (a closed
		// laptop, a killed editor) is kept alive server-side indefinitely.
		&mcp.StreamableHTTPOptions{SessionTimeout: sessionTimeout},
	)

	switch cfg.Auth.Mode {
	case config.AuthModeSSO:
		verifier, err := newOIDCVerifier(cfg)
		if err != nil {
			return nil, err
		}
		middleware := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{
			Scopes: cfg.MCP.Scopes,
			// Carried in the 401's WWW-Authenticate header, which is how a client
			// finds the authorization server without being told out of band.
			ResourceMetadataURL: cfg.Metadata.ResourceMetadataURL,
		})
		slog.Info("inbound authentication: OIDC",
			"issuer", cfg.OIDC.Issuer, "audience", cfg.OIDC.Audience,
			"user_id_claim", cfg.OIDC.UserIDClaim, "required_scopes", cfg.MCP.Scopes)
		return middleware(handler), nil
	case config.AuthModeAPI:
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

// newOIDCVerifier builds the AUTH_MODE=sso verifier, bounding OIDC discovery so
// a slow or unreachable identity provider cannot hang startup indefinitely.
//
// Under enforced scoping the verified identity also has to be usable as a tag
// component, so the scope package's own validation is handed to the verifier:
// an identity that cannot be scoped is then a 401 with one clear log line,
// instead of every tool failing later for a reason the caller cannot act on.
func newOIDCVerifier(cfg config.Config) (auth.TokenVerifier, error) {
	opts := smauth.OIDCOptions{
		Issuer:      cfg.OIDC.Issuer,
		Audience:    cfg.OIDC.Audience,
		UserIDClaim: cfg.OIDC.UserIDClaim,
	}
	if cfg.ScopeMode == scope.ModeEnforced {
		opts.ValidateUserID = func(userID string) error {
			_, err := scope.New(userID, nil)
			return err
		}
		logIdentityBudget(cfg.OIDC.UserIDClaim)
	}

	ctx, cancel := context.WithTimeout(context.Background(), providerBootTimeout)
	defer cancel()
	return smauth.NewOIDCVerifier(ctx, opts)
}

// logIdentityBudget records how the claim choice interacts with the tag budget:
// `user:<id>:<project>` has to fit upstream's 100-char container-tag limit, so a
// long identity eats into the usable project-name length. GUID-shaped claims
// (Entra's `oid`) are fixed at 36 characters; a `sub` can be longer, and its
// length is not knowable until the first token arrives.
//
// Info, not Warn, and emitted for every claim including `oid`. It used to warn
// on anything but `oid`, which meant every Keycloak/Auth0/Dex deployment running
// the DOCUMENTED DEFAULT (`sub`) logged a warning on every boot for a perfectly
// correct configuration — the same permanently-stuck-on misconfiguration signal
// that the startup probe was just fixed to stop emitting. There is nothing to act
// on here: an identity that genuinely cannot be scoped is rejected at
// verification with its own error, and an over-long tag fails its own call with a
// message naming the limit.
func logIdentityBudget(claim string) {
	slog.Info("enforced scoping: identity claim eats into the project-name budget",
		"user_id_claim", claim,
		"max_final_tag_len", scope.MaxFinalTagLen,
		"note", "a 36-char GUID leaves 58 characters for a project name; set OIDC_USER_ID_CLAIM=oid on Entra ID for that fixed length")
}

// ProtectedResourceMetadataHandler serves the RFC 9728 document that tells an
// MCP client where to authenticate for this resource. app.Run mounts it
// OUTSIDE the bearer middleware: a client that has no token yet must be able to
// read it, and the 401 from /mcp points here.
func ProtectedResourceMetadataHandler(cfg config.Config) http.Handler {
	prm := oauthex.ProtectedResourceMetadata{
		Resource:               cfg.Metadata.ResourceURL,
		AuthorizationServers:   cfg.Metadata.AuthorizationServers,
		ScopesSupported:        cfg.Metadata.ScopesSupported,
		BearerMethodsSupported: cfg.Metadata.BearerMethodsSupported,
	}
	return auth.ProtectedResourceMetadataHandler(&prm)
}
