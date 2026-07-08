---
name: run-e2e
description: Bring up the whole stack with docker compose and run end-to-end smoke checks (hr-api health, Flask /health, /models, a real /chat), then tear down. Use to validate that the Docker stack starts and works.
---

# End-to-end smoke test of the Docker stack

Validates that `docker compose up --build` produces a working stack: hr-api seeds
its SQLite from the OpenAPI examples, Flask reaches the MCP server, and a real
`/chat` flows all the way to hr-api.

## Preconditions
- Docker Desktop running.
- `flask-agent/.env` exists with a valid key for the configured `LLM_PROVIDER`
  (`OPENAI_API_KEY` or `OPENROUTER_API_KEY`). The `/chat` step needs it; the rest
  of the stack boots without it. Never invent a key.

## Steps

1. **Build & start** from the repo root (the first build compiles the Go
   services and may take a few minutes):
   ```
   docker compose up --build -d
   ```

2. **Wait for services.** Confirm the three services are up:
   ```
   docker compose ps                # hr-api, mcp-server, flask-agent
   docker compose logs hr-api       # expect "seed: loaded N rows ..." then "listening"
   ```

3. **Smoke-check the endpoints:**
   - `GET http://localhost:5000/health` → `{"status":"healthy","mcp_healthy":true}`.
   - `GET http://localhost:8080/api/gare` → `{"tenders":[...],"totale":15}` (seeded).
   - `GET http://localhost:5000/models` → provider, default model, and the list.

4. **Real `/chat` (end-to-end LLM → MCP tool → hr-api):**
   ```
   curl -s -X POST http://localhost:5000/chat \
     -H 'Content-Type: application/json' \
     -d '{"message":"Quante gare ci sono in totale?","lang":"it"}'
   ```
   Expect a non-error reply citing real tender ids (e.g. `TENDER-2025-001`), which
   proves the tool call reached hr-api's data.

5. **(Optional) streaming + write/HITL checks:**
   - `POST http://localhost:5000/chat/stream` returns `text/event-stream` (SSE).
   - A write request (e.g. "apri una posizione per Data Engineer…") returns
     `requires_confirmation`; confirm via `POST /chat/confirm`.

6. **(Optional) app-level scripts** against the running stack:
   `pwsh tests/test-full-flow.ps1`, `tests/test-context-retention.ps1`.

7. **Tear down** (keep the data volumes):
   ```
   docker compose down            # add -v to also wipe chat-data + hr-api-data
   ```

## Notes
- hr-api seeds only an empty DB; on restart it keeps the durable `hr-api-data`
  volume, so writes from a previous run persist.
- `/chat` errors with a clear in-chat message when the LLM key is missing/invalid;
  that means the stack is fine but the provider isn't configured.
