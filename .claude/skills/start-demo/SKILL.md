---
name: start-demo
description: Start the full SkillMatch demo stack (hr-api, Go MCP server, Flask agent) and verify each service is healthy. Use when asked to run, launch, or boot the app/demo.
---

# Start the SkillMatch demo stack

Bring up all three services in order and confirm health before reporting success.

## Preconditions
- Go installed (hr-api and the MCP server run via `go run`).
- `flask-agent/.env` exists with at least `OPENAI_API_KEY`. If missing, copy
  `flask-agent/.env.example` to `flask-agent/.env` and tell the user to fill in
  the key — do not invent one.
- Go and Python installed.

## Steps

1. **Preferred path — use the repo orchestrator.** From the repo root run
   `./start-demo.ps1`. It starts hr-api, the MCP server, and Flask in separate
   windows, waits for health, and opens the browser. It is interactive (waits for
   a keypress at the end), so if running non-interactively, start the services
   manually instead (step 2).

2. **Manual path (non-interactive / CI-like):**
   - hr-api: `cd hr-api && go run .`, then poll
     `http://localhost:8080/api/health` until it responds.
   - If fewer than 4 APIs are loaded (`GET http://localhost:8080/api/services`),
     run the `reimport-apis` skill.
   - MCP server: `cd mcp-server && go run . hrserver` (background). Poll
     `http://localhost:8083/health` and `http://localhost:8083/list_tools`.
   - Flask: `cd flask-agent`, activate the venv (`.venv` or `venv`), then
     `python app.py`. Poll `http://localhost:5000/mcp/status`.

3. **Verify** all three respond, then report the URLs:
   - hr-api `http://localhost:8080/health`, MCP `http://localhost:8083`,
     Flask UI `http://localhost:5000`.

## Notes
- Default Flask bind is `127.0.0.1`. To expose on the network, set
  `FLASK_HOST=0.0.0.0` in `.env` (only when intended).
- If `list_tools` returns fewer tools than expected, the Go server likely failed
  to start — check its window/output for a build error.
