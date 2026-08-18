package scoped

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"supermemory-mcp/internal/scope"
	"testing"
)

// stubReq is one captured upstream request.
type stubReq struct {
	method string
	path   string
	body   string
	header http.Header
}

// smStub is a fake supermemory-server: it records every request and serves
// canned responses keyed by "METHOD /path".
type smStub struct {
	reqs      []stubReq
	responses map[string]stubResp
}

type stubResp struct {
	status int
	body   string
	header map[string]string
}

func (s *smStub) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.reqs = append(s.reqs, stubReq{method: r.Method, path: r.URL.Path, body: string(body), header: r.Header.Clone()})
		resp, ok := s.responses[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unexpected request in test"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		for k, v := range resp.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(resp.status)
		_, _ = w.Write([]byte(resp.body))
	}
}

// testShared mirrors the scope package's test allowlist: platform-shared is
// world-readable with sondre as sole writer.
func testShared() []scope.SharedTag {
	return []scope.SharedTag{{
		Alias:       "platform-shared",
		Tag:         "platform:shared",
		Read:        scope.AccessList{All: true},
		Write:       scope.AccessList{Users: []string{"sondre"}},
		Description: "team-wide platform knowledge",
	}}
}

// newClient wires a real generated client at the stub for the given user.
func newClient(t *testing.T, stub *smStub, userID string) *Client {
	t.Helper()
	ts := httptest.NewServer(stub.handler())
	t.Cleanup(ts.Close)
	f, err := NewFactory(ts.URL, "master-key", ts.Client())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	sc, err := scope.New(userID, testShared())
	if err != nil {
		t.Fatalf("scope.New: %v", err)
	}
	return f.For(sc)
}

// newPassthroughClient wires a real generated client at the stub in
// passthrough mode, with an audit-only user (empty for the unauthenticated
// AUTH_MODE=none shape).
func newPassthroughClient(t *testing.T, stub *smStub, userID string) *Client {
	t.Helper()
	ts := httptest.NewServer(stub.handler())
	t.Cleanup(ts.Close)
	f, err := NewFactory(ts.URL, "master-key", ts.Client())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	return f.For(scope.NewPassthrough(userID))
}

// bodyJSON decodes a captured request body for field assertions.
func bodyJSON(t *testing.T, req stubReq) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(req.body), &m); err != nil {
		t.Fatalf("captured body is not JSON: %v (%s)", err, req.body)
	}
	return m
}

func TestSearch_InjectsResolvedTagAndCredentials(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"POST /v4/search": {status: 200, body: `{"results":[{"id":"m1","memory":"likes go","similarity":0.9,"updatedAt":"2026-01-01"}],"total":1,"timing":12}`},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.Search(context.Background(), "repo_a", "what does sondre like", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out.Results) != 1 || out.Results[0].Memory != "likes go" || out.Total != 1 {
		t.Fatalf("unexpected result: %+v", out)
	}

	req := stub.reqs[0]
	body := bodyJSON(t, req)
	if body["containerTag"] != "user:sondre:repo_a" {
		t.Fatalf("expected resolved tag in body, got %v", body["containerTag"])
	}
	if _, present := body["containerTags"]; present {
		t.Fatalf("plural containerTags must never be sent on search, body: %s", req.body)
	}
	if req.header.Get("Authorization") != "Bearer master-key" {
		t.Fatalf("master key missing, got %q", req.header.Get("Authorization"))
	}
	if req.header.Get("x-sm-source") != "supermemory-mcp-gateway" {
		t.Fatalf("x-sm-source missing, got %q", req.header.Get("x-sm-source"))
	}
}

func TestSearch_InvalidTag_RejectedBeforeHTTP(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{}}
	c := newClient(t, stub, "sondre")

	_, err := c.Search(context.Background(), "a:b", "q", nil)
	if !errors.Is(err, scope.ErrInvalidTag) {
		t.Fatalf("expected ErrInvalidTag, got %v", err)
	}
	if len(stub.reqs) != 0 {
		t.Fatalf("upstream must not be called for an invalid tag, got %d requests", len(stub.reqs))
	}
}

