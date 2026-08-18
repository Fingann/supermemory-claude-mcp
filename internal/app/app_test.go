package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"supermemory-mcp/internal/config"
	"testing"
)

func prmConfig(metadataURL string) config.Config {
	return config.Config{
		Auth: config.AuthConfig{Mode: config.AuthModeSSO},
		Metadata: config.MetadataConfig{
			ResourceURL:          "https://supermemory-mcp.example/mcp",
			ResourceMetadataURL:  metadataURL,
			AuthorizationServers: []string{"https://login.example/tenant/v2.0"},
			ScopesSupported:      []string{"supermemory.use"},
		},
	}
}

// get returns the status and decoded resource identifier served at path.
func get(t *testing.T, mux *http.ServeMux, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		return rec.Code, ""
	}
	var doc struct {
		Resource string `json:"resource"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("GET %s returned undecodable JSON: %v (%s)", path, err, rec.Body.String())
	}
	return rec.Code, doc.Resource
}

// TestMountProtectedResourceMetadata_SuffixedURLServesBothPaths is the defect
// this dual mount exists for. MCP_RESOURCE_METADATA_URL is echoed verbatim in
// the 401's WWW-Authenticate header, so under the RFC 9728 suffixed form a
// single bare-path mount 404s the exact URL the gateway just handed the client —
// discovery dies at first contact.
func TestMountProtectedResourceMetadata_SuffixedURLServesBothPaths(t *testing.T) {
	cfg := prmConfig("https://supermemory-mcp.example/.well-known/oauth-protected-resource/mcp")
	mux := http.NewServeMux()

	paths := mountProtectedResourceMetadata(mux, cfg)

	for _, want := range []string{"/.well-known/oauth-protected-resource/mcp", wellKnownPRMPath} {
		if !slices.Contains(paths, want) {
			t.Errorf("path %q was not mounted (got %v)", want, paths)
			continue
		}
		code, resource := get(t, mux, want)
		if code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", want, code)
		}
		if resource != cfg.Metadata.ResourceURL {
			t.Errorf("GET %s served resource %q, want %q", want, resource, cfg.Metadata.ResourceURL)
		}
	}
}

// TestMountProtectedResourceMetadata_TrailingSlashDoesNotPanic: an operator can
// perfectly well write the metadata URL with a trailing slash, and config accepts
// it (it has a path). ServeMux treats a trailing-slash pattern as a subtree and
// registers an implicit redirect from the bare form, so both the advertised URL
// and the bare one still resolve — what matters is that registering it alongside
// the bare well-known pattern does not panic the process at startup.
func TestMountProtectedResourceMetadata_TrailingSlashDoesNotPanic(t *testing.T) {
	cfg := prmConfig("https://supermemory-mcp.example" + wellKnownPRMPath + "/")
	mux := http.NewServeMux()

	paths := mountProtectedResourceMetadata(mux, cfg)

	if len(paths) != 2 {
		t.Fatalf("mounted %v, want the suffixed path and the bare one", paths)
	}
	if code, _ := get(t, mux, wellKnownPRMPath+"/"); code != http.StatusOK {
		t.Fatalf("GET %s/ = %d, want 200", wellKnownPRMPath, code)
	}
	// The bare form must resolve too — as a 200 or as ServeMux's redirect to the
	// subtree pattern; a 404 would strand clients that derive the bare path.
	code, _ := get(t, mux, wellKnownPRMPath)
	if code != http.StatusOK && code != http.StatusMovedPermanently {
		t.Fatalf("GET %s = %d, want 200 or a redirect", wellKnownPRMPath, code)
	}
}

// TestMountProtectedResourceMetadata_UnsuffixedURLMountsOnce: ServeMux panics on
// a duplicate pattern, so the common case — a metadata URL that already IS the
// bare well-known path — must not try to register it twice. That panic would be
// a startup crash on the most ordinary configuration there is.
func TestMountProtectedResourceMetadata_UnsuffixedURLMountsOnce(t *testing.T) {
	cfg := prmConfig("https://supermemory-mcp.example" + wellKnownPRMPath)
	mux := http.NewServeMux()

	paths := mountProtectedResourceMetadata(mux, cfg)

	if len(paths) != 1 || paths[0] != wellKnownPRMPath {
		t.Fatalf("mounted %v, want exactly [%s]", paths, wellKnownPRMPath)
	}
	if code, _ := get(t, mux, wellKnownPRMPath); code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", wellKnownPRMPath, code)
	}
}
