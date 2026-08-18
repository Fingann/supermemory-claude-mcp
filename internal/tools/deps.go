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

// Deps are the collaborators the tools need: the scoped-client factory, the
// shared-tag allowlist used to build each caller's scope, and the scoping mode
// that decides which kind of scope gets built.
type Deps struct {
	Upstream *scoped.Factory
	Shared   []scope.SharedTag
	// Mode selects tag enforcement. The zero value enforces: passthrough is
	// only ever entered by an explicit scope.ModePassthrough, never by a field
	// someone forgot to set.
	Mode scope.Mode
}

// Register wires all supermemory tools onto s.
func Register(s *mcp.Server, d Deps) {
	if d.Upstream == nil {
		return
	}
	registerMemoryTools(s, d)
	registerDocumentTools(s, d)
	registerProjectTools(s, d)
	registerTurnTools(s, d)
}
