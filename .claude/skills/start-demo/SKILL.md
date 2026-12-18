---
name: start-demo
description: Start the full Crewline demo stack (staffing-api, Go tool server, Flask agent) and verify each service is healthy. Use when asked to run, launch, or boot the app/demo.
---

# Start the Crewline demo stack

Bring up the three services in order and confirm health before reporting success.

## Preconditions
- Go 1.25+ and Python 3.10+ installed. On Windows, Go may not be on PATH in an
  open shell; `C:\Program Files\Go\bin\go.exe` works.
- `flask-agent/.env` exists with a valid key for the configured `LLM_PROVIDER`
  (`OPENAI_API_KEY` or `OPENROUTER_API_KEY`). If it is missing, copy
  `flask-agent/.env.example` and tell the user to fill in the key — never invent
  one.
- The tool server **refuses to start without `MCP_SHARED_TOKEN`**, and
  staffing-api rejects writes without `STAFFING_API_TOKEN`. `start-demo.ps1`
  reads both from `flask-agent/.env` (default `crewline-dev-token`) and exports
  them to all three processes; when starting by hand, set them yourself in every
  shell.

## Steps

1. **Preferred — the repo orchestrator.** From the repo root:
   `powershell -NoProfile -ExecutionPolicy Bypass -File start-demo.ps1`.
   It starts staffing-api, the tool server and Flask in separate windows, waits
   for health, checks that the tool server lists its tools, and opens the
   browser. It ends on a keypress, so in a non-interactive session use step 2
   instead.

2. **Manual path.** In three shells, each with `MCP_SHARED_TOKEN` and
   `STAFFING_API_TOKEN` set to the same value:
   - staffing-api: `cd staffing-api && go run .` — poll
     `http://localhost:8080/health`.
   - tool server: `cd mcp-server && go run . serve` — poll
     `http://localhost:8083/health`, which returns
     `{"status":"ok","tools_count":15,"sessions":N}`.
   - Flask: `cd flask-agent`, activate the venv (`venv` or `.venv`), then
     `python app.py` — poll `http://localhost:5000/health`, which is 200 only
     when the tool server answers (`mcp_healthy: true`), 503 otherwise.

3. **Report** the three URLs: UI `http://localhost:5000`, tool server
   `http://localhost:8083/health`, staffing-api
   `http://localhost:8080/health`.

## Notes
- Docker alternative: `docker compose up --build` from the repo root (same
  ports, tokens injected by compose).
- Flask binds `127.0.0.1` by default; `FLASK_HOST=0.0.0.0` exposes it on the
  network — only when intended.
- If `/list_tools` returns fewer than 15 tools, the Go server failed to start or
  to build: check its window for the error.
