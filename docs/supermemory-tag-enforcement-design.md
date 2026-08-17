# Design: Authorization-Derived Container Tag Enforcement for Self-Hosted Supermemory

**Status:** Draft
**Scope:** Tag namespacing, enforcement, and response filtering in the gateway sitting in front of `supermemory-server`. MCP transport and authentication architecture are explicitly out of scope (decided separately, implemented in Go).

---

## 1. Background and problem

The free self-hosted `supermemory-server` binary is single-tenant: one API key, no user
accounts, no server-side access control between container tags. Anyone holding the key
can read and write any tag. To share one instance across a team, isolation must be
enforced by a gateway that sits between clients and the Supermemory API.

Relevant Supermemory semantics (established earlier, drives the design):

- `containerTag` is a single opaque string per request (`^[a-zA-Z0-9_:-]+$`, ≤100
  chars). The plural `containerTags` array is deprecated; on `/v4` only the singular
  is accepted.
- Each distinct tag string is hashed into its own dedicated vector namespace.
  Isolation between two different tag strings is strict — there is no shared index.
- Tags are exact-match. `user:alice:repo_a` and `user:alice` are two unrelated
  namespaces. There is no prefix or wildcard querying in the Supermemory API itself.
- Tags are opaque to Supermemory: hierarchy encoded with `:` is our convention only.

## 2. Design principle

**Every tag that reaches Supermemory is prefixed with the authenticated user's
identity. The prefix is derived exclusively from the verified auth context and can
never be influenced by anything the client sends.**

The client supplies a tag as normal (tool argument or header). The gateway prepends
the user scope before the request goes upstream. Users keep the familiar per-project
tag ergonomics (`repo_a`, `projecta`) while being physically unable to address another
user's namespace, because the final tag string — and therefore the vector namespace —
always embeds their own identity.

Worst-case prompt injection: the model is tricked into using the wrong *suffix*
(`user:sondre:wrong-project` instead of `user:sondre:repo_a`). Data lands in the wrong
sub-namespace of the same user. Cross-user access is impossible by construction.

## 3. Tag scheme

```
Final tag  = "user:" + <user-id> + ":" + <supplied-tag>
Shared tag = taken verbatim from the shared allowlist (section 7)
```

Examples:

| Authenticated user | Client-supplied tag | Final tag sent upstream    |
|--------------------|---------------------|----------------------------|
| `sondre`           | `repo_a`            | `user:sondre:repo_a`       |
| `sondre`           | *(none)*            | `user:sondre:default`      |
| `alice`            | `repo_a`            | `user:alice:repo_a`        |
| `sondre`           | `platform-shared`   | `platform:shared` (via allowlist mapping) |

### 3.1 Rules

1. **User ID sanitization (at auth time, once):** the identity used in the prefix is
   taken from the verified token (`sub` claim or token-map lookup), normalized to
   `[a-z0-9_-]`, with `:` forbidden. Prefer stable IdP IDs over display names.
2. **Supplied-tag validation (per request):** must match `^[a-zA-Z0-9_-]{1,60}$`.
   `:` is forbidden in the supplied part — this keeps the namespace structure
   unambiguous and prevents anything resembling prefix smuggling. Empty maps to
   `default`. Reject (400) on validation failure; never pass through unvalidated.
3. **Length budget:** final tag must be ≤100 chars. `user:` (5) + user id (≤32) +
   `:` (1) leaves ≥60 for the supplied part; the regex cap enforces this.
4. **Delimiter collision:** because `:` is banned in both the sanitized user ID and
   the supplied tag, `user:a:b-c` can only ever parse one way. Do not relax this.
5. **No pass-through mode:** there is no code path where a client-provided string is
   used as the final tag without either prefixing or allowlist matching.

### 3.2 Header support

The gateway accepts a scoping header (mirroring the hosted MCP's `x-sm-project`
pattern), e.g. `x-sm-project: repo_a`. The header value is treated exactly like a
supplied tag: validated by the same regex, then prefixed. Precedence rule: if both a
header and a per-request tag are present and differ, reject with 400 rather than
silently choosing — ambiguity here is a bug in the client config and should surface.

