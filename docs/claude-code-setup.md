# Claude Code memory via supermemory-mcp

How a developer connects Claude Code to a deployed supermemory-mcp gateway and
gets persistent memory out of it. There is no plugin to install, no token to
copy, and no hook runtime: Claude Code authenticates itself with its built-in
MCP OAuth support, and the gateway's own server instructions drive the memory
behavior.

> Status: the gateway's `AUTH_MODE=sso` path is implemented and verified against
> a local test issuer, but **no identity-provider app registration exists yet**,
> so nothing below has been run against a real deployment. The client IDs and
> hostnames are placeholders until ops completes the registration (see the
> deployment example in the README).

## Connect

```sh
claude mcp add --transport http \
  --client-id <client-id> --callback-port 9473 \
  supermemory https://supermemory-mcp.<host>/mcp
```

Then `/mcp` → **Authenticate**. A browser window opens once; Claude Code
refreshes the token by itself from then on. The `--client-id` and
`--callback-port` are the shared public client registration's values, not
per-user secrets — the callback port is fixed by that registration's redirect
URI, so it cannot be changed locally. They are the same values the existing
`driftlock-mcp` server is already connected with, which is
also the host-naming precedent to follow.

Discovery does the rest: the gateway answers an unauthenticated request with
`WWW-Authenticate: Bearer resource_metadata=...`, Claude Code reads
`/.well-known/oauth-protected-resource`, finds the authorization server, and
runs the login there.

### Alternative: a project `.mcp.json`

For a repository whose whole team should get memory, check the connection in:

```json
{
  "mcpServers": {
    "supermemory": {
      "type": "http",
      "url": "https://supermemory-mcp.<host>/mcp",
      "oauth": {
        "clientId": "<client-id>",
        "callbackPort": 9473
      }
    }
  }
}
```

This has to be a **project** `.mcp.json` (or the `claude mcp add` one-liner) and
cannot ship inside a Claude Code plugin: marketplace sync currently strips the
`oauth` block from a plugin-bundled `.mcp.json`
([anthropics/claude-ai-mcp#359](https://github.com/anthropics/claude-ai-mcp/issues/359)),
which leaves the client unable to authenticate. If that is fixed, the same
config can move into a plugin unchanged.

## Auto-approve the read-only tools

Recall is only useful if it does not interrupt. Add the six read-only tools to
`permissions.allow` in `~/.claude/settings.json` (all repos) or a project
`.claude/settings.json`:

```json
{
  "permissions": {
    "allow": [
      "mcp__supermemory__supermemory_search",
      "mcp__supermemory__supermemory_get_profile",
      "mcp__supermemory__supermemory_list_memories",
      "mcp__supermemory__supermemory_list_documents",
      "mcp__supermemory__supermemory_get_document",
      "mcp__supermemory__supermemory_list_projects"
    ]
  }
}
```

Writes and deletes — `supermemory_add_memories`, `supermemory_add_document`,
`supermemory_update_memory`, `supermemory_delete_memory`,
`supermemory_delete_document` — are deliberately left out. They still prompt.

If you named the server something other than `supermemory` when adding it, the
tool prefix changes to match (`mcp__<name>__supermemory_search`).

## How the memory behavior actually works

The gateway returns MCP server instructions in its `initialize` response, and
those instructions sit in the model's context for the whole session. They tell
it to fetch context with `supermemory_get_profile` when a session begins
substantive work, to search before asking you something you may already have
said, and to save durable facts — preferences, conventions, decisions and their
why — as they surface. Scoping is server-side: personal facts go to your default
space, repository facts to `repo_<repository-name>`, team knowledge only to a
shared bucket that `supermemory_list_projects` actually lists.

This is model-driven, not deterministic. A session can skip it, which a
transcript-capture hook would not. That trade is deliberate — it buys an
authless client with no scripts and nothing to keep updated — and the escalation
path if it proves unreliable in practice is, in order: a static SessionStart
nudge hook that reminds the model to fetch the profile, then a properly
authenticated hook binary that does the fetch itself.

Under `SCOPE_MODE=enforced` your memories are namespaced by your verified
identity (`user:<id>:<project>`) and no other user can read or write them.

## Deliberately not built

The hosted supermemory plugin this design started from carried a 461-line
container-tag derivation, an OAuth browser flow with its own credential file,
HMAC request signing, a legacy 15-tag fan-out, a Stop-hook transcript capture
with tracker diffing, a self-update check, and a suite of skills and scripts.
None of that is here:

- **No hook runtime of any kind** — no Node, no binary, no scripts. Server-side
  scoping and server instructions replace them.
- **No OAuth-flow scripts or credential files** — Claude Code's built-in MCP
  OAuth does the flow and the refresh.
- **No HMAC headers, no legacy tag fan-out, no self-update check.**
- **No Stop-hook transcript capture.** Distillation quality on the self-hosted
  server is unproven, and explicit model-written memories are probably better
  input than a raw transcript. Revisit if recall turns out to be missing things
  in practice.
- **No micro-plugin.** With the `oauth` block stripped from plugin-bundled MCP
  config, a plugin's only remaining content would be one auto-approve hook,
  which the six-line `permissions.allow` snippet above already provides.
