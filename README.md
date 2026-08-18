# supermemory-mcp

An MCP gateway in front of a self-hosted [supermemory-server](https://supermemory.ai) instance.
The self-hosted binary is single-tenant — one master API key, no access control
between container tags — so this gateway can enforce per-user isolation: every
tag that reaches upstream embeds the authenticated caller's identity
(`user:<id>:<tag>`) or comes verbatim from a deploy-time shared-tag allowlist.
That enforcement is opt-in (`AUTH_MODE=sso SCOPE_MODE=enforced`); out of the
box the binary runs as a plain, unauthenticated supermemory agent. See
[Modes](#modes). The design of record is
[docs/supermemory-tag-enforcement-design.md](docs/supermemory-tag-enforcement-design.md)
(deliberate departures from it:
[docs/design-divergences.md](docs/design-divergences.md)); Claude Code client
setup is [docs/claude-code-setup.md](docs/claude-code-setup.md).

## Architecture

```
MCP client --bearer--> /mcp (StreamableHTTP, modelcontextprotocol/go-sdk)
  auth.RequireBearerToken(OIDC | static)       internal/auth      (AUTH_MODE=sso | api)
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
- `internal/tools` — the twelve MCP tools; LLM-facing vocabulary (`project`,
  never `containerTag`), error-to-prose mapping, per-call summary log.
- `internal/smclient` — oapi-codegen output; never hand-edited.
- `plugin/` — the Claude Code plugin: four hooks, all static files, no runtime.
  It makes the saving half of memory deterministic; see [plugin/README.md](plugin/README.md).

## Connecting an MCP client

The gateway speaks StreamableHTTP (`modelcontextprotocol/go-sdk`) at
`POST /mcp`; `GET /healthz` answers `200 ok` for probes. Any spec-compliant MCP
client works — what it needs to send depends on [`AUTH_MODE`](#modes):

- `none` — connect with no auth header.
- `api` — send a static `Authorization: Bearer <token>` header, where the token
  is one of the values configured in `AUTH_TOKENS`.
- `sso` — standard MCP OAuth discovery: a tokenless request gets a `401` with
  `WWW-Authenticate: Bearer resource_metadata=...`, the client fetches that
  RFC 9728 protected-resource metadata, finds the authorization server in it,
  and runs the provider login. Nothing needs to be configured out of band
  beyond the OAuth client ID.

What the connected client can do is under [Tools](#tools); what identity and
isolation mean in each configuration is under [Modes](#modes).

## Adding to Claude Code

[docs/claude-code-setup.md](docs/claude-code-setup.md) is the full guide; the
short version:

```sh
claude mcp add --transport http \
  --client-id <client-id> --callback-port 9473 \
  supermemory https://supermemory-mcp.<host>/mcp
```

Then `/mcp` → **Authenticate**. A browser opens once; Claude Code refreshes the
token by itself from then on. Alternatively, check the connection into a
repository as a project `.mcp.json`:

```json
{
  "mcpServers": {
    "supermemory": {
      "type": "http",
      "url": "https://supermemory-mcp.<host>/mcp",
      "oauth": { "clientId": "<client-id>", "callbackPort": 9473 }
    }
  }
}
```

Either way the server **must be named `supermemory`**: the plugin's hooks pin
that name, and under any other name they silently do nothing.

The optional Claude Code plugin (`claude plugin marketplace add <this repo>`
then `claude plugin install supermemory`, or `claude --plugin-dir ./plugin`
from a checkout) wires four hooks: a SessionStart directive to load your
profile, a UserPromptSubmit recall reminder, auto-approval of the read-only
tools, and a Stop hook that captures each turn's final assistant message via
`supermemory_save_turn` over Claude Code's own authenticated connection —
deterministic saving, no credential of its own, no model turn. Be aware that
it uploads the assistant's output on every turn, echoed secrets included;
[plugin/README.md](plugin/README.md) has the details and the off switch. If
you skip the plugin, the setup doc has a six-line `permissions.allow` snippet
that auto-approves just the read-only tools.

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
| `supermemory_save_turn` | `POST /v3/documents` | automatic capture, called by client hooks (see `plugin/`) |

`supermemory_save_turn` is the one tool not meant for agents: the plugin's Stop
hook calls it at the end of every turn over the client's own authenticated MCP
connection, which is what turns saving from something the server instructions
*ask* for into something that happens regardless. Everything requiring
judgement happens gateway-side: the project is derived from the last element of
`cwd`, turns under 80 characters are skipped as chaff (reported as a success),
and provenance (`session_id`, `source`, `capture: auto`) rides as document
metadata rather than content. Captures go through the document path, not
`add_memories`, so ingestion extracts the decisions instead of storing raw
transcript. Details — including the cwd-vs-git-root seam for sessions started
in a subdirectory — are in [plugin/README.md](plugin/README.md).

Every tool except `supermemory_save_turn` (which derives one) takes an optional
`project`; omitted means the `default` space. What a project *means* depends on
`SCOPE_MODE`: enforced accepts 1–60 chars of `[a-zA-Z0-9_-]` and namespaces it
under the caller (the effective length is whatever the identity leaves of the
100-char tag budget — as little as 30 for a long OIDC subject); passthrough
accepts 1–100 chars of `[a-zA-Z0-9:._-]` and uses it as the upstream container
tag directly. Shared projects are configured aliases (see `SHARED_TAGS`,
enforced only).

The tool descriptions teach LLMs a three-way bucket taxonomy so independent
sessions converge on the same names: personal facts → the default bucket (omit
`project`); repo facts → `repo_<reponame>` (the prefix keeps a repo named
`infrastructure` from colliding with a same-named team bucket, and `SHARED_TAGS`
aliases starting with `repo_` are rejected at startup to keep the namespace
reserved); team facts → a shared bucket discovered via
`supermemory_list_projects`, never invented — in enforced mode an invented
"team" name silently creates a private bucket. Memory `update`/`delete`
deliberately expose only `id`: the upstream exact-content-match alternative is
a footgun on destructive ops.

## Modes

Two independent switches, both defaulting to "plain supermemory agent":

| Var | Values | Default | Meaning |
|---|---|---|---|
| `AUTH_MODE` | `none` / `api` / `sso` | `none` | `none` serves `/mcp` unauthenticated; `api` requires a bearer token from `AUTH_TOKENS` (static, for development); `sso` verifies OIDC access tokens from an identity provider |
| `SCOPE_MODE` | `passthrough` / `enforced` | `passthrough` | `passthrough` sends the supplied project upstream verbatim; `enforced` rewrites it to `user:<id>:<project>` and filters responses |

Valid combinations:

| `AUTH_MODE` | `SCOPE_MODE` | Result |
|---|---|---|
| `none` | `passthrough` | **Default.** Plain supermemory agent: no auth, no isolation, one shared tag space. |
| `sso` | `enforced` | **The production configuration**: real user identities from the identity provider, per-user isolation. |
| `sso` | `passthrough` | Callers are authenticated and audited, but **not isolated** — everyone shares one tag space. |
| `api` | `enforced` | The same isolating gateway with static dev tokens instead of a provider. |
| `api` | `passthrough` | Authenticated and audited, **not isolated**. |
| `none` | `enforced` | **Rejected at startup**: there is no identity to scope to (deliberately no `DEFAULT_USER_ID`). |

Configurations refused outright rather than silently reinterpreted:

- `AUTH_TOKENS` set while `AUTH_MODE` is `none` — otherwise a deployment that
  upgrades without touching its config would go from authenticated to open.
- `AUTH_TOKENS` set while `AUTH_MODE` is `sso` — every identity comes from the
  provider, so a static token map would be a second, unaudited way in.
- `OIDC_ISSUER` or `OIDC_AUDIENCE` set while `AUTH_MODE` is not `sso` — the same
  fail-loud rule: an operator who configured an identity provider and mistyped
  the mode must not get an unauthenticated server instead.
- Any of `OIDC_ISSUER`, `OIDC_AUDIENCE`, `MCP_RESOURCE_URL`,
  `MCP_RESOURCE_METADATA_URL` missing under `sso`, or an `OIDC_ISSUER` that is
  not an absolute URL — discovery could never resolve it, so it fails at startup
  rather than on the first request.
- `SHARED_TAGS` set while `SCOPE_MODE` is `passthrough` — aliases mean nothing
  when the real tag is already addressable, so honoring the list would be a no-op.

Upgrading a deployment from before `AUTH_MODE` existed? The defaults do **not**
preserve the old behavior — see [docs/upgrading.md](docs/upgrading.md).

### SSO (`AUTH_MODE=sso`)

Inbound RS256 JWT access tokens are verified against the issuer's published keys
(OIDC discovery, JWKS with rotation). The configuration is **provider-generic** —
nothing in the code or the env names mentions any vendor — so Entra ID, Keycloak,
Auth0 or Dex all work with their own issuer and audience values.

Under `sso` the gateway also serves the RFC 9728 protected-resource metadata,
outside the bearer middleware because a client with no token has to be able to
read it. A tokenless request to `/mcp` gets `401` with
`WWW-Authenticate: Bearer resource_metadata=...`, which is how an MCP client
discovers where to authenticate without being told out of band.

The document is mounted at **both** the path in `MCP_RESOURCE_METADATA_URL` and
the bare `/.well-known/oauth-protected-resource`: RFC 9728 allows a per-resource
suffix, the 401 advertises the configured URL verbatim, and some clients derive
the bare path themselves — serving only one of the two would 404 the other. The
startup log names the paths it actually mounted.

Identity: `OIDC_USER_ID_CLAIM` picks the claim that becomes the user, and under
`SCOPE_MODE=enforced` the `<id>` in every `user:<id>:<project>` tag. It must
match `[a-zA-Z0-9_-]{1,64}`; a token whose identity does not is rejected with a
`401` and one clear log line, rather than breaking every tool call later. Case is
significant and identities are never normalized — folding case could merge two
distinct provider subjects into one namespace. Because the final tag must fit
upstream's 100-char limit, a long identity shrinks the usable project name: a
36-char `oid` leaves 58 characters, a 64-char identity leaves 30. A non-GUID
claim logs that budget at startup.

Deploying against Microsoft Entra ID — the app registration steps and the three
Entra-specific traps — is covered in
[docs/deploy-entra.md](docs/deploy-entra.md); any other OIDC provider needs only
its own issuer and audience values.

## Configuration (env only)

| Var | Required | Default | Notes |
|---|---|---|---|
| `SUPERMEMORY_BASE_URL` | iff `ENV` is not `dev` | `http://localhost:6767` under `ENV=dev` only | the self-hosted supermemory-server default. Outside dev an unset value fails startup rather than silently pointing at localhost |
| `SUPERMEMORY_API_KEY` | yes | — | the instance master key; never leaves the gateway |
| `AUTH_MODE` | no | `none` | `none` / `api` / `sso`; see [Modes](#modes) |
| `SCOPE_MODE` | no | `passthrough` | `passthrough` / `enforced`; `enforced` requires `AUTH_MODE=sso` or `api` |
| `AUTH_TOKENS` | iff `AUTH_MODE=api` | — | `userid=token,userid=token`; user IDs `[a-zA-Z0-9_-]{1,64}`. Rejected under `none` and `sso` |
| `OIDC_ISSUER` | iff `AUTH_MODE=sso` | — | full issuer URL; discovery runs at `<issuer>/.well-known/openid-configuration` and the token's `iss` must match it exactly. Rejected under other modes |
| `OIDC_AUDIENCE` | iff `AUTH_MODE=sso` | — | expected `aud` — this server's identifier at the provider. Rejected under other modes |
| `OIDC_USER_ID_CLAIM` | no | `sub` | claim that becomes the identity; set `oid` on Entra ID (see [docs/deploy-entra.md](docs/deploy-entra.md)) |
| `MCP_RESOURCE_URL` | iff `AUTH_MODE=sso` | — | resource identifier published in the protected-resource metadata. Must be an absolute URI with no fragment — any scheme, so `api://<app-id>` is fine — validated at startup, since the authorization server compares it byte-for-byte |
| `MCP_RESOURCE_METADATA_URL` | iff `AUTH_MODE=sso` | — | absolute URL of this server's protected-resource metadata; echoed in the 401 challenge and **served at its own path** as well as the bare well-known one. Must parse and carry a path (validated at startup) |
| `MCP_AUTHORIZATION_SERVERS` | no | `OIDC_ISSUER` | comma-separated; only needed when the authorization server is not the issuer |
| `MCP_SCOPES` | no | `mcp.tools` | comma-separated scopes **required** on an inbound token (checked against `scp` or `scope`) |
| `MCP_SCOPES_SUPPORTED` | no | `MCP_SCOPES` | scopes **advertised** to clients; Entra needs the double-slash form (see [docs/deploy-entra.md](docs/deploy-entra.md)) |
| `MCP_BEARER_METHODS` | no | `header` | advertised bearer methods |
| `SHARED_TAGS` | no | none | JSON array, see `.env.example`; validated at load; optional per-tag `description` (≤500 chars) is the purpose line shown by `supermemory_list_projects`. `SCOPE_MODE=enforced` only |
| `SUPERMEMORY_HTTP_TIMEOUT` | no | `15s` | Go duration |
| `HTTP_ADDR` | no | `:6768` | |
| `MCP_NAME` / `MCP_VERSION` | no | `supermemory-mcp` / `0.1.0` | |
| `LOG_LEVEL` / `LOG_FORMAT` | no | `info` / `json` | |
| `ENV` | no | `dev` | a log label, and the switch for convenience defaults: only `dev` lets `SUPERMEMORY_BASE_URL` fall back to localhost |

## Run & smoke test

The default run needs no tokens (`ENV` defaults to `dev`, where the upstream URL
falls back to `http://localhost:6767`):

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

The production configuration, against an identity provider (the `OIDC_*` and
`MCP_SCOPES_SUPPORTED` values come from the app registration — see
[docs/deploy-entra.md](docs/deploy-entra.md)):

```sh
SUPERMEMORY_API_KEY=<master-key> \
AUTH_MODE=sso SCOPE_MODE=enforced \
OIDC_ISSUER=https://login.microsoftonline.com/<tenant-guid>/v2.0 \
OIDC_AUDIENCE=<server-app-guid> OIDC_USER_ID_CLAIM=oid \
MCP_RESOURCE_URL=https://supermemory-mcp.<host>/ \
MCP_RESOURCE_METADATA_URL=https://supermemory-mcp.<host>/.well-known/oauth-protected-resource \
MCP_SCOPES_SUPPORTED=https://supermemory-mcp.<host>//mcp.tools \
go run ./cmd/server

# the discovery document, readable without a token
curl -s localhost:6768/.well-known/oauth-protected-resource

# a tokenless call must 401 AND say where to authenticate
curl -s -o /dev/null -D - -X POST localhost:6768/mcp \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' \
  | grep -Ei '^(HTTP/|WWW-Authenticate)'
# HTTP/1.1 401 Unauthorized
# Www-Authenticate: Bearer resource_metadata="https://.../.well-known/oauth-protected-resource", scope="mcp.tools"
```

A token for the wrong audience, an expired one, or one signed by another key is
a `401`; a valid token missing `mcp.tools` is a `403`.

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
   filter field reduces over-fetch, but the upstream tag filter is cooperative,
   not a security boundary — this gateway's response filter IS the boundary.

## Deferred (seams left in place)

Decided divergences from the design doc are catalogued separately in
[docs/design-divergences.md](docs/design-divergences.md). What remains open:

- **Identity-provider registration**: `AUTH_MODE=sso` is verified only against a
  local test issuer; no app registration exists yet. The steps and the
  Entra-specific traps are in [docs/deploy-entra.md](docs/deploy-entra.md);
  budget a debugging loop for AADSTS errors.
- **Raw transcript upload** is consciously dropped, not deferred: per-turn
  capture (`supermemory_save_turn`, driven by the hooks in `plugin/`) covers its
  use case without the single-use upload-ticket proxy it would require (see
  [plugin/README.md](plugin/README.md)). The seam is `AddDocument`.
- **Memory *retrieval* is still advisory.** Saving is enforced by the Stop hook,
  but an `mcp_tool` hook's result never reaches the model's context and the
  SessionStart hook fires before MCP servers connect, so fetching still depends
  on static directives the model must act on. See [plugin/README.md](plugin/README.md).
- **Self-hosted distillation quality** is unverified: whether
  `supermemory_get_profile` returns something useful after real `add_memories`
  writes needs a live check; if it is weak, the instructions should favor
  `supermemory_search` for context.
- **CI pipeline / ECR terraform / kustomize deploy** — mirror driftlock-mcp's
  when this graduates from dev.
- **Audit retention**: the design doc requires ≥90 days; that is the deploy
  pipeline's job (ship stdout to the log store), not this binary's.
- **Scoped keys**: upstream has `POST /v3/auth/scoped-key` (hosted/enterprise).
  If the self-hosted binary ever ships it, gateway-minted per-user keys would
  shrink the master-key blast radius without changing the tag scheme.
