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
	// ENV is load-bearing now (it gates the upstream-URL default), so it has to be
	// pinned here: a developer with ENV=prod exported would otherwise see every
	// test in this file fail for a reason none of them are about.
	t.Setenv("ENV", EnvDev)
	t.Setenv("SUPERMEMORY_BASE_URL", "http://localhost:6767")
	t.Setenv("SUPERMEMORY_API_KEY", "master-key")
	t.Setenv("AUTH_MODE", "")
	t.Setenv("SCOPE_MODE", "")
	t.Setenv("AUTH_TOKENS", "")
	t.Setenv("SHARED_TAGS", "")
	t.Setenv("SUPERMEMORY_HTTP_TIMEOUT", "")
	// The SSO block too: an OIDC_* value left in the developer's shell is now a
	// startup ERROR under the default AUTH_MODE, which would fail every test
	// here for a reason that has nothing to do with what it asserts.
	for _, key := range ssoEnvKeys {
		t.Setenv(key, "")
	}
}

// ssoEnvKeys is every var the sso block reads, so tests can start from a known
// state and enumerate the required ones.
var ssoEnvKeys = []string{
	"OIDC_ISSUER", "OIDC_AUDIENCE", "OIDC_USER_ID_CLAIM",
	"MCP_RESOURCE_URL", "MCP_RESOURCE_METADATA_URL", "MCP_AUTHORIZATION_SERVERS",
	"MCP_SCOPES", "MCP_SCOPES_SUPPORTED", "MCP_BEARER_METHODS",
}

// setSSOEnv is a minimal working AUTH_MODE=sso configuration: the four required
// values and nothing else, so each test can vary one thing.
func setSSOEnv(t *testing.T) {
	t.Helper()
	setUpstreamEnv(t)
	t.Setenv("AUTH_MODE", "sso")
	t.Setenv("OIDC_ISSUER", "https://login.microsoftonline.com/00000000-0000-0000-0000-000000000000/v2.0")
	t.Setenv("OIDC_AUDIENCE", "11111111-1111-1111-1111-111111111111")
	t.Setenv("MCP_RESOURCE_URL", "https://supermemory-mcp.example.com/")
	t.Setenv("MCP_RESOURCE_METADATA_URL", "https://supermemory-mcp.example.com/.well-known/oauth-protected-resource")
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

// TestLoad_SSO_ResourceIdentifierSchemes: MCP_RESOURCE_URL is an OAuth resource
// identifier, not an endpoint this gateway serves, so its scheme belongs to the
// provider. Entra's default Application ID URI is `api://<app-id>` (the README's
// own Entra walkthrough names that form), and validating it as an https URL would
// reject a working deployment — the exact over-correction this test exists to stop.
func TestLoad_SSO_ResourceIdentifierSchemes(t *testing.T) {
	for _, resource := range []string{
		"https://supermemory-mcp.example.com/",
		"api://11111111-1111-1111-1111-111111111111",
		"urn:example:supermemory-mcp",
	} {
		t.Run(resource, func(t *testing.T) {
			setSSOEnv(t)
			t.Setenv("MCP_RESOURCE_URL", resource)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("resource identifier %q must be accepted: %v", resource, err)
			}
			if cfg.Metadata.ResourceURL != resource {
				t.Fatalf("ResourceURL = %q, want it published verbatim as %q", cfg.Metadata.ResourceURL, resource)
			}
		})
	}
}

// TestLoad_UpstreamURLDefaultsOnlyInDev: the localhost default is a
// local-development convenience — a dev run needs nothing but the master key —
// and it must not extend to a real deployment. An unconditional default turns a
// missing (or mistyped) SUPERMEMORY_BASE_URL from a startup failure into a server
// that boots, warns once from the probe, and then fails every single tool call.
func TestLoad_UpstreamURLDefaultsOnlyInDev(t *testing.T) {
	t.Run("dev fills in localhost", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("SUPERMEMORY_BASE_URL", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("dev must not require the upstream URL: %v", err)
		}
		if cfg.Supermemory.BaseURL != localUpstreamURL {
			t.Fatalf("BaseURL = %q, want the dev default %q", cfg.Supermemory.BaseURL, localUpstreamURL)
		}
	})

	t.Run("any other env requires it", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("ENV", "prod")
		t.Setenv("SUPERMEMORY_BASE_URL", "")

		_, err := Load()
		if err == nil {
			t.Fatal("a deployment with no upstream URL must fail at startup, not at the first tool call")
		}
		for _, want := range []string{"SUPERMEMORY_BASE_URL", "prod"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error should name %q, got %v", want, err)
			}
		}
	})

	t.Run("any other env accepts an explicit value", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("ENV", "prod")
		t.Setenv("SUPERMEMORY_BASE_URL", "https://supermemory.internal:6767")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Supermemory.BaseURL != "https://supermemory.internal:6767" {
			t.Fatalf("BaseURL = %q", cfg.Supermemory.BaseURL)
		}
	})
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
		// sso is a real mode now, but an unconfigured one must still refuse to
		// boot rather than come up with no verifier.
		{name: "sso without oidc config", authMode: "sso", wantSub: "OIDC_ISSUER is required"},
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

