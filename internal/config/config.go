// Package config loads all runtime configuration from the environment
// (12-factor, no files). Shared tags arrive as a JSON array in SHARED_TAGS —
// deliberately env-only so the same value drops into a k8s ConfigMap later;
// promote to a SHARED_TAGS_FILE if the list ever outgrows an env var.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
	// SharedTags is the validated cross-user allowlist (design doc §7).
	// Changing it is a deploy — the right friction for a security boundary.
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
}

// SupermemoryConfig holds the outbound supermemory-server target. The API key
// is the instance's single master key: it never leaves the scoped client's
// request editor and is never logged.
type SupermemoryConfig struct {
	// BaseURL is the supermemory-server base URL, e.g. http://localhost:6767.
	BaseURL string
	// APIKey is the master key attached to every upstream request.
	//nolint:gosec // G117: this field intentionally holds the secret loaded from SUPERMEMORY_API_KEY; it is never serialized or logged.
	APIKey string
	// HTTPTimeout bounds every outbound call to supermemory-server.
	HTTPTimeout time.Duration
}

// AuthConfig holds the static dev token map. Entra replaces this whole block
// later; nothing else depends on its shape.
type AuthConfig struct {
	// TokenToUser maps a bearer token to the user ID it authenticates.
	// Multiple tokens may map to the same user; a token may not map to two.
	TokenToUser map[string]string
}

// defaultHTTPTimeout bounds outbound calls when SUPERMEMORY_HTTP_TIMEOUT is unset.
const defaultHTTPTimeout = 15 * time.Second

func Load() (Config, error) {
	cfg := Config{
		Env: env("ENV", "dev"),
		Log: LogConfig{
			Level:  env("LOG_LEVEL", "info"),
			Format: env("LOG_FORMAT", "json"),
		},
		HTTP: HTTPConfig{
			Addr: env("HTTP_ADDR", ":8080"),
		},
		MCP: MCPConfig{
			Name:    env("MCP_NAME", "supermemory-mcp"),
			Version: env("MCP_VERSION", "0.1.0"),
		},
		Supermemory: SupermemoryConfig{
			BaseURL:     env("SUPERMEMORY_BASE_URL", ""),
			APIKey:      env("SUPERMEMORY_API_KEY", ""),
			HTTPTimeout: parseDuration(env("SUPERMEMORY_HTTP_TIMEOUT", ""), defaultHTTPTimeout),
		},
	}

	if cfg.Supermemory.BaseURL == "" {
		return Config{}, errors.New("SUPERMEMORY_BASE_URL is required")
	}
	if cfg.Supermemory.APIKey == "" {
		return Config{}, errors.New("SUPERMEMORY_API_KEY is required")
	}

	tokens, err := parseAuthTokens(env("AUTH_TOKENS", ""))
	if err != nil {
		return Config{}, err
	}
	cfg.Auth.TokenToUser = tokens

	shared, err := parseSharedTags(env("SHARED_TAGS", ""))
	if err != nil {
		return Config{}, err
	}
	cfg.SharedTags = shared

	return cfg, nil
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
//	[{"alias":"platform-shared","tag":"platform:shared","read":"all","write":["sondre"]}]
//
// read/write accept "all", "none" (or omitted), or an array of user IDs.
type sharedTagJSON struct {
	Alias string          `json:"alias"`
	Tag   string          `json:"tag"`
	Read  json.RawMessage `json:"read"`
	Write json.RawMessage `json:"write"`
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
		out = append(out, scope.SharedTag{Alias: e.Alias, Tag: e.Tag, Read: read, Write: write})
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
