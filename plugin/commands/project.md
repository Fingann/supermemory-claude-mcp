---
description: Switch this session's default memory bucket — pick from your projects or name one
argument-hint: [name]
allowed-tools: Bash(git rev-parse:*), Read, mcp__supermemory__supermemory_list_projects, mcp__supermemory__supermemory_get_profile
---

Point this session's memory reads and curated writes at a different bucket —
typically a shared team bucket instead of the repo's own.

## Step 1: choose the bucket

**With `$ARGUMENTS`:** validate the name against `^[a-zA-Z0-9_-]{1,60}$` (the
gateway's charset; reject anything else with one line naming the rule) and use
it directly.

**Without arguments:** call `supermemory_list_projects`. Derive this
repository's default bucket — `repo_` + the git root's basename
(`git rev-parse --show-toplevel`), sanitized: runs of characters outside
`[a-zA-Z0-9_-]` collapse to a single `-`, leading/trailing `-` trimmed — and
prepend it to the choices if the list lacks it (the gateway only lists buckets
that have been written to). Present a picker with AskUserQuestion: for each
bucket show its name, kind, access, memory/document counts, and last activity,
so the user can tell an active team bucket from a stale one.

## Step 2: load and digest

Call `supermemory_get_profile` with the chosen bucket as `project` and report a
short digest of what lives there. Empty is fine — a bucket being adopted for
the first time — say so and continue.

## Step 3: declare the switch

State plainly: for the rest of this session, recall searches, profile reads,
and curated writes (`add_memories`, `add_document`) default to this bucket —
pass it as those tools' `project` parameter. Automatic turn captures are the
one thing that does not follow: they still land in `repo_<cwd-basename>`,
derived server-side from the working directory. Then actually honor that
default for the rest of the session.

## Step 4: offer to persist

Ask whether the choice should outlive the session. If yes:

- **This repository's default** — write or update the `bucket:` key in
  `.claude/supermemory.yaml` at the repository root (create the file if
  absent, preserve any other keys). Sessions in this repo — every teammate's,
  if the file is checked in — will read and write this bucket by default.
- **Available everywhere** — add the bucket to `team_buckets:` in
  `~/.claude/supermemory.yaml` instead (a `- name:` entry, with a one-line
  `description:`), so every session on this machine knows it exists without
  defaulting to it.

Write and Edit are deliberately not pre-approved here: the permission prompt on
the file write is the confirmation for a durable change. If the user declines,
the switch simply lasts until the session ends.

Example of the file being written:

```yaml
# Default bucket for sessions in this repository.
# Used for profile loads, recall searches, and curated memory/document writes.
# Automatic turn captures are NOT affected (they derive from cwd server-side).
bucket: repo_shared-infra
```