func TestAddMemories_SingularTagAndContent(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"POST /v4/memories": {status: 201, body: `{"documentId":"d1","memories":[{"id":"m1","memory":"x","isStatic":false,"createdAt":"2026-01-01","forgetAfter":null,"forgetReason":null,"metadata":null}]}`},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.AddMemories(context.Background(), "", []NewMemory{{Content: "x"}, {Content: "y", IsStatic: true}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.DocumentID != "d1" || len(out.Memories) != 1 {
		t.Fatalf("unexpected result: %+v", out)
	}

	body := bodyJSON(t, stub.reqs[0])
	if body["containerTag"] != "user:sondre:default" {
		t.Fatalf("empty project must resolve to the default tag, got %v", body["containerTag"])
	}
	mems := body["memories"].([]any)
	if len(mems) != 2 || mems[0].(map[string]any)["content"] != "x" {
		t.Fatalf("unexpected memories payload: %v", mems)
	}
	if mems[1].(map[string]any)["isStatic"] != true {
		t.Fatalf("isStatic not forwarded: %v", mems[1])
	}
}

func TestAddMemories_SharedWriteDenied_NoHTTP(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{}}
	c := newClient(t, stub, "alice")

	_, err := c.AddMemories(context.Background(), "platform-shared", []NewMemory{{Content: "x"}})
	if !errors.Is(err, scope.ErrSharedWriteDenied) {
		t.Fatalf("expected ErrSharedWriteDenied, got %v", err)
	}
	if len(stub.reqs) != 0 {
		t.Fatalf("upstream must not be called on a denied shared write")
	}
}

func TestListMemories_PluralHoldsExactlyOwnTag(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"POST /v4/memories/list": {status: 200, body: `{"memoryEntries":[],"pagination":{"currentPage":1,"totalItems":0,"totalPages":0}}`},
	}}
	c := newClient(t, stub, "sondre")

	limit := 10
	if _, err := c.ListMemories(context.Background(), "repo_a", nil, &limit); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	body := bodyJSON(t, stub.reqs[0])
	tags, ok := body["containerTags"].([]any)
	if !ok || len(tags) != 1 || tags[0] != "user:sondre:repo_a" {
		t.Fatalf("containerTags must be exactly the resolved tag, got %v", body["containerTags"])
	}
	if body["limit"] != float64(10) {
		t.Fatalf("limit must be encoded as a number, got %v", body["limit"])
	}
}

func TestUpdateMemory_EmptyID_RejectedBeforeHTTP(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{}}
	c := newClient(t, stub, "sondre")

	if _, err := c.UpdateMemory(context.Background(), "", "", "new"); err == nil || !strings.Contains(err.Error(), "id is required") {
		t.Fatalf("expected id-required error, got %v", err)
	}
	if len(stub.reqs) != 0 {
		t.Fatal("upstream must not be called without an id")
	}
}

func TestDeleteMemory_SendsIDNeverContent(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"DELETE /v4/memories": {status: 200, body: `{"forgotten":true,"id":"m1"}`},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.DeleteMemory(context.Background(), "repo_a", "m1", "stale")
	if err != nil || !out.Forgotten {
		t.Fatalf("unexpected: %+v, %v", out, err)
	}
	body := bodyJSON(t, stub.reqs[0])
	if body["id"] != "m1" || body["containerTag"] != "user:sondre:repo_a" || body["reason"] != "stale" {
		t.Fatalf("unexpected delete body: %s", stub.reqs[0].body)
	}
	if _, present := body["content"]; present {
		t.Fatalf("exact-content match must never be sent: %s", stub.reqs[0].body)
	}
}

