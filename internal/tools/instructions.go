package tools

import (
	"strings"
	"supermemory-mcp/internal/scope"
)

// The instructions are assembled from paragraph constants rather than kept as
// one literal per mode: the two modes differ in exactly one paragraph, and two
// near-identical multi-paragraph strings would drift the moment either is
// edited.

// introParagraph frames what the server is and, more importantly, WHEN to use
// it: this text is the whole memory behavior an agent will exhibit on its own,
// so a habit not stated here does not happen. It names the three moments that
// matter (session start, before asking the user, as facts surface) rather than
// leaving "be proactive" to interpretation. Mode-independent.
//
// The client-side plugin (plugin/) does now capture turns automatically through
// supermemory_save_turn, but that capture is deliberately NOT mentioned here,
// for two reasons. It is per-client — a plain MCP client with no hooks gets
// none of it, and instructions that describe someone else's plugin would be
// wrong for most callers. And telling an agent its output is already being
// saved invites it to stop curating memories, trading a written fact for
// whatever upstream manages to extract from raw transcript — a strictly worse
// store. The two paths are meant to overlap: the hook catches what the agent
// fails to write down, not the reverse.
const introParagraph = `supermemory-mcp is a persistent memory layer shared by your team's agents. Use it unprompted. When a session begins substantive work, call supermemory_get_profile for context (omit project; call it again with repo_<repository-name> when working in a repo). Search before asking the user something they may already have told you. As durable facts surface — preferences, conventions, decisions and their why — save them with supermemory_add_memories. Never store secrets or throwaway detail.`

// scopingEnforced describes the per-user namespacing the LLM can rely on,
// plus the bucket taxonomy that keeps independent sessions converging on the
// same names: personal → default, repo → repo_<reponame> (prefixed so a repo
// can never collide with a team bucket), team → discovered shared aliases only.
const scopingEnforced = `Scoping: every tool takes an optional "project". Route by audience: omit it for personal facts about the user (their default space); when working in a repository, pass repo_<repository-name> (letters/digits/_/-, no ':'); store team knowledge only in a shared project listed by supermemory_list_projects — an invented name creates a private space, not a shared one. Data is auto-scoped to YOUR identity — you cannot see or touch other users' spaces, and tags in responses are already display-form. A shared project may be read-only for you: a write can fail while reads still work.`

// scopingPassthrough must not imply privacy the deployment does not provide:
// every caller addresses the same flat tag space.
//
//nolint:gosec // G101: "Passthrough" matches gosec's credential-name heuristic; this is LLM-facing prose, not a secret.
const scopingPassthrough = `Scoping: every tool takes an optional "project", which is used directly as the supermemory container tag. Omit it for the shared "default" space; pass a tag name (≤100 chars of letters, digits, ':', '.', '_', '-') to keep per-project memory — repo_<repository-name> when working in a repository; reuse a tag from supermemory_list_projects before inventing one. There is NO per-user isolation on this server: every caller reads and writes the same tags, and listings include documents stored by anyone. Treat everything here as team-visible; never promise privacy for it.`

// bodyParagraphs are the mode-independent usage notes.
const bodyParagraphs = `Memories vs documents: supermemory_add_memories stores small entity-centric facts ("Sondre prefers table-driven tests"; isStatic=true for permanent traits). supermemory_add_document ingests larger content (plaintext or a URL) and extracts memories from it.

Writes are ASYNCHRONOUS: adds return immediately (documents "queued") and become searchable only once processing reaches "done" — poll supermemory_get_document; never expect an add to be searchable right away.

Reading: supermemory_search (semantic, per project) is the default; supermemory_get_profile gives a synthesized static/dynamic overview; supermemory_list_projects shows which buckets exist; supermemory_list_memories / supermemory_list_documents enumerate. IDs from list/search feed supermemory_update_memory, supermemory_delete_memory, supermemory_get_document, supermemory_delete_document (both deletes are destructive).`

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
