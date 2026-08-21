# Claude Code memory via supermemory-mcp

How a developer connects Claude Code to a deployed supermemory-mcp gateway and
gets persistent memory out of it. There is no token to copy and no hook runtime —
no Node, no binary, no scripts. Claude Code authenticates itself with its
built-in MCP OAuth support, the gateway's server instructions drive what the
model does on its own, and an optional plugin of static files (`plugin/`) makes
the saving half happen whether the model cooperates or not.

> Status: the gateway's `AUTH_MODE=sso` path is implemented and verified against
> a local test issuer, and the Entra app registration exists (values below are
> the live ones — see [deploy-entra.md](deploy-entra.md) for the record).
> Pending: tenant-wide admin consent on `mcp-client` and the gateway's actual
> deployment at `mcp.supermemory.sharedsvc.gdo.priv`.

## Connect

```sh
claude mcp add --transport http \
  --client-id 5de62453-6380-4441-b8a8-82e79c81870a --callback-port 9473 \
  supermemory https://mcp.supermemory.sharedsvc.gdo.priv/mcp
```

Then `/mcp` → **Authenticate**. A browser window opens once; Claude Code
refreshes the token by itself from then on. The `--client-id` and
`--callback-port` come from the shared public client registration and are not
per-user secrets — the callback port is fixed by that registration's redirect
URI, so it cannot be changed locally. They are the same values the existing
`driftlock-mcp` and `fauna-mcp` connections use: one shared public client
serves every MCP server in the tenant.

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
      "url": "https://mcp.supermemory.sharedsvc.gdo.priv/mcp",
      "oauth": {
        "clientId": "5de62453-6380-4441-b8a8-82e79c81870a",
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

**The server name matters.** Name it exactly `supermemory`. Every hook in
`plugin/` addresses the tools as `mcp__supermemory__…` and pins that server name
rather than wildcarding it — a wildcard would auto-approve any same-named tool on
any server you ever configure, which is an unprompted exfiltration channel for no
real gain. Under a different name the plugin silently does nothing;
`/supermemory:status` reports exactly that.

## Install the plugin

```sh
claude plugin marketplace add <path-or-repo-url-of-supermemory-mcp>
claude plugin install supermemory
```

Or, to try it straight from a checkout without a marketplace:
`claude --plugin-dir ./plugin`.

The plugin is static files only. It wires five hooks: a SessionStart directive
telling the model to fetch your profile, a second SessionStart hook that
injects the optional `supermemory.yaml` config files (below), a
UserPromptSubmit reminder to search before answering from nothing, a PreToolUse
rule that auto-approves the read-only tools, and — the one that is genuinely
deterministic — a Stop hook that calls `supermemory_save_turn` with the turn's
final assistant message. That last one runs over Claude Code's own
authenticated MCP connection, so it needs no credential of its own, prompts for
nothing, and costs no model turn.

**It uploads the assistant's final message on every turn.** If the assistant
echoed a secret back to you, that goes too. Your prompts are not captured unless
you opt in. `plugin/README.md` has the details and the off switch.

In a repository that has no memory yet, seed its bucket with
`/supermemory:index` — it surveys the codebase and saves one idempotent index
document that profile and search can return from the first session onward. The
bucket is derived from the git root, so it works from a subdirectory too.

### Per-repo bucket config: `.claude/supermemory.yaml`

By default a session's memory lives in `repo_<name>`, derived from the
repository. An optional `supermemory.yaml` overrides that default and names the
shared buckets a session should know about. Two scopes, injected at session
start by the plugin:

- `~/.claude/supermemory.yaml` — **user scope**: your standing `team_buckets`,
  known to every session on this machine.
- `<repo>/.claude/supermemory.yaml` — **repo scope**: this repository's default
  `bucket`. Repo wins for `bucket`; `team_buckets` lists merge.

```yaml
# Default bucket for sessions (repo scope usually sets this).
# Used for profile loads, recall searches, and curated memory/document writes.
# Automatic turn captures are NOT affected (they derive from cwd server-side).
bucket: repo_shared-infra

# Buckets worth knowing about, so the agent can offer them when saving or
# fetching team knowledge mid-session (user scope usually sets these).
team_buckets:
  - name: geodata-platform
    description: Cross-team platform conventions and decisions
```

**Team setup:** under `SCOPE_MODE=enforced` a genuinely shared bucket exists
only if the gateway's deploy-time `SHARED_TAGS` allowlist declares it, with
read/write access per member — a name that isn't on that list resolves into
each writer's own namespace, so teammates would silently write to private
buckets that happen to share a name. Once the alias exists, check a repo-scope
file with `bucket: <alias>` into the repository, and every teammate's sessions
in that repo read from and write curated memories to the shared bucket by
default. The file only selects a bucket; access is granted server-side.

The one thing the config cannot redirect is the automatic per-turn capture: the
Stop hook's `save_turn` derives its bucket from the working directory
server-side and takes no project override, so auto captures always land in
`repo_<cwd-basename>`. Curated writes, profile loads, and recall follow the
config; `plugin/README.md` covers the mechanics.

Mid-session, `/supermemory:load <bucket>` pulls a named bucket's contents into
context, and `/supermemory:project` switches the session's default (with an
offer to persist it into the file).

