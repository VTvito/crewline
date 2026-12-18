---
name: rebuild-mcp
description: Build, vet, test and restart the Go tool server after editing mcp-server/. Use after changing tool definitions or handlers in tool_server.go.
---

# Rebuild and restart the Go tool server

Run this after any edit under `mcp-server/`.

## Steps

1. **Build, vet, test:**
   ```
   cd mcp-server && go build ./... && go vet ./... && go test ./...
   gofmt -l .        # must print nothing
   ```
   Fix errors before restarting: a server that does not build fails
   `start-demo`'s check with a confusing "tools not available" message.
   `TestEnumsCoverSeedData` reads `../staffing-api/seed/*.json` and checks that
   every parameter `Enum` still matches the seeded data.

2. **Restart** the running server: stop the process listening on `:8083`, then
   start it again with the shared secrets set — it refuses to start without
   `MCP_SHARED_TOKEN`:
   ```
   $env:MCP_SHARED_TOKEN='crewline-dev-token'
   $env:STAFFING_API_TOKEN='crewline-dev-token'
   cd mcp-server; go run . serve
   ```

3. **Smoke-test the change:**
   - `GET http://localhost:8083/health` → `{"status":"ok","tools_count":15,...}`.
   - `GET http://localhost:8083/list_tools` → the tool you changed appears with
     the expected parameters, each carrying a `description`.
   - Exercise it:
     ```
     POST http://localhost:8083/execute_tool
     X-Agent-Token: crewline-dev-token
     Content-Type: application/json
     {"tool":"<name>","params":{"session_id":"test", ...}}
     ```
     Expect `success: true`, or `success: false` with a `code`
     (`validation_error`, `not_found`, `upstream_error`, `unknown_tool`).
     Without the header the answer is HTTP 401 `unauthorized`.

## When you changed a tool's parameters
Flask discovers tools at runtime, so no Python change is needed — but it caches
`/list_tools` for `TOOLS_CACHE_TTL` seconds (60 by default), so wait that long or
restart Flask. For array-of-objects parameters, set the `Items` JSON schema on
the Go `Param`, otherwise the model is told the array holds strings. Do not
rename an existing tool or parameter: the system prompts and the UI use them.
