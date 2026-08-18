package tools

import (
	"context"
	"supermemory-mcp/internal/scoped"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerDocumentTools(s *mcp.Server, d Deps) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_add_document",
		Title:       "Add a document",
		Description: "Ingest a document (plaintext or a URL to a website/PDF/image/video) into a project; memories are extracted from it automatically. For small standalone facts prefer supermemory_add_memories. Route by audience — personal material to the default bucket (omit project), repository material to repo_<repository-name>, team material only to a shared bucket from supermemory_list_projects. Ingestion is asynchronous: the tool returns id and status 'queued'; extracted memories become searchable once processing reaches 'done' (poll supermemory_get_document).",
	}, d.addDocument)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_list_documents",
		Title:       "List documents",
		Description: "List the documents visible to the caller in one project, paginated: IDs, titles, summaries, and ingestion status, but not full content — fetch one with supermemory_get_document. Pages can be shorter than the limit. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.listDocuments)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_get_document",
		Title:       "Get a document",
		Description: "Get one document by ID, including its content, ingestion status, and the memories extracted from it. Also the way to poll ingestion progress after supermemory_add_document. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.getDocument)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_delete_document",
		Title:       "Delete a document",
		Description: "Delete a document by ID. Destructive: the document and its extracted memories are removed.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true)},
	}, d.deleteDocument)
}

func (d Deps) addDocument(ctx context.Context, req *mcp.CallToolRequest, in AddDocumentInput) (*mcp.CallToolResult, scoped.AddDocumentResult, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.AddDocumentResult, error) {
		return c.AddDocument(ctx, derefStr(in.Project), scoped.NewDocument{
			Content:  in.Content,
			CustomID: derefStr(in.CustomID),
		})
	})
}

func (d Deps) listDocuments(ctx context.Context, req *mcp.CallToolRequest, in ListDocumentsInput) (*mcp.CallToolResult, scoped.DocumentList, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.DocumentList, error) {
		return c.ListDocuments(ctx, derefStr(in.Project), in.Page, in.Limit)
	})
}

func (d Deps) getDocument(ctx context.Context, req *mcp.CallToolRequest, in GetDocumentInput) (*mcp.CallToolResult, scoped.Document, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.Document, error) {
		return c.GetDocument(ctx, in.ID)
	})
}

func (d Deps) deleteDocument(ctx context.Context, req *mcp.CallToolRequest, in DeleteDocumentInput) (*mcp.CallToolResult, scoped.DeleteDocumentResult, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.DeleteDocumentResult, error) {
		return c.DeleteDocument(ctx, in.ID)
	})
}
