---
name: stop-demo
description: Stop all SkillMatch demo services (Flask agent, Go MCP server, Microcks containers). Use when asked to stop, shut down, or tear down the app/demo.
---

# Stop the SkillMatch demo stack

1. **Preferred:** from the repo root run `./stop-demo.ps1`, which stops the Flask
   and MCP processes and the Microcks containers gracefully.

2. **Manual fallback:**
   - Stop the Flask process listening on `:5000` and the MCP process on `:8083`
     (find them via the listening port and stop that PID).
   - Microcks: `cd microcks && docker-compose down`.

3. Confirm nothing is still listening on `:5000`, `:8083`, or `:8080` and report
   what was stopped.

Do not delete Docker volumes or the Microcks data unless explicitly asked — a
plain `docker-compose down` (no `-v`) is enough to stop the demo.
