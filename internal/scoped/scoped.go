// Package scoped is the tag-enforcement boundary in front of the generated
// supermemory client. It is the ONLY package allowed to import
// internal/smclient (depguard-enforced): every method resolves the caller's
// tag via scope.Scope, injects it into the typed request body (client input
// never reaches upstream tag fields), filters responses to the caller's
// allowed set, maps payloads to the hand-written DTOs, and emits one audit
// event per upstream call (design doc §4–§8).
package scoped

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/smclient"
)

// sourceHeader is the x-sm-source value attached to all upstream requests
// (upstream's convention for source attribution).
const sourceHeader = "supermemory-mcp-gateway"

// Factory holds the single shared generated client. The master API key lives
// only in its request editor: Client values never carry credentials.
type Factory struct {
	inner *smclient.ClientWithResponses
}

// NewFactory builds the inner generated client once, wiring the master key
// and source attribution into every request via a request editor. The tag
// itself is NOT injected here — it lives in typed request bodies, set by each
// Client method (editing bodies in a RequestEditorFn would mean fragile
// re-serialization).
func NewFactory(baseURL, apiKey string, httpClient *http.Client) (*Factory, error) {
	inner, err := smclient.NewClientWithResponses(
		baseURL,
		smclient.WithHTTPClient(httpClient),
		smclient.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+apiKey)
			req.Header.Set("x-sm-source", sourceHeader)
			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("build supermemory client: %w", err)
	}
	return &Factory{inner: inner}, nil
}

// For binds the shared client to one authenticated caller's scope.
func (f *Factory) For(sc scope.Scope) *Client {
	return &Client{inner: f.inner, scope: sc}
}

// Client executes upstream operations under one caller's scope. One method
// per operation; every method funnels tag resolution through begin and audit
// emission through audit so the enforcement and the §8 audit field set cannot
// drift across operations.
type Client struct {
	inner *smclient.ClientWithResponses
	scope scope.Scope
}

// RepoProject derives the repository project name for a client-supplied working
// directory (see scope.Scope.RepoProject). It is exposed here because the tools
// layer never holds a scope.Scope of its own — the whole point of this boundary
// is that identity-dependent naming happens on the same side of it as identity-
// dependent tagging, so a derived name is always sized for the caller who will
// resolve it.
func (c *Client) RepoProject(cwd string) string {
	return c.scope.RepoProject(cwd)
}

// call carries the audit fields shared by every operation.
type call struct {
	op       string
	supplied string
	tag      string
	shared   bool
	// docID is set by by-ID operations only.
	docID string
}

// begin resolves the supplied tag under permission p and returns the audit
// context. A resolve failure is itself audited (upstream_status 0): §8
// requires rejected tags to be logged, never silently dropped — a spike of
// rejects is the injection-attempt signal.
func (c *Client) begin(op, supplied string, p scope.Permission) (call, error) {
	tag, shared, err := c.scope.Resolve(supplied, p)
	cl := call{op: op, supplied: supplied, tag: tag, shared: shared}
	if err != nil {
		c.audit(cl, 0)
		return cl, err
	}
	return cl, nil
}

// audit emits the one structured event per upstream call (§8). Retention
// (≥90 days) is the deploy pipeline's job.
func (c *Client) audit(cl call, upstreamStatus int) {
	// An unauthenticated caller (AUTH_MODE=none) still gets an audit line;
	// "anonymous" says that outright rather than leaving the field blank,
	// where it reads as a logging bug. With AUTH_MODE=api the real verified
	// user is recorded even in passthrough mode.
	userID := c.scope.UserID
	if userID == "" {
		userID = "anonymous"
	}
	attrs := []any{
		"user_id", userID,
		"operation", cl.op,
		"supplied_tag", cl.supplied,
		"resolved_tag", cl.tag,
		"shared_hit", cl.shared,
		"upstream_status", upstreamStatus,
	}
	if c.scope.Passthrough() {
		// Explicit in the log line: a resolved_tag that carries no user prefix
		// is expected here, not a break in the enforcement.
		attrs = append(attrs, "passthrough", true)
	}
	if cl.docID != "" {
		attrs = append(attrs, "doc_id", cl.docID)
	}
	slog.Info("audit", attrs...)
}

// header returns the response headers, tolerating a nil *http.Response.
func header(r *http.Response) http.Header {
	if r == nil {
		return http.Header{}
	}
	return r.Header
}

// deref returns the value under p, or the zero value for nil.
func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