// docJSON builds a minimal by-ID document response with the given tags.
func docJSON(id string, tags ...string) string {
	doc := map[string]any{
		"id": id, "status": "done", "type": "text", "taskType": "memory",
		"dreamingStatus": "done", "createdAt": "2026-01-01", "updatedAt": "2026-01-02",
		"title": "T", "content": "body of " + id,
	}
	if tags != nil {
		doc["containerTags"] = tags
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func TestGetDocument_ForeignTags_NotOwner(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1": {status: 200, body: docJSON("doc1", "user:alice:repo_a")},
	}}
	c := newClient(t, stub, "sondre")

	if _, err := c.GetDocument(context.Background(), "doc1"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("expected ErrNotOwner, got %v", err)
	}
}

func TestGetDocument_NoTags_FailsClosed(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1": {status: 200, body: docJSON("doc1")},
	}}
	c := newClient(t, stub, "sondre")

	if _, err := c.GetDocument(context.Background(), "doc1"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("a document without containerTags must fail closed, got %v", err)
	}
}

func TestGetDocument_OwnAndSharedTags_DisplayedWithoutLeaking(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1": {status: 200, body: docJSON("doc1", "user:sondre:repo_a", "platform:shared", "user:alice:private")},
	}}
	c := newClient(t, stub, "sondre")

	doc, err := c.GetDocument(context.Background(), "doc1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(doc.Tags) != 2 || doc.Tags[0] != "repo_a" || doc.Tags[1] != "platform-shared" {
		t.Fatalf("expected display tags [repo_a platform-shared] (alice's tag dropped), got %v", doc.Tags)
	}
	if doc.Content != "body of doc1" {
		t.Fatalf("content missing: %+v", doc)
	}
}

func TestDeleteDocument_Foreign_NoDeleteSent(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1":    {status: 200, body: docJSON("doc1", "user:alice:repo_a")},
		"DELETE /v3/documents/doc1": {status: 200, body: `{}`},
	}}
	c := newClient(t, stub, "sondre")

	if _, err := c.DeleteDocument(context.Background(), "doc1"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("expected ErrNotOwner, got %v", err)
	}
	for _, r := range stub.reqs {
		if r.method == http.MethodDelete {
			t.Fatalf("DELETE must never be sent for a foreign document")
		}
	}
}

func TestDeleteDocument_SharedReadOnly_WriteDenied(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1": {status: 200, body: docJSON("doc1", "platform:shared")},
	}}
	c := newClient(t, stub, "alice") // alice may read platform:shared, not write

	if _, err := c.DeleteDocument(context.Background(), "doc1"); !errors.Is(err, scope.ErrSharedWriteDenied) {
		t.Fatalf("expected ErrSharedWriteDenied, got %v", err)
	}
	for _, r := range stub.reqs {
		if r.method == http.MethodDelete {
			t.Fatalf("DELETE must never be sent without write permission")
		}
	}
}

func TestDeleteDocument_Owned_FetchThenDelete(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1":    {status: 200, body: docJSON("doc1", "user:sondre:repo_a")},
		"DELETE /v3/documents/doc1": {status: 200, body: `{}`},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.DeleteDocument(context.Background(), "doc1")
	if err != nil || !out.Deleted {
		t.Fatalf("unexpected: %+v, %v", out, err)
	}
	if len(stub.reqs) != 2 || stub.reqs[0].method != http.MethodGet || stub.reqs[1].method != http.MethodDelete {
		t.Fatalf("expected GET then DELETE, got %+v", stub.reqs)
	}
}

