---
description: Load the supermemory profile — personal and this repository's, or a named bucket's — into context now
argument-hint: [bucket]
allowed-tools: Bash(git rev-parse:*), Read, mcp__supermemory__supermemory_get_profile, mcp__supermemory__supermemory_list_memories
---

Load saved supermemory context into this session, now and deterministically.
This is the manual counterpart to the SessionStart directive: that directive is
advisory and a session can skip it, but the user just invoked this command, so
there is no judgement call left to make. Every call here is read-only and
pre-approved; do not ask for permission.

## With an argument: load that bucket

If `$ARGUMENTS` names a bucket, this is the mid-session "pull a team bucket
into context" path. Validate the name against `^[a-zA-Z0-9_-]{1,60}$` (the
gateway's charset — reject anything else with one line naming the rule), then:

1. `supermemory_get_profile` with `project` set to the bucket — the aggregated
   view of what it holds.
2. `supermemory_list_memories` with the same `project` — the individual
   entries, so you know what exists to fetch deeper.

Report a short digest: what kind of knowledge lives there, the themes, anything
directly relevant to the work at hand. The point is to know what the bucket can
answer later — reach for `supermemory_search` or `supermemory_get_document`
against it when the session needs the detail. Skip the personal/repo loading
below entirely.

## Without an argument

### Step 1: the personal profile

Call `supermemory_get_profile` with no project. This is the user's own
long-term context: who they are, their preferences, standing decisions.

### Step 2: the repository profile

The repository bucket, in order of precedence:

1. The `bucket` from a `<supermemory-config scope="project">` block in context.
   If no such block is in context, `Read` `.claude/supermemory.yaml` at the
   repository root — a config added mid-session won't have been injected yet.
   Use its `bucket` key if present.
2. Otherwise run `git rev-parse --show-toplevel`. If it fails, this session is
   not in a git repository — skip this step and say so in one line. Otherwise
   derive the bucket from the **repository root's** basename, sanitized the way
   the gateway sanitizes it: every run of characters outside `[a-zA-Z0-9_-]`
   collapses to a single `-`, leading and trailing `-` are trimmed, case is
   preserved. So `next.js-app` → `repo_next-js-app`.

Call `supermemory_get_profile` with that project.

Using the config (or the root) instead of the working directory is deliberate —
curated memories and the `/supermemory:index` document live there. But the Stop
hook's automatic captures are filed under the *working directory's* basename,
so whenever the loaded bucket differs from `repo_<cwd-basename>` — configured
bucket, or a session started in a subdirectory — mention in one line that this
session's captures are landing in `repo_<cwd-basename>` instead.

### Step 3: report and absorb

Report a short digest — a few bullets on who the user is, the conventions and
decisions that apply here, and any active work — not the raw profile dump. An
empty profile is a fresh store, not an error: say that plainly and move on. If
a call errors, quote the error and point at `/supermemory:status` for the full
wiring diagnosis.

Then fold what came back into how you work for the rest of the session: if the
profile says the user prefers table-driven tests, write table-driven tests. The
digest is for the user's confirmation; the behavior change is the point.
