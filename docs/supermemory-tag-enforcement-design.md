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
5. **No pass-through mode (within enforced scoping):** there is no code path where an
   enforced scope uses a client-provided string as the final tag without either
   prefixing or allowlist matching. Pass-through later became a separate,
   explicitly selected mode — see the 2026-08-18 amendment at the end of this
   document; it does not weaken this rule, which governs enforced scopes.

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
  reduce over-fetch before gateway-side filtering). *Resolved for
  `GET /v3/container-tags/list` (2026-08-18): the endpoint takes no filter
  parameters at all, so full-fetch-then-filter is the only option there; still
  open for the document/memory list endpoints.*
- Decide retention/rotation for audit logs and whether they feed the existing SOC
  pipeline.
- If Supermemory ships working scoped keys on the local binary in a future release,
  revisit: per-user scoped keys minted by the gateway would shrink the master-key
  blast radius without changing this document's tag scheme.

## Amendment 2026-08-18: optional auth and optional scoping

The gateway now serves two audiences from one binary: the isolating multi-user
gateway this document specifies, and a plain single-tenant supermemory agent for
someone who just wants MCP access to their own server. Two env switches select
between them, and **both default to the plain agent**:

- `AUTH_MODE` = `none` (default) | `api` | `sso`. `api` is the static bearer
  verifier described in §2; `none` installs no middleware at all; `sso` verifies
  OIDC access tokens from an identity provider (see the 2026-08-18 SSO amendment
  below).
- `SCOPE_MODE` = `passthrough` (default) | `enforced`. `enforced` is this
  document. `passthrough` uses the supplied project verbatim as the upstream
  container tag.

### What passthrough is, mechanically

`scope.NewPassthrough` builds a distinct `Scope` whose `Resolve` returns the
supplied tag unchanged (empty still maps to `default`, since several upstream
operations require a non-empty `containerTag`), whose `Allowed`/`AllowedFor` are
constant true, and whose `Display` is the identity. The mode lives on the
`Scope` itself, is unexported, and the zero value enforces — an enforced scope
cannot fall into pass-through, which is what §3.1 rule 5 protects.

Its tag charset is a deliberate superset of the enforced one: `^[a-zA-Z0-9:_.-]{1,100}$`.
`:` is permitted precisely because passthrough addresses **pre-existing** upstream
tags, including the `user:<id>:<tag>` tags this gateway itself wrote in enforced
mode. The `:` ban of rule 4 exists to keep the prefixing scheme unambiguous, and
there is no prefixing scheme running here.

Four behaviors in the scoped client are structurally different rather than
merely differently-resolved, which is why the mode is threaded through instead
of hidden behind a resolver: the §6 list filter is skipped (untagged and other
callers' documents are returned, and upstream totals are forwarded because
nothing was filtered out), the §5 by-ID ownership check on get is skipped,
the fetch-then-check pre-fetch before a by-ID delete is skipped entirely — one
upstream round trip, one audit event — and the project listing
(`GET /v3/container-tags/list`) is forwarded verbatim with no display
rewriting and no personal/shared labeling, since kind and access only mean
something when tags carry an identity.

Audit logging (§8) is unchanged in shape. It gains `passthrough: true` so an
unprefixed `resolved_tag` reads as expected rather than as a break in the
enforcement, and falls back to `user_id: anonymous` when there is no verified
caller.

### Safety rules at config load

Two combinations are refused at startup rather than silently reinterpreted:

- `SCOPE_MODE=enforced` with `AUTH_MODE=none`: there is no identity to scope to.
  A `DEFAULT_USER_ID` was considered and rejected — it would put every caller in
  one identity's namespace while the logs claimed per-user isolation.
- `AUTH_TOKENS` set with `AUTH_MODE=none`: a deployment predating these switches
  would otherwise go from authenticated to open on upgrade, without an error.
  The message names the two-variable fix.

`SHARED_TAGS` (§7) is enforced-mode only for the same class of reason: under
passthrough the upstream tag is already directly addressable, so an allowlist
entry would be a no-op, and a silently-ignored access-control list is worse than
a rejected one.

