// Package config loads all runtime configuration from the environment
// (12-factor, no files). Shared tags arrive as a JSON array in SHARED_TAGS —
// deliberately env-only so the same value drops into a k8s ConfigMap later;
// promote to a SHARED_TAGS_FILE if the list ever outgrows an env var.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"supermemory-mcp/internal/scope"
	"time"
)

type Config struct {
	Env         string
	Log         LogConfig
	HTTP        HTTPConfig
	MCP         MCPConfig
	Supermemory SupermemoryConfig
	Auth        AuthConfig
	// OIDC configures the AUTH_MODE=sso token verifier. Empty in every other
	// mode.
	OIDC OIDCConfig
	// Metadata is the OAuth protected-resource document served at
	// /.well-known/oauth-protected-resource. Populated only under
	// AUTH_MODE=sso, which is the only mode where a client has an
	// authorization server to discover.
	Metadata MetadataConfig
	// ScopeMode selects tag enforcement (SCOPE_MODE): scope.ModePassthrough
	// (default) sends supplied project names upstream verbatim;
	// scope.ModeEnforced namespaces them under the caller's identity and
	// requires authentication.
	ScopeMode scope.Mode
	// SharedTags is the validated cross-user allowlist (design doc §7).
	// Changing it is a deploy — the right friction for a security boundary.
	// Enforced mode only.
	SharedTags []scope.SharedTag
}

// LogConfig controls the structured logger. Level is one of debug|info|warn|
// error (default info); Format is json|text (default json, override to text for
// local development).
type LogConfig struct {
	Level  string
	Format string
}

type HTTPConfig struct {
	Addr string
}

type MCPConfig struct {
	Name    string
	Version string
	// Scopes are the scope values REQUIRED on an inbound token (AUTH_MODE=sso).
	// Distinct from Metadata.ScopesSupported, which is what clients are told to
	// ask for; see that field.
	Scopes []string
}

// OIDCConfig is the provider-generic inbound-token verifier configuration
// (AUTH_MODE=sso). Nothing here names an identity provider: any compliant
// issuer works — Entra ID, Keycloak, Auth0, Dex — and the provider-specific
// values live entirely in the deployment's environment (README has the Entra
// example).
type OIDCConfig struct {
	// Issuer is the full OIDC issuer URL, used for discovery
	// (<issuer>/.well-known/openid-configuration) and matched exactly against
	// the token's `iss`. For Entra that is
	// https://login.microsoftonline.com/<tenant-guid>/v2.0 — exact issuer
	// matching is what pins the tenant, so no separate `tid` check is needed.
	Issuer string
	// Audience is the expected `aud` value (the resource this server is).
	Audience string
	// UserIDClaim is the claim whose value becomes TokenInfo.UserID and, in
	// enforced scoping, the identity inside every container tag. Defaults to
	// the standard `sub`; Entra deployments set `oid`, which is stable per user
	// per tenant across applications (`sub` is per-application).
	UserIDClaim string
}

// MetadataConfig is the RFC 9728 protected-resource metadata this server
// publishes so an MCP client can discover where to authenticate.
type MetadataConfig struct {
	ResourceURL            string
	ResourceMetadataURL    string
	AuthorizationServers   []string
	ScopesSupported        []string
	BearerMethodsSupported []string
}

// SupermemoryConfig holds the outbound supermemory-server target. The API key
// is the instance's single master key: it never leaves the scoped client's
// request editor and is never logged.
type SupermemoryConfig struct {
	// BaseURL is the supermemory-server base URL; defaults to the self-hosted
	// default of http://localhost:6767.
	BaseURL string
	// APIKey is the master key attached to every upstream request.
	//nolint:gosec // G117: this field intentionally holds the secret loaded from SUPERMEMORY_API_KEY; it is never serialized or logged.
	APIKey string
	// HTTPTimeout bounds every outbound call to supermemory-server.
	HTTPTimeout time.Duration
}

// AuthMode selects how (or whether) inbound callers are authenticated.
type AuthMode string

// The inbound authentication modes (AUTH_MODE).
const (
	// AuthModeNone serves /mcp unauthenticated — the default, for running as a
	// plain single-tenant supermemory agent on a trusted network.
	AuthModeNone AuthMode = "none"
	// AuthModeAPI is the static AUTH_TOKENS bearer-token verifier.
	AuthModeAPI AuthMode = "api"
	// AuthModeSSO verifies OIDC access tokens from an external identity
	// provider (OIDC_* settings) — the production mode for human users.
	AuthModeSSO AuthMode = "sso"
)

