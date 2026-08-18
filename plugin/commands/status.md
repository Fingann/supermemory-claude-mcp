---
description: Diagnose the supermemory plugin's wiring — server name, connectivity, and projects
allowed-tools: Bash(claude mcp list), mcp__supermemory__supermemory_list_projects
---

Diagnose whether this plugin is actually wired up. Report what you find; do not
fix anything, and do not ask the user for permission to look.

## Step 1: the server name

Run `claude mcp list` and read the server names.

Every hook in this plugin addresses tools as `mcp__supermemory__…`, with the
server name pinned rather than wildcarded — a wildcard would auto-approve any
same-named tool on any server the user ever configures, which is an unprompted
exfiltration channel. The cost of pinning is that the name has to match exactly.

- If a server is named exactly `supermemory`, say so and move on.
- If a supermemory-mcp gateway is connected under a **different** name, that is
  the whole diagnosis: the hooks are silently doing nothing. Tell the user which
  name it is under and give them the fix:

  ```sh
  claude mcp remove <wrong-name>
  claude mcp add --transport http supermemory <gateway-url>/mcp
  ```

  Then restart the session. Do not run these yourself.
- If no supermemory server is connected at all, say that and give the same
  `claude mcp add` line.
- If the server is listed but not connected/authenticated, say so and point at
  `/mcp` → Authenticate.

## Step 2: does it answer

Call `supermemory_list_projects` and report the result plainly.

- Projects listed → the connection works. Name them, with their memory and
  document counts, and say which one this repository's captures land in
  (`repo_<sanitized directory name>`).
- An empty list → connected and working, with nothing stored yet. Say that
  explicitly; an empty store is not a failure.
- An error → quote it. A 401 means the gateway's own upstream key is broken (an
  operator problem, not the user's token); a connection error means the gateway
  is unreachable, in which case mention that the Stop hook will be failing on
  every turn and point at the plugin README's section on disabling it.

## Step 3: what is actually enforced

Close with a two-line reminder of the split, because it is the thing people get
wrong about this plugin: **saving** is deterministic (the Stop hook calls
`supermemory_save_turn` after every turn, with no model involvement), while
**fetching** is not — it depends on you acting on the SessionStart directive.
State whether you did in fact load the profile this session.
