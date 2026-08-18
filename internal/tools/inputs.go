package tools

// Tool input types. The `jsonschema` struct tag becomes the property
// description the LLM sees, verbatim. The tag argument is exposed as an
// optional `project` everywhere — LLM-facing vocabulary; the containerTag
// mechanics are a gateway implementation detail the model never touches.
// Query filters are deliberately not exposed in v1.
//
// Every `project` description teaches the same three-way bucket taxonomy
// (strongest wording on write paths): personal facts → omit (the default
// bucket), repo/project facts → repo_<repository-name> (deterministic, so
// independent sessions converge; the prefix keeps repo buckets from colliding
// with team bucket names), team facts → a shared bucket discovered via
// supermemory_list_projects, never an invented name — in enforced mode an
// invented "team" name silently creates a PRIVATE bucket.

// SearchInput drives supermemory_search.
type SearchInput struct {
	Query   string  `json:"query" jsonschema:"Natural-language search query, e.g. 'what editor does the user prefer'."`
	Project *string `json:"project,omitempty" jsonschema:"Project to search in. Omit for personal facts about the user (their default personal bucket); when working in a repository, pass repo_<repository-name>; for team-shared buckets use a name from supermemory_list_projects."`
	Limit   *int    `json:"limit,omitempty" jsonschema:"Maximum number of results to return."`
}

// MemoryInput is one memory to store.
type MemoryInput struct {
	Content  string `json:"content" jsonschema:"The memory text. Keep it entity-centric and self-contained, e.g. 'Sondre prefers table-driven Go tests'."`
	IsStatic *bool  `json:"isStatic,omitempty" jsonschema:"Set true for permanent traits (name, role, hometown). Defaults to false."`
}

// AddMemoriesInput drives supermemory_add_memories.
type AddMemoriesInput struct {
	Memories []MemoryInput `json:"memories" jsonschema:"Memories to store (at least one)."`
	Project  *string       `json:"project,omitempty" jsonschema:"Project to store the memories in. Omit for personal facts about the user (their default personal bucket). When working in a repository, pass repo_<repository-name>. For team-shared buckets use a name from supermemory_list_projects — never invent shared bucket names."`
}

// ListMemoriesInput drives supermemory_list_memories.
type ListMemoriesInput struct {
	Project *string `json:"project,omitempty" jsonschema:"Project whose memories to list: omit for the default personal bucket, pass repo_<repository-name> for repo memories, or a shared name from supermemory_list_projects."`
	Page    *int    `json:"page,omitempty" jsonschema:"Page number to fetch, starting at 1."`
	Limit   *int    `json:"limit,omitempty" jsonschema:"Number of memories per page."`
}

// UpdateMemoryInput drives supermemory_update_memory.
type UpdateMemoryInput struct {
	ID         string  `json:"id" jsonschema:"ID of the memory to update. Obtain it from supermemory_list_memories or supermemory_search."`
	NewContent string  `json:"newContent" jsonschema:"The new content that replaces the existing memory (a new version is created)."`
	Project    *string `json:"project,omitempty" jsonschema:"Project the memory lives in: omit for the default personal bucket, repo_<repository-name> for repo memories, or a shared name from supermemory_list_projects."`
}

// DeleteMemoryInput drives supermemory_delete_memory.
type DeleteMemoryInput struct {
	ID      string  `json:"id" jsonschema:"ID of the memory to forget. Obtain it from supermemory_list_memories or supermemory_search."`
	Reason  *string `json:"reason,omitempty" jsonschema:"Optional reason for forgetting this memory."`
	Project *string `json:"project,omitempty" jsonschema:"Project the memory lives in: omit for the default personal bucket, repo_<repository-name> for repo memories, or a shared name from supermemory_list_projects."`
}

// GetProfileInput drives supermemory_get_profile.
type GetProfileInput struct {
	Project *string `json:"project,omitempty" jsonschema:"Project whose profile to fetch: omit for the default personal bucket (the user's own profile), repo_<repository-name> for a repo, or a shared name from supermemory_list_projects."`
}

// AddDocumentInput drives supermemory_add_document.
type AddDocumentInput struct {
	Content  string  `json:"content" jsonschema:"The document content: plaintext, or a URL to a website/PDF/image/video to ingest."`
	CustomID *string `json:"customId,omitempty" jsonschema:"Optional stable custom ID for the document (max 100 chars: letters, digits, hyphens, underscores, dots)."`
	Project  *string `json:"project,omitempty" jsonschema:"Project to file the document under. Omit for personal material (the default personal bucket). When working in a repository, pass repo_<repository-name>. For team-shared buckets use a name from supermemory_list_projects — never invent shared bucket names."`
}

// ListDocumentsInput drives supermemory_list_documents.
type ListDocumentsInput struct {
	Project *string `json:"project,omitempty" jsonschema:"Project whose documents to list: omit for the default personal bucket, repo_<repository-name> for repo documents, or a shared name from supermemory_list_projects."`
	Page    *int    `json:"page,omitempty" jsonschema:"Page number to fetch, starting at 1. Pages can hold fewer items than the limit."`
	Limit   *int    `json:"limit,omitempty" jsonschema:"Number of documents per page (before visibility filtering)."`
}

// GetDocumentInput drives supermemory_get_document.
type GetDocumentInput struct {
	ID string `json:"id" jsonschema:"ID of the document to fetch. Obtain it from supermemory_list_documents or supermemory_add_document."`
}

// DeleteDocumentInput drives supermemory_delete_document.
type DeleteDocumentInput struct {
	ID string `json:"id" jsonschema:"ID of the document to delete (its extracted memories are removed with it)."`
}

// ListProjectsInput drives supermemory_list_projects. It takes no parameters;
// the zero-field struct still reflects to a real {"type":"object"} schema.
type ListProjectsInput struct{}

// SaveTurnInput drives supermemory_save_turn. Its field names are snake_case
// where the rest of this file is camelCase, deliberately: the sole caller is a
// client hook whose config substitutes ${session_id} and ${cwd} into this
// payload, and matching those template names keeps the hook JSON readable as
// what it is. No `project` field — the bucket is derived from cwd, since a hook
// has no way to choose one.
type SaveTurnInput struct {
	Content   string  `json:"content" jsonschema:"The raw text of the turn to capture, typically the assistant's final message."`
	SessionID string  `json:"session_id" jsonschema:"The client's session identifier, recorded as capture metadata."`
	Cwd       string  `json:"cwd" jsonschema:"Absolute path of the session's working directory; the repository project is derived from its last element."`
	Source    *string `json:"source,omitempty" jsonschema:"Which hook produced this capture, e.g. 'stop' for an end-of-turn assistant message or 'prompt' for a user prompt. Defaults to 'stop'."`
}