The known and accepted cost is `AUTH_MODE=api` with `SCOPE_MODE=passthrough`:
callers are authenticated and audited by real identity, but share one tag space.
That is a legitimate deployment (an authenticated team agent), and it is the
combination an operator lands in by half-following the upgrade note, so the
README states its consequence explicitly.

## Amendment 2026-08-18: `AUTH_MODE=sso` (OIDC identities)

§2 assumed the caller's identity would arrive from Entra ID specifically. It
arrives from **any** compliant OIDC provider instead: the verifier is
configuration-driven (`OIDC_ISSUER`, `OIDC_AUDIENCE`, `OIDC_USER_ID_CLAIM`) and
no identity provider is named anywhere in the code or the env names. Entra is
this deployment's values, and the README carries them as an example.

RS256 JWT access tokens are verified against the issuer's published keys via
OIDC discovery, behind the same go-sdk `auth.TokenVerifier` seam the static
verifier uses — so §3–§8 are untouched. Everything downstream still keys off
`TokenInfo.UserID` alone and cannot tell the two verifiers apart. RS256 is
pinned rather than read from issuer metadata, so `none` is unreachable.

### The tenant is pinned by the issuer, not by a claim

Driftlock-mcp checks Entra's `tid` claim explicitly. That is redundant here:
exact issuer matching already pins the tenant for a per-tenant issuer, and a
`tid` check would be Entra-specific logic in a provider-generic verifier.

### Which claim is the identity, and what that costs

`OIDC_USER_ID_CLAIM` defaults to the standard `sub`. Entra deployments set `oid`,
which is stable per user per tenant across applications where `sub` is
per-application — two apps would otherwise see one person as two users, each with
their own namespace.

The consequence for §3.1 is a widened user-ID charset:
`[a-zA-Z0-9_-]{1,64}`, up from `[a-z0-9_-]{1,36}`. Real subject values are
mixed-case and longer than a GUID (an Entra `sub` is ~43 base64url characters).
Two rules hold that open door closed:

- **`:` stays banned.** That was always the anti-prefix-smuggling rule (rule 4),
  never a charset preference.
- **Identities are never normalized.** Case-folding would map two distinct
  provider subjects onto one namespace — a cross-user leak, i.e. exactly what
  this document exists to prevent. Case is therefore significant, and a test
  asserts the namespaces stay disjoint in both directions.

Since a 64-char identity plus a 60-char project would be 130 characters, the
explicit final-length check (§3.1's 100-char `containerTag` bound) is now what
protects the limit, not the regex arithmetic. A long identity simply shrinks the
usable project name: a 36-char `oid` leaves 58 characters, a 64-char identity
leaves 30. A non-GUID claim logs that budget at startup.

An identity that cannot be expressed in a tag at all (`auth0|abc123`,
`user@example.com`) is rejected during verification under enforced scoping, as a
401 with one clear log line — rather than verifying successfully and breaking all
eleven tools later for a reason the caller cannot act on.

### Discovery endpoint

Under `sso` the gateway serves `/.well-known/oauth-protected-resource`
(RFC 9728) outside the bearer middleware, and the 401 from `/mcp` carries
`WWW-Authenticate: Bearer resource_metadata=...`. A client that has never
authenticated must be able to read that document, and it contains no secrets —
only the resource identifier, its authorization servers, and the scopes to ask
for. The scopes advertised there are a separate setting from the scopes validated
on an inbound token, because Entra requires the fully-qualified (double-slash)
form in an authorize request while emitting the short form in `scp`.

### Safety rules, extended

The §"Safety rules at config load" list gains two refusals in the same spirit:

- `AUTH_TOKENS` with `AUTH_MODE=sso`: a static token map alongside a provider is
  a second, unaudited way in.
- `OIDC_ISSUER`/`OIDC_AUDIENCE` with any other `AUTH_MODE`: an operator who
  configured a provider and mistyped the mode must not get an unauthenticated
  server. Same reasoning as the `AUTH_TOKENS`-under-`none` refusal.
