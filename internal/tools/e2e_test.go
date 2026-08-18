package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/scoped"
	"sync"
	"testing"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- stateful fake supermemory-server ----------------------------------
//
// The fake mimics the worst-case upstream: the single-tenant binary that
// stores everything under one key and — crucially — IGNORES the deprecated
// containerTags filter on the document list, returning every tenant's
// documents. The gateway's response filter must be the boundary.

type fakeMemory struct {
	id, tag, content string
}

type fakeDoc struct {
	id      string
	tags    []string
	content string
	// customID and metadata are recorded so the automatic session capture's wire
	// shape is assertable from the client side of the round trip.
	customID string
	metadata map[string]any
}

type fakeSM struct {
	mu       sync.Mutex
	memories []fakeMemory
	docs     map[string]fakeDoc
	nextID   int
	requests int
}

func newFakeSM() *fakeSM {
	return &fakeSM{docs: map[string]fakeDoc{}}
}

func (f *fakeSM) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s%d", prefix, f.nextID)
}

func (f *fakeSM) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests++
		w.Header().Set("Content-Type", "application/json")

		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		str := func(k string) string { s, _ := body[k].(string); return s }

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v4/memories":
			tag := str("containerTag")
			var out []map[string]any
			for _, m := range body["memories"].([]any) {
				content, _ := m.(map[string]any)["content"].(string)
				id := f.id("mem")
				f.memories = append(f.memories, fakeMemory{id: id, tag: tag, content: content})
				out = append(out, map[string]any{"id": id, "memory": content, "isStatic": false})
			}
			w.WriteHeader(http.StatusCreated)
			writeJSON(w, map[string]any{"documentId": f.id("doc"), "memories": out})

		case r.Method == http.MethodPost && r.URL.Path == "/v4/search":
			tag := str("containerTag")
			results := []map[string]any{}
			for _, m := range f.memories {
				if m.tag == tag && strings.Contains(m.content, str("q")) {
					results = append(results, map[string]any{
						"id": m.id, "memory": m.content, "similarity": 1.0, "updatedAt": "2026-01-01",
					})
				}
			}
			writeJSON(w, map[string]any{"results": results, "total": len(results), "timing": 1})

		case r.Method == http.MethodPost && r.URL.Path == "/v4/memories/list":
			wantTags, _ := body["containerTags"].([]any)
			entries := []map[string]any{}
			for _, m := range f.memories {
				for _, wt := range wantTags {
					if wt == m.tag {
						entries = append(entries, map[string]any{"id": m.id, "memory": m.content})
					}
				}
			}
			writeJSON(w, map[string]any{
				"memoryEntries": entries,
				"pagination":    map[string]any{"currentPage": 1, "totalItems": len(entries), "totalPages": 1},
			})

		case r.Method == http.MethodDelete && r.URL.Path == "/v4/memories":
			id, tag := str("id"), str("containerTag")
			for i, m := range f.memories {
				if m.id == id && m.tag == tag {
					f.memories = append(f.memories[:i], f.memories[i+1:]...)
					writeJSON(w, map[string]any{"forgotten": true, "id": id})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]any{"error": "memory not found"})

		case r.Method == http.MethodPost && r.URL.Path == "/v4/profile":
			// Echo the tag back as a static fact: it makes the resolved tag
			// assertable from the tool's own output.
			writeJSON(w, map[string]any{"profile": map[string]any{"static": []string{"tag is " + str("containerTag")}}})

		case r.Method == http.MethodPost && r.URL.Path == "/v3/documents":
			id := f.id("doc")
			metadata, _ := body["metadata"].(map[string]any)
			f.docs[id] = fakeDoc{
				id: id, tags: []string{str("containerTag")}, content: str("content"),
				customID: str("customId"), metadata: metadata,
			}
			writeJSON(w, map[string]any{"id": id, "status": "queued"})

		case r.Method == http.MethodPost && r.URL.Path == "/v3/documents/list":
			// Deliberately ignores the containerTags filter: worst-case upstream.
			docs := []map[string]any{}
			for _, d := range f.docs {
				docs = append(docs, map[string]any{
					"id": d.id, "containerTags": d.tags, "status": "done", "type": "text",
					"createdAt": "c", "updatedAt": "u",
				})
			}
			writeJSON(w, map[string]any{
				"memories":   docs,
				"pagination": map[string]any{"currentPage": 1, "totalItems": len(docs), "totalPages": 1},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/v3/container-tags/list":
			// No tag registry in the fake: synthesize the org-wide listing by
			// unioning every tag anyone ever wrote — worst-case upstream again,
			// the gateway filter is the unit under test.
			memCount, docCount := map[string]int{}, map[string]int{}
			for _, m := range f.memories {
				memCount[m.tag]++
			}
			for _, d := range f.docs {
				for _, tag := range d.tags {
					docCount[tag]++
				}
			}
			tags := map[string]bool{}
			for tag := range memCount {
				tags[tag] = true
			}
			for tag := range docCount {
				tags[tag] = true
			}
			rows := []map[string]any{}
			for tag := range tags {
				rows = append(rows, map[string]any{
					"id": "sp-" + tag, "name": tag, "containerTag": tag,
					"description": "topics of " + tag, "createdAt": "c", "updatedAt": "u",
					"isExperimental": false, "isNova": false,
					"memoryCount": memCount[tag], "documentCount": docCount[tag],
					"lastActivityAt": nil,
				})
			}
			writeJSON(w, rows)

		case strings.HasPrefix(r.URL.Path, "/v3/documents/"):
			id := strings.TrimPrefix(r.URL.Path, "/v3/documents/")
			d, ok := f.docs[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				writeJSON(w, map[string]any{"error": "document not found"})
				return
			}
			switch r.Method {
			case http.MethodGet:
				writeJSON(w, map[string]any{
					"id": d.id, "containerTags": d.tags, "content": d.content,
					"status": "done", "type": "text", "taskType": "memory",
					"dreamingStatus": "done", "createdAt": "c", "updatedAt": "u",
				})
			case http.MethodDelete:
				delete(f.docs, id)
				writeJSON(w, map[string]any{})
			}

		default:
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]any{"error": "unhandled fake route " + r.Method + " " + r.URL.Path})
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

