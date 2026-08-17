package tools

// ServerInstructions orients an MCP client (and its LLM) on what
// supermemory-mcp is and how to drive its tools. It is surfaced in the
// initialize response's `instructions` field. Keep it <= 2048 bytes: Claude
// Code (and some other clients) truncate server instructions at 2KB.
// instructions_test.go guards this bound.
const ServerInstructions = `supermemory-mcp is a persistent memory layer shared by your team's agents, isolated per user. Reach for it proactively: search when a task could benefit from past context ("what do we know about X", user preferences, prior decisions), and store durable facts as you learn them (preferences, project conventions, decisions with their why) without being asked. Do not store secrets or throwaway detail.

Scoping: every tool takes an optional "project". Omit it for your default space; pass a short name (letters/digits/_/-, no ':') to keep per-project memory, e.g. the repo name. Data is auto-scoped to YOUR identity — you cannot see or touch other users' spaces, and tags in responses are already display-form. Team-shared projects exist as configured aliases (e.g. "platform-shared"); they may be read-only for you — a write can fail with "read-only access" while reads still work.

Memories vs documents: supermemory_add_memories stores small entity-centric facts ("Sondre prefers table-driven tests"; isStatic=true for permanent traits). supermemory_add_document ingests larger content (plaintext or a URL) and extracts memories from it.

Writes are ASYNCHRONOUS: adds return immediately (documents with status "queued") but become searchable only after processing reaches "done" — poll supermemory_get_document for status; do not expect an immediate search hit after an add.

Reading: supermemory_search (semantic, per project) is the default; supermemory_get_profile gives a synthesized static/dynamic overview; supermemory_list_memories / supermemory_list_documents enumerate. Memory/document IDs come from list/search results and feed supermemory_update_memory, supermemory_delete_memory, supermemory_get_document, supermemory_delete_document (both deletes are destructive).`
