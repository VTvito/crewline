---
name: stop-demo
description: Stop all Crewline demo services (Flask agent, Go tool server, staffing-api). Use when asked to stop, shut down, or tear down the app/demo.
---

# Stop the Crewline demo stack

1. **Preferred:** from the repo root run
   `powershell -NoProfile -ExecutionPolicy Bypass -File stop-demo.ps1`. It stops
   whatever is listening on `:5000`, `:8083` and `:8080`, one port at a time,
   and reports what it stopped.

2. **Manual fallback:** find the process listening on each of those ports and
   stop that PID.

3. **If the stack was started with Docker:** `docker compose down` from the repo
   root. Do not add `-v` unless the user asks — that wipes the
   `staffing-api-data` and `chat-data` volumes, losing the staffing writes and
   the chat history.

Confirm nothing is still listening on `:5000`, `:8083` or `:8080`, then report
what was stopped.