## Auto-approve the read-only tools without the plugin

If you would rather not install the plugin, the auto-approve half is six lines of
config. Recall is only useful if it does not interrupt — add the read-only tools
to `permissions.allow` in `~/.claude/settings.json` (all repos) or a project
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
`supermemory_save_turn` is absent for a different reason: nothing calls it here.
It is only ever invoked by the plugin's Stop hook, and a hook's own tool call does
not go through the permission system at all.

This snippet works under any server name — the tool prefix just follows it
(`mcp__<name>__supermemory_search`). The plugin does not: its hooks pin
`supermemory`.

## How the memory behavior actually works

The gateway returns MCP server instructions in its `initialize` response, and
those instructions sit in the model's context for the whole session. They tell
it to fetch context with `supermemory_get_profile` when a session begins
substantive work, to search before asking you something you may already have
said, and to save durable facts — preferences, conventions, decisions and their
why — as they surface. Scoping is server-side: personal facts go to your default
space, repository facts to `repo_<repository-name>`, team knowledge only to a
shared bucket that `supermemory_list_projects` actually lists.

That part is model-driven, not deterministic: a session can skip all of it. The
plugin closes half the gap and cannot close the other half.

**Saving is enforced.** The Stop hook calls `supermemory_save_turn` after every
turn regardless of what the model decided, and the gateway derives the project
from the working directory, drops turns too short to hold a fact, and files the
rest for memory extraction.

**Fetching is not, and cannot be with hooks alone.** Two measured limits, not
guesses: an `mcp_tool` hook's *result is not injected into the model's context*
(the documentation reads as though it were), and on `SessionStart` the hook fires
*before the MCP servers have connected*, so the call never happens at all. A hook
can therefore write to memory without the model's involvement, but it cannot hand
the model what it read. Injection stays a static directive — the plugin's
SessionStart text plus the server instructions — that the model has to act on.

When a session ignores the directive, `/supermemory:load` loads the profile on
demand — a typed command the model acts on, unlike a paragraph it may skim. The
remaining escalation path beyond that, if recall still misses things, is an
authenticated hook that fetches the profile itself and prints it to stdout,
where a command hook's output *is* injected. That needs a credential in the
hook process, which is exactly what this design avoids, so it is not built.

Under `SCOPE_MODE=enforced` your memories are namespaced by your verified
identity (`user:<id>:<project>`) and no other user can read or write them.

## Deliberately not built

The hosted supermemory plugin this design started from carried a 461-line
container-tag derivation, an OAuth browser flow with its own credential file,
HMAC request signing, a legacy 15-tag fan-out, a Stop-hook transcript capture
with tracker diffing, a self-update check, and a suite of skills and scripts.
None of that is here:

- **No hook runtime** — no Node, no binary, no script files, no `jq`. The
  plugin is static files; the only executables in hooks are `cat` and one
  `git rev-parse` (to find the repo's config file from a subdirectory).
  Everything that needs a decision (which project, whether the turn is worth
  keeping) happens gateway-side in Go, where it is testable.
- **No OAuth-flow scripts or credential files** — Claude Code's built-in MCP
  OAuth does the flow and the refresh, and the `mcp_tool` hook rides that same
  connection instead of holding a token of its own.
- **No HMAC headers, no legacy tag fan-out, no self-update check.**
- **No raw transcript upload.** Per-turn capture covers the same ground. Sending a
  whole transcript would need the gateway to proxy upstream's
  `POST /v3/documents/file` behind a single-use upload ticket, so the bytes could
  go disk→network without being read into the model's context first. Worth
  building only if per-turn capture proves insufficient.
- **No `SubagentStop` capture.** A subagent's last message is not the session's
  conclusion, and wiring it would multiply writes per turn.
- **No plugin-bundled MCP config.** Marketplace sync strips the `oauth` block from
  a plugin-bundled `.mcp.json`
  ([anthropics/claude-ai-mcp#359](https://github.com/anthropics/claude-ai-mcp/issues/359)),
  which leaves the client unable to authenticate, so connecting stays a
  `claude mcp add` (or project `.mcp.json`) step even with the plugin installed.