// AuthConfig holds the inbound authentication settings.
type AuthConfig struct {
	// Mode is the verifier to install in front of /mcp.
	Mode AuthMode
	// TokenToUser maps a bearer token to the user ID it authenticates.
	// Multiple tokens may map to the same user; a token may not map to two.
	// Populated only under AuthModeAPI.
	TokenToUser map[string]string
}

// defaultHTTPTimeout bounds outbound calls when SUPERMEMORY_HTTP_TIMEOUT is unset.
const defaultHTTPTimeout = 15 * time.Second

// defaultScope is the scope required on an inbound SSO token (and advertised to
// clients) when MCP_SCOPES is unset.
const defaultScope = "mcp.tools"

// EnvDev is the ENV value that permits convenience defaults. It is the default
// value of ENV itself, so a developer gets them without opting in and a
// deployment loses them by setting ENV to anything else. Exported because it is
// now load-bearing — ENV used to be a log label only.
const EnvDev = "dev"

// localUpstreamURL is the dev-only default for SUPERMEMORY_BASE_URL: the
// supermemory-server default port on the same box (HTTP_ADDR defaults to one
// above it, so the pair co-locates predictably).
const localUpstreamURL = "http://localhost:6767"

func Load() (Config, error) {
	cfg := Config{
		Env: env("ENV", EnvDev),
		Log: LogConfig{
			Level:  env("LOG_LEVEL", "info"),
			Format: env("LOG_FORMAT", "json"),
		},
		HTTP: HTTPConfig{
			// One above the default supermemory-server port (6767), so the
			// pair co-locates predictably on a dev box.
			Addr: env("HTTP_ADDR", ":6768"),
		},
		MCP: MCPConfig{
			Name:    env("MCP_NAME", "supermemory-mcp"),
			Version: env("MCP_VERSION", "0.1.0"),
			Scopes:  splitCSV(env("MCP_SCOPES", defaultScope)),
		},
		Supermemory: SupermemoryConfig{
			// Deliberately no default here; it is applied below, under ENV=dev only.
			BaseURL:     env("SUPERMEMORY_BASE_URL", ""),
			APIKey:      env("SUPERMEMORY_API_KEY", ""),
			HTTPTimeout: parseDuration(env("SUPERMEMORY_HTTP_TIMEOUT", ""), defaultHTTPTimeout),
		},
		OIDC: OIDCConfig{
			Issuer:      env("OIDC_ISSUER", ""),
			Audience:    env("OIDC_AUDIENCE", ""),
			UserIDClaim: env("OIDC_USER_ID_CLAIM", "sub"),
		},
		Metadata: MetadataConfig{
			ResourceURL:          env("MCP_RESOURCE_URL", ""),
			ResourceMetadataURL:  env("MCP_RESOURCE_METADATA_URL", ""),
			AuthorizationServers: splitCSV(env("MCP_AUTHORIZATION_SERVERS", "")),
			// Scopes ADVERTISED to clients (PRM scopes_supported), deliberately
			// decoupled from the scopes VALIDATED on the inbound token
			// (MCP.Scopes): a provider can emit a short value in the token while
			// requiring the fully-qualified form in the authorize request. Entra
			// does exactly that — pairing a bare scope with a resource indicator
			// is rejected (AADSTS9010010), and its resource prefix is compared
			// byte-for-byte, so the advertised value must be
			// https://host//mcp.tools (double slash) when the Application ID URI
			// is https://host/. Defaults to MCP_SCOPES.
			ScopesSupported:        splitCSV(env("MCP_SCOPES_SUPPORTED", env("MCP_SCOPES", defaultScope))),
			BearerMethodsSupported: splitCSV(env("MCP_BEARER_METHODS", "header")),
		},
	}

	if cfg.Supermemory.APIKey == "" {
		return Config{}, errors.New("SUPERMEMORY_API_KEY is required")
	}
	// The upstream URL defaults ONLY in dev, where the point is that a local run
	// needs nothing but the master key. Everywhere else an unset (or mistyped)
	// variable has to fail here: with an unconditional localhost default, a
	// production deployment missing it boots successfully, logs a single probe
	// warning, and then fails every tool call — a silent runtime failure in place
	// of a loud startup one, which is the opposite of how this loader treats
	// AUTH_TOKENS, OIDC_ISSUER and the MCP_RESOURCE_* settings.
	if cfg.Supermemory.BaseURL == "" {
		if cfg.Env != EnvDev {
			return Config{}, fmt.Errorf("SUPERMEMORY_BASE_URL is required when ENV is %q "+
				"(it defaults to %s under ENV=dev only)", cfg.Env, localUpstreamURL)
		}
		cfg.Supermemory.BaseURL = localUpstreamURL
	}

	authMode, err := parseAuthMode(env("AUTH_MODE", string(AuthModeNone)))
	if err != nil {
		return Config{}, err
	}
	scopeMode, err := parseScopeMode(env("SCOPE_MODE", string(scope.ModePassthrough)))
	if err != nil {
		return Config{}, err
	}
	cfg.Auth.Mode, cfg.ScopeMode = authMode, scopeMode

	// Per-user isolation needs a user: there is deliberately no DEFAULT_USER_ID
	// that would let everyone share one identity's namespace.
	if scopeMode == scope.ModeEnforced && authMode == AuthModeNone {
		return Config{}, errors.New(`SCOPE_MODE "enforced" requires authentication: set AUTH_MODE=sso (or AUTH_MODE=api for static dev tokens)`)
	}

	// AUTH_TOKENS is parsed whenever the static verifier is in use, regardless
	// of SCOPE_MODE: api+passthrough still audits real, verified users.
	rawTokens := env("AUTH_TOKENS", "")
	switch {
	case authMode == AuthModeAPI:
		tokens, tokErr := parseAuthTokens(rawTokens)
		if tokErr != nil {
			return Config{}, tokErr
		}
		cfg.Auth.TokenToUser = tokens
	case rawTokens != "" && authMode == AuthModeSSO:
		// Under sso every identity comes from the provider; a static token map
		// would be a second, unaudited way in.
		return Config{}, errors.New(`AUTH_TOKENS is set but AUTH_MODE is "sso": ` +
			`identities come from the identity provider — unset AUTH_TOKENS`)
	case rawTokens != "":
		// Fail loud rather than quietly serving an open port with credentials
		// sitting unused in the environment — the shape a pre-AUTH_MODE
		// deployment takes if it upgrades without touching its config.
		return Config{}, errors.New(`AUTH_TOKENS is set but AUTH_MODE is "none": ` +
			`to keep this deployment's previous behavior set AUTH_MODE=api AND SCOPE_MODE=enforced; ` +
			`to run open, unset AUTH_TOKENS — refusing to start an unauthenticated server with credentials configured`)
	}

	if err := loadSSO(&cfg, authMode); err != nil {
		return Config{}, err
	}

	rawShared := env("SHARED_TAGS", "")
	if scopeMode == scope.ModePassthrough && rawShared != "" {
		// Aliases only mean something to the enforced resolver; honoring the
		// list here would silently do nothing.
		return Config{}, errors.New(`SHARED_TAGS is set but SCOPE_MODE is "passthrough": ` +
			`set SCOPE_MODE=enforced or unset SHARED_TAGS`)
	}
	shared, err := parseSharedTags(rawShared)
	if err != nil {
		return Config{}, err
	}
	cfg.SharedTags = shared

	return cfg, nil
}

