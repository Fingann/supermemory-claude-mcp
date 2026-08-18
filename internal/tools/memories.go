package tools

import (
	"context"
	"errors"
	"strings"
	"supermemory-mcp/internal/scoped"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerMemoryTools(s *mcp.Server, d Deps) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_search",
		Title:       "Search memories",
		Description: "Semantic search over the caller's stored memories in one project. Use it proactively whenever past context could help: user preferences, prior decisions, 'what do we know about X'. Returns matching memories (and document chunks) with similarity scores; for a general overview without a specific query use supermemory_get_profile instead. Freshly added memories/documents are searchable only after asynchronous processing finishes. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.search)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_add_memories",
		Title:       "Add memories",
		Description: "Store one or more memories in a project: small, self-contained facts worth recalling later (preferences, decisions and their why, conventions). Store durable facts proactively as you learn them; never store secrets. Route by audience — personal facts to the default bucket (omit project), repository facts to repo_<repository-name>, team facts only to a shared bucket from supermemory_list_projects. For larger content or URLs use supermemory_add_document instead. Processing is asynchronous: entries are returned immediately but become searchable only once ingestion completes.",
	}, d.addMemories)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_list_memories",
		Title:       "List memories",
		Description: "List the caller's memories in one project, paginated, including the IDs needed by supermemory_update_memory and supermemory_delete_memory. Prefer supermemory_search for recall by meaning; use this to enumerate or audit what is stored. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.listMemories)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_update_memory",
		Title:       "Update a memory",
		Description: "Replace a memory's content by ID, creating a new version (the history is kept). Prefer this over delete-and-re-add when a fact changes. Repeating the call with the same content is safe.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
	}, d.updateMemory)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_delete_memory",
		Title:       "Forget a memory",
		Description: "Forget (delete) a memory by ID. Use when information is wrong or the user asks to remove it; if a fact merely changed, use supermemory_update_memory instead. Destructive: the memory stops appearing in search and profile results.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
	}, d.deleteMemory)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_get_profile",
		Title:       "Get the memory profile",
		Description: "Get the synthesized profile for one project: static long-term traits, dynamic recent context, and any configured buckets. Useful at the start of a task to load who the user is and what they are working on without a specific query; use supermemory_search when you have one. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.getProfile)
}

func ptr[T any](v T) *T { return &v }

func (d Deps) search(ctx context.Context, req *mcp.CallToolRequest, in SearchInput) (*mcp.CallToolResult, scoped.SearchResult, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, scoped.SearchResult{}, errors.New("query is required")
	}
	return do(d, req, func(c *scoped.Client) (*scoped.SearchResult, error) {
		return c.Search(ctx, derefStr(in.Project), in.Query, in.Limit)
	})
}

func (d Deps) addMemories(ctx context.Context, req *mcp.CallToolRequest, in AddMemoriesInput) (*mcp.CallToolResult, scoped.AddMemoriesResult, error) {
	memories := make([]scoped.NewMemory, 0, len(in.Memories))
	for _, m := range in.Memories {
		memories = append(memories, scoped.NewMemory{
			Content:  m.Content,
			IsStatic: m.IsStatic != nil && *m.IsStatic,
		})
	}
	return do(d, req, func(c *scoped.Client) (*scoped.AddMemoriesResult, error) {
		return c.AddMemories(ctx, derefStr(in.Project), memories)
	})
}

func (d Deps) listMemories(ctx context.Context, req *mcp.CallToolRequest, in ListMemoriesInput) (*mcp.CallToolResult, scoped.MemoryList, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.MemoryList, error) {
		return c.ListMemories(ctx, derefStr(in.Project), in.Page, in.Limit)
	})
}

func (d Deps) updateMemory(ctx context.Context, req *mcp.CallToolRequest, in UpdateMemoryInput) (*mcp.CallToolResult, scoped.UpdateMemoryResult, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.UpdateMemoryResult, error) {
		return c.UpdateMemory(ctx, derefStr(in.Project), in.ID, in.NewContent)
	})
}

func (d Deps) deleteMemory(ctx context.Context, req *mcp.CallToolRequest, in DeleteMemoryInput) (*mcp.CallToolResult, scoped.DeleteMemoryResult, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.DeleteMemoryResult, error) {
		return c.DeleteMemory(ctx, derefStr(in.Project), in.ID, derefStr(in.Reason))
	})
}

func (d Deps) getProfile(ctx context.Context, req *mcp.CallToolRequest, in GetProfileInput) (*mcp.CallToolResult, scoped.Profile, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.Profile, error) {
		return c.GetProfile(ctx, derefStr(in.Project))
	})
}
