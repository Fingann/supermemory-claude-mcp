# Upgrading a pre-`AUTH_MODE` deployment

What breaks when a deployment from before the `AUTH_MODE`/`SCOPE_MODE` split
picks up this version. Referenced from the
[Modes section of the README](../README.md#modes).

## Auth and scoping

Set **both** `AUTH_MODE=api` **and** `SCOPE_MODE=enforced` to keep today's
behavior. `AUTH_MODE=api` alone keeps the 401s but dissolves isolation: every
`user:<id>:<project>` tag becomes addressable by every caller (passthrough
permits `:` precisely so pre-existing tags stay reachable), and every user's
`default` project collapses into one shared `default`. The startup log states
both modes; `AUTH_MODE=none` also logs a warning that `/mcp` is open.

## Three more breaking changes

None of them related to auth:

- **`HTTP_ADDR` now defaults to `:6768`** (it was `:8080`), so it sits one above
  the supermemory-server default port. A Service, ingress or compose healthcheck
  pinned to 8080 stops matching. Either set `HTTP_ADDR=:8080` explicitly or move
  the target.
- **`SUPERMEMORY_BASE_URL` is required unless `ENV=dev`.** The localhost default
  is a local-run convenience only; a deployment that never set the variable used
  to boot and fail every tool call, and now refuses to start. The container image
  sets `ENV=container` for exactly this reason — inside a container, a localhost
  fallback points at the container itself — so `docker run` needs the upstream URL
  passed explicitly (or `-e ENV=dev` to opt back into the fallback).
- **`SHARED_TAGS` aliases may no longer start with `repo_`**, which is reserved
  for per-user repository buckets. A previously valid allowlist containing one is
  now a startup failure; rename the alias.
