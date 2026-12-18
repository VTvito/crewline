---
name: run-e2e
description: Bring up the whole Crewline stack with docker compose and run end-to-end smoke checks (health, token gate, seeded data, a real /chat), then tear down. Use to validate that the Docker stack starts and works.
---

# End-to-end smoke test of the Docker stack

Checks that `docker compose up --build` produces a working stack: staffing-api
seeds its SQLite from the OpenAPI examples, the tool server answers only with
the shared token, Flask reaches it, and a real `/chat` turn goes all the way to
staffing-api.

## Preconditions
- Docker Desktop running, with a few GB free on the disk holding its image
  store (three images, roughly 290 MB total, but the build needs more).
- `flask-agent/.env` exists with a valid key for the configured `LLM_PROVIDER`
  (`OPENAI_API_KEY` or `OPENROUTER_API_KEY`). Compose requires the file; only
  step 4 needs the key to be real. Never invent a key, never print it.

## Steps

1. **Build and start** from the repo root (the first build compiles both Go
   services and takes a few minutes):
   ```
   docker compose up --build -d
   ```
   The compose project is named `crewline`, so the images and containers are
   `crewline-staffing-api`, `crewline-mcp-server`, `crewline-flask-agent`.

2. **Wait for the services:**
   ```
   docker compose ps
   docker compose logs staffing-api  # seed line, then the listening line
   ```

3. **Smoke-check the endpoints:**
   - `GET http://localhost:5000/health` → `{"status":"healthy","mcp_healthy":true}`.
   - `GET http://localhost:8083/health` → `{"status":"ok","tools_count":15,...}`.
   - `GET http://localhost:8080/api/engagements` →
     `{"engagements":[...],"total":15}`, ids `ENG-2026-001` and up.
   - `POST http://localhost:8083/execute_tool` **without** `X-Agent-Token` → 401;
     with `X-Agent-Token: crewline-dev-token` and
     `{"tool":"list_all_engagements","params":{"session_id":"smoke"}}` →
     `success: true`.
   - `GET http://localhost:5000/models` → provider, default model, list.

4. **Real `/chat`** (LLM → tool → staffing-api), one call, so one turn of
   credit:
   ```
   curl -s -X POST http://localhost:5000/chat \
     -H 'Content-Type: application/json' \
     -d '{"message":"How many engagements are there in total?","lang":"en"}'
   ```
   Expect a reply citing real ids (`ENG-2026-...`), which proves the tool call
   reached staffing-api's data.

5. **Optional — streaming and the write gate:**
   - `POST /chat/stream` returns `text/event-stream`, starting with `event: meta`.
   - A write request ("open a staffing request for a Data Engineer...") answers
     `requires_confirmation` with a `pending_action.token`; decide it with
     `POST /chat/confirm {"token":"...","confirmed":false}` (use `true` only if a
     real write is wanted). Replaying the same token → 409, unknown token → 404.
   - `GET /audit?limit=5` shows the decision; `GET /conversations/<id>/trace`
     shows the turn's events.

6. **Optional — the PowerShell flows** against the running stack (they make
   several real LLM calls):
   `powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-full-flow.ps1`.

7. **Tear down**, keeping the data:
   ```
   docker compose down      # add -v to also wipe staffing-api-data + chat-data
   ```

## Notes
- staffing-api seeds only an empty DB. With the `staffing-api-data` volume kept,
  writes from a previous run are still there, so counts can exceed the seeded 15.
- `/chat` answers with a clear in-chat message when the LLM key is missing or
  invalid: that means the stack is fine and the provider is not configured.
- A build failing on a checksum after an out-of-disk error is stale build cache:
  `docker builder prune -af`, then build again.
