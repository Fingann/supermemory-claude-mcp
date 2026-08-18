package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

// The claim-mapping tests below run without an issuer: they exercise the part
// with all the provider variation in it (which claim carries the identity, the
// three shapes a scope claim comes in) directly. The end-to-end tests further
// down stand up a real signing issuer, because signature, audience, issuer and
// algorithm handling is the half that a hand-built TokenInfo cannot prove.

func claims(t *testing.T, kv map[string]any) map[string]json.RawMessage {
	t.Helper()
	out := make(map[string]json.RawMessage, len(kv))
	for k, v := range kv {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal claim %q: %v", k, err)
		}
		out[k] = raw
	}
	return out
}

func TestTokenInfo_UserIDClaim(t *testing.T) {
	tests := []struct {
		name    string
		claim   string
		kv      map[string]any
		want    string
		wantErr bool
	}{
		{
			name:  "configured claim wins over sub",
			claim: "oid",
			kv:    map[string]any{"sub": "per-app-subject", "oid": "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b"},
			want:  "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b",
		},
		{name: "sub is the default", claim: "sub", kv: map[string]any{"sub": "alice"}, want: "alice"},
		// An absent or empty identity must never become a usable TokenInfo: with
		// enforced scoping an empty UserID would collapse every caller into the
		// same `user::<project>` namespace.
		{name: "claim absent", claim: "oid", kv: map[string]any{"sub": "alice"}, wantErr: true},
		{name: "claim empty", claim: "sub", kv: map[string]any{"sub": ""}, wantErr: true},
		{name: "claim not a string", claim: "sub", kv: map[string]any{"sub": map[string]any{"id": "alice"}}, wantErr: true},
		{name: "claim numeric", claim: "sub", kv: map[string]any{"sub": 12345}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := tokenInfo(claims(t, tt.kv), OIDCOptions{UserIDClaim: tt.claim})
			if tt.wantErr {
				if !errors.Is(err, sdkauth.ErrInvalidToken) {
					t.Fatalf("expected ErrInvalidToken, got info=%v err=%v", info, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if info.UserID != tt.want {
				t.Fatalf("UserID = %q, want %q", info.UserID, tt.want)
			}
		})
	}
}

// TestTokenInfo_ValidateUserID: an identity the deployment cannot use (too long
// or wrong charset for a container tag) must fail once at the door, not turn
// every later tool call into an opaque error.
func TestTokenInfo_ValidateUserID(t *testing.T) {
	opts := OIDCOptions{
		UserIDClaim:    "sub",
		ValidateUserID: func(id string) error { return fmt.Errorf("user id %q is unusable", id) },
	}
	if _, err := tokenInfo(claims(t, map[string]any{"sub": "alice"}), opts); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("a rejected identity must fail verification, got %v", err)
	}

	opts.ValidateUserID = func(string) error { return nil }
	if _, err := tokenInfo(claims(t, map[string]any{"sub": "alice"}), opts); err != nil {
		t.Fatalf("an accepted identity must verify: %v", err)
	}
}

func TestScopesFromClaims(t *testing.T) {
	tests := []struct {
		name string
		kv   map[string]any
		want []string
	}{
		{name: "entra scp is space separated", kv: map[string]any{"scp": "mcp.tools other"}, want: []string{"mcp.tools", "other"}},
		{name: "standard scope claim", kv: map[string]any{"scope": "mcp.tools"}, want: []string{"mcp.tools"}},
		{name: "scp as an array", kv: map[string]any{"scp": []string{"mcp.tools", "other"}}, want: []string{"mcp.tools", "other"}},
		{name: "scp wins over scope", kv: map[string]any{"scp": "from-scp", "scope": "from-scope"}, want: []string{"from-scp"}},
		// No scopes must stay nil rather than [""], so the go-sdk's required-scope
		// check sees an empty grant and 403s.
		{name: "no scope claim", kv: map[string]any{"sub": "alice"}, want: nil},
		{name: "blank scope claim", kv: map[string]any{"scope": "   "}, want: nil},
		{name: "empty array falls through", kv: map[string]any{"scp": []string{}, "scope": "mcp.tools"}, want: []string{"mcp.tools"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scopesFromClaims(claims(t, tt.kv))
			if strings.Join(got, " ") != strings.Join(tt.want, " ") {
				t.Fatalf("scopes = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewOIDCVerifier_RequiresConfiguration(t *testing.T) {
	for _, opts := range []OIDCOptions{
		{Audience: "aud", UserIDClaim: "sub"},
		{Issuer: "https://issuer.example", UserIDClaim: "sub"},
		{Issuer: "https://issuer.example", Audience: "aud"},
	} {
		if _, err := NewOIDCVerifier(context.Background(), opts); err == nil {
			t.Errorf("NewOIDCVerifier(%+v): expected an error", opts)
		}
	}
}

// TestNewOIDCVerifier_UnreachableIssuer: discovery failure must fail startup
// with a diagnosable error rather than yielding a verifier that 401s everything.
func TestNewOIDCVerifier_UnreachableIssuer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := NewOIDCVerifier(context.Background(), OIDCOptions{
		Issuer: srv.URL, Audience: "aud", UserIDClaim: "sub",
	})
	if err == nil {
		t.Fatal("expected an OIDC discovery error")
	}
	if !strings.Contains(err.Error(), "discovery") {
		t.Fatalf("error should name discovery, got %v", err)
	}
}

// --- end-to-end verification against a local signing issuer ---------------
//
// The issuer is hand-rolled (discovery document, JWKS, RS256 signing) rather
// than mocked at the library boundary: what needs proving is that the real
// go-oidc verifier, configured the way this package configures it, accepts our
// tokens and rejects the forgeries — audience swap, issuer swap, expiry,
// algorithm substitution, unknown key.

type testIssuer struct {
	url string
	key *rsa.PrivateKey
	kid string
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	iss := &testIssuer{key: key, kid: "test-key-1"}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{
			"issuer":                                iss.url,
			"jwks_uri":                              iss.url + "/keys",
			"authorization_endpoint":                iss.url + "/authorize",
			"token_endpoint":                        iss.url + "/token",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{"keys": []any{map[string]any{
			"kty": "RSA",
			"alg": "RS256",
			"use": "sig",
			"kid": iss.kid,
			"n":   b64(key.N.Bytes()),
			"e":   b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	iss.url = srv.URL
	return iss
}

// sign builds a JWT with the given header overrides and claims. Header
// overrides exist so a test can attempt algorithm substitution.
func (i *testIssuer) sign(t *testing.T, header map[string]any, payload map[string]any) string {
	t.Helper()
	h := map[string]any{"alg": "RS256", "typ": "JWT", "kid": i.kid}
	for k, v := range header {
		h[k] = v
	}
	signingInput := b64(mustJSON(t, h)) + "." + b64(mustJSON(t, payload))
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := i.key.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return signingInput + "." + b64(sig)
}

// token mints a valid token for this issuer, with the supplied claims layered
// over a working baseline so each test states only what it is varying.
func (i *testIssuer) token(t *testing.T, audience string, overrides map[string]any) string {
	t.Helper()
	payload := map[string]any{
		"iss": i.url,
		"aud": audience,
		"sub": "per-app-subject",
		"oid": "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b",
		"scp": "mcp.tools",
		"iat": time.Now().Add(-time.Minute).Unix(),
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	for k, v := range overrides {
		payload[k] = v
	}
	return i.sign(t, nil, payload)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return out
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(mustJSON(t, v)); err != nil {
		t.Errorf("write response: %v", err)
	}
}

func TestOIDCVerifier_AcceptsAValidToken(t *testing.T) {
	iss := newTestIssuer(t)
	verify, err := NewOIDCVerifier(context.Background(), OIDCOptions{
		Issuer: iss.url, Audience: "server-app-guid", UserIDClaim: "oid",
	})
	if err != nil {
		t.Fatalf("NewOIDCVerifier: %v", err)
	}

	info, err := verify(context.Background(), iss.token(t, "server-app-guid", nil), nil)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if info.UserID != "2f0e8a4c-9d31-4b7a-8f6e-1c2d3e4f5a6b" {
		t.Fatalf("UserID = %q, want the oid claim", info.UserID)
	}
	if strings.Join(info.Scopes, ",") != "mcp.tools" {
		t.Fatalf("Scopes = %v, want [mcp.tools]", info.Scopes)
	}
	// go-sdk v1.6.1's RequireBearerToken rejects a zero or past Expiration, so
	// the passthrough of the token's own expiry is load-bearing.
	if info.Expiration.IsZero() || info.Expiration.Before(time.Now()) {
		t.Fatalf("Expiration = %v, want the token's future expiry", info.Expiration)
	}
}

func TestOIDCVerifier_RejectsForgedTokens(t *testing.T) {
	iss := newTestIssuer(t)
	other := newTestIssuer(t)
	verify, err := NewOIDCVerifier(context.Background(), OIDCOptions{
		Issuer: iss.url, Audience: "server-app-guid", UserIDClaim: "oid",
	})
	if err != nil {
		t.Fatalf("NewOIDCVerifier: %v", err)
	}

	tests := []struct {
		name  string
		token func() string
	}{
		{
			// A token minted for a different resource must not work here: this is
			// the check that stops a token for another API being replayed at us.
			name:  "audience for another resource",
			token: func() string { return iss.token(t, "some-other-api", nil) },
		},
		{
			name:  "issuer claim does not match",
			token: func() string { return iss.token(t, "server-app-guid", map[string]any{"iss": "https://evil.example"}) },
		},
		{
			// Signed by a different key, and claiming our issuer.
			name: "signed by another issuer's key",
			token: func() string {
				return other.sign(t, nil, map[string]any{"iss": iss.url, "aud": "server-app-guid", "oid": "x", "exp": time.Now().Add(time.Hour).Unix()})
			},
		},
		{
			name: "expired",
			token: func() string {
				return iss.token(t, "server-app-guid", map[string]any{"exp": time.Now().Add(-time.Minute).Unix()})
			},
		},
		{
			// Algorithm substitution: the header claims an algorithm we do not
			// accept, so the token must be refused before any signature check.
			name: "unsupported algorithm",
			token: func() string {
				return iss.sign(t, map[string]any{"alg": "HS256"}, map[string]any{"iss": iss.url, "aud": "server-app-guid", "oid": "x", "exp": time.Now().Add(time.Hour).Unix()})
			},
		},
		{
			name: "unsigned token",
			token: func() string {
				return iss.sign(t, map[string]any{"alg": "none"}, map[string]any{"iss": iss.url, "aud": "server-app-guid", "oid": "x", "exp": time.Now().Add(time.Hour).Unix()})
			},
		},
		{
			name: "unknown key id",
			token: func() string {
				return iss.sign(t, map[string]any{"kid": "rotated-away"}, map[string]any{"iss": iss.url, "aud": "server-app-guid", "oid": "x", "exp": time.Now().Add(time.Hour).Unix()})
			},
		},
		{name: "not a jwt", token: func() string { return "not-a-token" }},
		{
			// Verified, but carrying no usable identity.
			name: "missing the identity claim",
			token: func() string {
				return iss.sign(t, nil, map[string]any{"iss": iss.url, "aud": "server-app-guid", "sub": "only-sub", "exp": time.Now().Add(time.Hour).Unix()})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := verify(context.Background(), tt.token(), nil)
			if !errors.Is(err, sdkauth.ErrInvalidToken) {
				t.Fatalf("expected ErrInvalidToken, got info=%+v err=%v", info, err)
			}
		})
	}
}

// TestOIDCVerifier_RejectsUnscopableIdentity wires the real enforced-scoping
// validator shape: a verified but unusable identity is a 401, not a
// half-working session.
func TestOIDCVerifier_RejectsUnscopableIdentity(t *testing.T) {
	iss := newTestIssuer(t)
	verify, err := NewOIDCVerifier(context.Background(), OIDCOptions{
		Issuer: iss.url, Audience: "server-app-guid", UserIDClaim: "sub",
		ValidateUserID: func(id string) error {
			if strings.ContainsAny(id, ":|@") {
				return fmt.Errorf("user id %q contains a forbidden character", id)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewOIDCVerifier: %v", err)
	}

	// The shape an Auth0-style subject takes: verifiable, but not expressible
	// inside a `user:<id>:<project>` container tag.
	bad := iss.token(t, "server-app-guid", map[string]any{"sub": "auth0|abc123"})
	if _, err := verify(context.Background(), bad, nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for an unscopable identity, got %v", err)
	}

	good := iss.token(t, "server-app-guid", map[string]any{"sub": "clean-subject"})
	if _, err := verify(context.Background(), good, nil); err != nil {
		t.Fatalf("a scopable identity must verify: %v", err)
	}
}

// captureLogs redirects the default logger for the duration of one test and
// returns a func yielding everything logged. Log CONTENT is the unit under test
// below: the rejection path returns the same opaque ErrInvalidToken whatever went
// wrong, so the log line is the only thing an operator can debug from.
func captureLogs(t *testing.T) func() string {
	t.Helper()
	var buf strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf.String
}

// TestTokenInfo_ClaimFailuresAreDistinguishable: pointing OIDC_USER_ID_CLAIM at
// an array-valued claim (`roles`, `groups`, Okta-style multi-values) is an easy
// misconfiguration to make. Reporting it as "missing" — which is what happens
// when stringClaim's error is discarded — sends the operator looking for a claim
// that is right there in the token. Each of the three failures has to name itself.
func TestTokenInfo_ClaimFailuresAreDistinguishable(t *testing.T) {
	tests := []struct {
		name    string
		claim   string
		kv      map[string]any
		wantLog []string
		denyLog string
	}{
		{
			name:    "wrong shape says so, not missing",
			claim:   "roles",
			kv:      map[string]any{"sub": "alice", "roles": []string{"admin", "dev"}},
			wantLog: []string{"user_id_claim_unusable", "roles", "not a string"},
			denyLog: "missing",
		},
		{
			name:    "absent claim reports the underlying reason",
			claim:   "oid",
			kv:      map[string]any{"sub": "alice"},
			wantLog: []string{"user_id_claim_unusable", "oid", "not present"},
		},
		{
			name:    "present but blank is its own case",
			claim:   "sub",
			kv:      map[string]any{"sub": ""},
			wantLog: []string{"empty_user_id", "sub"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)

			if _, err := tokenInfo(claims(t, tt.kv), OIDCOptions{UserIDClaim: tt.claim}); !errors.Is(err, sdkauth.ErrInvalidToken) {
				t.Fatalf("expected ErrInvalidToken, got %v", err)
			}
			got := logs()
			for _, want := range tt.wantLog {
				if !strings.Contains(got, want) {
					t.Errorf("log should mention %q, got: %s", want, got)
				}
			}
			if tt.denyLog != "" && strings.Contains(got, tt.denyLog) {
				t.Errorf("log must not claim %q for a present-but-wrong-shaped claim, got: %s", tt.denyLog, got)
			}
			// Whatever else it says, it must never echo a claim value.
			for _, secret := range []string{"admin", "alice"} {
				if strings.Contains(got, secret) {
					t.Errorf("log leaked a claim value (%q): %s", secret, got)
				}
			}
		})
	}
}
