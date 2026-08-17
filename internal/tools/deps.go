// Package tools registers the supermemory-mcp tools on an MCP server. Each
// tool builds the caller's scope from the verified TokenInfo, drives exactly
// one scoped.Client operation (the tag-enforcement boundary — this package
// never sees the generated client), maps errors to self-correcting prose for
// the LLM, and returns the scoped DTO as typed structured output.
package tools

import (
	"supermemory-mcp/internal/scope"
	"supermemory-mcp/internal/scoped"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Deps are the collaborators the tools need: the scoped-client factory and
// the shared-tag allowlist used to build each caller's scope.
type Deps struct {
	Upstream *scoped.Factory
	Shared   []scope.SharedTag
}

// Register wires all supermemory tools onto s.
func Register(s *mcp.Server, d Deps) {
	if d.Upstream == nil {
		return
	}
	registerMemoryTools(s, d)
	registerDocumentTools(s, d)
}
