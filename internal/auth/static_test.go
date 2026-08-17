package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

func TestStaticVerifier(t *testing.T) {
	verify := NewStaticVerifier(map[string]string{"devtoken": "sondre", "tok2": "alice"})

	ti, err := verify(context.Background(), "devtoken", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ti.UserID != "sondre" {
		t.Fatalf("unexpected user: %q", ti.UserID)
	}
	// RequireBearerToken 401s on zero or past expiration, so the static
	// verifier must stamp a future one.
	if !ti.Expiration.After(time.Now()) {
		t.Fatalf("expiration must be in the future, got %v", ti.Expiration)
	}

	if _, err := verify(context.Background(), "wrong", nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
	if _, err := verify(context.Background(), "", nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("empty token must be invalid, got %v", err)
	}
}