// ---- harness ------------------------------------------------------------

// e2e wires fake upstream -> scoped factory -> registered tools -> in-memory
// MCP transport, with TokenInfo injected by middleware the way the HTTP
// bearer middleware would in production. currentUser switches the caller.
type e2e struct {
	fake        *fakeSM
	cs          *mcp.ClientSession
	currentUser string
}

// e2eOpts configures the harness. The zero value is the original setup:
// enforced scoping with TokenInfo injected, which is what every pre-existing
// scenario expects.
type e2eOpts struct {
	// Mode selects tag enforcement; zero value enforces.
	Mode scope.Mode
	// Anonymous drops the TokenInfo middleware, reproducing AUTH_MODE=none
	// where handlers see no verified caller at all.
	Anonymous bool
}

// newE2E is the enforced, authenticated harness.
func newE2E(t *testing.T) *e2e {
	t.Helper()
	return newE2EWith(t, e2eOpts{})
}

func newE2EWith(t *testing.T, opts e2eOpts) *e2e {
	t.Helper()
	fake := newFakeSM()
	ts := httptest.NewServer(fake.handler())
	t.Cleanup(ts.Close)

	factory, err := scoped.NewFactory(ts.URL, "master-key", ts.Client())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	shared := []scope.SharedTag{{
		Alias:       "platform-shared",
		Tag:         "platform:shared",
		Read:        scope.AccessList{All: true},
		Write:       scope.AccessList{Users: []string{"sondre"}},
		Description: "team-wide platform knowledge",
	}}

	server := mcp.NewServer(&mcp.Implementation{Name: "supermemory-mcp", Version: "test"}, nil)
	Register(server, Deps{Upstream: factory, Shared: shared, Mode: opts.Mode})

	h := &e2e{fake: fake}
	if !opts.Anonymous {
		// Inject TokenInfo the way auth.RequireBearerToken would in production.
		server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				if r, ok := req.(*mcp.CallToolRequest); ok {
					r.Extra = &mcp.RequestExtra{TokenInfo: &sdkauth.TokenInfo{UserID: h.currentUser}}
				}
				return next(ctx, method, req)
			}
		})
	}

	ctx := context.Background()
	clientT, serverT := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverT, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	h.cs = cs
	return h
}

// call invokes a tool as the given user and returns the result.
func (h *e2e) call(t *testing.T, user, tool string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	h.currentUser = user
	res, err := h.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("call %s as %s: %v", tool, user, err)
	}
	return res
}

