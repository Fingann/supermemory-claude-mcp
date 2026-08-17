package config

import (
	"strings"
	"testing"
	"time"
)

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SUPERMEMORY_BASE_URL", "http://localhost:6767")
	t.Setenv("SUPERMEMORY_API_KEY", "master-key")
	t.Setenv("AUTH_TOKENS", "sondre=devtoken,alice=alicetoken")
	t.Setenv("SHARED_TAGS", "")
	t.Setenv("SUPERMEMORY_HTTP_TIMEOUT", "")
}

func TestLoad_HappyPathDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.HTTP.Addr != ":8080" {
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

func TestLoad_RequiredFields(t *testing.T) {
	for _, missing := range []string{"SUPERMEMORY_BASE_URL", "SUPERMEMORY_API_KEY", "AUTH_TOKENS"} {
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
	t.Setenv("SHARED_TAGS", `[
		{"alias":"platform-shared","tag":"platform:shared","read":"all","write":["sondre"]},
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
	rb := cfg.SharedTags[1]
	if rb.Read.All || !rb.Read.Allows("alice") || rb.Write.Allows("sondre") {
		t.Fatalf("unexpected second entry acls: %+v", rb)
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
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