// parseAuthMode validates AUTH_MODE.
func parseAuthMode(raw string) (AuthMode, error) {
	switch AuthMode(raw) {
	case AuthModeNone, AuthModeAPI, AuthModeSSO:
		return AuthMode(raw), nil
	default:
		return "", fmt.Errorf(`AUTH_MODE %q: must be "none", "api", or "sso"`, raw)
	}
}

// setting pairs an env var name with its loaded value, so a presence check can
// report the variable an operator has to fix rather than a struct field.
type setting struct{ name, value string }

// loadSSO validates and completes the OIDC and protected-resource-metadata
// settings. Under AUTH_MODE=sso the four provider/resource URLs are required;
// under any other mode a configured OIDC_ISSUER or OIDC_AUDIENCE is a startup
// error, for the same reason AUTH_TOKENS is: a deployment that meant to enable
// SSO and mistyped AUTH_MODE must not come up unauthenticated instead.
func loadSSO(cfg *Config, mode AuthMode) error {
	// Neither of these two has a default, so the loaded value IS the configured
	// value — which is what makes them the honest signal of intent to run SSO.
	provider := []setting{
		{"OIDC_ISSUER", cfg.OIDC.Issuer},
		{"OIDC_AUDIENCE", cfg.OIDC.Audience},
	}
	if mode != AuthModeSSO {
		for _, p := range provider {
			if p.value != "" {
				return fmt.Errorf("%s is set but AUTH_MODE is %q: set AUTH_MODE=sso or unset %s "+
					"— refusing to ignore identity-provider configuration", p.name, mode, p.name)
			}
		}
		// Nothing in these blocks means anything without a verifier; leave them
		// zero (required scopes included — no other mode checks a scope, and a
		// value sitting here would invite one to start) so nothing downstream can
		// read a half-set value.
		cfg.OIDC, cfg.Metadata, cfg.MCP.Scopes = OIDCConfig{}, MetadataConfig{}, nil
		return nil
	}

	resource := []setting{
		{"MCP_RESOURCE_URL", cfg.Metadata.ResourceURL},
		{"MCP_RESOURCE_METADATA_URL", cfg.Metadata.ResourceMetadataURL},
	}
	for _, r := range slices.Concat(provider, resource) {
		if r.value == "" {
			return fmt.Errorf(`%s is required when AUTH_MODE is "sso"`, r.name)
		}
	}
	if err := validateAbsoluteURL("OIDC_ISSUER", cfg.OIDC.Issuer); err != nil {
		return err
	}
	// The resource identifier is published verbatim as the PRM `resource` value
	// and compared byte-for-byte by the authorization server against the resource
	// indicator the client sends. A value missing its scheme still starts the
	// gateway, then fails at the provider (AADSTS-class errors on Entra) with
	// nothing in the gateway's own logs about the cause.
	//
	// Checked as a URI, not as an http(s) URL: unlike the metadata URL below —
	// which this gateway actually SERVES over HTTP and so must be http(s) — a
	// resource identifier only has to be an absolute URI (RFC 8707), and Entra's
	// default Application ID URI form is `api://<app-id>`. Demanding https here
	// would reject a perfectly valid deployment.
	if err := validateResourceIdentifier("MCP_RESOURCE_URL", cfg.Metadata.ResourceURL); err != nil {
		return err
	}
	// The metadata URL is not just advertised in the 401's WWW-Authenticate
	// header — the gateway serves the document at that URL's own path (RFC 9728
	// allows a suffixed form, `…/oauth-protected-resource/mcp`). An unparseable
	// or path-less value would therefore mount the discovery document nowhere a
	// client is going to look, and auth would fail at first contact with nothing
	// in the logs to explain it.
	if err := validateAbsoluteURL("MCP_RESOURCE_METADATA_URL", cfg.Metadata.ResourceMetadataURL); err != nil {
		return err
	}
	if u, _ := url.Parse(cfg.Metadata.ResourceMetadataURL); u.Path == "" || u.Path == "/" {
		return fmt.Errorf("MCP_RESOURCE_METADATA_URL %q: must include the metadata path "+
			"(e.g. https://host/.well-known/oauth-protected-resource)", cfg.Metadata.ResourceMetadataURL)
	}
	if cfg.OIDC.UserIDClaim == "" {
		return errors.New("OIDC_USER_ID_CLAIM must name a claim (default: sub)")
	}
	if len(cfg.MCP.Scopes) == 0 {
		return errors.New("MCP_SCOPES contained no usable scope values")
	}
	if len(cfg.Metadata.AuthorizationServers) == 0 {
		// The issuer is its own authorization server in every deployment we
		// expect; an operator with a split setup sets MCP_AUTHORIZATION_SERVERS.
		cfg.Metadata.AuthorizationServers = []string{cfg.OIDC.Issuer}
	}
	return nil
}

