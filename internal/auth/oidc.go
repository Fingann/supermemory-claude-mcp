package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

// scopeClaims are the claim names carrying granted scopes, in the order they
// are consulted. Microsoft Entra emits `scp`; most other providers emit the
// standard `scope`. Both hold a space-separated list, though some providers
// (Okta, for one) send `scp` as a JSON array, so both shapes are accepted.
var scopeClaims = []string{"scp", "scope"}

// OIDCOptions configures the inbound OIDC access-token verifier. It is
// deliberately provider-agnostic: every provider-specific value (issuer,
// audience, which claim carries the identity) arrives from configuration, so
// the same code verifies Entra ID, Keycloak, Auth0 or Dex tokens.
type OIDCOptions struct {
	// Issuer is the OIDC issuer URL. Discovery runs against it at startup and
	// the token's `iss` must match it exactly — which is also what pins a
	// deployment to one tenant for providers whose issuer embeds the tenant.
	Issuer string
	// Audience is the expected `aud`: this server's identifier at the provider.
	// A token minted for some other resource is rejected, which is what stops a
	// token issued for another API from being replayed here.
	Audience string
	// UserIDClaim names the claim to use as TokenInfo.UserID (e.g. `sub`, or
	// `oid` on Entra). A token whose claim is absent or empty is rejected: an
	// anonymous identity would collapse every caller into one namespace.
	UserIDClaim string
	// ValidateUserID, when set, must accept the extracted identity or the token
	// is rejected. Enforced scoping passes the scope package's user-ID check
	// here so an unusable identity fails once, at the door, with a logged
	// reason — rather than turning every subsequent tool call into an opaque
	// error.
	ValidateUserID func(userID string) error
}

// NewOIDCVerifier builds a TokenVerifier that validates RS256 JWT access
// tokens against the issuer's published keys. Discovery (and the initial JWKS
// fetch) happen here, under ctx; the returned verifier re-fetches keys on
// rotation by itself.
//
// Tokens are never logged, and a verification failure returns only the reason
// class to the caller — the details go to the server log.
func NewOIDCVerifier(ctx context.Context, opts OIDCOptions) (sdkauth.TokenVerifier, error) {
	if opts.Issuer == "" || opts.Audience == "" || opts.UserIDClaim == "" {
		return nil, errors.New("auth: OIDC verifier needs an issuer, an audience, and a user-id claim")
	}
	provider, err := oidc.NewProvider(ctx, opts.Issuer)
	if err != nil {
		return nil, fmt.Errorf("auth: OIDC discovery against %q failed: %w", opts.Issuer, err)
	}
	// RS256 only: leaving the algorithm to the token would accept whatever the
	// issuer's metadata happens to advertise, and `none` must never be reachable.
	tokenVerifier := provider.Verifier(&oidc.Config{
		ClientID:             opts.Audience,
		SupportedSigningAlgs: []string{oidc.RS256},
	})

	return func(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		verified, err := tokenVerifier.Verify(ctx, token)
		if err != nil {
			// Signature, issuer, audience and expiry failures all land here.
			slog.Warn("token verification failed", "reason", "verify", "error", err.Error())
			return nil, sdkauth.ErrInvalidToken
		}
		var claims map[string]json.RawMessage
		if err := verified.Claims(&claims); err != nil {
			slog.Warn("token verification failed", "reason", "claims", "error", err.Error())
			return nil, sdkauth.ErrInvalidToken
		}
		info, err := tokenInfo(claims, opts)
		if err != nil {
			return nil, err
		}
		info.Expiration = verified.Expiry
		slog.Debug("token verified", "user", info.UserID, "scopes", info.Scopes)
		return info, nil
	}, nil
}

// tokenInfo maps verified claims onto a TokenInfo. Split out from the verifier
// so the claim handling — the part with all the provider variation in it — is
// testable without an issuer.
func tokenInfo(claims map[string]json.RawMessage, opts OIDCOptions) (*sdkauth.TokenInfo, error) {
	userID, err := stringClaim(claims, opts.UserIDClaim)
	if err != nil {
		// stringClaim already distinguishes an absent claim from a present one of
		// the wrong shape, and the distinction is the whole diagnostic value of
		// this line: pointing OIDC_USER_ID_CLAIM at an array-valued claim
		// (`roles`, `groups`, Okta-style multi-values) is an easy misconfiguration
		// to make and an impossible one to debug if the log says the claim is
		// "missing" when it is right there in the token. Neither message includes
		// any claim VALUE, so this is safe to log.
		slog.Warn("token verification failed", "reason", "user_id_claim_unusable",
			"claim", opts.UserIDClaim, "error", err.Error())
		return nil, sdkauth.ErrInvalidToken
	}
	if userID == "" {
		// Present, a string, and empty: the provider is emitting a blank identity,
		// which is a different problem from either of the above.
		slog.Warn("token verification failed", "reason", "empty_user_id", "claim", opts.UserIDClaim)
		return nil, sdkauth.ErrInvalidToken
	}
	if opts.ValidateUserID != nil {
		if err := opts.ValidateUserID(userID); err != nil {
			// The identity is real but unusable here (charset or length). Say so
			// once, loudly, naming the claim: this is a deployment
			// misconfiguration — a different claim is probably the right one.
			slog.Error("token rejected: identity cannot be used for tag scoping",
				"claim", opts.UserIDClaim, "error", err.Error())
			return nil, sdkauth.ErrInvalidToken
		}
	}
	return &sdkauth.TokenInfo{UserID: userID, Scopes: scopesFromClaims(claims)}, nil
}

// stringClaim reads a claim that must be a JSON string. A claim of another
// shape (an object, an array) is a configuration error, not a valid identity.
func stringClaim(claims map[string]json.RawMessage, name string) (string, error) {
	raw, ok := claims[name]
	if !ok {
		return "", fmt.Errorf("claim %q not present", name)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("claim %q is not a string: %w", name, err)
	}
	return s, nil
}

// scopesFromClaims extracts granted scopes from the first scope claim present,
// accepting both the space-separated string form and the array form. Absent
// scopes yield nil, which the go-sdk's RequireBearerToken then measures against
// the required set.
func scopesFromClaims(claims map[string]json.RawMessage) []string {
	for _, name := range scopeClaims {
		raw, ok := claims[name]
		if !ok {
			continue
		}
		var joined string
		if err := json.Unmarshal(raw, &joined); err == nil {
			if fields := strings.Fields(joined); len(fields) > 0 {
				return fields
			}
			continue
		}
		var list []string
		if err := json.Unmarshal(raw, &list); err == nil && len(list) > 0 {
			return list
		}
	}
	return nil
}
