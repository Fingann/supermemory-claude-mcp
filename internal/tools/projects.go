package tools

import (
	"context"
	"supermemory-mcp/internal/scoped"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerProjectTools wires the project-discovery tool: the anchor of the
// bucket taxonomy. Models converge on names they can see, so the tool exists
// to be called BEFORE a project name is chosen or invented.
func registerProjectTools(s *mcp.Server, d Deps) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "supermemory_list_projects",
		Title:       "List projects",
		Description: "List the projects (memory buckets) available to you, with per-bucket topic summaries, counts, and — for team-shared buckets — your access level and the bucket's purpose. Call this before choosing or inventing a project name: reuse an existing bucket when one fits, and only store team knowledge in a bucket listed as shared. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, d.listProjects)
}

func (d Deps) listProjects(ctx context.Context, req *mcp.CallToolRequest, _ ListProjectsInput) (*mcp.CallToolResult, scoped.ProjectList, error) {
	return do(d, req, func(c *scoped.Client) (*scoped.ProjectList, error) {
		return c.ListProjects(ctx)
	})
}