// validateResourceIdentifier checks a value that is an OAuth resource
// identifier rather than an endpoint: it must be an absolute URI with no
// fragment (RFC 8707 §2), but its scheme is the provider's business — Entra
// hands out `api://<app-id>` by default and an https origin only if you ask.
// The check that matters is that a scheme is present at all, since a bare
// `host/path` typo is indistinguishable from a working value until the
// authorization server compares it and refuses.
func validateResourceIdentifier(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s %q: not a valid URI: %w", name, raw, err)
	}
	if !u.IsAbs() {
		return fmt.Errorf("%s %q: must be an absolute URI including its scheme "+
			"(e.g. https://supermemory-mcp.host/ or api://<app-id>)", name, raw)
	}
	if u.Fragment != "" {
		return fmt.Errorf("%s %q: must not contain a fragment", name, raw)
	}
	return nil
}

// validateAbsoluteURL rejects an issuer that discovery could never resolve, at
// startup rather than on the first request. http is tolerated for local test
// issuers; anything else (a bare host, a path, an empty host) is a typo.
func validateAbsoluteURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s %q: not a valid URL: %w", name, raw, err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%s %q: must be an absolute https URL (e.g. https://login.microsoftonline.com/<tenant>/v2.0)", name, raw)
	}
	return nil
}

