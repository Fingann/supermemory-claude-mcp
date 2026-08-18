package tools

import (
	"strings"
	"supermemory-mcp/internal/scope"
)

// The instructions are assembled from paragraph constants rather than kept as
// one literal per mode: the two modes differ in exactly one paragraph, and two
// near-identical multi-paragraph strings would drift the moment either is
// edited.

// introParagraph frames what the server is and when to reach for it. It stays
// mode-independent: proactive use is the point in both modes.
const introParagraph = `supermemory-mcp is a persistent memory layer shared by your team's agents. Reach for it proactively: search when a task could benefit from past context ("what do we know about X", user preferences, prior decisions), and store durable facts as you learn them (preferences, project conventions, decisions with their why) without being asked. Do not store secrets or throwaway detail.`

// scopingEnforced describes the per-user namespacing the LLM can rely on,
// plus the bucket taxonomy that keeps independent sessions converging on the
// same names: personal → default, repo → repo_<reponame> (prefixed so a repo
// can never collide with a team bucket), team → discovered shared aliases only.
const scopingEnforced = `Scoping: every tool takes an optional "project". Route by audience: omit it for personal facts about the user (their default space); when working in a repository, pass repo_<repository-name>, e.g. repo_supermemory-mcp (letters/digits/_/-, no ':'); store team knowledge only in a shared project listed by supermemory_list_projects — an invented name creates a private space, not a shared one. Data is auto-scoped to YOUR identity — you cannot see or touch other users' spaces, and tags in responses are already display-form. Shared projects may be read-only for you — a write can fail with "read-only access" while reads still work.`

// scopingPassthrough must not imply privacy the deployment does not provide:
// every caller addresses the same flat tag space.
//
//nolint:gosec // G101: "Passthrough" matches gosec's credential-name heuristic; this is LLM-facing prose, not a secret.
const scopingPassthrough = `Scoping: every tool takes an optional "project", which is used directly as the supermemory container tag. Omit it for the shared "default" space; pass a tag name (up to 100 characters of letters, digits, ':', '.', '_' or '-') to keep per-project memory — repo_<repository-name> when working in a repository (the prefix keeps repos from colliding with team buckets); reuse a tag from supermemory_list_projects before inventing one. There is NO per-user isolation on this server: every caller reads and writes the same tags, and listings include documents stored by anyone. Treat everything here as visible to the whole team and never promise privacy for it.`

// bodyParagraphs are the mode-independent usage notes.
const bodyParagraphs = `Memories vs documents: supermemory_add_memories stores small entity-centric facts ("Sondre prefers table-driven tests"; isStatic=true for permanent traits). supermemory_add_document ingests larger content (plaintext or a URL) and extracts memories from it.

Writes are ASYNCHRONOUS: adds return immediately (documents with status "queued") but become searchable only after processing reaches "done" — poll supermemory_get_document for status; do not expect an immediate search hit after an add.

Reading: supermemory_search (semantic, per project) is the default; supermemory_get_profile gives a synthesized static/dynamic overview; supermemory_list_projects shows which buckets exist; supermemory_list_memories / supermemory_list_documents enumerate. Memory/document IDs come from list/search results and feed supermemory_update_memory, supermemory_delete_memory, supermemory_get_document, supermemory_delete_document (both deletes are destructive).`

// ServerInstructions orients an MCP client (and its LLM) on what
// supermemory-mcp is and how to drive its tools under the given scoping mode.
// It is surfaced in the initialize response's `instructions` field. Keep every
// variant <= 2048 bytes: Claude Code (and some other clients) truncate server
// instructions at 2KB. instructions_test.go guards this bound.
func ServerInstructions(mode scope.Mode) string {
	scoping := scopingEnforced
	if mode == scope.ModePassthrough {
		scoping = scopingPassthrough
	}
	return strings.Join([]string{introParagraph, scoping, bodyParagraphs}, "\n\n")
}