// TestListDocuments_FilterIsTheTrustBoundary is the §9.3 scenario: a mixed
// upstream page is reduced to the caller's own + shared documents, with
// recomputed counts and display tags, while the request still carries the
// over-fetch-reducing tag filter.
func TestListDocuments_FilterIsTheTrustBoundary(t *testing.T) {
	page := `{"memories":[
		{"id":"d-own","containerTags":["user:sondre:repo_a"],"status":"done","type":"text","createdAt":"c","updatedAt":"u","customId":null,"connectionId":null,"filepath":null,"metadata":null,"summary":"mine","title":"Mine"},
		{"id":"d-alice","containerTags":["user:alice:repo_a"],"status":"done","type":"text","createdAt":"c","updatedAt":"u","customId":null,"connectionId":null,"filepath":null,"metadata":null,"summary":null,"title":"Hers"},
		{"id":"d-shared","containerTags":["platform:shared"],"status":"done","type":"text","createdAt":"c","updatedAt":"u","customId":null,"connectionId":null,"filepath":null,"metadata":null,"summary":null,"title":"Ours"},
		{"id":"d-untagged","status":"done","type":"text","createdAt":"c","updatedAt":"u","customId":null,"connectionId":null,"filepath":null,"metadata":null,"summary":null,"title":"Ghost"}
	],"pagination":{"currentPage":1,"limit":50,"totalItems":340,"totalPages":7}}`
	stub := &smStub{responses: map[string]stubResp{
		"POST /v3/documents/list": {status: 200, body: page},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.ListDocuments(context.Background(), "", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Count != 2 || len(out.Documents) != 2 {
		t.Fatalf("expected exactly own+shared documents, got %+v", out)
	}
	if out.Documents[0].ID != "d-own" || out.Documents[0].Tags[0] != "repo_a" {
		t.Fatalf("own document missing or tag not display-rewritten: %+v", out.Documents[0])
	}
	if out.Documents[1].ID != "d-shared" || out.Documents[1].Tags[0] != "platform-shared" {
		t.Fatalf("shared document missing or alias not applied: %+v", out.Documents[1])
	}
	if !out.HasMore || out.Page != 1 {
		t.Fatalf("pagination hints wrong: %+v", out)
	}
	// The upstream totals (340 items across all tenants) must not appear
	// anywhere in the serialized DTO.
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "340") || strings.Contains(string(raw), "totalItems") {
		t.Fatalf("upstream totals leaked: %s", raw)
	}

	// The fail-open guard: the request must carry the tag filter (if a
	// refactor drops it, upstream would return the whole org and only the
	// response filter would stand between tenants).
	body := bodyJSON(t, stub.reqs[0])
	tags, ok := body["containerTags"].([]any)
	if !ok || len(tags) != 1 || tags[0] != "user:sondre:default" {
		t.Fatalf("request must carry the resolved tag filter, got %v", body["containerTags"])
	}
}

func TestUpstreamError_BothBodyShapesAndRetryAfter(t *testing.T) {
	tests := []struct {
		name    string
		resp    stubResp
		status  int
		wantSub string
	}{
		{"error+details shape", stubResp{status: 402, body: `{"error":"Memory limit reached","details":"upgrade your plan"}`}, 402, "Memory limit reached: upgrade your plan"},
		{"message shape", stubResp{status: 400, body: `{"message":"q is required"}`}, 400, "q is required"},
		{"raw body fallback", stubResp{status: 500, body: `boom`, header: map[string]string{"Content-Type": "text/plain"}}, 500, "boom"},
		{"429 retry-after", stubResp{status: 429, body: `{"error":"rate limited"}`, header: map[string]string{"Retry-After": "17"}}, 429, "retry after 17 seconds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := &smStub{responses: map[string]stubResp{"POST /v4/search": tt.resp}}
			c := newClient(t, stub, "sondre")

			_, err := c.Search(context.Background(), "", "q", nil)
			var ue *UpstreamError
			if !errors.As(err, &ue) {
				t.Fatalf("expected UpstreamError, got %v", err)
			}
			if ue.Status != tt.status || !strings.Contains(ue.Message, tt.wantSub) {
				t.Fatalf("unexpected UpstreamError: %+v (want status %d, message containing %q)", ue, tt.status, tt.wantSub)
			}
		})
	}
}

func TestGetProfile_MapsSections(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"POST /v4/profile": {status: 200, body: `{"profile":{"static":["is Norwegian"],"dynamic":["working on mcp"],"buckets":{"prefs":["dark mode"]}}}`},
	}}
	c := newClient(t, stub, "sondre")

	p, err := c.GetProfile(context.Background(), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(p.Static) != 1 || len(p.Dynamic) != 1 || len(p.Buckets["prefs"]) != 1 {
		t.Fatalf("unexpected profile: %+v", p)
	}
	if body := bodyJSON(t, stub.reqs[0]); body["containerTag"] != "user:sondre:default" {
		t.Fatalf("profile must be tag-scoped, got %v", body["containerTag"])
	}
}

