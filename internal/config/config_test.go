package config

import (
	"strings"
	"supermemory-mcp/internal/scope"
	"testing"
	"time"
)

// setUpstreamEnv sets only the two unconditionally required vars and clears
// everything mode-related, so a test starts from the shipped defaults
// (AUTH_MODE=none, SCOPE_MODE=passthrough) regardless of the developer's shell.
func setUpstreamEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SUPERMEMORY_BASE_URL", "http://localhost:6767")
	t.Setenv("SUPERMEMORY_API_KEY", "master-key")
	t.Setenv("AUTH_MODE", "")
	t.Setenv("SCOPE_MODE", "")
	t.Setenv("AUTH_TOKENS", "")
	t.Setenv("SHARED_TAGS", "")
	t.Setenv("SUPERMEMORY_HTTP_TIMEOUT", "")
}

// setRequiredEnv is setUpstreamEnv plus a working static-token setup. It must
// set AUTH_MODE=api: with tokens configured under the default AUTH_MODE=none,
// Load refuses to start (the fail-loud rule), so every test built on this
// helper would fail for the wrong reason.
func setRequiredEnv(t *testing.T) {
	t.Helper()
	setUpstreamEnv(t)
	t.Setenv("AUTH_MODE", "api")
	t.Setenv("AUTH_TOKENS", "sondre=devtoken,alice=alicetoken")
}

func TestLoad_HappyPathDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.HTTP.Addr != ":6768" {
		t.Fatalf("unexpected addr default: %s", cfg.HTTP.Addr)
	}
	if cfg.MCP.Name != "supermemory-mcp" {
		t.Fatalf("unexpected MCP name default: %s", cfg.MCP.Name)
	}
	if cfg.Supermemory.HTTPTimeout != 15*time.Second {
		t.Fatalf("expected default 15s timeout, got %s", cfg.Supermemory.HTTPTimeout)
	}
	if cfg.Auth.TokenToUser["devtoken"] != "sondre" || cfg.Auth.TokenToUser["alicetoken"] != "alice" {
		t.Fatalf("unexpected token map: %v", cfg.Auth.TokenToUser)
	}
	if len(cfg.SharedTags) != 0 {
		t.Fatalf("expected no shared tags, got %v", cfg.SharedTags)
	}
}

// TestLoad_Modes_Defaults pins the shipped default: with nothing but the
// upstream target configured, the gateway is a plain supermemory agent — no
// auth, no tag enforcement.
func TestLoad_Modes_Defaults(t *testing.T) {
	setUpstreamEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Auth.Mode != AuthModeNone {
		t.Fatalf("expected AUTH_MODE default none, got %q", cfg.Auth.Mode)
	}
	if cfg.ScopeMode != scope.ModePassthrough {
		t.Fatalf("expected SCOPE_MODE default passthrough, got %q", cfg.ScopeMode)
	}
	if cfg.Auth.TokenToUser != nil {
		t.Fatalf("no tokens must be parsed under AUTH_MODE=none, got %v", cfg.Auth.TokenToUser)
	}
}

// TestLoad_Modes_Matrix covers every rejected mode combination plus the three
// valid ones. The rejections are the security-relevant half: a misconfigured
// gateway must refuse to boot rather than run open.
func TestLoad_Modes_Matrix(t *testing.T) {
	tests := []struct {
		name      string
		authMode  string
		scopeMode string
		tokens    string
		shared    string
		wantSub   string // "" = must load
	}{
		{name: "defaults", wantSub: ""},
		{name: "api and enforced", authMode: "api", scopeMode: "enforced", tokens: "sondre=tok"},
		{name: "api and passthrough", authMode: "api", scopeMode: "passthrough", tokens: "sondre=tok"},
		{name: "bad auth mode", authMode: "basic", wantSub: `AUTH_MODE "basic": must be`},
		{name: "sso reserved", authMode: "sso", wantSub: "not implemented yet"},
		{name: "bad scope mode", scopeMode: "strict", wantSub: `SCOPE_MODE "strict": must be`},
		{name: "enforced without auth", scopeMode: "enforced", wantSub: "requires authentication"},
		{name: "api without tokens", authMode: "api", wantSub: "AUTH_TOKENS is required"},
		{name: "tokens without api", tokens: "sondre=tok", wantSub: "AUTH_TOKENS is set but AUTH_MODE"},
		{
			name:   "tokens with enforced but no auth mode",
			tokens: "sondre=tok", scopeMode: "enforced",
			wantSub: "requires authentication", // the missing verifier is reported first
		},
		{
			name:    "shared tags under passthrough",
			shared:  `[{"alias":"a","tag":"team:x","read":"all"}]`,
			wantSub: "SHARED_TAGS is set but SCOPE_MODE",
		},
		// A whitespace-only value is an unset value everywhere else in this
		// loader (env trims); the presence checks must not diverge from that.
		{name: "whitespace tokens are unset", tokens: "   ", wantSub: ""},
		{name: "whitespace shared tags are unset", shared: "  ", wantSub: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setUpstreamEnv(t)
			t.Setenv("AUTH_MODE", tt.authMode)
			t.Setenv("SCOPE_MODE", tt.scopeMode)
			t.Setenv("AUTH_TOKENS", tt.tokens)
			t.Setenv("SHARED_TAGS", tt.shared)

			_, err := Load()
			if tt.wantSub == "" {
				if err != nil {
					t.Fatalf("expected a valid configuration, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tt.wantSub, err)
			}
		})
	}
}

// TestLoad_BaseURLDefault pins the self-hosted supermemory-server default, so
// a bare local run needs only the API key.
func TestLoad_BaseURLDefault(t *testing.T) {
	setUpstreamEnv(t)
	t.Setenv("SUPERMEMORY_BASE_URL", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Supermemory.BaseURL != "http://localhost:6767" {
		t.Fatalf("expected default base URL http://localhost:6767, got %q", cfg.Supermemory.BaseURL)
	}
}

func TestLoad_RequiredFields(t *testing.T) {
	for _, missing := range []string{"SUPERMEMORY_API_KEY", "AUTH_TOKENS"} {
		t.Run(missing, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(missing, "")
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("expected error naming %s, got %v", missing, err)
			}
		})
	}
}