// ok asserts a successful call and decodes the structured content into out.
func (h *e2e) ok(t *testing.T, user, tool string, args map[string]any, out any) {
	t.Helper()
	res := h.call(t, user, tool, args)
	if res.IsError {
		t.Fatalf("%s as %s failed: %+v", tool, user, res.Content)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode %s output: %v (%s)", tool, err, raw)
	}
}

// fail asserts a tool-level error whose message contains sub.
func (h *e2e) fail(t *testing.T, user, tool string, args map[string]any, sub string) {
	t.Helper()
	res := h.call(t, user, tool, args)
	if !res.IsError {
		t.Fatalf("%s as %s should have failed", tool, user)
	}
	raw, _ := json.Marshal(res.Content)
	if !strings.Contains(string(raw), sub) {
		t.Fatalf("%s error should mention %q, got %s", tool, sub, raw)
	}
}

// ---- scenarios -------------------------------------------------------------

// TestE2E_CrossTenantIsolation: alice writes, sondre searches the same
// supplied project name and sees nothing.
func TestE2E_CrossTenantIsolation(t *testing.T) {
	h := newE2E(t)
	h.ok(t, "alice", "supermemory_add_memories", map[string]any{
		"project":  "repo_a",
		"memories": []map[string]any{{"content": "alice's secret plan"}},
	}, &scoped.AddMemoriesResult{})

	var mine scoped.SearchResult
	h.ok(t, "sondre", "supermemory_search", map[string]any{"project": "repo_a", "query": "secret"}, &mine)
	if mine.Total != 0 || len(mine.Results) != 0 {
		t.Fatalf("cross-tenant search must return nothing, got %+v", mine)
	}

	var hers scoped.SearchResult
	h.ok(t, "alice", "supermemory_search", map[string]any{"project": "repo_a", "query": "secret"}, &hers)
	if hers.Total != 1 {
		t.Fatalf("owner search must find the memory, got %+v", hers)
	}
}

// TestE2E_PrefixIntegrity_RejectedBeforeUpstream: a smuggled full tag is
// rejected by validation without any upstream request.
func TestE2E_PrefixIntegrity_RejectedBeforeUpstream(t *testing.T) {
	h := newE2E(t)
	before := h.fake.requests
	h.fail(t, "sondre", "supermemory_search", map[string]any{"project": "user:alice:repo_a", "query": "x"}, "project name")
	if h.fake.requests != before {
		t.Fatal("upstream must not be called for an invalid project")
	}
}

// TestE2E_ThreeUserListFiltering seeds documents for three users plus a
// shared one against an upstream that ignores tag filters; each user must see
// exactly their own document plus the shared one, with display tags.
func TestE2E_ThreeUserListFiltering(t *testing.T) {
	h := newE2E(t)
	for _, u := range []string{"sondre", "alice", "bob"} {
		h.ok(t, u, "supermemory_add_document", map[string]any{
			"project": "notes", "content": "doc of " + u,
		}, &scoped.AddDocumentResult{})
	}
	// The shared doc: sondre is the allowed writer.
	h.ok(t, "sondre", "supermemory_add_document", map[string]any{
		"project": "platform-shared", "content": "team conventions",
	}, &scoped.AddDocumentResult{})

	for _, u := range []string{"sondre", "alice", "bob"} {
		var list scoped.DocumentList
		h.ok(t, u, "supermemory_list_documents", map[string]any{"project": "notes"}, &list)
		if list.Count != 2 || len(list.Documents) != 2 {
			t.Fatalf("user %s must see exactly own+shared (2), got %+v", u, list)
		}
		seen := map[string]bool{}
		for _, d := range list.Documents {
			for _, tag := range d.Tags {
				seen[tag] = true
				if strings.HasPrefix(tag, "user:") {
					t.Fatalf("raw prefixed tag leaked to user %s: %q", u, tag)
				}
			}
		}
		if !seen["notes"] || !seen["platform-shared"] {
			t.Fatalf("user %s expected display tags notes+platform-shared, got %v", u, seen)
		}
	}
}

