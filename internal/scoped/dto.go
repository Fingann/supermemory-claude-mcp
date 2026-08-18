package scoped

// Hand-written output DTOs, mapped from the generated client's anonymous
// JSON200 structs. They exist for three load-bearing reasons: the generated
// 200-payloads are anonymous inline structs that cannot be named in method
// signatures; the depguard boundary forbids the tools layer from seeing
// smclient types at all; and the MCP SDK reflects tool output schemas from
// these types, so keeping them lean keeps the schemas the LLM sees lean.
// Container tags are rewritten to their display form (own prefix stripped,
// shared tags as their alias) during mapping — raw `user:<id>:` tags never
// leave this package.

// Known document/memory processing statuses. Status fields stay open strings
// (never closed enums): upstream has added values between its own releases.
// The ingestion flow is unknown|queued|extracting|chunking|embedding|indexing|
// done|failed; adds return "queued" and can stay there for a while on the
// RAM-limited self-hosted ingest queue.
const (
	StatusQueued = "queued"
	StatusDone   = "done"
	StatusFailed = "failed"
)

// SearchResult is the outcome of a v4 search, scoped to one resolved tag.
type SearchResult struct {
	// Results are matching memories (and document chunks in hybrid mode).
	Results []SearchHit `json:"results"`
	// Total is the number of results returned.
	Total int `json:"total"`
	// Timing is upstream search time in milliseconds.
	Timing float64 `json:"timing"`
}

