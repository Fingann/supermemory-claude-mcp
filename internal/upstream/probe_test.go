package upstream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// startUpstream serves the given status on the probe's endpoint and captures the
// Authorization header the probe sends. Anything else is a 404 and a test
// failure: a probe pointed at a path upstream does not serve classifies a
// healthy server as broken, which is how the /v3/settings defect survived.
func startUpstream(t *testing.T, status int, gotAuth *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != probePath {
			t.Errorf("unexpected probe request: %s %s (want GET %s)", r.Method, r.URL.Path, probePath)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		*gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestProbePathExistsInTheVendoredSpec is the test that would have caught the
// original defect, and the reason it is worth reading a JSON file from a unit
// test: every other test here stubs the upstream, so all of them passed happily
// against GET /v3/settings — an endpoint the real server only exposes as PATCH,
// making StatusOK unreachable in production while the suite stayed green. The
// vendored spec is the only local evidence of what upstream actually serves.
func TestProbePathExistsInTheVendoredSpec(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "openapi", "supermemory-openapi.json"))
	if err != nil {
		t.Fatalf("read the vendored spec: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse the vendored spec: %v", err)
	}
	ops, ok := spec.Paths[probePath]
	if !ok {
		t.Fatalf("the probe calls %q, which the vendored spec does not declare at all", probePath)
	}
	if _, ok := ops["get"]; !ok {
		methods := make([]string, 0, len(ops))
		for m := range ops {
			methods = append(methods, m)
		}
		sort.Strings(methods)
		t.Fatalf("the probe GETs %q, but the vendored spec declares only %v for it", probePath, methods)
	}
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