// TestE2E_SharedWritePermissions: the configured writer succeeds, a
// read-only user gets a self-correcting error and nothing is stored.
func TestE2E_SharedWritePermissions(t *testing.T) {
	h := newE2E(t)
	h.ok(t, "sondre", "supermemory_add_memories", map[string]any{
		"project":  "platform-shared",
		"memories": []map[string]any{{"content": "use conventional commits"}},
	}, &scoped.AddMemoriesResult{})

	h.fail(t, "alice", "supermemory_add_memories", map[string]any{
		"project":  "platform-shared",
		"memories": []map[string]any{{"content": "alice writes here"}},
	}, "read-only access")

	// Alice can still read the shared project.
	var res scoped.SearchResult
	h.ok(t, "alice", "supermemory_search", map[string]any{"project": "platform-shared", "query": "conventional"}, &res)
	if res.Total != 1 {
		t.Fatalf("shared read must work for alice, got %+v", res)
	}
	if len(h.fake.memories) != 1 {
		t.Fatalf("denied write must not reach upstream, stored: %+v", h.fake.memories)
	}
}

// TestE2E_ByIDDeleteOfForeignDocument: the delete is refused as "not found"
// (no existence oracle) and the document survives upstream.
func TestE2E_ByIDDeleteOfForeignDocument(t *testing.T) {
	h := newE2E(t)
	var added scoped.AddDocumentResult
	h.ok(t, "alice", "supermemory_add_document", map[string]any{"project": "notes", "content": "alice's doc"}, &added)

	h.fail(t, "sondre", "supermemory_delete_document", map[string]any{"id": added.ID}, "not found")
	if _, exists := h.fake.docs[added.ID]; !exists {
		t.Fatal("foreign document must survive the denied delete")
	}
	// get is refused identically.
	h.fail(t, "sondre", "supermemory_get_document", map[string]any{"id": added.ID}, "not found")

	// The owner can delete it.
	var del scoped.DeleteDocumentResult
	h.ok(t, "alice", "supermemory_delete_document", map[string]any{"id": added.ID}, &del)
	if !del.Deleted {
		t.Fatalf("owner delete failed: %+v", del)
	}
	if _, exists := h.fake.docs[added.ID]; exists {
		t.Fatal("owner delete must remove the document")
	}
}

// TestE2E_ListToolsSchemas: every tool is exposed with input+output schemas,
// namespaced, and annotated read-only where expected — identically in both
// scoping modes. The tool surface is mode-independent by design: passthrough
// changes what a project means, never which tools exist or what they accept.
func TestE2E_ListToolsSchemas(t *testing.T) {
	for _, mode := range []scope.Mode{scope.ModeEnforced, scope.ModePassthrough} {
		t.Run(string(mode), func(t *testing.T) {
			h := newE2EWith(t, e2eOpts{Mode: mode})
			listed, err := h.cs.ListTools(context.Background(), nil)
			if err != nil {
				t.Fatalf("list tools: %v", err)
			}
			// The exact set, not a count: a rename is as much a client-breaking
			// change as an addition, and the hook wiring in plugin/hooks/hooks.json
			// pins supermemory_save_turn by name.
			want := map[string]bool{
				"supermemory_search":          true,
				"supermemory_add_memories":    true,
				"supermemory_list_memories":   true,
				"supermemory_update_memory":   true,
				"supermemory_delete_memory":   true,
				"supermemory_get_profile":     true,
				"supermemory_add_document":    true,
				"supermemory_list_documents":  true,
				"supermemory_get_document":    true,
				"supermemory_delete_document": true,
				"supermemory_list_projects":   true,
				"supermemory_save_turn":       true,
			}
			got := map[string]bool{}
			for _, tool := range listed.Tools {
				got[tool.Name] = true
			}
			for name := range want {
				if !got[name] {
					t.Errorf("tool %q is not exposed", name)
				}
			}
			for name := range got {
				if !want[name] {
					t.Errorf("unexpected tool %q exposed", name)
				}
			}
			readOnly := map[string]bool{
				"supermemory_search":         true,
				"supermemory_list_memories":  true,
				"supermemory_get_profile":    true,
				"supermemory_list_documents": true,
				"supermemory_get_document":   true,
				"supermemory_list_projects":  true,
			}
			for _, tool := range listed.Tools {
				if !strings.HasPrefix(tool.Name, "supermemory_") {
					t.Fatalf("tool %q is not namespaced", tool.Name)
				}
				if tool.InputSchema == nil || tool.OutputSchema == nil {
					t.Fatalf("tool %q missing schema (in=%v out=%v)", tool.Name, tool.InputSchema, tool.OutputSchema)
				}
				isRO := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
				if isRO != readOnly[tool.Name] {
					t.Fatalf("tool %q read-only annotation = %v, want %v", tool.Name, isRO, readOnly[tool.Name])
				}
				// The tag vocabulary the LLM sees is "project"; containerTag must
				// never surface in a schema.
				raw, _ := json.Marshal(tool.InputSchema)
				if strings.Contains(string(raw), "containerTag") {
					t.Fatalf("tool %q leaks containerTag in its input schema: %s", tool.Name, raw)
				}
			}
		})
	}
}

