---
description: Survey this repository and save one idempotent index document to its memory bucket
allowed-tools: Read, Glob, Grep, Bash(git log:*), Bash(git ls-files:*), mcp__supermemory__supermemory_add_document, mcp__supermemory__supermemory_get_document
---

Survey this repository and file **one** index document in its memory bucket, so
future sessions get real material back from `supermemory_get_profile` and
`supermemory_search` before any turns have accumulated. Re-running this command
replaces the document; it never creates a second one.

## Bucket and id — get these right first

- **`project`** is `repo_` + the last path element of the current working
  directory, sanitized: every run of characters outside `[a-zA-Z0-9_-]`
  collapses to a single `-`, leading and trailing `-` are trimmed, case is
  preserved. So `next.js-app` → `repo_next-js-app`, `supermemory-mcp` →
  `repo_supermemory-mcp`. This is the same derivation the gateway applies to
  the Stop hook's automatic captures, which is the point — the index lands in
  the bucket those captures already fill.
- **`customId`** is `repo-index-` + that same sanitized name (without the
  `repo_` prefix), e.g. `repo-index-supermemory-mcp`. The repo-name suffix is
  **mandatory**: the gateway passes customId verbatim upstream, unscoped, so a
  bare `repo-index` would collide across repositories. The customId is what
  makes a re-run an upsert instead of a duplicate.
- If the session was started in a **subdirectory** of the repository, the
  automatic captures are filed under the subdirectory's basename, not the
  repo's. Tell the user to re-run from the repository root rather than
  guessing which bucket they meant.

## Read CLAUDE.md first — as input, not as content

Read `CLAUDE.md` and `AGENTS.md` if they exist. They are injected into every
session already, so the index must **not** restate them. Record what they
*don't* cover: the architecture map, where important logic actually lives,
conventions visible only in the code and git history. Mention in one line that
CLAUDE.md exists and what ground it claims, so a future session knows the two
documents divide the work.

## Survey

Budget roughly 20–40 tool calls. Skip dependency and build output directories
(`node_modules`, `vendor`, `target`, `bin`, `obj`, `build`, `dist`,
`__pycache__`, `.gradle`, `deps`), generated files, and lock files —
`git ls-files` sidesteps most of this for free.

**Detect the ecosystem** — glob for manifests at the root and one level deep:
`go.mod`, `package.json`, `Cargo.toml`, `pyproject.toml`/`setup.py`/
`requirements.txt`, `*.sln`/`*.csproj`, `pom.xml`/`build.gradle*`, `Gemfile`,
`composer.json`, `Package.swift`, `mix.exs`. A repo may be several at once
(JS frontend, Go backend). Let what you find steer the rest.

**Overview** — README, the manifests, CI config (`.github/workflows/` etc.),
Docker files. Gather: what the project is for, the stack, and the actual
build/test/run commands.

**Architecture** — `git ls-files` for the layout, then the entry points and
the module map: which packages/directories own which responsibility, and how
data flows between them.

**Conventions** — naming, error handling, test style, file organization; then
`git log --oneline -20` for the conventions the history enforces (commit
message shape, how changes are scoped).

**Key files** — where auth, persistence, configuration, and shared utilities
live. Paths, not prose: a future session should be able to jump straight there.

## The document

Compile the findings into exactly this shape:

```
# Repo index: <name>

## Purpose & stack
## Build, test, run
## Architecture
## Conventions
## Key files
## Gotchas

Indexed <date> at commit <short-sha>.
```

The trailing line matters: it makes staleness visible wherever the document
surfaces. Save it as a **document** (`supermemory_add_document`), not as
discrete memories — upstream ingestion extracts memories from it, the profile
aggregates those, and search still hits the raw chunks for long-tail detail.
Discrete `add_memories` would pile up duplicates on every re-run with nothing
to reconcile them.

## Save and verify

One `supermemory_add_document` call with `content`, `customId`, and `project`
as derived above. Then `supermemory_get_document` with the returned id, and
report: the document id, the customId, the bucket it landed in, the ingestion
status, and that re-running this command will replace it in place.
