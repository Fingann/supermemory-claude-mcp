package tools

// Tool input types. The `jsonschema` struct tag becomes the property
// description the LLM sees, verbatim. The tag argument is exposed as an
// optional `project` everywhere — LLM-facing vocabulary; the containerTag
// mechanics are a gateway implementation detail the model never touches.
// Query filters are deliberately not exposed in v1.

// SearchInput drives supermemory_search.
type SearchInput struct {
	Query   string  `json:"query" jsonschema:"Natural-language search query, e.g. 'what editor does the user prefer'."`
	Project *string `json:"project,omitempty" jsonschema:"Project to search in: one of your own project names or a shared project alias. Omit for your default project."`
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
	Project  *string       `json:"project,omitempty" jsonschema:"Project to store the memories in. Omit for your default project."`
}

// ListMemoriesInput drives supermemory_list_memories.
type ListMemoriesInput struct {
	Project *string `json:"project,omitempty" jsonschema:"Project whose memories to list. Omit for your default project."`
	Page    *int    `json:"page,omitempty" jsonschema:"Page number to fetch, starting at 1."`
	Limit   *int    `json:"limit,omitempty" jsonschema:"Number of memories per page."`
}

// UpdateMemoryInput drives supermemory_update_memory.
type UpdateMemoryInput struct {
	ID         string  `json:"id" jsonschema:"ID of the memory to update. Obtain it from supermemory_list_memories or supermemory_search."`
	NewContent string  `json:"newContent" jsonschema:"The new content that replaces the existing memory (a new version is created)."`
	Project    *string `json:"project,omitempty" jsonschema:"Project the memory lives in. Omit for your default project."`
}

// DeleteMemoryInput drives supermemory_delete_memory.
type DeleteMemoryInput struct {
	ID      string  `json:"id" jsonschema:"ID of the memory to forget. Obtain it from supermemory_list_memories or supermemory_search."`
	Reason  *string `json:"reason,omitempty" jsonschema:"Optional reason for forgetting this memory."`
	Project *string `json:"project,omitempty" jsonschema:"Project the memory lives in. Omit for your default project."`
}

// GetProfileInput drives supermemory_get_profile.
type GetProfileInput struct {
	Project *string `json:"project,omitempty" jsonschema:"Project whose profile to fetch. Omit for your default project."`
}

// AddDocumentInput drives supermemory_add_document.
type AddDocumentInput struct {
	Content  string  `json:"content" jsonschema:"The document content: plaintext, or a URL to a website/PDF/image/video to ingest."`
	CustomID *string `json:"customId,omitempty" jsonschema:"Optional stable custom ID for the document (max 100 chars: letters, digits, hyphens, underscores, dots)."`
	Project  *string `json:"project,omitempty" jsonschema:"Project to file the document under. Omit for your default project."`
}

// ListDocumentsInput drives supermemory_list_documents.
type ListDocumentsInput struct {
	Project *string `json:"project,omitempty" jsonschema:"Project whose documents to list. Omit for your default project."`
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
