# Divergences from the design doc

Deliberate departures from the design of record,
[supermemory-tag-enforcement-design.md](supermemory-tag-enforcement-design.md),
decided during implementation. Referenced from the
[README](../README.md)'s intro and its
[Deferred](../README.md#deferred-seams-left-in-place) section.

## Decided divergences

- **By-ID ownership failure returns "not found", not 403** (§9.5 wording):
  a 403 would be an existence oracle for other tenants' document IDs. The true
  reason is preserved in the audit log (`operation=get_document/delete_document`).
- **`x-sm-project` header support (§3.2) is dropped, not deferred**: upstream
  removed it in their MCP revamp; tool arguments are the input surface.
- **A shared-alias match is authoritative**: a permission failure on a shared
  alias errors (read → "not readable", write → "read-only access") instead of
  falling through to a personal tag that would silently shadow the alias.
- `SHARED_TAGS` is JSON-in-env rather than the doc's YAML sketch (stdlib-only,
  drops into a ConfigMap value); promote to `SHARED_TAGS_FILE` if it grows.
- **Pass-through exists as a mode**, against the doc's §3.1 anti-goal. It is
  opt-in (`SCOPE_MODE=passthrough`), never reachable from an enforced scope,
  and config refuses to pair it with anything that would look like enforcement.
  See the dated amendment in the design doc.

## Passthrough-mode divergences

`SCOPE_MODE=passthrough` keeps the same twelve tools and the same `project`
vocabulary, but:

- The project is still **validated** (1–100 chars of `[a-zA-Z0-9:._-]`, matching
  upstream's own containerTag limit) — permissive, not unchecked. `:` and `.`
  are allowed because passthrough addresses pre-existing upstream tags,
  including `user:<id>:<project>` ones this gateway wrote in enforced mode.
- An empty project always maps to `"default"`, never to a tag-less query over
  all data: several upstream operations require a non-empty `containerTag`, and
  a silent all-data search is not what "no project" should mean.
- Memory listing still sends a single-element `containerTags`, and
  `update`/`delete` are still by-ID only. Multi-tag listing and a genuinely
  tag-less search are documented gaps, not built.
- Document listings include untagged and other callers' documents, and forward
  upstream's `total`. There is no filtering to make ragged pages out of.
