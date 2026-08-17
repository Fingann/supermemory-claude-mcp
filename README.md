# supermemory-mcp

An MCP gateway in front of a self-hosted [supermemory-server](https://supermemory.ai) instance.
The self-hosted binary is single-tenant — one master API key, no access control
between container tags — so this gateway enforces per-user isolation: every tag
that reaches upstream embeds the authenticated caller's identity
(`user:<id>:<tag>`) or comes verbatim from a deploy-time shared-tag allowlist.
The design of record is [docs/supermemory-tag-enforcement-design.md](docs/supermemory-tag-enforcement-design.md).

```
MCP client --bearer--> /mcp (StreamableHTTP, modelcontextprotocol/go-sdk)
  auth.RequireBearerToken(static verifier)     internal/auth      (Entra seam)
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
- `internal/tools` — the ten MCP tools; LLM-facing vocabulary (`project`,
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

Every tool takes an optional `project` (1–60 chars of `[a-zA-Z0-9_-]`); omitted
means the user's `default` space. Shared projects are configured aliases (see
`SHARED_TAGS`). Memory `update`/`delete` deliberately expose only `id` — the
upstream exact-content-match alternative is a footgun on destructive ops.

## Configuration (env only)

| Var | Required | Default | Notes |
|---|---|---|---|
| `SUPERMEMORY_BASE_URL` | yes | — | e.g. `http://localhost:6767` |
| `SUPERMEMORY_API_KEY` | yes | — | the instance master key; never leaves the gateway |
| `AUTH_TOKENS` | yes | — | `userid=token,userid=token`; user IDs `[a-z0-9_-]{1,36}` |
| `SHARED_TAGS` | no | none | JSON array, see `.env.example`; validated at load |
| `SUPERMEMORY_HTTP_TIMEOUT` | no | `15s` | Go duration |
| `HTTP_ADDR` | no | `:8080` | |
| `MCP_NAME` / `MCP_VERSION` | no | `supermemory-mcp` / `0.1.0` | |
| `LOG_LEVEL` / `LOG_FORMAT` | no | `info` / `json` | |
| `ENV` | no | `dev` | |

## Run & smoke test

```sh
SUPERMEMORY_BASE_URL=http://localhost:6767 \
SUPERMEMORY_API_KEY=<master-key> \
AUTH_TOKENS=sondre=devtoken \
go run ./cmd/server

curl -s localhost:8080/healthz                      # 200 ok
curl -s -o /dev/null -w '%{http_code}\n' -X POST localhost:8080/mcp  # 401 without a token
curl -s -X POST localhost:8080/mcp \
  -H 'Authorization: Bearer devtoken' \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
```

Then point an MCP client at `http://localhost:8080/mcp` with
`Authorization: Bearer devtoken`, add + search a memory, and confirm the audit
log lines show `resolved_tag=user:sondre:default`.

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

## Deferred (seams left in place)

- **Entra ID auth**: replace `auth.NewStaticVerifier` with an OIDC verifier
  behind the same go-sdk `auth.TokenVerifier` seam (see the comment in
  `internal/mcpserver/server.go`; driftlock-mcp has the reference
  implementation). User IDs already fit a 36-char Entra `oid`.
- **PRM endpoint** (`/.well-known/oauth-protected-resource`) — arrives with Entra.
- **CI pipeline / ECR terraform / kustomize deploy** — mirror driftlock-mcp's
  when this graduates from dev.
- **Audit retention**: the design doc requires ≥90 days; that is the deploy
  pipeline's job (ship stdout to the log store), not this binary's.
- **Scoped keys**: upstream has `POST /v3/auth/scoped-key` (hosted/enterprise).
  If the self-hosted binary ever ships it, gateway-minted per-user keys would
  shrink the master-key blast radius without changing the tag scheme.