// TestLoad_SSO_Defaults pins what a deployment gets for free once it supplies
// the four required values: the standard `sub` identity claim, one required
// scope, and the issuer as its own authorization server.
func TestLoad_SSO_Defaults(t *testing.T) {
	setSSOEnv(t)
	t.Setenv("SCOPE_MODE", "enforced")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Auth.Mode != AuthModeSSO || cfg.ScopeMode != scope.ModeEnforced {
		t.Fatalf("unexpected modes: %q / %q", cfg.Auth.Mode, cfg.ScopeMode)
	}
	if cfg.OIDC.UserIDClaim != "sub" {
		t.Errorf("expected the standard sub claim by default, got %q", cfg.OIDC.UserIDClaim)
	}
	if strings.Join(cfg.MCP.Scopes, ",") != "mcp.tools" {
		t.Errorf("expected the default required scope, got %v", cfg.MCP.Scopes)
	}
	if strings.Join(cfg.Metadata.ScopesSupported, ",") != "mcp.tools" {
		t.Errorf("advertised scopes must default to the required ones, got %v", cfg.Metadata.ScopesSupported)
	}
	if strings.Join(cfg.Metadata.AuthorizationServers, ",") != cfg.OIDC.Issuer {
		t.Errorf("authorization servers must default to the issuer, got %v", cfg.Metadata.AuthorizationServers)
	}
	if strings.Join(cfg.Metadata.BearerMethodsSupported, ",") != "header" {
		t.Errorf("expected the header bearer method, got %v", cfg.Metadata.BearerMethodsSupported)
	}
	if cfg.Auth.TokenToUser != nil {
		t.Errorf("no static tokens may be parsed under sso, got %v", cfg.Auth.TokenToUser)
	}
}

// TestLoad_SSO_ScopesSupportedDecoupledFromRequiredScopes: the scope value
// VALIDATED on an inbound token and the one ADVERTISED to clients have to be
// settable independently. Entra forces exactly this split — it emits the short
// value in `scp`, but byte-compares the resource prefix in an authorize
// request, so clients must be told the double-slash form.
func TestLoad_SSO_ScopesSupportedDecoupledFromRequiredScopes(t *testing.T) {
	setSSOEnv(t)
	t.Setenv("MCP_SCOPES", "mcp.tools")
	t.Setenv("MCP_SCOPES_SUPPORTED", "https://supermemory-mcp.example.com//mcp.tools")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Join(cfg.MCP.Scopes, ",") != "mcp.tools" {
		t.Errorf("required scopes must stay the short form, got %v", cfg.MCP.Scopes)
	}
	if strings.Join(cfg.Metadata.ScopesSupported, ",") != "https://supermemory-mcp.example.com//mcp.tools" {
		t.Errorf("advertised scopes must be the configured value verbatim, got %v", cfg.Metadata.ScopesSupported)
	}
}

// TestLoad_SSO_MultiValuedSettings: the comma-separated settings must survive
// whitespace, and drop empties rather than producing a "" scope that no token
// can ever satisfy.
func TestLoad_SSO_MultiValuedSettings(t *testing.T) {
	setSSOEnv(t)
	t.Setenv("MCP_SCOPES", " mcp.tools , mcp.admin ,")
	t.Setenv("MCP_AUTHORIZATION_SERVERS", "https://a.example, https://b.example")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Join(cfg.MCP.Scopes, "|") != "mcp.tools|mcp.admin" {
		t.Errorf("unexpected scopes: %v", cfg.MCP.Scopes)
	}
	if strings.Join(cfg.Metadata.AuthorizationServers, "|") != "https://a.example|https://b.example" {
		t.Errorf("unexpected authorization servers: %v", cfg.Metadata.AuthorizationServers)
	}
}