// ---- passthrough mode (SCOPE_MODE=passthrough) ---------------------------

// TestPassthrough_TagReachesUpstreamVerbatim: the supplied project IS the
// upstream containerTag, including forms enforced mode would reject outright,
// and empty still becomes "default" so the required field is never blank.
func TestPassthrough_TagReachesUpstreamVerbatim(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"POST /v4/memories": {status: 201, body: `{"documentId":"d1","memories":[{"id":"m1","memory":"x","isStatic":false,"createdAt":"2026-01-01","forgetAfter":null,"forgetReason":null,"metadata":null}]}`},
		"POST /v4/search":   {status: 200, body: `{"results":[],"total":0,"timing":1}`},
	}}
	c := newPassthroughClient(t, stub, "")

	if _, err := c.AddMemories(context.Background(), "team:x", []NewMemory{{Content: "x"}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tag := bodyJSON(t, stub.reqs[0])["containerTag"]; tag != "team:x" {
		t.Fatalf("expected the supplied tag verbatim, got %v", tag)
	}

	if _, err := c.Search(context.Background(), "", "q", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tag := bodyJSON(t, stub.reqs[1])["containerTag"]; tag != "default" {
		t.Fatalf("empty project must still resolve to %q, got %v", "default", tag)
	}
}

// TestPassthrough_ListForwardsEverything: no gateway-side filter, so untagged
// and foreign-tagged documents both survive and upstream's total is forwarded.
func TestPassthrough_ListForwardsEverything(t *testing.T) {
	page := `{"memories":[
		{"id":"d-untagged","status":"done","type":"text","createdAt":"c","updatedAt":"u","customId":null,"connectionId":null,"filepath":null,"metadata":null,"summary":null,"title":"Ghost"},
		{"id":"d-foreign","containerTags":["user:alice:repo_a"],"status":"done","type":"text","createdAt":"c","updatedAt":"u","customId":null,"connectionId":null,"filepath":null,"metadata":null,"summary":null,"title":"Hers"}
	],"pagination":{"currentPage":1,"limit":50,"totalItems":340,"totalPages":7}}`
	stub := &smStub{responses: map[string]stubResp{
		"POST /v3/documents/list": {status: 200, body: page},
	}}
	c := newPassthroughClient(t, stub, "sondre")

	out, err := c.ListDocuments(context.Background(), "", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Count != 2 || len(out.Documents) != 2 {
		t.Fatalf("expected both documents, got %+v", out)
	}
	if out.Documents[0].ID != "d-untagged" || len(out.Documents[0].Tags) != 0 {
		t.Fatalf("untagged document must survive with no tags: %+v", out.Documents[0])
	}
	if out.Documents[1].Tags[0] != "user:alice:repo_a" {
		t.Fatalf("foreign tag must be forwarded verbatim, got %v", out.Documents[1].Tags)
	}
	if out.Total == nil || *out.Total != 340 {
		t.Fatalf("upstream total must be forwarded in passthrough, got %v", out.Total)
	}
}

// TestPassthrough_GetReturnsTagsNotJustDocument: fetchDocument hands back the
// document tag-less, so skipping the ownership check without re-attaching the
// tags would silently ship an empty tag list.
func TestPassthrough_GetReturnsTagsNotJustDocument(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/documents/doc1": {status: 200, body: docJSON("doc1", "user:alice:repo_a", "platform:shared")},
	}}
	c := newPassthroughClient(t, stub, "")

	doc, err := c.GetDocument(context.Background(), "doc1")
	if err != nil {
		t.Fatalf("a foreign-tagged document must be readable in passthrough: %v", err)
	}
	if len(doc.Tags) != 2 || doc.Tags[0] != "user:alice:repo_a" || doc.Tags[1] != "platform:shared" {
		t.Fatalf("expected both upstream tags verbatim, got %v", doc.Tags)
	}
	if doc.Content != "body of doc1" {
		t.Fatalf("content missing: %+v", doc)
	}
}

// TestPassthrough_DeleteSkipsPreFetch: only the DELETE route is registered, so
// a pre-fetch GET would 404 and fail the call. Exactly one recorded request
// also means exactly one audit event.
func TestPassthrough_DeleteSkipsPreFetch(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"DELETE /v3/documents/doc1": {status: 200, body: `{}`},
	}}
	c := newPassthroughClient(t, stub, "")

	out, err := c.DeleteDocument(context.Background(), "doc1")
	if err != nil || !out.Deleted {
		t.Fatalf("unexpected: %+v, %v", out, err)
	}
	if len(stub.reqs) != 1 || stub.reqs[0].method != http.MethodDelete {
		t.Fatalf("expected exactly one DELETE and no pre-fetch GET, got %+v", stub.reqs)
	}
}