// SearchHit is one search result: a memory (Memory set) or a document chunk
// (Chunk set).
type SearchHit struct {
	ID string `json:"id"`
	// Memory is the memory text (memory results only).
	Memory string `json:"memory,omitempty"`
	// Chunk is the chunk content (document-chunk results only).
	Chunk string `json:"chunk,omitempty"`
	// Similarity is the query↔result similarity score.
	Similarity float64 `json:"similarity"`
	// Metadata is the arbitrary key-value metadata attached to the memory.
	Metadata map[string]any `json:"metadata,omitempty"`
	// UpdatedAt is the memory's last update timestamp.
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// AddMemoriesResult is the outcome of creating memories.
type AddMemoriesResult struct {
	// DocumentID is the backing source document created for the batch.
	DocumentID string `json:"documentId,omitempty"`
	// Memories are the created entries.
	Memories []AddedMemory `json:"memories"`
}

// AddedMemory is one created memory entry.
type AddedMemory struct {
	ID       string `json:"id"`
	Memory   string `json:"memory"`
	IsStatic bool   `json:"isStatic"`
}

// MemoryList is one page of the caller's memories under a resolved tag.
type MemoryList struct {
	Memories   []MemoryEntry `json:"memories"`
	Pagination Pagination    `json:"pagination"`
}

// Pagination describes a page of the v4 memories listing. Forwarding upstream
// totals is safe HERE because the request is scoped to exactly one tag the
// caller owns, so the totals contain no other tenant's data. Contrast
// DocumentList, whose response is gateway-filtered and gets no totals.
type Pagination struct {
	CurrentPage int `json:"currentPage"`
	TotalItems  int `json:"totalItems"`
	TotalPages  int `json:"totalPages"`
}

// MemoryEntry is one stored memory.
type MemoryEntry struct {
	ID          string         `json:"id"`
	Memory      string         `json:"memory"`
	IsLatest    bool           `json:"isLatest"`
	IsForgotten bool           `json:"isForgotten"`
	IsStatic    bool           `json:"isStatic"`
	Version     int            `json:"version"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   string         `json:"createdAt"`
	UpdatedAt   string         `json:"updatedAt"`
}

// UpdateMemoryResult is the new memory version created by an update.
type UpdateMemoryResult struct {
	ID             string `json:"id"`
	Memory         string `json:"memory"`
	Version        int    `json:"version"`
	ParentMemoryID string `json:"parentMemoryId,omitempty"`
	CreatedAt      string `json:"createdAt"`
}

// DeleteMemoryResult confirms a forgotten memory.
type DeleteMemoryResult struct {
	ID        string `json:"id"`
	Forgotten bool   `json:"forgotten"`
}

// Profile is the memory profile for one resolved tag.
type Profile struct {
	// Static is long-term profile information (permanent traits).
	Static []string `json:"static,omitempty"`
	// Dynamic is recent profile information.
	Dynamic []string `json:"dynamic,omitempty"`
	// Buckets are per-bucket memory lists, keyed by bucket key.
	Buckets map[string][]string `json:"buckets,omitempty"`
}

// AddDocumentResult confirms an accepted (asynchronously processed) document.
type AddDocumentResult struct {
	ID string `json:"id"`
	// Status is the ingestion status; freshly added documents report "queued"
	// and are searchable only once processing reaches "done".
	Status string `json:"status"`
}

// DocumentList is one page of documents visible to the caller. In enforced
// mode the page is filtered in the gateway (the response-side trust boundary),
// so pages can be ragged: Count is the post-filter size of THIS page, and
// upstream totals are deliberately not forwarded — they could reveal other
// tenants' volume.
type DocumentList struct {
	Documents []Document `json:"documents"`
	// Count is the number of documents on this page after filtering.
	Count int `json:"count"`
	// Page echoes the requested page number.
	Page int `json:"page"`
	// HasMore reports whether upstream has further pages to request.
	HasMore bool `json:"hasMore"`
	// Total is upstream's total across all pages. Set in passthrough mode
	// only, where nothing is filtered out and the number therefore describes
	// exactly what the caller can see; nil (and omitted) in enforced mode,
	// which keeps enforced payloads byte-for-byte what they always were. A
	// pointer, not a plain int, so a legitimate total of 0 still reports.
	Total *int `json:"total,omitempty"`
}

// Document is one stored document. Tags holds display-form container tags
// (only the ones the caller is allowed to see).
type Document struct {
	ID       string `json:"id"`
	CustomID string `json:"customId,omitempty"`
	Title    string `json:"title,omitempty"`
	Summary  string `json:"summary,omitempty"`
	// Content is the extracted content; populated on get, not on list.
	Content string `json:"content,omitempty"`
	Type    string `json:"type,omitempty"`
	// Status is the ingestion status (see StatusQueued/StatusDone/StatusFailed).
	Status string `json:"status"`
	// Tags are the document's container tags in display form.
	Tags      []string `json:"tags,omitempty"`
	URL       string   `json:"url,omitempty"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	// Memories are entries extracted from this document (get only; omitted
	// while the document is still processing).
	Memories []MemoryEntry `json:"memories,omitempty"`
}

// DeleteDocumentResult confirms a deleted document.
type DeleteDocumentResult struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// ProjectList is the caller's visible projects (memory buckets). In enforced
// mode the upstream listing is filtered in the gateway (the response-side
// trust boundary), so Count is recomputed post-filter and upstream totals are
// never forwarded — they could reveal other tenants' bucket volume.
type ProjectList struct {
	// Projects are the buckets the caller may read.
	Projects []Project `json:"projects"`
	// Count is the number of projects after filtering.
	Count int `json:"count"`
}

// Project is one memory bucket visible to the caller. Name is the display
// form (own prefix stripped, shared tags as their alias); the upstream space
// ID is deliberately absent — it is not a valid `project` value and would only
// tempt an LLM to pass it back.
type Project struct {
	// Name is the project name in display form — pass it as `project`.
	Name string `json:"name"`
	// Kind is "personal" or "shared"; set in enforced mode only.
	Kind string `json:"kind,omitempty"`
	// Access is the caller's level on a shared project: "read" or "read-write".
	Access string `json:"access,omitempty"`
	// Purpose is the operator-configured purpose line of a shared project.
	Purpose string `json:"purpose,omitempty"`
	// Description is upstream's auto-maintained summary of the bucket's
	// recurring topics, refreshed on each ingestion.
	Description string `json:"description,omitempty"`
	// MemoryCount is the number of active memories in the bucket.
	MemoryCount int `json:"memoryCount"`
	// DocumentCount is the number of documents in the bucket.
	DocumentCount int `json:"documentCount"`
	// LastActivity is the most recent activity timestamp across the bucket.
	LastActivity string `json:"lastActivityAt,omitempty"`
}

// The Project.Kind values (enforced mode only).
const (
	// KindPersonal marks a bucket in the caller's own namespace.
	KindPersonal = "personal"
	// KindShared marks an operator-configured team bucket.
	KindShared = "shared"
)

// The Project.Access values (shared projects only).
const (
	// AccessRead marks a shared project the caller may only read.
	AccessRead = "read"
	// AccessReadWrite marks a shared project the caller may also write.
	AccessReadWrite = "read-write"
)

// NewMemory is one memory to create.
type NewMemory struct {
	// Content is the memory text, e.g. "John prefers dark mode".
	Content string
	// IsStatic marks permanent traits (name, profession, hometown).
	IsStatic bool
}

// NewDocument is one document to ingest. It is a struct rather than a widening
// parameter list because the optional fields are all upstream metadata that
// only some callers set — a positional (content, customID, metadata) signature
// puts three same-typed values in a row at every call site.
type NewDocument struct {
	// Content is the document body: plaintext, or a URL to ingest.
	Content string
	// CustomID is an optional stable client-side identifier (upstream caps it at
	// 100 characters of letters, digits, hyphens, underscores and dots).
	CustomID string
	// Metadata is arbitrary key-value metadata stored alongside the document and
	// carried onto the memories extracted from it. Values are strings only: the
	// upstream field is a union (string/number/bool/[]string) and the gateway has
	// no need for the other arms, so keeping it to strings avoids exporting a
	// union type across this boundary. Provenance belongs here rather than in
	// Content — anything embedded in the content becomes part of what upstream
	// extracts memories from.
	Metadata map[string]string
}
