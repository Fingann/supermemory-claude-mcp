package tools

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// substantialTurn is a capture comfortably over minTurnChars, so tests that are
// about routing are not accidentally about the skip guard.
const substantialTurn = "Switched the startup probe to GET /v3/container-tags/list because the vendored spec has /v3/settings as PATCH-only, so the old probe could never return 2xx. The list endpoint takes no request body and answers an empty filter with 200, which makes it the cheapest authenticated call in the spec, and the probe comment now records that reasoning so a future spec bump does not quietly reintroduce the PATCH-only path."

// TestE2E_SaveTurn_FilesUnderTheDerivedRepoProject: the capture's whole reason
// for existing is that the hook cannot choose a bucket. It sends a path; the
// gateway has to turn that into the same repo_<name> project the LLM would have
// picked, inside the caller's own namespace.
func TestE2E_SaveTurn_FilesUnderTheDerivedRepoProject(t *testing.T) {
	h := newE2E(t)
	var res SaveTurnResult
	h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
		"content":    substantialTurn,
		"session_id": "0f9c1a7e-3b2d-4c58-9a10-7d6e5f4c3b2a",
		"cwd":        "/home/sondre/git/github/supermemory-mcp",
	}, &res)

	if res.Skipped {
		t.Fatalf("a substantial turn must not be skipped: %+v", res)
	}
	if res.Project != "repo_supermemory-mcp" {
		t.Fatalf("project = %q, want repo_supermemory-mcp", res.Project)
	}
	if res.DocumentID == "" || res.Status != "queued" {
		t.Fatalf("unexpected result: %+v", res)
	}

	doc, ok := h.fake.docs[res.DocumentID]
	if !ok {
		t.Fatalf("document %q never reached upstream", res.DocumentID)
	}
	if want := "user:sondre:repo_supermemory-mcp"; doc.tags[0] != want {
		t.Fatalf("stored under tag %q, want %q", doc.tags[0], want)
	}
	// The turn text is stored as-is: provenance rides in metadata precisely so it
	// cannot be extracted back out as a remembered "fact".
	if doc.content != substantialTurn {
		t.Fatalf("content was rewritten: %q", doc.content)
	}
	for _, marker := range []string{"session", "source", "capture"} {
		if strings.Contains(doc.content, marker) {
			t.Fatalf("capture metadata leaked into the document content (%q): %q", marker, doc.content)
		}
	}
}

// TestE2E_SaveTurn_CustomIDAndMetadataShape pins the wire shape the audit trail
// and any later dedupe work depend on: a per-turn customId keyed by session, and
// string-valued metadata (the upstream field is a union — if the generated
// client's arms are ever reordered, these values would serialize as something
// other than plain strings).
func TestE2E_SaveTurn_CustomIDAndMetadataShape(t *testing.T) {
	h := newE2E(t)
	var res SaveTurnResult
	h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
		"content":    substantialTurn,
		"session_id": "0f9c1a7e-3b2d-4c58-9a10-7d6e5f4c3b2a",
		"cwd":        "/w/repo",
		"source":     "prompt",
	}, &res)

	doc := h.fake.docs[res.DocumentID]
	customID := regexp.MustCompile(`^session_0f9c1a7e-3b2d-4c58-9a10-7d6e5f4c3b2a_\d{19}$`)
	if !customID.MatchString(doc.customID) {
		t.Fatalf("customId = %q, want session_<id>_<unix-nanos>", doc.customID)
	}
	want := map[string]string{
		"session_id": "0f9c1a7e-3b2d-4c58-9a10-7d6e5f4c3b2a",
		"source":     "prompt",
		"capture":    "auto",
	}
	for k, v := range want {
		got, ok := doc.metadata[k].(string)
		if !ok {
			t.Fatalf("metadata[%q] = %#v, want the string %q", k, doc.metadata[k], v)
		}
		if got != v {
			t.Fatalf("metadata[%q] = %q, want %q", k, got, v)
		}
	}
}

// TestE2E_SaveTurn_BackToBackCapturesGetDistinctIDs: upstream treats customId as
// a stable client-side identifier, so two captures that collide on it mean the
// second upserts over the first and a turn disappears. Back-to-back calls in one
// session are exactly what the Stop hook plus the opt-in prompt capture produce.
func TestE2E_SaveTurn_BackToBackCapturesGetDistinctIDs(t *testing.T) {
	h := newE2E(t)
	ids := map[string]bool{}
	for i, source := range []string{"stop", "prompt", "stop"} {
		var res SaveTurnResult
		h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
			"content":    fmt.Sprintf("%s (capture %d)", substantialTurn, i),
			"session_id": "0f9c1a7e-3b2d-4c58-9a10-7d6e5f4c3b2a",
			"cwd":        "/w/repo",
			"source":     source,
		}, &res)

		customID := h.fake.docs[res.DocumentID].customID
		if ids[customID] {
			t.Fatalf("capture %d reused customId %q — the earlier turn would be overwritten", i, customID)
		}
		ids[customID] = true
	}
	if len(h.fake.docs) != 3 {
		t.Fatalf("expected 3 stored captures, got %d", len(h.fake.docs))
	}
}