func TestLoad_HTTPTimeout_ParsedAndFallback(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SUPERMEMORY_HTTP_TIMEOUT", "30s")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Supermemory.HTTPTimeout != 30*time.Second {
		t.Fatalf("expected 30s timeout, got %s", cfg.Supermemory.HTTPTimeout)
	}

	// A malformed value falls back to the default rather than erroring.
	t.Setenv("SUPERMEMORY_HTTP_TIMEOUT", "not-a-duration")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Supermemory.HTTPTimeout != 15*time.Second {
		t.Fatalf("expected fallback to 15s, got %s", cfg.Supermemory.HTTPTimeout)
	}
}

func TestLoad_AuthTokens_Malformed(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		wantSub string
	}{
		{"no equals", "sondredevtoken", "userid=token"},
		{"empty token", "sondre=", "userid=token"},
		{"empty user", "=tok", "userid=token"},
		{"invalid user id charset", "Sondre!=tok", "user id"},
		{"colon in user id", "a:b=tok", "user id"},
		{"duplicate token", "sondre=tok,alice=tok", "already assigned"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("AUTH_TOKENS", tt.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tt.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tt.wantSub, err)
			}
		})
	}
}

func TestLoad_AuthTokens_MultipleTokensPerUserAllowed(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("AUTH_TOKENS", "sondre=tok1, sondre=tok2")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Auth.TokenToUser["tok1"] != "sondre" || cfg.Auth.TokenToUser["tok2"] != "sondre" {
		t.Fatalf("unexpected token map: %v", cfg.Auth.TokenToUser)
	}
}

func TestLoad_SharedTags_Parsed(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SCOPE_MODE", "enforced")
	t.Setenv("SHARED_TAGS", `[
		{"alias":"platform-shared","tag":"platform:shared","read":"all","write":["sondre"],"description":"team-wide platform knowledge"},
		{"alias":"team-runbooks","tag":"team:runbooks","read":["sondre","alice"],"write":"none"}
	]`)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.SharedTags) != 2 {
		t.Fatalf("expected 2 shared tags, got %d", len(cfg.SharedTags))
	}
	st := cfg.SharedTags[0]
	if st.Alias != "platform-shared" || st.Tag != "platform:shared" {
		t.Fatalf("unexpected first entry: %+v", st)
	}
	if !st.Read.All || !st.Read.Allows("anyone") {
		t.Fatalf("expected read: all, got %+v", st.Read)
	}
	if !st.Write.Allows("sondre") || st.Write.Allows("alice") {
		t.Fatalf("expected write restricted to sondre, got %+v", st.Write)
	}
	if st.Description != "team-wide platform knowledge" {
		t.Fatalf("description not carried through, got %+v", st)
	}
	rb := cfg.SharedTags[1]
	if rb.Read.All || !rb.Read.Allows("alice") || rb.Write.Allows("sondre") {
		t.Fatalf("unexpected second entry acls: %+v", rb)
	}
	if rb.Description != "" {
		t.Fatalf("omitted description must stay empty, got %+v", rb)
	}
}

func TestLoad_SharedTags_ErrorsCiteIndexAndField(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		wantSub []string
	}{
		{"not json", "nope", []string{"SHARED_TAGS", "JSON"}},
		{"bad access value", `[{"alias":"a","tag":"t","read":"everyone"}]`, []string{"entry 0", "read", "everyone"}},
		{"user prefixed tag", `[{"alias":"ok","tag":"team:x","read":"all"},{"alias":"bad","tag":"user:sondre:leak","read":"all"}]`, []string{"shared tag 1", "user:"}},
		{"bad alias", `[{"alias":"a:b","tag":"team:x","read":"all"}]`, []string{"alias"}},
		{"repo-reserved alias", `[{"alias":"repo_infrastructure","tag":"team:infra","read":"all"}]`, []string{"shared tag 0", "repo_"}},
		{"description over cap", `[{"alias":"ok","tag":"team:x","read":"all","description":"` + strings.Repeat("d", 501) + `"}]`, []string{"shared tag 0", "description", "max 500"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("SCOPE_MODE", "enforced")
			t.Setenv("SHARED_TAGS", tt.value)
			_, err := Load()
			if err == nil {
				t.Fatal("expected error")
			}
			for _, sub := range tt.wantSub {
				if !strings.Contains(err.Error(), sub) {
					t.Fatalf("expected error containing %q, got %v", sub, err)
				}
			}
		})
	}
}
