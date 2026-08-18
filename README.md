# supermemory-mcp

An MCP gateway in front of a self-hosted [supermemory-server](https://supermemory.ai) instance.
The self-hosted binary is single-tenant — one master API key, no access control
between container tags — so this gateway can enforce per-user isolation: every
tag that reaches upstream embeds the authenticated caller's identity
(`user:<id>:<tag>`) or comes verbatim from a deploy-time shared-tag allowlist.
That enforcement is opt-in (`AUTH_MODE=api SCOPE_MODE=enforced`); out of the
box the binary runs as a plain, unauthenticated supermemory agent. See
[Modes](#modes). The design of record is
[docs/supermemory-tag-enforcement-design.md](docs/supermemory-tag-enforcement-design.md).

```
MCP client --bearer--> /mcp (StreamableHTTP, modelcontextprotocol/go-sdk)
  auth.RequireBearerToken(static verifier)     internal/auth      (AUTH_MODE=api; Entra seam)
  tool handlers on Deps, do[Out] helper        internal/tools
  scope.New(userID, shared).Resolve(...)       internal/scope     (pure, fuzz-tested)
  scoped.Client (only importer of smclient)    internal/scoped    (enforcement + audit)
  generated client, master key via editor      internal/smclient  (client.gen.go)
  --> supermemory-server :6767
```

- `internal/scope` — pure tag logic: validation, prefixing, shared-alias
  resolution, the `Allowed`/`Display` predicates. Zero HTTP deps; the
  isolation invariant is fuzz-tested.
- `internal/scoped` — the enforcement boundary. The **only** package allowed
  to import the generated client (a depguard rule in `.golangci.yml` enforces
  this). Injects resolved tags into typed request bodies, filters list
  responses, gates by-ID access via fetch-then-check, maps payloads to lean
  DTOs, and emits one audit event per upstream call.
- `internal/tools` — the eleven MCP tools; LLM-facing vocabulary (`project`,
  never `containerTag`), error-to-prose mapping, per-call summary log.
- `internal/smclient` — oapi-codegen output; never hand-edited.

## Tools

| Tool | Upstream op | Notes |
|---|---|---|
| `supermemory_search` | `POST /v4/search` | read-only |
| `supermemory_add_memories` | `POST /v4/memories` | async ingestion |
| `supermemory_list_memories` | `POST /v4/memories/list` | read-only |
| `supermemory_update_memory` | `PATCH /v4/memories` | by ID only |
| `supermemory_delete_memory` | `DELETE /v4/memories` | destructive, by ID only |
| `supermemory_get_profile` | `POST /v4/profile` | read-only |
| `supermemory_add_document` | `POST /v3/documents` | async ingestion (`status: queued`) |
| `supermemory_list_documents` | `POST /v3/documents/list` | read-only, response-filtered |
| `supermemory_get_document` | `GET /v3/documents/{id}` | read-only, ownership-checked |
| `supermemory_delete_document` | `DELETE /v3/documents/{id}` | destructive, fetch-then-check |
| `supermemory_list_projects` | `GET /v3/container-tags/list` | read-only, response-filtered |

Every tool takes an optional `project`; omitted means the `default` space. What
a project *means* depends on `SCOPE_MODE`: enforced accepts 1–60 chars of
`[a-zA-Z0-9_-]` and namespaces it under the caller, passthrough accepts 1–100
chars of `[a-zA-Z0-9:._-]` and uses it as the upstream container tag directly.
Shared projects are configured aliases (see `SHARED_TAGS`, enforced only).

The tool descriptions teach LLMs a three-way bucket taxonomy so independent
sessions converge on the same names: personal facts → the default bucket (omit
`project`), repo facts → `repo_<reponame>` (the prefix keeps a repo named
`infrastructure` from colliding with a team bucket of the same name; `SHARED_TAGS`
aliases starting with `repo_` are rejected at startup to keep the namespace
reserved), team facts → a shared bucket discovered via
`supermemory_list_projects` (never invented — in enforced mode an invented
"team" name silently creates a private bucket).
Memory `update`/`delete` deliberately expose only `id` — the upstream
exact-content-match alternative is a footgun on destructive ops.

## Modes

Two independent switches, both defaulting to "plain supermemory agent":

| Var | Values | Default | Meaning |
|---|---|---|---|
| `AUTH_MODE` | `none` / `api` / `sso` | `none` | `none` serves `/mcp` unauthenticated; `api` requires a bearer token from `AUTH_TOKENS`; `sso` is reserved for Entra ID and refuses to start today |
| `SCOPE_MODE` | `passthrough` / `enforced` | `passthrough` | `passthrough` sends the supplied project upstream verbatim; `enforced` rewrites it to `user:<id>:<project>` and filters responses |

Valid combinations:

| `AUTH_MODE` | `SCOPE_MODE` | Result |
|---|---|---|
| `none` | `passthrough` | **Default.** Plain supermemory agent: no auth, no isolation, one shared tag space. |
| `api` | `enforced` | The isolating gateway the design doc describes. |
| `api` | `passthrough` | Callers are authenticated and audited, but **not isolated** — everyone shares one tag space. |
| `none` | `enforced` | **Rejected at startup**: there is no identity to scope to (deliberately no `DEFAULT_USER_ID`). |

Two configurations are refused outright rather than silently reinterpreted:

- `AUTH_TOKENS` set while `AUTH_MODE` is `none` — otherwise a deployment that
  upgrades without touching its config would go from authenticated to open.
- `SHARED_TAGS` set while `SCOPE_MODE` is `passthrough` — aliases mean nothing
  when the real tag is already addressable, so honoring the list would be a no-op.

**Upgrading an existing deployment:** set **both** `AUTH_MODE=api` **and**
`SCOPE_MODE=enforced` to keep today's behavior. `AUTH_MODE=api` alone keeps the
401s but dissolves isolation: every `user:<id>:<project>` tag becomes
addressable by every caller (passthrough permits `:` precisely so pre-existing
tags stay reachable), and every user's `default` project collapses into one
shared `default`. The startup log states both modes; `AUTH_MODE=none` also logs
a warning that `/mcp` is open.

## Configuration (env only)

| Var | Required | Default | Notes |
|---|---|---|---|
| `SUPERMEMORY_BASE_URL` | no | `http://localhost:6767` | the self-hosted supermemory-server default |
| `SUPERMEMORY_API_KEY` | yes | — | the instance master key; never leaves the gateway |
| `AUTH_MODE` | no | `none` | `none` / `api` / `sso`; see [Modes](#modes) |
| `SCOPE_MODE` | no | `passthrough` | `passthrough` / `enforced`; `enforced` requires `AUTH_MODE=api` |
| `AUTH_TOKENS` | iff `AUTH_MODE=api` | — | `userid=token,userid=token`; user IDs `[a-z0-9_-]{1,36}`. Rejected when `AUTH_MODE=none` |
| `SHARED_TAGS` | no | none | JSON array, see `.env.example`; validated at load; optional per-tag `description` (≤500 chars) is the purpose line shown by `supermemory_list_projects`. `SCOPE_MODE=enforced` only |
| `SUPERMEMORY_HTTP_TIMEOUT` | no | `15s` | Go duration |
| `HTTP_ADDR` | no | `:6768` | |
| `MCP_NAME` / `MCP_VERSION` | no | `supermemory-mcp` / `0.1.0` | |
| `LOG_LEVEL` / `LOG_FORMAT` | no | `info` / `json` | |
| `ENV` | no | `dev` | |

## Run & smoke test

The default run needs no tokens (upstream defaults to `http://localhost:6767`):

```sh
SUPERMEMORY_API_KEY=<master-key> \
go run ./cmd/server
# logs: auth_mode=none scope_mode=passthrough + "authentication is DISABLED"

curl -s localhost:6768/healthz                      # 200 ok
curl -s -X POST localhost:6768/mcp \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
```

Point an MCP client at `http://localhost:6768/mcp` (no auth header), add a
memory with `project: "whatever:tag"`, and confirm the audit line shows
`resolved_tag=whatever:tag passthrough=true`.

The isolating configuration, with auth:

```sh
SUPERMEMORY_API_KEY=<master-key> \
AUTH_MODE=api SCOPE_MODE=enforced AUTH_TOKENS=sondre=devtoken \
go run ./cmd/server

curl -s -o /dev/null -w '%{http_code}\n' -X POST localhost:6768/mcp  # 401 without a token
curl -s -X POST localhost:6768/mcp \
  -H 'Authorization: Bearer devtoken' \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
```

Here an added memory must log `resolved_tag=user:sondre:default`.

`make test` / `make lint` / `make docker-build`.

## Client regeneration

The vendored spec (`openapi/supermemory-openapi.json`) is OpenAPI 3.1, which
oapi-codegen cannot load. `make openapi-client` runs the committed conversion
pipeline (openapi-down-convert → jq `exclusiveMinimum` fix → two-pass
anyOf-null collapse) and regenerates `internal/smclient/client.gen.go`. On a
supermemory-server upgrade:

1. Re-fetch the spec **from the running local binary** (the hosted API serves
   *different* documents at `/v3/openapi` and `/v4/openapi`) into
   `openapi/supermemory-openapi.json` and diff it — this doubles as change
   detection for the fast-moving server.
2. `make openapi-client && go build ./... && go test ./...`.
3. Re-verify empirically that the deprecated `containerTags` filter on
   `POST /v3/documents/list` still behaves (or is still safely ignored): the
   gateway's response filter is the trust boundary either way, but the filter
   field reduces over-fetch. The upstream tag filter is cooperative, not a
   security boundary — this gateway IS the boundary.

## Decided divergences from the design doc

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

### Passthrough-mode divergences

`SCOPE_MODE=passthrough` keeps the same eleven tools and the same `project`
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

## Deferred (seams left in place)

- **Entra ID auth**: `AUTH_MODE=sso` is the reserved slot — it parses, then
  refuses to start. Landing it means replacing `auth.NewStaticVerifier` with an
  OIDC verifier behind the same go-sdk `auth.TokenVerifier` seam and adding a
  third case to the switch in `internal/mcpserver/server.go` (driftlock-mcp has
  the reference implementation). User IDs already fit a 36-char Entra `oid`.
- **PRM endpoint** (`/.well-known/oauth-protected-resource`) — arrives with Entra.
- **CI pipeline / ECR terraform / kustomize deploy** — mirror driftlock-mcp's
  when this graduates from dev.
- **Audit retention**: the design doc requires ≥90 days; that is the deploy
  pipeline's job (ship stdout to the log store), not this binary's.
- **Scoped keys**: upstream has `POST /v3/auth/scoped-key` (hosted/enterprise).
  If the self-hosted binary ever ships it, gateway-minted per-user keys would
  shrink the master-key blast radius without changing the tag scheme.