// TestE2E_SaveTurn_SkipsTrivialTurnsSuccessfully: the skip has to be a success.
// The caller is a hook firing at the end of every turn, including all the ones
// that just say "Done." — returning an error for those would report a failure on
// a large share of turns for behaviour that is entirely intended.
func TestE2E_SaveTurn_SkipsTrivialTurnsSuccessfully(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "empty", content: ""},
		{name: "one word", content: "Done."},
		{name: "whitespace only", content: "   \n\t  "},
		// Whitespace is trimmed before measuring, so padding cannot buy a pass.
		{name: "short but padded past the floor", content: "  Yes.  " + strings.Repeat(" ", 2*minTurnChars)},
		// One rune under the floor in two-byte runes: twice the floor in bytes,
		// so counting bytes would hold a Norwegian turn to a lower bar than an
		// English one.
		{name: "just under the floor in multi-byte text", content: strings.Repeat("æ", minTurnChars-1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newE2E(t)
			var res SaveTurnResult
			h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
				"content":    tt.content,
				"session_id": "s1",
				"cwd":        "/w/repo",
			}, &res)

			if !res.Skipped {
				t.Fatalf("expected a skip, got %+v", res)
			}
			if res.Reason == "" {
				t.Fatal("a skip must say why: an operator watching captures vanish needs the reason")
			}
			if res.DocumentID != "" {
				t.Fatalf("a skip must not store anything, got document %q", res.DocumentID)
			}
			if len(h.fake.docs) != 0 {
				t.Fatalf("a skip must not reach upstream, got %d documents", len(h.fake.docs))
			}
			// The derived project is still reported: it is what the hook would
			// have written to, which is the thing an operator debugging a wrong
			// bucket wants to see even on a skip.
			if res.Project != "repo_repo" {
				t.Fatalf("project = %q, want repo_repo even on a skip", res.Project)
			}
		})
	}
}

// TestE2E_SaveTurn_DegenerateCwdFallsBackToTheDefaultBucket: a hook that fires
// from a directory yielding no usable name must still land the turn somewhere.
// The personal default is a slightly wrong bucket; an error would lose the turn.
func TestE2E_SaveTurn_DegenerateCwdFallsBackToTheDefaultBucket(t *testing.T) {
	h := newE2E(t)
	var res SaveTurnResult
	h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
		"content":    substantialTurn,
		"session_id": "s1",
		"cwd":        "/",
	}, &res)

	if res.Skipped || res.Project != "" {
		t.Fatalf("expected a save into the default bucket, got %+v", res)
	}
	if want := "user:sondre:default"; h.fake.docs[res.DocumentID].tags[0] != want {
		t.Fatalf("stored under %q, want %q", h.fake.docs[res.DocumentID].tags[0], want)
	}
}

// TestE2E_SaveTurn_DirtyDirectoryNameStillSaves is the regression this tool's
// sanitizer exists for: `next.js-app` is an ordinary directory name, and passed
// through unsanitized it fails tag validation on every single turn.
func TestE2E_SaveTurn_DirtyDirectoryNameStillSaves(t *testing.T) {
	h := newE2E(t)
	var res SaveTurnResult
	h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
		"content":    substantialTurn,
		"session_id": "s1",
		"cwd":        "/home/sondre/work/next.js-app",
	}, &res)

	if res.Skipped || res.Project != "repo_next-js-app" {
		t.Fatalf("expected a save under repo_next-js-app, got %+v", res)
	}
}

// TestE2E_SaveTurn_HostileSessionIDCannotShapeTheRequest: session_id is client
// input that ends up in a customId and in metadata. It is not a tag, so it
// cannot smuggle a namespace — but it should not be able to smuggle path
// separators or delimiters into an upstream identifier either.
func TestE2E_SaveTurn_HostileSessionIDCannotShapeTheRequest(t *testing.T) {
	h := newE2E(t)
	var res SaveTurnResult
	h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
		"content":    substantialTurn,
		"session_id": "../../user:alice:secret " + strings.Repeat("x", 200),
		"cwd":        "/w/repo",
		"source":     "sto p/../y",
	}, &res)

	doc := h.fake.docs[res.DocumentID]
	if doc.tags[0] != "user:sondre:repo_repo" {
		t.Fatalf("session_id influenced the tag: %q", doc.tags[0])
	}
	for _, field := range []string{doc.customID, doc.metadata["session_id"].(string), doc.metadata["source"].(string)} {
		if strings.ContainsAny(field, `:/\. `) {
			t.Fatalf("unsanitized client input reached upstream: %q", field)
		}
	}
	// customId stays inside upstream's 100-character cap even when the client
	// sends an unbounded id.
	if len(doc.customID) > 100 {
		t.Fatalf("customId is %d characters, over upstream's 100-character cap: %q", len(doc.customID), doc.customID)
	}
}

// TestE2E_SaveTurn_IsAvailableInPassthroughToo: the tool surface is
// mode-independent (see TestE2E_ListToolsSchemas), and so is the capture — a
// passthrough deployment derives the same project name, just without the
// identity prefix.
func TestE2E_SaveTurn_IsAvailableInPassthroughToo(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: "passthrough"})
	var res SaveTurnResult
	h.ok(t, "sondre", "supermemory_save_turn", map[string]any{
		"content":    substantialTurn,
		"session_id": "s1",
		"cwd":        "/w/next.js-app",
	}, &res)

	if res.Project != "repo_next-js-app" {
		t.Fatalf("project = %q, want repo_next-js-app", res.Project)
	}
	if want := "repo_next-js-app"; h.fake.docs[res.DocumentID].tags[0] != want {
		t.Fatalf("stored under %q, want the verbatim %q", h.fake.docs[res.DocumentID].tags[0], want)
	}
}