// TestE2E_MemoryLifecycle drives add -> list -> update -> delete within one
// user's project through the full MCP round-trip.
func TestE2E_MemoryLifecycle(t *testing.T) {
	h := newE2E(t)
	var added scoped.AddMemoriesResult
	h.ok(t, "sondre", "supermemory_add_memories", map[string]any{
		"memories": []map[string]any{{"content": "prefers dark mode"}},
	}, &added)
	if len(added.Memories) != 1 {
		t.Fatalf("unexpected add result: %+v", added)
	}

	var list scoped.MemoryList
	h.ok(t, "sondre", "supermemory_list_memories", map[string]any{}, &list)
	if len(list.Memories) != 1 || list.Memories[0].ID != added.Memories[0].ID {
		t.Fatalf("unexpected list: %+v", list)
	}

	h.fail(t, "sondre", "supermemory_update_memory", map[string]any{"id": "", "newContent": "x"}, "id is required")

	var del scoped.DeleteMemoryResult
	h.ok(t, "sondre", "supermemory_delete_memory", map[string]any{"id": added.Memories[0].ID}, &del)
	_ = del // the fake does not implement DELETE /v4/memories semantics beyond 404
}

// ---- passthrough scenarios (SCOPE_MODE=passthrough) ----------------------

// TestE2E_Passthrough_Unauthenticated is the default deployment: no auth, no
// enforcement. Tools must work with no verified caller at all, and the project
// must reach upstream verbatim — including a tag shaped like enforced mode's
// own output, which is the point of passthrough.
func TestE2E_Passthrough_Unauthenticated(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: scope.ModePassthrough, Anonymous: true})

	h.ok(t, "", "supermemory_add_memories", map[string]any{
		"project":  "user:alice:repo_a",
		"memories": []map[string]any{{"content": "shared plan"}},
	}, &scoped.AddMemoriesResult{})
	if len(h.fake.memories) != 1 || h.fake.memories[0].tag != "user:alice:repo_a" {
		t.Fatalf("project must reach upstream verbatim, stored: %+v", h.fake.memories)
	}

	var found scoped.SearchResult
	h.ok(t, "", "supermemory_search", map[string]any{"project": "user:alice:repo_a", "query": "shared"}, &found)
	if found.Total != 1 {
		t.Fatalf("search under the same verbatim tag must find it, got %+v", found)
	}

	// No project at all lands in the shared "default" space, never a blank tag.
	h.ok(t, "", "supermemory_add_memories", map[string]any{
		"memories": []map[string]any{{"content": "unfiled note"}},
	}, &scoped.AddMemoriesResult{})
	if h.fake.memories[1].tag != "default" {
		t.Fatalf("an omitted project must resolve to %q, got %q", "default", h.fake.memories[1].tag)
	}

	// get_profile is the read that would surface a missing identity first.
	var profile scoped.Profile
	h.ok(t, "", "supermemory_get_profile", map[string]any{}, &profile)
	if len(profile.Static) != 1 || profile.Static[0] != "tag is default" {
		t.Fatalf("profile must be served unauthenticated under the default tag, got %+v", profile)
	}
}

// TestE2E_Passthrough_TooLongProjectRejected: passthrough is permissive, not
// unvalidated, and the guidance names the passthrough charset.
func TestE2E_Passthrough_TooLongProjectRejected(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: scope.ModePassthrough, Anonymous: true})
	before := h.fake.requests
	h.fail(t, "", "supermemory_search", map[string]any{
		"project": strings.Repeat("a", 101), "query": "x",
	}, "1-100 characters")
	if h.fake.requests != before {
		t.Fatal("upstream must not be called for an invalid project")
	}
}

