# Deploying against Microsoft Entra ID

The provider-specific half of an `AUTH_MODE=sso` deployment: the Entra ID app
registration and the traps that cost a debugging loop each. The provider-generic
behavior (JWT verification, RFC 9728 discovery, identity claims) is in the
[SSO section of the README](../README.md#sso-auth_modesso).

> **Not done yet — this is the ops to-do**, and nothing below has been run
> against a live tenant. The `sso` path is verified only against a local test
> issuer.

## App registration

1. Register a new server application for supermemory-mcp with
   `requestedAccessTokenVersion: 2`.
2. Set its Application ID URI to the server origin (e.g.
   `https://supermemory-mcp.<host>/`, and `api://<appid>`).
3. Expose a delegated scope `mcp.tools`.
4. Grant the existing shared public client `mcp-client` (`<client-id>`)
   delegated permission to it, with admin consent.

## Gateway configuration

```sh
OIDC_ISSUER=https://login.microsoftonline.com/<tenant-guid>/v2.0
OIDC_AUDIENCE=<server app GUID>
OIDC_USER_ID_CLAIM=oid
MCP_SCOPES=mcp.tools
MCP_SCOPES_SUPPORTED=https://supermemory-mcp.<host>//mcp.tools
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
