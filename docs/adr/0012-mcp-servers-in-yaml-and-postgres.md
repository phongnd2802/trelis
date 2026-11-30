# MCP servers live in YAML and Postgres, reloaded per answer

External Tools (#71) were configured only in `mcp.servers` in the YAML file, so adding an HTTP MCP server meant editing the file and restarting Trelis. #242 lets an operator store HTTP servers through the API and applies a save or delete without a restart. This ADR records where the definitions live, why only the HTTP transport can be stored, who may change them, and how a change reaches a running answer.

## YAML stays the source for stdio and boot-time servers; Postgres adds HTTP servers

`mcp.servers` keeps working exactly as before: every entry there is listed through the API with `source: "config"`, in config order, and cannot be created, updated, deleted or shadowed through the API. Stored servers are rows in `mcp_servers` (`name`, `url`, `timeout_ms`, `tools`) and are listed with `source: "api"` after the YAML entries, by name. A name may belong to only one source: creating or updating to a name the YAML block uses answers 409, and a stored row whose name a later YAML edit takes is skipped at startup and listed with status `conflict`. That conflicting row can still be deleted through the API — the delete removes the row only and leaves the YAML server's session alone — while a YAML name with no stored row answers 409 on delete. The YAML entry itself is never changed through the API.

At startup the process creates one `mcpclient.Manager`, applies the YAML servers in config order, then the stored rows by name. A failed dial does not block a save or a start: the row is stored, the list item says `status: "failed"` with the log-safe `last_error`, and the next save of that server or the next restart retries.

## Only the HTTP transport can be stored

A stored server is always streamable HTTP: the create and update bodies have no transport, command or args field, and the decoder rejects unknown fields, so `transport` or `command` in a body is a 400. A stdio server runs a command on the Trelis host, and letting one be typed into a web form would turn the API into remote command execution for anyone who is an operator. YAML is reviewed with the deployment, so it is the only place a stdio command is named.

## The routes are operator-only and invisible to everyone else

Every `/mcp-servers` route sits behind the existing operator flag. A caller who is not an operator gets byte for byte what an unknown route answers — the router's `http.NotFoundHandler` 404 in text/plain — not the 403 the Group membership routes use, so a non-operator cannot map the routes. The service checks the flag again on every method, so a missing middleware cannot open it. The one capability this grants is deliberate: a test connection makes Trelis dial any URL an operator sends. That is accepted because only an operator can reach it, and it is the same reach the stored servers already need.

## A save swaps the tool set; each answer snapshots it

The manager owns every session: YAML and stored. `Apply` dials outside its lock, then swaps that server's entry; `Remove` drops it. Each Agent Answer takes a snapshot when `Begin` runs and builds its own tool registry from the built-in tools plus that snapshot. The turn releases the snapshot when `Run` returns, including on a failure. Each session counts the snapshots that hold it, so a replaced or removed server keeps its session open while an answer in flight still uses it and closes it when the last holding snapshot releases. Tool Approval, the Restricted Document block and the untrusted-result wrapping key on the tools themselves, so they are unchanged.

A failed re-apply replaces the old entry with a failed one: the operator's saved definition is what now applies, and the old server's tools are not offered from a definition that no longer exists.

## Consequences

- One process manages its own sessions (ADR-0010). A second replica would not see a save made through the first, and its list would not reflect it; the deployment runs one process today.
- A save that cannot connect is still a 200/201 with `status: "failed"`; an operator must read `last_error` rather than rely on the save answering an error.
- A stored server's row may exist while its session does not (failed dial, or a conflict with YAML); the list's status is the source of truth for what the next answer offers.
- The test-connection route closes its session after listing; it stores nothing, so it cannot leak a session or change the tool set.

## Considered Options

- **Keep YAML only and restart.** Rejected: the operator workflow the parent issue asks for is adding a server without editing a deployed file and restarting, and a restart also drops every answer in flight.
- **Allow stdio through the API.** Rejected: it would let an operator (or a stolen operator key) run arbitrary commands on the Trelis host through a web request, far beyond the reach of a URL dial.
- **Swap the whole registry on save and close every session at once.** Rejected: it would tear a session out from under an answer in flight. The per-server snapshot with reference-counted close keeps a running answer's tools valid and still frees a replaced session promptly.
- **Store the definitions in a file the API rewrites.** Rejected: concurrent writes, quoting and permissions make it worse than a table, and Postgres already holds the service's state.