// TestE2E_Passthrough_AuthenticatedUsersShareTags is the exact inverse of
// TestE2E_CrossTenantIsolation: with AUTH_MODE=api and SCOPE_MODE=passthrough,
// callers are identified (and audited) but not isolated. This is the
// combination the README's upgrade note warns about, pinned as behavior.
func TestE2E_Passthrough_AuthenticatedUsersShareTags(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: scope.ModePassthrough})

	h.ok(t, "alice", "supermemory_add_memories", map[string]any{
		"project":  "repo_a",
		"memories": []map[string]any{{"content": "alice's plan"}},
	}, &scoped.AddMemoriesResult{})

	var his scoped.SearchResult
	h.ok(t, "sondre", "supermemory_search", map[string]any{"project": "repo_a", "query": "plan"}, &his)
	if his.Total != 1 {
		t.Fatalf("passthrough gives every caller the same tag space, got %+v", his)
	}
}

// TestE2E_Passthrough_ListShowsEverything: against the same filter-ignoring
// upstream that enforced mode defends against, passthrough deliberately shows
// every document — other callers' and untagged alike — plus upstream's total.
func TestE2E_Passthrough_ListShowsEverything(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: scope.ModePassthrough})
	for _, u := range []string{"sondre", "alice"} {
		h.ok(t, u, "supermemory_add_document", map[string]any{
			"project": "user:" + u + ":notes", "content": "doc of " + u,
		}, &scoped.AddDocumentResult{})
	}
	// An untagged document, which enforced mode drops as fail-closed.
	h.fake.docs["d-untagged"] = fakeDoc{id: "d-untagged", content: "ghost"}

	var list scoped.DocumentList
	h.ok(t, "sondre", "supermemory_list_documents", map[string]any{"project": "user:sondre:notes"}, &list)
	if list.Count != 3 || len(list.Documents) != 3 {
		t.Fatalf("expected both callers' documents plus the untagged one, got %+v", list)
	}
	if list.Total == nil || *list.Total != 3 {
		t.Fatalf("upstream total must be forwarded in passthrough, got %v", list.Total)
	}
	seen := map[string]bool{}
	for _, d := range list.Documents {
		for _, tag := range d.Tags {
			seen[tag] = true
		}
	}
	if !seen["user:alice:notes"] {
		t.Fatalf("another caller's tag must be visible and unrewritten, got %v", seen)
	}
}

// TestE2E_Passthrough_DeleteIsASingleRequest: no ownership to establish means
// no pre-fetch GET — the delete costs exactly one upstream round trip.
func TestE2E_Passthrough_DeleteIsASingleRequest(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: scope.ModePassthrough, Anonymous: true})
	var added scoped.AddDocumentResult
	h.ok(t, "", "supermemory_add_document", map[string]any{"project": "notes", "content": "doomed"}, &added)

	before := h.fake.requests
	var del scoped.DeleteDocumentResult
	h.ok(t, "", "supermemory_delete_document", map[string]any{"id": added.ID}, &del)
	if !del.Deleted {
		t.Fatalf("delete failed: %+v", del)
	}
	if got := h.fake.requests - before; got != 1 {
		t.Fatalf("expected exactly 1 upstream request (DELETE only), got %d", got)
	}
	if _, exists := h.fake.docs[added.ID]; exists {
		t.Fatal("the document must be gone")
	}
}

// TestE2E_Enforced_StillRejectsAnonymous: the not-authenticated guard moved
// onto the enforced path; it must still be there.
func TestE2E_Enforced_StillRejectsAnonymous(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Anonymous: true})
	h.fail(t, "", "supermemory_search", map[string]any{"query": "x"}, "not authenticated")
	h.fail(t, "", "supermemory_list_projects", map[string]any{}, "not authenticated")
}

// projectsByName indexes a listing for order-independent assertions (the fake
// synthesizes rows from a map, so upstream order is nondeterministic).
func projectsByName(list scoped.ProjectList) map[string]scoped.Project {
	out := make(map[string]scoped.Project, len(list.Projects))
	for _, p := range list.Projects {
		out[p.Name] = p
	}
	return out
}

