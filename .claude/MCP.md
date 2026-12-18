# MCP configuration for Crewline development

The repo ships **no** project-scoped `.mcp.json`: nothing here needs an MCP
server to be developed, and a tracked one would ask every contributor to approve
servers (and install their runtimes) on clone. Claude Code's built-in file and
shell tools cover the repo; personal MCP servers belong in your user scope.

## Poking the running services

With the stack up, the read endpoints need no token:

- staffing-api: `http://localhost:8080/health`,
  `http://localhost:8080/api/engagements`.
- Tool server: `http://localhost:8083/health` (returns `tools_count` and
  `sessions`), `http://localhost:8083/list_tools`.
- Flask agent: `http://localhost:5000/health`, `http://localhost:5000/mcp/status`.

`POST /execute_tool` and `GET /context` need the
`X-Agent-Token: <MCP_SHARED_TOKEN>` header, so a plain request to those returns
401.

## Exposing the tool server as a real MCP server

The Go server under `mcp-server/` is MCP-*style*: it speaks a custom HTTP/JSON
protocol (`/list_tools`, `/execute_tool`, `/context`) that the Flask agent
consumes directly. It is **not** a Model Context Protocol server, so it cannot be
added to an `.mcp.json` as-is. Two ways to change that:

1. **Wrap it.** Write a small stdio MCP server (Python `mcp` SDK or
   `@modelcontextprotocol/sdk`) that proxies `GET /list_tools` on `list_tools`
   and `POST /execute_tool` on `call_tool`, forwarding the shared token. Register
   it in a `.mcp.json` at the repo root:
   ```json
   "crewline-tools": {
     "command": "python",
     "args": ["tools/mcp_bridge.py"],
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

Until then, exercise the tool server over HTTP with the endpoints above.

## Hooks

`.claude/settings.json` registers two hooks.

`.claude/hooks/commit_gate.py` (`PreToolUse`) runs `tools/scrub-check.ps1` before
a `git commit` and blocks it when the residue gate finds something. If the gate
cannot run (no PowerShell, for instance) the commit goes through with a warning;
CI runs the same gate.

`.claude/hooks/go_check.py` (`PostToolUse`): after an edit to a `.go` file it runs
`go build ./...` and `go vet ./...` in the Go module that owns the file
(`staffing-api/` or `mcp-server/`) and checks that the file is gofmt-formatted,
and returns the errors to the model if any of them fails. It needs Python 3 (`python` or `python3`) and Go on the PATH;
without Go it does nothing.