// tagRowsJSON builds a GET /v3/container-tags/list body from (tag, memories,
// documents) triples, with the required nullable fields populated.
func tagRowsJSON(t *testing.T, rows ...tagRow) string {
	t.Helper()
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"id": "sp_" + r.tag, "name": r.tag, "containerTag": r.tag,
			"description": "topics of " + r.tag, "createdAt": "c", "updatedAt": "u",
			"isExperimental": false, "isNova": false,
			"memoryCount": r.mems, "documentCount": r.docs,
			"lastActivityAt": "2026-08-01",
		})
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal tag rows: %v", err)
	}
	return string(b)
}

type tagRow struct {
	tag        string
	mems, docs int
}

// TestListProjects_FilterIsTheTrustBoundary mirrors the document-list test:
// the endpoint has no filter parameters, so the full org-wide listing comes
// back and the gateway filter is the only boundary — foreign namespaces and
// unreadable shared tags are dropped, survivors are display-form and labeled,
// Count is recomputed post-filter, and internal space IDs never leave.
func TestListProjects_FilterIsTheTrustBoundary(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/container-tags/list": {status: 200, body: tagRowsJSON(t,
			tagRow{tag: "user:sondre:repo_a", mems: 2, docs: 1},
			tagRow{tag: "user:sondre:default", mems: 5},
			tagRow{tag: "user:alice:private", mems: 9, docs: 9},
			tagRow{tag: "platform:shared", mems: 3},
			tagRow{tag: "untagged-team-tag", mems: 1},
		)},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Count != 3 || len(out.Projects) != 3 {
		t.Fatalf("expected exactly own+shared projects with post-filter count, got %+v", out)
	}
	repo := out.Projects[0]
	if repo.Name != "repo_a" || repo.Kind != KindPersonal || repo.MemoryCount != 2 || repo.DocumentCount != 1 {
		t.Fatalf("own project not display-form personal: %+v", repo)
	}
	if repo.Description != "topics of user:sondre:repo_a" || repo.LastActivity != "2026-08-01" {
		t.Fatalf("upstream summary/activity not mapped: %+v", repo)
	}
	if def := out.Projects[1]; def.Name != "default" || def.Kind != KindPersonal || def.MemoryCount != 5 {
		t.Fatalf("default bucket must appear as the real upstream row: %+v", def)
	}
	sh := out.Projects[2]
	if sh.Name != "platform-shared" || sh.Kind != KindShared || sh.Access != AccessReadWrite {
		t.Fatalf("shared project not labeled with alias+access: %+v", sh)
	}
	if sh.Purpose != "team-wide platform knowledge" {
		t.Fatalf("operator purpose line missing: %+v", sh)
	}
	raw, _ := json.Marshal(out)
	for _, leak := range []string{"alice", "untagged-team-tag", "sp_"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("serialized listing leaks %q: %s", leak, raw)
		}
	}
}

