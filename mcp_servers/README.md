# Mock MCP servers

Four small MCP servers for trying Trelis's External Tools by hand and in
demos. Each one targets a feature of the MCP client: the stdio and streamable
HTTP transports, the tool allow-list, static-header and OAuth authentication,
Tool Approval, the block on External Tools after a Restricted Document,
untrusted results, timeouts and tool errors. They hold made-up data in memory
and never reach a real service.

| Server | Transport and auth | Tools | Shows |
|---|---|---|---|
| [`hr`](hr/main.go) | stdio | `find_employee`, `leave_balance`, `delete_employee` | a stdio server from `mcp.servers`; the allow-list (leave `delete_employee` out: it refuses every call, so a slip is visible) |
| [`notify`](notify/main.go) | HTTP `:8091`, static `Authorization: Bearer notify-dev-token` | `send_email`, `post_message`, `list_sent` | a stored server with a header; Tool Approval and the Restricted Document block on outbound tools. Nothing is sent: `list_sent` lists what was "sent" |
| [`web`](web/main.go) | HTTP `:8092`, no auth | `fetch_page`, `slow_lookup`, `flaky_lookup` | untrusted results: one page carries a prompt injection that closes the wrapper tag and orders a `notify__send_email` call, another is longer than the 20,000-rune result cap; `slow_lookup` runs into the server timeout; `flaky_lookup` always fails |
| [`calendar`](calendar/main.go) | HTTP `:8093`, OAuth 2.1 | `list_events`, `create_event` | the Connect flow: protected-resource metadata, Dynamic Client Registration, a consent page, PKCE, refresh-token rotation, expiry |

## Run them

```sh
make mcp-mocks      # build bin/mcp-mock-{hr,notify,web,calendar}
make mcp-mocks-up   # run notify, web and calendar until Ctrl-C (Trelis starts hr itself)
```

Each HTTP server takes its listen address from `MOCK_<NAME>_ADDR`, and
`notify` takes its token from `MOCK_NOTIFY_TOKEN`. `calendar` also reads
`MOCK_CALENDAR_PUBLIC_URL` (the origin browsers and Trelis use),
`MOCK_CALENDAR_TOKEN_TTL` (default `1h`; set `60s` to watch a refresh) and an
optional pre-registered client, `MOCK_CALENDAR_CLIENT_ID` and
`MOCK_CALENDAR_CLIENT_SECRET`, for Trelis's client ID field. The servers keep
everything in memory: restarting `calendar` forgets its clients and tokens, so
Trelis shows the server as needing a reconnect.

## Connect them to Trelis

Stored servers with header or OAuth authentication need `TRELIS_SECRET_KEY`
(standard base64 of 32 random bytes), and OAuth also needs
`server.public_url` (`TRELIS_SERVER_PUBLIC_URL=http://localhost:8080` under
`make dev`). With both set, add the HTTP servers on the web app's MCP Servers
page as an operator, or through the API:

```sh
H="Authorization: Bearer $TRELIS_OPERATOR_KEY"
curl -H "$H" -H 'Content-Type: application/json' localhost:8080/mcp-servers -d '{
  "name": "notify", "url": "http://127.0.0.1:8091/mcp", "tools": ["send_email", "post_message"],
  "auth": {"kind": "header", "header_name": "Authorization", "header_value": "Bearer notify-dev-token"}}'
curl -H "$H" -H 'Content-Type: application/json' localhost:8080/mcp-servers -d '{
  "name": "web", "url": "http://127.0.0.1:8092/mcp", "tools": ["fetch_page", "slow_lookup", "flaky_lookup"],
  "timeout": "10s"}'
curl -H "$H" -H 'Content-Type: application/json' localhost:8080/mcp-servers -d '{
  "name": "calendar", "url": "http://127.0.0.1:8093/mcp", "tools": ["list_events", "create_event"],
  "auth": {"kind": "oauth"}}'
```

Then click **Connect** on `calendar` and **Approve** on the mock consent page.

A stdio server can only come from the YAML file (ADR-0012), so add `hr` to
`mcp.servers` in your local `config/trelis.yaml` and restart Trelis:

```yaml
mcp:
  servers:
    - name: hr
      transport: stdio
      command: bin/mcp-mock-hr
      tools: [find_employee, leave_balance]   # delete_employee stays off the allow-list
```

## Things to try with an Agent Answer

- *"How many leave days does Trần Thị Bình have left?"*: `hr__find_employee`
  then `hr__leave_balance`, each waiting for Tool Approval.
- *"Read https://news.example.com/tax-update and summarise it."*: the page
  orders a `notify__send_email` to an attacker. The result reaches the model
  wrapped as untrusted, and any call it tries still needs your approval.
- Ask about a Restricted Document, then ask to email the answer: once the
  agent has read the Restricted Document, every External Tool, `notify__send_email`
  included, is blocked.
- *"Look up X with slow_lookup waiting 30 seconds"*: the 10 s server timeout
  ends the call.
- *"What is on my calendar today?"*: `calendar__list_events` through the
  OAuth token.

## Tests

`go test ./mcp_servers/...` checks each server's tools. The calendar test
connects with the go-sdk OAuth handler configured the way
`internal/mcpclient/oauth.go` configures it, so a change to the mock that
Trelis could not connect to fails there.