## 4. Client generation with oapi-codegen

The upstream client is generated from Supermemory's OpenAPI spec (served by the local
binary at `/v4/openapi`; verify the exact path against the running version).

Approach:

1. Fetch and vendor the spec into the repo (`api/supermemory-openapi.json`), pin it,
   and regenerate on server upgrades. Diffing the vendored spec across upgrades doubles
   as a change-detection mechanism for the fast-moving local server.
2. Generate with `oapi-codegen` (`client` + `types`), e.g.:

   ```yaml
   # oapi-codegen.yaml
   package: smclient
   generate:
     client: true
     models: true
   output: internal/smclient/client.gen.go
   ```

3. **Do not expose the generated client to the rest of the codebase.** Wrap it in a
   `ScopedClient` that owns the enforced scope and is the only type handlers may use:

   ```go
   type ScopedClient struct {
       inner  *smclient.ClientWithResponses // generated; unexported
       scope  Scope                          // user id + allowed shared tags, from auth
   }

   func (c *ScopedClient) Search(ctx context.Context, q string, supplied string) (...) {
       tag, err := c.scope.Resolve(supplied) // prefix or allowlist; error on invalid
       if err != nil { return nil, err }
       return c.inner.PostV4SearchWithResponse(ctx, smclient.V4SearchJSONRequestBody{
           Q:            q,
           ContainerTag: &tag,
       })
   }
   ```

   The tag lives in the JSON request body, so injection happens at the wrapper level
   where the typed request body is constructed — not via `RequestEditorFn`, which
   edits `http.Request` and would require fragile body rewriting. Reserve
   `RequestEditorFn` for what it is good at: attaching the master `Authorization`
   header from the gateway's secret store.

4. Master key handling: the single Supermemory API key is set once on the inner
   client via a request editor; `ScopedClient` instances never carry credentials.

5. Compile-time guardrail: an `internal/` package boundary (or a lint rule) prevents
   any handler from importing `smclient` directly. All upstream traffic flows through
   `ScopedClient`, so the enforcement point cannot be bypassed accidentally.

## 5. Endpoint enforcement matrix

Every upstream operation falls into one of three enforcement classes:

| Class | Operations (typical) | Enforcement |
|---|---|---|
| **Tag-in-request** | add document (`POST /v3/documents`), search (`/v3/search`, `/v4/search`), profile (`/v4/profile`), memory update (`PATCH /v4/memories`) | Replace/set `containerTag` in the request body with the resolved tag before sending. Any client-supplied tag field in the body is discarded, not merged. |
| **List/enumerate** | list documents (`GET /v3/documents`), list spaces/tags, any future enumeration endpoints | Request may be sent broadly (single-key binary returns everything), but the **response is filtered** before returning to the client — see section 6. Where the upstream supports a tag filter parameter, also set it to the user's resolved tag to reduce over-fetching. |
| **By-ID access** | get/delete document by ID (`GET/DELETE /v3/documents/{id}`) | The ID alone does not carry tag information. The gateway must fetch the resource first, check its containerTag against the user's allowed set, and only then return/delete. Never expose raw by-ID delete without this ownership check. |

The by-ID class is easy to overlook and is the classic IDOR hole in designs like this:
prefix enforcement on writes/searches is worthless if any user can `DELETE /documents/{id}`
with a guessed or leaked ID belonging to someone else.

## 6. Response filtering for list operations

Because the binary has one key and no tenancy, list endpoints return entries across
all tags. The gateway must treat upstream list responses as untrusted-for-visibility
and filter before returning:

```
allowed(tag) :=
    strings.HasPrefix(tag, "user:"+scope.UserID+":") ||
    scope.SharedReadSet.Contains(tag)
```

Rules:

- Filter on the **final tag string** returned by upstream, never on client input.
- Applies to every enumeration surface: document lists, space/tag listings, and any
  aggregate counts. Counts must be recomputed post-filter — leaking "you can see 12 of
  340 documents" reveals the existence and volume of other tenants' data.
- When presenting tags back to the client (e.g. a "list my tags" tool), **strip the
  prefix for display**: `user:sondre:repo_a` renders as `repo_a`. Shared tags render
  under their allowlist alias (section 7). The raw prefixed form should never be
  needed by, or shown to, end users — it is an implementation detail of the gateway.
- Pagination: filtering after fetch can produce short or empty pages. Either
  over-fetch and re-paginate in the gateway, or accept ragged pages; do not leak
  upstream cursors that would let a client probe unfiltered offsets.

## 7. Shared tags

Cross-user memory is deliberate, never emergent. The gateway holds a static,
config-defined allowlist of shared tags:

```yaml
shared_tags:
  - alias: platform-shared        # what clients use / see
    tag: platform:shared          # actual upstream containerTag
    read: all                     # all authenticated users
    write: all                    # or: [sondre, alice] / none
  - alias: team-runbooks
    tag: team:runbooks
    read: all
    write: [sondre]
```

Resolution order for a supplied tag:

1. If the supplied value matches a shared alias **and** the user has the required
   permission (read for search/profile/list, write for add/update/delete), resolve to
   the allowlist's upstream tag verbatim.
2. Otherwise, validate and prefix as a personal tag (section 3).

Notes:

- Aliases live in the same validation charset as supplied tags, so a shared alias can
  never collide with the prefixed form of anyone's personal tag (personal final tags
  always start with `user:`; allowlist upstream tags must be forbidden from using the
  `user:` prefix — enforce this at config load).
- Write-to-shared should default to a narrower set than read. A team-wide readable
  convention store with a small set of writers keeps quality high and matches the
  earlier `platform:shared` design.
- The shared list is config, not API-mutable. Changing it is a deploy, which is the
  right friction for a security boundary.

## 8. Audit logging

Log one structured event per upstream call:

```
{ ts, user_id, operation, supplied_tag, resolved_tag, shared_hit(bool),
  upstream_status, doc_ids?(for by-id ops) }
```

Retain ≥90 days. This is both the isolation proof and the drift detector — a spike of
`supplied_tag` values that don't match the user's usual repos indicates client
misconfiguration or injection attempts. Also log and reject (never silently drop) any
request where a tag field appears in an unexpected location in the body.

## 9. Testing requirements

Minimum test set, run in CI against a disposable `supermemory-server` instance:

1. **Cross-tenant read:** write as `alice`, search/list/profile as `sondre` with every
   trick available (same supplied tag, header variants, tag field injected into body,
   by-ID fetch of alice's document ID) → zero results / 403 in all cases.
2. **Prefix integrity:** fuzz supplied tags (`:` injection, unicode, length, empty,
   `user:alice:x` as supplied value) → all either rejected or safely prefixed; the
   final tag always starts with the caller's own `user:<id>:`.
3. **List filtering:** seed documents under three users + one shared tag; each user's
   list returns exactly their own set plus shared, with correct counts and stripped
   display tags.
4. **Shared permissions:** read-only user attempting write to a shared tag → 403;
   allowed writer succeeds.
5. **By-ID ownership:** delete of another user's document ID → 403 and the document
   still exists.

## 10. Open items

- Confirm the exact OpenAPI spec path and shape on the pinned `supermemory-server`
  release; regenerate the client and re-run the enforcement-matrix mapping on every
  server upgrade (endpoints have shifted between /v3 and /v4).
- Verify whether local list endpoints support server-side tag filter parameters (to
  reduce over-fetch before gateway-side filtering).
- Decide retention/rotation for audit logs and whether they feed the existing SOC
  pipeline.
- If Supermemory ships working scoped keys on the local binary in a future release,
  revisit: per-user scoped keys minted by the gateway would shrink the master-key
  blast radius without changing this document's tag scheme.
