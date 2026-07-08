---
name: stop-demo
description: Stop all SkillMatch demo services (Flask agent, Go MCP server, hr-api). Use when asked to stop, shut down, or tear down the app/demo.
---

# Stop the SkillMatch demo stack

1. **Preferred:** from the repo root run `./stop-demo.ps1`, which stops the Flask
   MCP, and hr-api processes gracefully.

2. **Manual fallback:**
   - Stop the Flask process listening on `:5000` and the MCP process on `:8083`
     (find them via the listening port and stop that PID).
   - hr-api: stop the process listening on :8080.

3. Confirm nothing is still listening on `:5000`, `:8083`, or `:8080` and report
   what was stopped.

Do not delete Docker volumes or the hr-api SQLite data unless explicitly asked — a
plain `docker-compose down` (no `-v`) is enough to stop the demo.