// TestListProjects_UnwrittenSharedAndDefaultAreDiscoverable: a configured
// shared bucket nobody has written to and the caller's untouched default
// bucket must both appear (zero counts) — the taxonomy's buckets have to be
// visible before their first write, or "reuse an existing bucket" points at an
// incomplete list. Alice is read-only on the shared tag.
func TestListProjects_UnwrittenSharedAndDefaultAreDiscoverable(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/container-tags/list": {status: 200, body: tagRowsJSON(t,
			tagRow{tag: "user:alice:repo_b", mems: 1},
		)},
	}}
	c := newClient(t, stub, "alice")

	out, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Count != 3 || len(out.Projects) != 3 {
		t.Fatalf("expected repo_b + merged shared + synthetic default, got %+v", out)
	}
	sh := out.Projects[1]
	if sh.Name != "platform-shared" || sh.Kind != KindShared || sh.Access != AccessRead {
		t.Fatalf("unwritten shared bucket must be merged in read-only: %+v", sh)
	}
	if sh.Purpose != "team-wide platform knowledge" || sh.MemoryCount != 0 || sh.DocumentCount != 0 {
		t.Fatalf("merged shared bucket must carry purpose and zero counts: %+v", sh)
	}
	if def := out.Projects[2]; def.Name != "default" || def.Kind != KindPersonal || def.MemoryCount != 0 {
		t.Fatalf("synthetic default row missing or mislabeled: %+v", def)
	}
}

// TestListProjects_NullableFieldsTolerated: description and lastActivityAt are
// required-but-nullable upstream; nulls must map to omitted, not crash.
func TestListProjects_NullableFieldsTolerated(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/container-tags/list": {status: 200, body: `[{
			"id":"sp_1","name":"d","containerTag":"user:sondre:default",
			"description":null,"createdAt":"c","updatedAt":"u",
			"isExperimental":false,"isNova":false,
			"memoryCount":0,"documentCount":0,"lastActivityAt":null
		}]`},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if def := out.Projects[0]; def.Name != "default" || def.Description != "" || def.LastActivity != "" {
		t.Fatalf("null upstream fields must map to empty, got %+v", out)
	}
}

// TestPassthrough_ListProjectsForwardsEverything: no identity means no
// filtering, no display rewriting, and no kind/access labels — plus the same
// synthetic default when upstream has no such row.
func TestPassthrough_ListProjectsForwardsEverything(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"GET /v3/container-tags/list": {status: 200, body: tagRowsJSON(t,
			tagRow{tag: "user:alice:private", mems: 9},
			tagRow{tag: "platform:shared", mems: 3},
		)},
	}}
	c := newPassthroughClient(t, stub, "")

	out, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Count != 3 || len(out.Projects) != 3 {
		t.Fatalf("expected both rows verbatim plus synthetic default, got %+v", out)
	}
	if p := out.Projects[0]; p.Name != "user:alice:private" || p.Kind != "" || p.Access != "" || p.Purpose != "" {
		t.Fatalf("passthrough rows must be verbatim and unlabeled: %+v", p)
	}
	if p := out.Projects[1]; p.Name != "platform:shared" || p.Kind != "" {
		t.Fatalf("shared upstream tag must not be aliased in passthrough: %+v", p)
	}
	if def := out.Projects[2]; def.Name != "default" || def.Kind != "" {
		t.Fatalf("synthetic default must be unlabeled in passthrough: %+v", def)
	}
}

// TestPassthrough_EnforcedPayloadUnchanged: the DTO gained a Total field for
// passthrough; enforced-mode JSON must be byte-identical to what it was.
func TestPassthrough_EnforcedPayloadUnchanged(t *testing.T) {
	stub := &smStub{responses: map[string]stubResp{
		"POST /v3/documents/list": {status: 200, body: `{"memories":[],"pagination":{"currentPage":1,"limit":50,"totalItems":340,"totalPages":7}}`},
	}}
	c := newClient(t, stub, "sondre")

	out, err := c.ListDocuments(context.Background(), "", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "total") {
		t.Fatalf("enforced mode must not gain a total field: %s", raw)
	}
}
