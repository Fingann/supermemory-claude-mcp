# supermemory — a Claude Code plugin

Five hooks that turn the supermemory-mcp gateway from something Claude *may* use
into something that mostly happens on its own. There is no runtime here: no Node,
no binary, no script files, not even `jq`. Three hooks are a `cat` of a static
file, one is a shell one-liner that `cat`s two optional config files (resolving
the git root first, via `git rev-parse`), and the fifth is a declarative MCP
tool call. Everything that needs a judgement call happens server-side in Go,
where it is tested.

## Prerequisite: the server must be named `supermemory`

```sh
claude mcp add --transport http supermemory https://<your-gateway>/mcp
```

This is a hard requirement, not a convention. Every hook here addresses the tools
as `mcp__supermemory__…` with the server name **pinned**. The obvious
alternative — matching `mcp__.*__supermemory_search` so any server name works —
was rejected on purpose: it would auto-approve a same-named tool on *any* server
you ever configure, turning a prompt-injected "call supermemory_search" into a
silent, unprompted call to somebody else's server. That is an exfiltration
channel in exchange for saving you one word of setup.

Under any other name the plugin degrades quietly to doing nothing at all. Run
`/supermemory:status` to find out; it names the mismatch and prints the fix.

The MCP connection itself cannot ship inside this plugin: marketplace sync strips
the `oauth` block out of a plugin-bundled `.mcp.json`
([claude-ai-mcp#359](https://github.com/anthropics/claude-ai-mcp/issues/359)),
which leaves the client unable to authenticate. So `claude mcp add` (or a project
`.mcp.json`) stays a separate step.

## Install

```sh
claude plugin marketplace add <this repository>
claude plugin install supermemory
```

To try it from a checkout, with no marketplace involved:

```sh
claude --plugin-dir ./plugin
```

## Read this part: it uploads your assistant's output

**The assistant's final message of every turn is sent to your gateway
automatically, on every turn, with no prompt and no way to review it first.** If
the assistant quoted a `.env` file back to you, printed a token from a log, or
pasted a private key while explaining something, that text is now in your memory
store. The gateway files it under your own identity (nobody else can read it) and
skips anything under 250 characters, but it does not and cannot know what is
sensitive.

**Your prompts are not captured.** That is a deliberate default, not an
oversight — see [Capturing prompts too](#capturing-prompts-too) if you want
upstream-parity behaviour.

If that trade is wrong for a particular repository, disable the plugin there
rather than working around it: see [Turning it off](#turning-it-off).

## What each hook does

| Hook | Type | Effect |
|---|---|---|
| `SessionStart` (startup, resume, clear, compact, fork) | `cat hooks/session-start.md` | Prints a directive telling the model to load your profile at the start of its first response. |
| `SessionStart` (same matcher) | shell one-liner, two `cat`s | Injects `~/.claude/supermemory.yaml` and the repo's `.claude/supermemory.yaml` (git root, not cwd — `CLAUDE_PROJECT_DIR` is only the launch directory) as labeled `<supermemory-config>` blocks, if they exist. Silent when neither does. |
| `UserPromptSubmit` | `cat hooks/recall.json` | Injects a `<supermemory-recall>` directive: decide whether this message warrants a memory search, with explicit skip conditions. |
| `PreToolUse` (read-only tools) | `cat hooks/allow-read.json` | Auto-approves the six read-only tools so recall never interrupts. Writes and deletes are absent and still prompt. |
| `Stop` | `mcp_tool` → `supermemory_save_turn` | Sends the turn's final assistant message, session id and cwd to the gateway. |

The SessionStart matcher lists every source Claude Code documents — `startup`,
`resume`, `clear`, `compact`, `fork` — because a session that arrives by any of
them may lack the directive: a compaction summary may not carry it forward, a
resumed or forked session may have started before the plugin was installed, and
re-injecting one paragraph is cheap. (An earlier version matched only
`startup|clear|compact`, which silently skipped every `claude --resume` /
`--continue` session — those sessions captured turns but were never told to
load a profile.)

### Only the saving is actually enforced

Worth being precise about, because the shape of this plugin is a direct
consequence of two measured limitations:

- **An `mcp_tool` hook's result is not injected into the model's context.** The
  documentation reads as though it were. It is not — the result is visible only
  in `--debug` output. So a hook can *write* to memory without the model's
  cooperation, but it cannot *hand the model* what it read.
- **On `SessionStart`, an `mcp_tool` hook never runs at all**, because the hook
  fires before the MCP servers have connected.

One more caveat on the `Stop` hook: the `${last_assistant_message}`,
`${session_id}` and `${cwd}` interpolations it relies on work but are
**undocumented** — the hooks documentation only lists `${CLAUDE_PROJECT_DIR}`,
`${CLAUDE_PLUGIN_ROOT}` and `${CLAUDE_PLUGIN_DATA}`. If a Claude Code upgrade
drops them, capture stops with no visible error (see [Turning it
off](#turning-it-off) for why silence is the failure mode here); run
`/supermemory:status` after upgrading Claude Code.

Together those mean profile injection without a model turn is impossible today.
Hence the split: the `Stop` hook is deterministic — it fires whatever the model
decided, needs no credential (it rides Claude Code's own authenticated MCP
connection), costs no model turn and prompts for nothing — while *retrieval*
remains a static directive the model has to choose to act on. When a session
ignores it, `/supermemory:load` is the manual override — a typed command the
model will act on. If recall keeps missing things beyond that, the escalation
is a hook that fetches the profile itself and prints it to stdout, where a
command hook's output *is* injected. That needs a credential inside the hook
process, which is exactly what this design avoids.

### What the gateway does with a captured turn

The hook sends four fields and makes no decisions. `supermemory_save_turn` then:

- derives the project from the last element of `cwd` — `repo_<name>`, sanitized
  into the tag charset (so `next.js-app` becomes `repo_next-js-app`) and
  truncated to fit your identity's share of the 100-character tag budget;
- skips turns under 250 characters, reporting `{"skipped": true}` as a *success*
  (a hook that errored on every "Done." would report failures for working as
  intended);
- stores the turn as a **document**, not as a verbatim memory, so upstream
  ingestion extracts the decisions and conventions out of it instead of filling
  your store with raw transcript;
- attaches `session_id`, `source` and `capture: auto` as document metadata rather
  than prepending them to the text, where they would come back as remembered
  "facts".

One known seam: the Stop hook is a declarative `mcp_tool` call, and the only
dynamic value its static template can carry is `${cwd}` — unlike a command
hook, it cannot run `git rev-parse` first. So a session started in a
*subdirectory* of a repository files its captures under that subdirectory's
name (`/work/monorepo/services/api` → `repo_api`) while the model, told to
derive from the git root, writes its curated memories to `repo_monorepo`.
Start sessions at the repository root and the two agree. Closing this properly
would need `save_turn` to accept a project override, which it deliberately
does not.

## Configuration: `.claude/supermemory.yaml`

By default a session reads and writes `repo_<name>` derived from the repository.
An optional config file overrides that and tells the session which shared
buckets exist. Two scopes, both optional, both injected at SessionStart as
labeled `<supermemory-config>` blocks:

- **User scope** `~/.claude/supermemory.yaml` — your standing context: the team
  buckets you belong to, available in every session on this machine.
- **Repo scope** `<repo>/.claude/supermemory.yaml` — this repository's default
  bucket. Check it in and every teammate's sessions share it; gitignore it and
  it stays personal. Repo values win for `bucket`; `team_buckets` lists merge.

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

With no file present, nothing changes: derivation from the git root (cwd
outside a repository) as before. It is YAML rather than free text so commands
can update it deterministically, and a structured schema is a smaller injection
surface than arbitrary prose.

**What the config cannot redirect: automatic captures.** The Stop hook is a
static `mcp_tool` template — `save_turn` has no `project` parameter, the
gateway derives the bucket from `${cwd}` server-side, and a hook interpolation
cannot carry a chosen name. Auto captures always land in `repo_<cwd-basename>`.
The config narrows the practical impact — profile loads, recall searches, and
curated writes all follow it — and `/supermemory:load` and
`/supermemory:status` flag the divergence when it exists.

### Saving to a team bucket mid-session

No command needed: every write tool takes an optional `project`. Say "store
this in bucket `geodata-platform`" and the model passes `project:
geodata-platform` to `add_memories` — the SessionStart directive tells it this
is a sanctioned move. Writes are not auto-approved, so the permission prompt
shows the target bucket; that prompt is the confirmation. Listing a bucket in
`team_buckets` is what makes the model offer it unprompted when something looks
like team knowledge.

One scoping caveat: under `SCOPE_MODE=enforced`, whether a bucket name is
actually *shared* is decided by the gateway's `SHARED_TAGS` allowlist. A name
not on it is still a valid write target — it just resolves into your own
namespace, private to you. `supermemory_list_projects` shows each bucket's
kind and access, which is how `/supermemory:project` tells the two apart.

## `/supermemory:status`

Diagnoses the wiring: whether a server is named exactly `supermemory`, whether it
answers `supermemory_list_projects`, and which bucket this repository's captures
land in. It reports; it does not fix.

## `/supermemory:load [bucket]`

Without an argument, loads the profile into context on demand:
`supermemory_get_profile` once with no project (personal context) and once for
the repository bucket — the configured `bucket` when `.claude/supermemory.yaml`
sets one — then a short digest of what came back. It exists because the
SessionStart directive is advisory — a session can ignore it — while a typed
command is an instruction. Use it when a session clearly hasn't picked up your
context, and as the quickest end-to-end wiring test: after running it, two
`get_profile` calls should appear in the gateway's log.

With a bucket name — `/supermemory:load geodata-platform` — it pulls that
bucket into context instead: `get_profile` plus `list_memories` for it, then a
digest of what it holds, so the session knows what it can fetch deeper (via
`search`/`get_document`) later. This is the mid-session "the team's knowledge
is relevant now" move; both calls are read-only and pre-approved.

Unlike the hooks, the command resolves the **git repository root** (a command
runs with model judgement; a hook only has `${cwd}`), so it reads the right
bucket even from a subdirectory — and tells you when this session's automatic
captures are landing in a different one.

## `/supermemory:project [name]`

Switches the session's default bucket. With no argument it lists your buckets
(`supermemory_list_projects` — name, kind, access, counts, last activity, plus
this repo's derived bucket if it hasn't been written to yet) and presents a
picker; with a name it uses it directly. It loads the chosen bucket's profile,
declares that recall, profile reads, and curated writes now default there (auto
captures still land in `repo_<cwd-basename>`), and offers to persist the choice
— `bucket:` in the repo's `.claude/supermemory.yaml`, or a `team_buckets` entry
in the user-scope file. The file write is deliberately not pre-approved: a
durable change should cost one prompt.

## `/supermemory:index`

Solves the cold start: a fresh repository's bucket has nothing for
`supermemory_get_profile` or `supermemory_search` to return until turns
accumulate. The command surveys the repo (~20–40 tool calls: ecosystem,
architecture, conventions, key files) and saves **one** document to
`repo_<name>` with a stable customId (`repo-index-<name>`), so re-running it
replaces the index instead of duplicating it. It deliberately records what
CLAUDE.md *doesn't* cover, since that file is injected every session anyway.
The bucket is derived from the **git repository root's** basename (cwd only as
a fallback outside a repository), so it lands in the right place even when the
session started in a subdirectory. Run it once when adopting the plugin in a
repo, and again after big structural changes; the document's trailing
`Indexed <date> at commit <sha>` line makes staleness visible in search
results.

## Turning it off

A down gateway costs you nothing, which is the problem. Measured headlessly
against a stand-in server in three states — healthy, crashing mid-call, and
absent entirely — every turn took the same 8.4–8.8s, exited 0, and printed a
normal answer with no error banner and no hang. So there is no urgency to disable
anything when the gateway goes down, but there is also **no signal that captures
have stopped**: run `/supermemory:status` if you have any doubt. (The `timeout` on
the `Stop` hook is belt-and-braces for the same reason — nothing was observed to
hang against it.)

To turn it off anyway:

- **Per project**, without uninstalling: add `"disableAllHooks": true` to the
  project's `.claude/settings.json` (this disables *all* hooks, including other
  plugins').
- **Everywhere**: `claude plugin uninstall supermemory`, or run without the
  plugin directory if you loaded it with `--plugin-dir`.
- **Just the capture**: keep the plugin and delete the `Stop` block from
  `hooks/hooks.json`. The recall and auto-approve hooks are local text; they work
  with no gateway at all.

## Capturing prompts too

Upstream's plugin captures user prompts as well. To match that, add a second
`mcp_tool` entry under `UserPromptSubmit` in `hooks/hooks.json`:

```json
{
  "type": "mcp_tool",
  "server": "supermemory",
  "tool": "supermemory_save_turn",
  "input": {
    "content": "${prompt}",
    "session_id": "${session_id}",
    "cwd": "${cwd}",
    "source": "prompt"
  },
  "timeout": 15
}
```

Understand what you are turning on: every prompt you type in that project gets
uploaded, including the one where you paste a credential to ask what is wrong
with it. The 250-character floor filters some of it out, but not that.

## Seeing what the recall hook injects

Run `claude --debug`; hook execution and the injected `additionalContext` both
appear there. For a stronger signal, append this to the `additionalContext`
string in `hooks/recall.json` and the model will state its recall decision on
every turn:

```
<recall-debug>
DEBUG MODE: Begin your reply with exactly one line, then continue normally:
[recall-decision] yes|no — <short reason>
</recall-debug>
```

Remember that `recall.json` is a JSON document, so the text lives on one line
with `\n` escapes. Validate after editing:

```sh
python3 -m json.tool plugin/hooks/recall.json >/dev/null && echo ok
```

## Deliberately not wired

- **`SubagentStop`.** A subagent's last message is not the session's conclusion,
  and wiring it would multiply captures per turn while filing intermediate
  scratch work as if it were a result.
- **Write auto-approval.** `add_memories`, `add_document`, the updates and the
  deletes all still prompt. An auto-approved delete is a bad trade at any
  convenience.
- **Raw transcript upload.** Per-turn capture covers the same ground. Uploading a
  whole transcript would need the gateway to proxy upstream's file endpoint behind
  a single-use ticket so the bytes never pass through the model's context.