// splitCSV parses a comma-separated env value into trimmed, non-empty items.
func splitCSV(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// parseScopeMode validates SCOPE_MODE.
func parseScopeMode(raw string) (scope.Mode, error) {
	switch scope.Mode(raw) {
	case scope.ModePassthrough, scope.ModeEnforced:
		return scope.Mode(raw), nil
	default:
		return "", fmt.Errorf(`SCOPE_MODE %q: must be "passthrough" or "enforced"`, raw)
	}
}

// parseAuthTokens parses AUTH_TOKENS ("userid=token,userid=token") into a
// token→user map. User IDs must satisfy the scope package's charset (they end
// up inside container tags); duplicate tokens are ambiguous and rejected.
func parseAuthTokens(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("AUTH_TOKENS is required (format: userid=token,userid=token)")
	}
	out := make(map[string]string)
	for i, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		userID, token, ok := strings.Cut(pair, "=")
		userID, token = strings.TrimSpace(userID), strings.TrimSpace(token)
		if !ok || userID == "" || token == "" {
			return nil, fmt.Errorf("AUTH_TOKENS entry %d (%q): expected userid=token", i, pair)
		}
		// scope.New performs the authoritative user-ID validation; reusing it
		// here means a user ID that loads is guaranteed to resolve at runtime.
		if _, err := scope.New(userID, nil); err != nil {
			return nil, fmt.Errorf("AUTH_TOKENS entry %d: %w", i, err)
		}
		if existing, dup := out[token]; dup {
			return nil, fmt.Errorf("AUTH_TOKENS entry %d: token already assigned to user %q", i, existing)
		}
		out[token] = userID
	}
	if len(out) == 0 {
		return nil, errors.New("AUTH_TOKENS contained no usable entries")
	}
	return out, nil
}

// sharedTagJSON is the SHARED_TAGS wire shape:
//
//	[{"alias":"platform-shared","tag":"platform:shared","read":"all","write":["sondre"],
//	  "description":"team-wide infrastructure knowledge"}]
//
// read/write accept "all", "none" (or omitted), or an array of user IDs.
// description is the optional operator-authored purpose line surfaced to LLMs
// by supermemory_list_projects.
type sharedTagJSON struct {
	Alias       string          `json:"alias"`
	Tag         string          `json:"tag"`
	Read        json.RawMessage `json:"read"`
	Write       json.RawMessage `json:"write"`
	Description string          `json:"description"`
}

// parseSharedTags parses and validates the SHARED_TAGS JSON array. Every error
// cites the failing array index and field so a deploy-time typo is a
// ten-second fix.
func parseSharedTags(raw string) ([]scope.SharedTag, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var entries []sharedTagJSON
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("SHARED_TAGS: not a valid JSON array: %w", err)
	}
	out := make([]scope.SharedTag, 0, len(entries))
	for i, e := range entries {
		read, err := parseAccessList(e.Read)
		if err != nil {
			return nil, fmt.Errorf("SHARED_TAGS entry %d (%s): field read: %w", i, e.Alias, err)
		}
		write, err := parseAccessList(e.Write)
		if err != nil {
			return nil, fmt.Errorf("SHARED_TAGS entry %d (%s): field write: %w", i, e.Alias, err)
		}
		out = append(out, scope.SharedTag{Alias: e.Alias, Tag: e.Tag, Read: read, Write: write, Description: e.Description})
	}
	if err := scope.ValidateShared(out); err != nil {
		return nil, fmt.Errorf("SHARED_TAGS: %w", err)
	}
	return out, nil
}

// parseAccessList parses one read/write field: "all", "none"/absent (nobody),
// or an array of user IDs (validated later by scope.ValidateShared).
func parseAccessList(raw json.RawMessage) (scope.AccessList, error) {
	if len(raw) == 0 {
		return scope.AccessList{}, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch s {
		case "all":
			return scope.AccessList{All: true}, nil
		case "none", "":
			return scope.AccessList{}, nil
		default:
			return scope.AccessList{}, fmt.Errorf(`unknown value %q (expected "all", "none", or a user-id array)`, s)
		}
	}
	var users []string
	if err := json.Unmarshal(raw, &users); err != nil {
		return scope.AccessList{}, fmt.Errorf(`expected "all", "none", or a user-id array, got %s`, raw)
	}
	return scope.AccessList{Users: users}, nil
}

func env(key, fallback string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return v
}

// parseDuration parses a Go duration string (e.g. "15s", "1m"), falling back to
// the default on an empty or malformed value.
func parseDuration(value string, fallback time.Duration) time.Duration {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}
