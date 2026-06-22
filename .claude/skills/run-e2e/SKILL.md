---
name: run-e2e
description: Bring up the whole stack with docker compose and run end-to-end smoke checks (Microcks health, spec import, Flask /health, /models, a real /chat), then tear down. Use to validate that the Docker stack starts and works.
---

# End-to-end smoke test of the Docker stack

Validates that `docker compose up --build` produces a working stack: Microcks
imports the 4 specs, Flask reaches the MCP server, and a real `/chat` flows all
the way to the mock APIs.

## Preconditions
- Docker Desktop running.
- `flask-agent/.env` exists with a valid key for the configured `LLM_PROVIDER`
  (`OPENAI_API_KEY` or `OPENROUTER_API_KEY`). The `/chat` step needs it; the rest
  of the stack boots without it. Never invent a key.

## Steps

1. **Build & start** from the repo root (the first build pulls Microcks and may
   take a few minutes):
   ```
   docker compose up --build -d
   ```

2. **Wait for health & import.** Confirm Microcks is healthy and the one-shot
   importer loaded all four specs:
   ```
   docker compose ps                      # microcks should be (healthy)
   docker compose logs microcks-importer  # expect 4x "... OK" + "Import complete."
   ```

3. **Smoke-check the endpoints:**
   - `GET http://localhost:5000/health` → `{"status":"healthy","mcp_healthy":true}`.
   - `GET http://localhost:8080/api/services` → at least 4 services (the HR APIs).
   - `GET http://localhost:5000/models` → provider, default model, and the list.

4. **Real `/chat` (end-to-end LLM → MCP tool → Microcks):**
   ```
   curl -s -X POST http://localhost:5000/chat \
     -H 'Content-Type: application/json' \
     -d '{"message":"Quante gare ci sono in totale?","lang":"it"}'
   ```
   Expect a non-error reply citing real tender ids (e.g. `TENDER-2025-001`), which
   proves the tool call reached the mock data.

5. **(Optional) app-level scripts** against the running stack:
   `pwsh tests/test-full-flow.ps1`, `tests/test-context-retention.ps1`.

6. **Tear down** (keep the chat-history volume):
   ```
   docker compose down            # add -v to also wipe the chat-data volume
   ```

## Notes
- If the importer logged a FAILED, Microcks likely wasn't healthy yet — re-run
  the importer service or `reimport-apis-clean.ps1`, or restart the stack.
- `/chat` errors with a clear in-chat message when the LLM key is missing/invalid;
  that means the stack is fine but the provider isn't configured.