// TestE2E_ListProjects_Enforced: against an upstream listing that contains
// every tenant's tags, each user sees only their own buckets (display form,
// kind "personal"), the shared bucket with their own access level and the
// operator's purpose line, and the synthetic default — never another user's
// tags, and Count is recomputed post-filter.
func TestE2E_ListProjects_Enforced(t *testing.T) {
	h := newE2E(t)
	h.ok(t, "alice", "supermemory_add_memories", map[string]any{
		"project":  "repo_a",
		"memories": []map[string]any{{"content": "alice's fact"}},
	}, &scoped.AddMemoriesResult{})
	h.ok(t, "sondre", "supermemory_add_memories", map[string]any{
		"project":  "repo_b",
		"memories": []map[string]any{{"content": "sondre's fact"}},
	}, &scoped.AddMemoriesResult{})
	h.ok(t, "sondre", "supermemory_add_memories", map[string]any{
		"project":  "platform-shared",
		"memories": []map[string]any{{"content": "team convention"}},
	}, &scoped.AddMemoriesResult{})

	var his scoped.ProjectList
	h.ok(t, "sondre", "supermemory_list_projects", map[string]any{}, &his)
	if his.Count != 3 || len(his.Projects) != 3 {
		t.Fatalf("sondre must see repo_b + shared + default, got %+v", his)
	}
	byName := projectsByName(his)
	if p := byName["repo_b"]; p.Kind != "personal" || p.MemoryCount != 1 {
		t.Fatalf("own bucket must be display-form personal with counts: %+v", p)
	}
	if p := byName["platform-shared"]; p.Kind != "shared" || p.Access != "read-write" || p.Purpose != "team-wide platform knowledge" {
		t.Fatalf("shared bucket must carry writer access and purpose: %+v", p)
	}
	if p, ok := byName["default"]; !ok || p.Kind != "personal" {
		t.Fatalf("synthetic default bucket missing: %+v", his)
	}
	// No trace of alice's bucket anywhere in the payload. (The fake embeds the
	// raw tag in the upstream description text, so the caller's OWN "user:"
	// prefix legitimately appears there — the leak to test for is other users.)
	raw, _ := json.Marshal(his)
	if strings.Contains(string(raw), "alice") || strings.Contains(string(raw), "repo_a") {
		t.Fatalf("another user's tags leaked into the listing: %s", raw)
	}

	// Alice sees her own bucket and the shared one as read-only.
	var hers scoped.ProjectList
	h.ok(t, "alice", "supermemory_list_projects", map[string]any{}, &hers)
	byName = projectsByName(hers)
	if p := byName["platform-shared"]; p.Access != "read" {
		t.Fatalf("alice must be read-only on the shared bucket: %+v", p)
	}
	if _, ok := byName["repo_a"]; !ok {
		t.Fatalf("alice's own bucket missing: %+v", hers)
	}
	if _, ok := byName["repo_b"]; ok {
		t.Fatalf("sondre's bucket leaked to alice: %+v", hers)
	}
}

// TestE2E_Passthrough_ListProjects: no filtering, no display rewriting, no
// kind/access labels — the org's tags verbatim, as stored.
func TestE2E_Passthrough_ListProjects(t *testing.T) {
	h := newE2EWith(t, e2eOpts{Mode: scope.ModePassthrough, Anonymous: true})
	h.ok(t, "", "supermemory_add_memories", map[string]any{
		"project":  "user:alice:repo_a",
		"memories": []map[string]any{{"content": "x"}},
	}, &scoped.AddMemoriesResult{})
	h.ok(t, "", "supermemory_add_memories", map[string]any{
		"project":  "team:x",
		"memories": []map[string]any{{"content": "y"}},
	}, &scoped.AddMemoriesResult{})

	var list scoped.ProjectList
	h.ok(t, "", "supermemory_list_projects", map[string]any{}, &list)
	if list.Count != 3 || len(list.Projects) != 3 {
		t.Fatalf("expected both tags verbatim plus synthetic default, got %+v", list)
	}
	byName := projectsByName(list)
	for _, name := range []string{"user:alice:repo_a", "team:x", "default"} {
		p, ok := byName[name]
		if !ok {
			t.Fatalf("tag %q missing from passthrough listing: %+v", name, list)
		}
		if p.Kind != "" || p.Access != "" || p.Purpose != "" {
			t.Fatalf("passthrough rows must carry no enforcement labels: %+v", p)
		}
	}
}
