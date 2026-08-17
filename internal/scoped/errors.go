package scoped

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrNotOwner marks a by-ID access to a resource whose container tags are all
// outside the caller's allowed set. Tool handlers surface it as "not found"
// rather than 403 — a 403 would be an existence oracle for other tenants'
// document IDs; the true reason is preserved in the audit log.
var ErrNotOwner = errors.New("resource is not owned by the caller")

// UpstreamError is a non-2xx response from supermemory-server. Message is the
// best-effort human-readable detail extracted from the body; Status drives
// the tool layer's generic prose (401 = master key broken, 402 = plan/memory
// limit, 429 carries Retry-After in Message, ...).
type UpstreamError struct {
	Op      string
	Status  int
	Message string
}

func (e *UpstreamError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("supermemory %s failed with status %d", e.Op, e.Status)
	}
	return fmt.Sprintf("supermemory %s failed with status %d: %s", e.Op, e.Status, e.Message)
}

// upstreamErr builds an UpstreamError from a raw response body. The server
// uses two error body shapes — {"error": "...", "details": "..."} and
// {"message": "..."} — so extraction tries `error`, then `message`, then the
// raw body (mirroring the official client's extractApiErrorMessage). For 429
// the Retry-After header is folded into the message so the LLM can back off.
func upstreamErr(op string, status int, body []byte, header http.Header) *UpstreamError {
	msg := extractMessage(body)
	if status == http.StatusTooManyRequests {
		if ra := header.Get("Retry-After"); ra != "" {
			msg = strings.TrimSpace(msg + " (retry after " + ra + " seconds)")
		}
	}
	return &UpstreamError{Op: op, Status: status, Message: msg}
}

func extractMessage(body []byte) string {
	var shape struct {
		Error   string `json:"error"`
		Details string `json:"details"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &shape); err == nil {
		switch {
		case shape.Error != "" && shape.Details != "":
			return shape.Error + ": " + shape.Details
		case shape.Error != "":
			return shape.Error
		case shape.Message != "":
			return shape.Message
		}
	}
	raw := strings.TrimSpace(string(body))
	const maxRaw = 300
	if len(raw) > maxRaw {
		raw = raw[:maxRaw] + "…"
	}
	return raw
}
