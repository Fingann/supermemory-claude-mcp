package tools

import (
	"context"
	"fmt"
	"strings"
	"supermemory-mcp/internal/scoped"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The automatic session-capture tool. It exists for one caller: a client-side
// hook (Claude Code's `mcp_tool` hook type) that fires at the end of every turn
// and calls it over the client's already-authenticated MCP connection. That is
// what makes memory behavior enforceable instead of advisory — the server
// instructions can only ask an agent to save things, and a session is free to
// ignore them.
//
// It is a separate tool rather than a flag on supermemory_add_document because
// the hook cannot make decisions: it has a path and a blob of text, no judgement
// about whether either is worth storing. Everything the hook cannot decide —
// which project the path belongs to, whether the text is substantive enough to
// keep, what provenance to attach — is decided here.

const (
	// minTurnChars is the floor for a capture worth storing. Turns below it are
	// the conversational chaff every session is full of — one-line confirmations
	// ("Done.", "Yes, that works"), but also the short status narration a turn
	// ends on while waiting for background work ("both agents are running;
	// nothing further to do until then"), which clears any floor set for
	// one-liners. Ingesting chaff costs an upstream extraction round per turn
	// and dilutes search with content that has no facts in it. Length is only a
	// proxy, so this floor also drops the occasional short turn that did hold a
	// fact; that loss is accepted — a fact that fits in a sentence recalls far
	// better through supermemory_add_memories, which the server instructions
	// already steer agents toward.
	minTurnChars = 250
	// sourceStop is the default provenance marker: the assistant's final message
	// of a turn, which is what the Stop hook captures.
	sourceStop = "stop"
	// maxLabelLen bounds the free-form identifiers the hook supplies. They end up
	// in a customId (upstream caps it at 100 characters) and in metadata, so
	// unbounded client strings have no business flowing through verbatim.
	maxLabelLen = 64
)

// SaveTurnResult reports what the capture did. Skipped is part of the normal
// success path, not an error: a hook that got an error back on every trivial
// turn would fill the client's logs with failures that mean "working as
// intended".
type SaveTurnResult struct {
	// Project is the bucket the turn was filed under, in display form. Empty
	// means the caller's default (personal) bucket, which is where captures from
	// a directory that yields no usable name land.
	Project string `json:"project,omitempty"`
	// Skipped reports that nothing was stored.
	Skipped bool `json:"skipped,omitempty"`
	// Reason explains a skip.
	Reason string `json:"reason,omitempty"`
	// DocumentID is the queued document (unset on a skip).
	DocumentID string `json:"documentId,omitempty"`
	// Status is the ingestion status; a fresh capture reports "queued" and its
	// memories become searchable only once processing reaches "done".
	Status string `json:"status,omitempty"`
}

func registerTurnTools(s *mcp.Server, d Deps) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_save_turn",
		Title:       "Save a session turn (called by client hooks)",
		Description: "Automatic session capture, called by the MCP client's end-of-turn hook — not a tool for agents to call. It takes the raw text of a turn plus the session id and working directory, derives the repository project from the directory, drops turns too short to hold a fact, and files the rest for memory extraction. If you are an agent deciding that something is worth remembering, use supermemory_add_memories (a curated fact recalls far better than raw transcript text) or supermemory_add_document for larger material; calling this yourself only duplicates what the hook already captured.",
	}, d.saveTurn)
}

func (d Deps) saveTurn(ctx context.Context, req *mcp.CallToolRequest, in SaveTurnInput) (*mcp.CallToolResult, SaveTurnResult, error) {
	return do(d, req, func(c *scoped.Client) (*SaveTurnResult, error) {
		// Derived inside the closure because the derivation is identity-dependent
		// (the length budget shrinks with the caller's subject), and the tools
		// layer only ever sees a scope through a bound client.
		project := c.RepoProject(in.Cwd)

		// Runes, not bytes: the floor is a judgement about how much was said, and
		// counting bytes would silently hold a Norwegian or Japanese turn to a
		// lower bar than an English one.
		content := strings.TrimSpace(in.Content)
		if length := utf8.RuneCountInString(content); length < minTurnChars {
			// Returned through the same path as a real save so the skip still gets
			// its per-call log line: "captures are being skipped" is exactly the
			// kind of thing an operator needs to be able to see.
			return &SaveTurnResult{
				Project: project,
				Skipped: true,
				Reason:  fmt.Sprintf("turn is %d characters, below the %d-character floor for a capture worth storing", length, minTurnChars),
			}, nil
		}

		session := sanitizeLabel(in.SessionID)
		source := sanitizeLabel(derefStr(in.Source))
		if source == "" {
			source = sourceStop
		}

		res, err := c.AddDocument(ctx, project, scoped.NewDocument{
			Content: content,
			// The document path, not supermemory_add_memories, on purpose: a turn
			// is raw material, and upstream's document ingestion is what separates
			// the decisions and conventions in it from the transient chatter around
			// them. Storing turns as verbatim memories instead would fill the store
			// with unextracted transcript and degrade every later search.
			// Nanoseconds, not seconds: upstream treats customId as a stable
			// client-side identifier, so two captures colliding on it means the
			// second upserts over the first and a turn is silently lost. Second
			// granularity makes that reachable — a fast turn plus the opt-in
			// prompt capture can both land inside one second. Sequential requests
			// cannot share a nanosecond. 8 + 64 (the label cap) + 1 + 19 = 92,
			// inside upstream's 100-character limit.
			CustomID: fmt.Sprintf("session_%s_%d", session, time.Now().UnixNano()),
			// Provenance goes in metadata rather than into the content: anything
			// added to the content becomes part of what upstream extracts memories
			// from, so a "session: abc123, source: stop" preamble would eventually
			// come back as a remembered fact.
			Metadata: map[string]string{
				"session_id": session,
				"source":     source,
				"capture":    "auto",
			},
		})
		if err != nil {
			return nil, err
		}
		return &SaveTurnResult{
			Project:    project,
			DocumentID: res.ID,
			Status:     res.Status,
		}, nil
	})
}

// sanitizeLabel reduces a client-supplied identifier to the characters that are
// safe in an upstream customId, bounded by maxLabelLen. A Claude Code session id
// (a UUID) passes through unchanged; anything stranger is trimmed rather than
// rejected, since the hook that sent it cannot act on a rejection.
func sanitizeLabel(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if b.Len() == maxLabelLen {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		}
	}
	return b.String()
}
