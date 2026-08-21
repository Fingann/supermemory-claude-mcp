# Deploying against Microsoft Entra ID

The provider-specific half of an `AUTH_MODE=sso` deployment: the Entra ID app
registration and the traps that cost a debugging loop each. The provider-generic
behavior (JWT verification, RFC 9728 discovery, identity claims) is in the
[SSO section of the README](../README.md#sso-auth_modesso).

> The `sso` path is verified against a local test issuer. The live app
> registration below was created 2026-08-21; the authorize-endpoint probe
> accepts the scope/resource pair. Still pending: tenant-wide admin consent on
> `mcp-client` (internal IT) and the first end-to-end login against a deployed
> gateway.

## App registration

The registration exists in the tenant. Record of the live values:

| Thing | Value |
|---|---|
| Tenant | `202e0187-92c7-416f-b2c8-713686ef68e9` |
| Server app `supermemory-mcp` (= `OIDC_AUDIENCE`) | `aca08520-210d-4282-8dff-a40966332410` |
| `mcp.tools` scope object id | `744f2231-ac80-4268-be77-17c4a9cf858f` |
| Shared public client `mcp-client` | `5de62453-6380-4441-b8a8-82e79c81870a` |
| Server origin | `https://mcp.supermemory.sharedsvc.gdo.priv` |

How it was built (repeat only for a new environment):

1. Register a new server application for supermemory-mcp with
   `requestedAccessTokenVersion: 2`.
2. Set its Application ID URIs to the server origin
   (`https://mcp.supermemory.sharedsvc.gdo.priv`, plus the `/mcp` form and
   `api://<appid>`).
3. Expose a delegated scope `mcp.tools` (admin consent only).
4. Grant the existing shared public client `mcp-client`
   (`5de62453-6380-4441-b8a8-82e79c81870a`) delegated permission to it, with
   admin consent — the permission is added; the tenant-wide consent itself is
   internal IT's action:

   ```sh
   az ad app permission admin-consent --id 5de62453-6380-4441-b8a8-82e79c81870a
   ```

## Gateway configuration

```sh
OIDC_ISSUER=https://login.microsoftonline.com/202e0187-92c7-416f-b2c8-713686ef68e9/v2.0
OIDC_AUDIENCE=aca08520-210d-4282-8dff-a40966332410
OIDC_USER_ID_CLAIM=oid
MCP_RESOURCE_URL=https://mcp.supermemory.sharedsvc.gdo.priv
MCP_RESOURCE_METADATA_URL=https://mcp.supermemory.sharedsvc.gdo.priv/.well-known/oauth-protected-resource
MCP_SCOPES=mcp.tools
MCP_SCOPES_SUPPORTED=https://mcp.supermemory.sharedsvc.gdo.priv//mcp.tools
```

## Three Entra-specific traps

Each of these costs a debugging loop if missed:

- **Use the tenant GUID in the issuer**, not the domain form: the token's `iss`
  is compared exactly against the discovery document's, and the domain form does
  not match.
- **`OIDC_USER_ID_CLAIM=oid`**, not the `sub` default: `oid` is stable per user
  per tenant across applications, while `sub` is per-application (a second app
  would see the same person as a different user).
- **The advertised scope needs the double slash.** Entra emits the short
  `mcp.tools` in `scp`, but rejects an authorize request that pairs a bare scope
  with a resource indicator (AADSTS9010010), and it byte-compares the resource
  prefix — so with an Application ID URI of `https://host/` the advertised value
  must be `https://host//mcp.tools`. That is what `MCP_SCOPES_SUPPORTED` exists
  for.

Any other OIDC provider needs only its own issuer and audience, and can keep the
`sub` default.
