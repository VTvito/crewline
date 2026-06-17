---
name: reimport-apis
description: Re-import the OpenAPI specs in openapi/ into a running Microcks instance. Use after editing any openapi/*.yaml, or when Microcks shows missing/stale mock APIs.
---

# Re-import the HR mock APIs into Microcks

Use this whenever an `openapi/*.yaml` spec changes, or when `start-demo` reports
fewer than 4 loaded APIs.

## Preconditions
- Microcks is running and healthy: `GET http://localhost:8080/api/health`
  returns OK. If not, start it first (`cd microcks && docker-compose up -d`).

## Steps

1. From the repo root run `./reimport-apis-clean.ps1`. It uploads each spec as a
   Microcks artifact via `POST http://localhost:8080/api/artifact/upload`
   (multipart form field `file`):
   - `openapi/hr-employees.yaml`
   - `openapi/training-catalog.yaml`
   - `openapi/tender-planning.yaml`
   - `openapi/job-positions.yaml`

2. **Verify:** `GET http://localhost:8080/api/services` lists all four services
   and the import count reports `4/4`.

3. If a tool now returns "Invalid API response format" or an empty result, the
   mock example data in the edited spec likely changed shape — re-check the
   `examples` in that YAML against what the Go handler in
   `mcp-server/mcp_hr_server.go` expects.

## Notes
- Re-importing is idempotent: Microcks updates the existing service definition.
- Microcks must already be up; this skill does not start it.
