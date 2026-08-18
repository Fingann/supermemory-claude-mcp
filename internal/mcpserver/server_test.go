package mcpserver

import (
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
	if _, err := NewHandler(testConfig(config.AuthModeSSO, scope.ModeEnforced)); err == nil {
		t.Fatal("expected an unsupported-AUTH_MODE error")
	}
}
