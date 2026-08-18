package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"supermemory-mcp/internal/config"
	"supermemory-mcp/internal/scope"
	"testing"
	"time"
)

// testConfig is a loadable configuration for the given modes. The upstream URL
// is never dialed: these tests stop at the auth middleware.
func testConfig(authMode config.AuthMode, scopeMode scope.Mode) config.Config {
	cfg := config.Config{
		MCP: config.MCPConfig{Name: "supermemory-mcp", Version: "test"},
		Supermemory: config.SupermemoryConfig{
			BaseURL:     "http://127.0.0.1:6767",
			APIKey:      "master-key",
			HTTPTimeout: time.Second,
		},
		Auth:      config.AuthConfig{Mode: authMode},
		ScopeMode: scopeMode,
	}
	if authMode == config.AuthModeAPI {
		cfg.Auth.TokenToUser = map[string]string{"devtoken": "sondre"}
	}
	return cfg
}

// postMCP sends a tokenless POST /mcp and returns the status code.
func postMCP(t *testing.T, h http.Handler) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// TestNewHandler_AuthModeAPI_RejectsTokenlessRequests: AUTH_MODE=api keeps
// today's behavior — the bearer middleware answers before the MCP handler.
func TestNewHandler_AuthModeAPI_RejectsTokenlessRequests(t *testing.T) {
	h, err := NewHandler(testConfig(config.AuthModeAPI, scope.ModeEnforced))
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	if got := postMCP(t, h); got != http.StatusUnauthorized {
		t.Fatalf("expected 401 without a token, got %d", got)
	}
}

// TestNewHandler_AuthModeNone_ServesWithoutToken: with no verifier installed,
// a tokenless request must reach the MCP handler. The assertion is "not 401"
// rather than "200": the streamable handler is free to answer a bare POST with
// its own 4xx, and what matters here is that auth is not what stopped it.
func TestNewHandler_AuthModeNone_ServesWithoutToken(t *testing.T) {
	h, err := NewHandler(testConfig(config.AuthModeNone, scope.ModePassthrough))
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	if got := postMCP(t, h); got == http.StatusUnauthorized {
		t.Fatal("AUTH_MODE=none must not install the bearer middleware")
	}
}

// TestNewHandler_UnknownAuthMode_Fails: the defensive default case. A mode
// added to config but not wired here must fail loudly at startup instead of
// silently serving the unauthenticated handler.
func TestNewHandler_UnknownAuthMode_Fails(t *testing.T) {
	if _, err := NewHandler(testConfig(config.AuthMode("basic"), scope.ModeEnforced)); err == nil {
		t.Fatal("expected an unsupported-AUTH_MODE error")
	}
}

// discoveryOnlyIssuer serves just enough OIDC metadata for provider
// construction. Signing keys are fetched lazily on the first verification, so
// tests that never present a token need no key material; internal/auth's tests
// own the full signing-issuer coverage.
func discoveryOnlyIssuer(t *testing.T) string {
	t.Helper()
	var issuer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"` + issuer + `","jwks_uri":"` + issuer + `/keys",` +
			`"authorization_endpoint":"` + issuer + `/authorize","token_endpoint":"` + issuer + `/token",` +
			`"response_types_supported":["code"],"subject_types_supported":["public"],` +
			`"id_token_signing_alg_values_supported":["RS256"]}`))
	}))
	t.Cleanup(srv.Close)
	issuer = srv.URL
	return issuer
}

// ssoConfig is testConfig plus a working SSO block pointed at a local issuer.
func ssoConfig(t *testing.T, scopeMode scope.Mode) config.Config {
	t.Helper()
	cfg := testConfig(config.AuthModeSSO, scopeMode)
	cfg.MCP.Scopes = []string{"mcp.tools"}
	cfg.OIDC = config.OIDCConfig{
		Issuer:      discoveryOnlyIssuer(t),
		Audience:    "server-app-guid",
		UserIDClaim: "oid",
	}
	cfg.Metadata = config.MetadataConfig{
		ResourceURL:            "https://supermemory-mcp.example.com/",
		ResourceMetadataURL:    "https://supermemory-mcp.example.com/.well-known/oauth-protected-resource",
		AuthorizationServers:   []string{cfg.OIDC.Issuer},
		ScopesSupported:        []string{"https://supermemory-mcp.example.com//mcp.tools"},
		BearerMethodsSupported: []string{"header"},
	}
	return cfg
}

// TestNewHandler_AuthModeSSO_RejectsTokenlessRequests: the 401 must carry
// resource_metadata. That header is the entire discovery path for an MCP client
// that has never authenticated here — without it, Claude Code cannot find the
// login it needs, and the connection just looks broken.
func TestNewHandler_AuthModeSSO_RejectsTokenlessRequests(t *testing.T) {
	cfg := ssoConfig(t, scope.ModeEnforced)
	h, err := NewHandler(cfg)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without a token, got %d", rec.Code)
	}
	challenge := rec.Header().Get("WWW-Authenticate")
	if !strings.Contains(challenge, cfg.Metadata.ResourceMetadataURL) {
		t.Fatalf("WWW-Authenticate must point at the resource metadata, got %q", challenge)
	}
}

// TestNewHandler_AuthModeSSO_BadTokenIsRejected: a syntactically valid bearer
// header signed by nobody must not get further than the tokenless case.
func TestNewHandler_AuthModeSSO_BadTokenIsRejected(t *testing.T) {
	h, err := NewHandler(ssoConfig(t, scope.ModeEnforced))
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for an unverifiable token, got %d", rec.Code)
	}
}

// TestNewHandler_AuthModeSSO_UnreachableIssuerFailsStartup: an identity provider
// that cannot be discovered must stop the process, not produce a gateway that
// 401s every request for a reason nobody can see.
func TestNewHandler_AuthModeSSO_UnreachableIssuerFailsStartup(t *testing.T) {
	cfg := ssoConfig(t, scope.ModeEnforced)
	cfg.OIDC.Issuer = "http://127.0.0.1:1/not-an-issuer"

	if _, err := NewHandler(cfg); err == nil {
		t.Fatal("expected startup to fail on an unreachable issuer")
	}
}

// TestProtectedResourceMetadataHandler: the document a client fetches before it
// has any token. It must advertise the resource, its authorization servers and
// the scopes to request — the last of which is deliberately not the same string
// as the scope required on the token (see config.MetadataConfig).
func TestProtectedResourceMetadataHandler(t *testing.T) {
	cfg := ssoConfig(t, scope.ModeEnforced)
	rec := httptest.NewRecorder()
	ProtectedResourceMetadataHandler(cfg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var doc struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
		ScopesSupported      []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("metadata is not valid JSON: %v (%s)", err, rec.Body.String())
	}
	if doc.Resource != cfg.Metadata.ResourceURL {
		t.Errorf("resource = %q, want %q", doc.Resource, cfg.Metadata.ResourceURL)
	}
	if strings.Join(doc.AuthorizationServers, ",") != cfg.OIDC.Issuer {
		t.Errorf("authorization_servers = %v, want the issuer", doc.AuthorizationServers)
	}
	if strings.Join(doc.ScopesSupported, ",") != cfg.Metadata.ScopesSupported[0] {
		t.Errorf("scopes_supported = %v, want the advertised form", doc.ScopesSupported)
	}
}