// TestLoad_SSO_Rejections covers every way an sso deployment can be
// misconfigured. All of them must fail at startup: a gateway that comes up
// without the verifier its operator intended is the one outcome worth failing
// loudly to avoid.
func TestLoad_SSO_Rejections(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T)
		wantSub string
	}{
		{
			name:    "missing issuer",
			setup:   func(t *testing.T) { t.Setenv("OIDC_ISSUER", "") },
			wantSub: "OIDC_ISSUER is required",
		},
		{
			name:    "missing audience",
			setup:   func(t *testing.T) { t.Setenv("OIDC_AUDIENCE", "") },
			wantSub: "OIDC_AUDIENCE is required",
		},
		{
			name:    "missing resource url",
			setup:   func(t *testing.T) { t.Setenv("MCP_RESOURCE_URL", "") },
			wantSub: "MCP_RESOURCE_URL is required",
		},
		{
			name:    "missing resource metadata url",
			setup:   func(t *testing.T) { t.Setenv("MCP_RESOURCE_METADATA_URL", "") },
			wantSub: "MCP_RESOURCE_METADATA_URL is required",
		},
		{
			// Published verbatim as the PRM `resource` and compared byte-for-byte
			// at the authorization server, so a scheme-less value starts fine and
			// then fails at the provider with nothing in this gateway's logs.
			name:    "resource url is not absolute",
			setup:   func(t *testing.T) { t.Setenv("MCP_RESOURCE_URL", "supermemory-mcp.example.com/") },
			wantSub: "must be an absolute URI",
		},
		{
			name:    "resource url with a fragment",
			setup:   func(t *testing.T) { t.Setenv("MCP_RESOURCE_URL", "https://supermemory-mcp.example.com/#frag") },
			wantSub: "must not contain a fragment",
		},
		{
			// The gateway serves the metadata document at this URL's own path, so
			// a value it cannot take a path from would publish discovery nowhere a
			// client looks — and the failure would show up as an auth error with
			// nothing in the logs about the cause.
			name:    "resource metadata url is not a URL",
			setup:   func(t *testing.T) { t.Setenv("MCP_RESOURCE_METADATA_URL", "supermemory-mcp.example.com/.well-known") },
			wantSub: "must be an absolute https URL",
		},
		{
			name:    "resource metadata url has no path",
			setup:   func(t *testing.T) { t.Setenv("MCP_RESOURCE_METADATA_URL", "https://supermemory-mcp.example.com") },
			wantSub: "must include the metadata path",
		},
		{
			// Discovery could never resolve these, so catching them at startup
			// beats a first request that fails for an unrelated-looking reason.
			name:    "issuer is not a URL",
			setup:   func(t *testing.T) { t.Setenv("OIDC_ISSUER", "login.microsoftonline.com/tenant/v2.0") },
			wantSub: "must be an absolute https URL",
		},
		{
			name:    "issuer has no host",
			setup:   func(t *testing.T) { t.Setenv("OIDC_ISSUER", "https:///v2.0") },
			wantSub: "must be an absolute https URL",
		},
		{
			// A second, unaudited way in — and one whose identities would sit in
			// the same namespace as the provider's.
			name:    "static tokens alongside sso",
			setup:   func(t *testing.T) { t.Setenv("AUTH_TOKENS", "sondre=devtoken") },
			wantSub: `AUTH_TOKENS is set but AUTH_MODE is "sso"`,
		},
		{
			name:    "identity claim explicitly blanked",
			setup:   func(t *testing.T) { t.Setenv("OIDC_USER_ID_CLAIM", " ") },
			wantSub: "", // whitespace is an unset value everywhere in this loader
		},
		{
			name:    "no usable scope values",
			setup:   func(t *testing.T) { t.Setenv("MCP_SCOPES", " , ") },
			wantSub: "MCP_SCOPES contained no usable scope",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setSSOEnv(t)
			tt.setup(t)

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

// TestLoad_OIDCConfigWithoutSSOMode is the mirror of the AUTH_TOKENS fail-loud
// rule: identity-provider settings present while some other mode is selected
// means the operator meant to enable SSO. Serving open (or with dev tokens)
// instead would be the wrong reading of that intent.
func TestLoad_OIDCConfigWithoutSSOMode(t *testing.T) {
	for _, mode := range []string{"", "api"} {
		for _, key := range []string{"OIDC_ISSUER", "OIDC_AUDIENCE"} {
			t.Run(mode+"/"+key, func(t *testing.T) {
				if mode == "api" {
					setRequiredEnv(t)
				} else {
					setUpstreamEnv(t)
				}
				t.Setenv(key, "https://login.microsoftonline.com/tenant/v2.0")

				_, err := Load()
				if err == nil || !strings.Contains(err.Error(), key+" is set but AUTH_MODE is") {
					t.Fatalf("expected a rejection naming %s, got %v", key, err)
				}
			})
		}
	}
}

// TestLoad_NonSSOModesLeaveTheOIDCBlockZero: no other mode may read a
// half-populated verifier or publish metadata for an authorization server it
// does not have.
func TestLoad_NonSSOModesLeaveTheOIDCBlockZero(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("MCP_RESOURCE_URL", "https://supermemory-mcp.example.com/")
	t.Setenv("MCP_SCOPES", "mcp.tools")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.OIDC != (OIDCConfig{}) {
		t.Errorf("expected a zero OIDC block under api, got %+v", cfg.OIDC)
	}
	if cfg.Metadata.ResourceURL != "" || len(cfg.Metadata.ScopesSupported) != 0 {
		t.Errorf("expected zero protected-resource metadata under api, got %+v", cfg.Metadata)
	}
	if len(cfg.MCP.Scopes) != 0 {
		t.Errorf("no mode but sso validates scopes; expected none, got %v", cfg.MCP.Scopes)
	}
}

// TestLoad_EnforcedWithoutAuthRecommendsSSO: the error an operator is most
// likely to hit must point at the production mode, not only at the dev one.
func TestLoad_EnforcedWithoutAuthRecommendsSSO(t *testing.T) {
	setUpstreamEnv(t)
	t.Setenv("SCOPE_MODE", "enforced")

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "AUTH_MODE=sso") {
		t.Fatalf("expected the error to recommend AUTH_MODE=sso, got %v", err)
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
