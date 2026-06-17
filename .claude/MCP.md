# MCP configuration for SkillMatch development

This repo ships a project-scoped `.mcp.json` (repo root) with MCP servers that
help **develop and operate** SkillMatch from Claude Code. Project MCP servers are
opt-in: Claude Code asks for approval before connecting the first time.

## Configured servers

### `filesystem` (`npx -y @modelcontextprotocol/server-filesystem .`)
Scoped browse/read/write over the repo — handy for navigating the OpenAPI specs,
Go server, and Flask agent. Scope is the project directory (the `.` argument);
edit that argument to narrow or widen it.
- Requires Node.js (`npx`).

### `fetch` (`uvx mcp-server-fetch`)
Lets the assistant call the running HTTP services while developing/testing:
- Microcks: `http://localhost:8080/api/health`, `.../api/services`, and the
  mocked HR endpoints.
- Go MCP server: `http://localhost:8083/health`, `.../list_tools`.
- Flask agent: `http://localhost:5000/mcp/status`.
- Requires `uv`/`uvx` (Astral). If you prefer, replace with the Node fetch
  server: `npx -y @modelcontextprotocol/server-fetch`.

> These servers help you inspect and drive the stack; they are **not** required
> for the app itself to run.

## Exposing the HR server as a real MCP server

The Go server under `mcp-server/` is named "MCP" but currently speaks a **custom
HTTP/JSON protocol** (`/list_tools`, `/execute_tool`, `/context`), which the
Flask agent consumes directly. It is **not** a Model Context Protocol server, so
it cannot be wired into `.mcp.json` as-is.

To make the HR tools callable from any MCP client (Claude Code, Claude Desktop):

1. **Wrap it (lowest effort):** write a small stdio MCP server (Python
   `mcp` SDK or `@modelcontextprotocol/sdk`) that, on `list_tools`, proxies
   `GET http://localhost:8083/list_tools` and maps each tool to an MCP tool, and
   on `call_tool` proxies `POST http://localhost:8083/execute_tool`. Register it
   in `.mcp.json`:
   ```json
   "skillmatch-hr": {
     "command": "python",
     "args": ["tools/hr_mcp_bridge.py"],
     "env": { "MCP_SERVER_URL": "http://localhost:8083" }
   }
   ```
2. **Or implement MCP natively** in the Go server using an MCP Go SDK and expose
   a stdio or streamable-HTTP transport alongside the existing REST endpoints.

Until then, use the `fetch` server above to exercise the HR server over HTTP.
