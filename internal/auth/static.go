// Package auth provides the inbound token verifiers behind the go-sdk's
// auth.TokenVerifier seam: NewStaticVerifier over a static AUTH_TOKENS map for
// development, and NewOIDCVerifier (oidc.go) over an identity provider's JWT
// access tokens for production. Both produce a TokenInfo whose UserID is the
// verified identity; everything downstream keys off that field alone and cannot
// tell the two apart.
package auth

import (
	"context"
	"crypto/sha256"
	"net/http"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

// staticTokenTTL is the Expiration stamped on accepted static tokens. It must
// be non-zero and in the future: go-sdk v1.6.1's RequireBearerToken rejects a
// zero or past TokenInfo.Expiration with a 401.
const staticTokenTTL = 24 * time.Hour

// NewStaticVerifier builds a TokenVerifier over the AUTH_TOKENS map. Tokens
// are compared by SHA-256 digest (a lookup over digests rather than raw
// strings, so no comparison ever runs on the secret itself) and are never
// logged — on a miss the caller only sees auth.ErrInvalidToken.
func NewStaticVerifier(tokenToUser map[string]string) sdkauth.TokenVerifier {
	byDigest := make(map[[sha256.Size]byte]string, len(tokenToUser))
	for token, userID := range tokenToUser {
		byDigest[sha256.Sum256([]byte(token))] = userID
	}
	return func(_ context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		userID, ok := byDigest[sha256.Sum256([]byte(token))]
		if !ok {
			return nil, sdkauth.ErrInvalidToken
		}
		return &sdkauth.TokenInfo{
			UserID:     userID,
			Expiration: time.Now().Add(staticTokenTTL),
		}, nil
	}
}
