package tools

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/scoped"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// do is the shared execution path for every tool handler. It extracts the
// verified user from the request, builds their scope, hands a bound
// scoped.Client to the closure, and maps every failure mode to a
// self-correcting message (returned as the handler error). On success the
// dereferenced payload becomes the typed structured output.
//
// The *mcp.CallToolResult is always nil: these tools' entire output is the
// typed payload (the SDK auto-populates StructuredContent from it).
func do[Out any](
	d Deps,
	req *mcp.CallToolRequest,
	fn func(c *scoped.Client) (*Out, error),
) (result *mcp.CallToolResult, out Out, retErr error) {
	start := time.Now()
	tool := toolName(req)
	user := userID(req)
	defer func() { logToolCall(tool, user, retErr, time.Since(start)) }()

	var zero Out
	sc, err := d.scopeFor(user)
	if err != nil {
		return nil, zero, err
	}
	payload, err := fn(d.Upstream.For(sc))
	if err != nil {
		return nil, zero, d.mapError(err)
	}
	return nil, *payload, nil
}

// scopeFor builds the caller's tag-resolution context. Passthrough needs no
// identity — under AUTH_MODE=none there is none, and an authenticated user is
// audit metadata only — so the not-authenticated rejection lives on the
// enforced path, where a missing user really does mean nothing can be scoped.
func (d Deps) scopeFor(user string) (scope.Scope, error) {
	if d.Mode == scope.ModePassthrough {
		return scope.NewPassthrough(user), nil
	}
	if user == "" {
		return scope.Scope{}, errors.New("not authenticated: no token info on request")
	}
	sc, err := scope.New(user, d.Shared)
	if err != nil {
		// A verified identity that fails scope validation is a deployment bug
		// (the config loader validates AUTH_TOKENS the same way).
		return scope.Scope{}, fmt.Errorf("authenticated user cannot be scoped: %w", err)
	}
	return sc, nil
}

// toolName returns the invoked tool's name, or "" if unavailable.
func toolName(req *mcp.CallToolRequest) string {
	if req == nil || req.Params == nil {
		return ""
	}
	return req.Params.Name
}

// userID extracts the verified caller identity, returning "" when no token
// info is present. Both req.Extra and req.Extra.TokenInfo can be nil (go-sdk
// v1.6.1), so both are guarded.
func userID(req *mcp.CallToolRequest) string {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return ""
	}
	return req.Extra.TokenInfo.UserID
}

// logToolCall emits the single per-call summary line (the scoped client
// separately emits one audit event per upstream call). The error message is
// the already-mapped, LLM-safe message — no secrets, no raw tags beyond what
// the caller supplied.
func logToolCall(tool, user string, err error, dur time.Duration) {
	attrs := []any{"tool", tool, "duration", dur}
	if user != "" {
		attrs = append(attrs, "user", user)
	}
	if err != nil {
		attrs = append(attrs, "outcome", "error", "error", err.Error())
	} else {
		attrs = append(attrs, "outcome", "ok")
	}
	slog.Info("tool call", attrs...)
}

// mapError turns scoped-layer failures into messages the LLM can act on.
// Sentinel checks go through errors.Is/As so wrapping context is preserved.
// It hangs off Deps because the accepted project charset — the one piece of
// guidance the LLM will act on literally — differs between the modes.
func (d Deps) mapError(err error) error {
	var ue *scoped.UpstreamError
	switch {
	case errors.Is(err, scope.ErrInvalidTag):
		if d.Mode == scope.ModePassthrough {
			return fmt.Errorf("%v — a project name is 1-100 characters of letters, digits, ':', '.', '_' or '-'; omit project entirely for the default space", err)
		}
		// Deliberately not "1-60 characters": 60 is only the charset regex's
		// bound, and the real budget is 100 minus the caller's identity prefix —
		// as little as 30 characters for a long OIDC subject (see scope.userIDRe).
		// Advising a retry within 60 would send the LLM straight back into the
		// same rejection, and would contradict the wrapped error, which cites the
		// 100-character final-tag limit.
		return fmt.Errorf("%v — a project name is letters, digits, '_' and '-' only (no ':'), short enough that user:<your-id>:<project> fits in 100 characters; omit project entirely for your default space", err)
	case errors.Is(err, scope.ErrSharedWriteDenied):
		return fmt.Errorf("%v — you have read-only access to this shared project; write to one of your own projects instead", err)
	case errors.Is(err, scope.ErrSharedReadDenied):
		return fmt.Errorf("%v — this shared project is not readable by you", err)
	case errors.Is(err, scoped.ErrNotOwner):
		// Deliberately indistinguishable from a truly missing ID: a 403-style
		// message would confirm the existence of another tenant's document.
		return errors.New("document not found")
	case errors.As(err, &ue):
		return mapUpstream(ue)
	default:
		return err
	}
}

// mapUpstream maps a non-2xx upstream response to guidance by status class.
func mapUpstream(ue *scoped.UpstreamError) error {
	detail := ""
	if ue.Message != "" {
		detail = ": " + ue.Message
	}
	switch ue.Status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return fmt.Errorf("supermemory rejected the request%s — check the parameters and retry", detail)
	case http.StatusUnauthorized:
		// The caller's own token was already verified; a 401 here means the
		// gateway's master key is broken.
		return errors.New("the gateway's supermemory API key was rejected upstream — a server configuration problem, not your token; contact the operator")
	case http.StatusPaymentRequired:
		return fmt.Errorf("the supermemory instance has hit its plan/memory limit%s", detail)
	case http.StatusForbidden:
		return fmt.Errorf("supermemory refused the request%s", detail)
	case http.StatusNotFound:
		return fmt.Errorf("not found%s", detail)
	case http.StatusTooManyRequests:
		return fmt.Errorf("rate limited by supermemory%s", detail)
	default:
		if ue.Status >= 500 {
			return fmt.Errorf("supermemory server error%s — retry later", detail)
		}
		return ue
	}
}

// derefStr returns the string under p, or "" for nil (optional tool inputs).
func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
