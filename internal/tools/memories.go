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
		Description: "Semantic search over the caller's stored memories in one project. Returns matching memories with similarity scores. Freshly added memories/documents are searchable only after asynchronous processing finishes. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.search)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_add_memories",
		Title:       "Add memories",
		Description: "Store one or more memories in a project. Processing is asynchronous: entries are returned immediately but become searchable only once ingestion completes.",
	}, d.addMemories)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_list_memories",
		Title:       "List memories",
		Description: "List the caller's memories in one project, paginated. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.listMemories)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_update_memory",
		Title:       "Update a memory",
		Description: "Replace a memory's content by ID, creating a new version (the history is kept). Repeating the call with the same content is safe.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
	}, d.updateMemory)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_delete_memory",
		Title:       "Forget a memory",
		Description: "Forget (delete) a memory by ID. Destructive: the memory stops appearing in search and profile results.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
	}, d.deleteMemory)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_get_profile",
		Title:       "Get the memory profile",
		Description: "Get the synthesized profile for one project: static long-term traits, dynamic recent context, and any configured buckets. Read-only.",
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
