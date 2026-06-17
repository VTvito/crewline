---
name: rebuild-mcp
description: Build, vet, and restart the Go MCP server after editing mcp-server/. Use after changing tool definitions or handlers in mcp_hr_server.go.
---

# Rebuild & restart the Go MCP server

Run this after any edit under `mcp-server/`.

## Steps

1. **Build & vet** (catches the most common breakages):
   ```
   cd mcp-server && go build ./... && go vet ./...
   ```
   Fix any errors before restarting. A non-building server will fail
   `start-demo`'s health check with a confusing "tools not available" message.

2. **Restart** the running server:
   - Stop the process listening on `:8083` (find the PID by port, stop it).
   - Start fresh: `cd mcp-server && go run . hrserver`.

3. **Smoke-test** the change:
   - `GET http://localhost:8083/health` → expect healthy.
   - `GET http://localhost:8083/list_tools` → confirm the tool you changed appears
     with the expected parameters.
   - For a tool that calls Microcks, exercise it via
     `POST http://localhost:8083/execute_tool` with
     `{"tool":"<name>","parameters":{...,"session_id":"test"}}` and confirm
     `success: true`.

## When you changed a tool's parameters
The Flask side discovers tools dynamically, so no Python change is needed — but
restart Flask too if it caches tools for the session. For array-of-objects
params, make sure the Go `Param` carries the `Items` JSON schema so the LLM
receives the correct element shape.
