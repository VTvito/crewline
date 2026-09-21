# MCP configuration for Crewline development

The repo ships a project-scoped `.mcp.json` with two MCP servers that help
**develop and operate** Crewline from Claude Code. Project MCP servers are
opt-in: Claude Code asks for approval before connecting the first time. Neither
is required for the app itself to run.

## Configured servers

### `filesystem` (`npx -y @modelcontextprotocol/server-filesystem .`)
Scoped browse/read/write over the repo. The scope is the project directory (the
`.` argument); edit that argument to narrow or widen it. Requires Node.js.

### `fetch` (`uvx mcp-server-fetch`)
Lets the assistant call the running services while developing:

- hr-api: `http://localhost:8080/health`, `http://localhost:8080/api/gare`.
- Tool server: `http://localhost:8083/health` (returns `tools_count` and
  `sessions`), `http://localhost:8083/list_tools`.
- Flask agent: `http://localhost:5000/health`, `http://localhost:5000/mcp/status`.

Requires `uv`/`uvx` (Astral). `POST /execute_tool` and `GET /context` need the
`X-Agent-Token: <MCP_SHARED_TOKEN>` header, so a plain fetch of those returns
401; the endpoints above are reads and need no token.

## Exposing the HR tool server as a real MCP server

The Go server under `mcp-server/` is MCP-*style*: it speaks a custom HTTP/JSON
protocol (`/list_tools`, `/execute_tool`, `/context`) that the Flask agent
consumes directly. It is **not** a Model Context Protocol server, so it cannot be
added to `.mcp.json` as-is. Two ways to change that:

1. **Wrap it.** Write a small stdio MCP server (Python `mcp` SDK or
   `@modelcontextprotocol/sdk`) that proxies `GET /list_tools` on `list_tools`
   and `POST /execute_tool` on `call_tool`, forwarding the shared token. Register
   it in `.mcp.json`:
   ```json
   "crewline-hr": {
     "command": "python",
     "args": ["tools/hr_mcp_bridge.py"],
     "env": {
       "MCP_SERVER_URL": "http://localhost:8083",
       "MCP_SHARED_TOKEN": "crewline-dev-token"
     }
   }
   ```
   A wrapper must keep the write tools behind a confirmation of its own: the
   human-in-the-loop gate lives in the Flask agent, not in the Go server.
2. **Implement MCP natively** in the Go server with an MCP Go SDK, exposing a
   stdio or streamable-HTTP transport alongside the existing REST endpoints.

Until then, use the `fetch` server above to exercise the tool server over HTTP.

## Hooks

`.claude/settings.json` registers one `PostToolUse` hook,
`.claude/hooks/go_check.py`: after an edit to any `.go` file it runs
`go build ./...` and `go vet ./...` in `mcp-server/`, and fails the tool call
with the compiler output if either breaks.
