package upstream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// startUpstream serves the given status on GET /v3/settings and captures the
// Authorization header the probe sends.
func startUpstream(t *testing.T, status int, gotAuth *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v3/settings" {
			t.Errorf("unexpected probe request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		*gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProbe_OK(t *testing.T) {
	var auth string
	srv := startUpstream(t, http.StatusOK, &auth)

	res := Probe(context.Background(), srv.URL, "master-key", time.Second)

	if res.Status != StatusOK {
		t.Fatalf("expected StatusOK, got %v (err=%v)", res.Status, res.Err)
	}
	if auth != "Bearer master-key" {
		t.Fatalf("expected bearer auth with the API key, got %q", auth)
	}
}

func TestProbe_Unauthorized(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		var auth string
		srv := startUpstream(t, code, &auth)

		res := Probe(context.Background(), srv.URL, "wrong-key", time.Second)

		if res.Status != StatusUnauthorized {
			t.Fatalf("status %d: expected StatusUnauthorized, got %v", code, res.Status)
		}
	}
}

func TestProbe_UnexpectedStatus(t *testing.T) {
	var auth string
	srv := startUpstream(t, http.StatusInternalServerError, &auth)

	res := Probe(context.Background(), srv.URL, "master-key", time.Second)

	if res.Status != StatusUnexpected {
		t.Fatalf("expected StatusUnexpected, got %v", res.Status)
	}
	if res.Err == nil {
		t.Fatal("expected an error naming the unexpected status code")
	}
}

func TestProbe_Unreachable(t *testing.T) {
	// Grab a URL that refuses connections by closing the server first.
	var auth string
	srv := startUpstream(t, http.StatusOK, &auth)
	url := srv.URL
	srv.Close()

	res := Probe(context.Background(), url, "master-key", time.Second)

	if res.Status != StatusUnreachable {
		t.Fatalf("expected StatusUnreachable, got %v", res.Status)
	}
	if res.Err == nil {
		t.Fatal("expected the transport error to be surfaced")
	}
}
