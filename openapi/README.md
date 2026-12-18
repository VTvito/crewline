# OpenAPI specs — contract and seed of `staffing-api`

The four specs in this folder play two roles:

1. **Contract**: they are the APIs that the `staffing-api/` service (Go + SQLite)
   implements under `http://localhost:8080/api`.
2. **Seed**: the richest `examples` of each spec are extracted into
   `staffing-api/seed/*.json` and loaded into the DB on first start (empty DB). From
   then on the DB (`STAFFING_DB_PATH`) is the source of truth and writes (`POST`/`PUT`)
   persist.

The Go tool server (`mcp-server/`) does not read the specs: it calls the
`staffing-api` routes directly. The conversation context (defined projects, last
engagements, last search results) stays in the tool server's session memory, separate
from the datastore.

## The domain

A consulting firm that staffs its **consultants** on client **engagements**. An
engagement in the pipeline lists the skills it needs and a staffing coverage (covered
or not, number of gaps). A role the firm cannot cover becomes a **staffing request**,
for which people are put forward as **proposals** (internal consultants or external
contractors). **Courses** close skill gaps by upskilling the people already on the
roster.

## Spec → endpoint → tool

| Spec | `staffing-api` endpoints | Tools of the Go server |
|------|--------------------------|------------------------|
| `engagements.yaml` | `GET /api/engagements`, `GET /api/engagements/{id}`, `POST /api/engagements`, `PUT /api/engagements/{id}` | `list_all_engagements`, `list_understaffed_engagements`, `analyze_skill_gap`, **`create_engagement`** |
| `consultants.yaml` | `GET /api/consultants`, `GET /api/consultants/{id}`, `POST /api/consultants`, `PUT /api/consultants/{id}/skills`, `PUT /api/consultants/{id}/availability` | `search_consultants`, `get_consultant_by_name`, **`update_consultant_availability`** |
| `training-catalog.yaml` | `GET /api/courses`, `GET /api/courses/{id}`, `GET /api/courses/recommendations`, `POST /api/courses/{id}/enrollments` | `get_course_recommendations`, **`enroll_consultants_in_course`** |
| `staffing-requests.yaml` | `GET /api/staffing-requests`, `GET /api/staffing-requests/{id}`, `POST /api/staffing-requests`, `GET/POST /api/staffing-requests/{id}/proposals` | `list_staffing_requests`, `get_staffing_request_details`, `list_staffing_proposals`, **`create_staffing_request`**, **`submit_staffing_proposal`** |
| — (session memory only) | none | `define_project_requirements` |

The tools in **bold** write (`mutating`) and need the user's confirmation
(human-in-the-loop) before they run; the current list is returned by
`GET http://localhost:8083/list_tools`. The gap analysis (`analyze_skill_gap`) is
computed by the tool server by crossing engagements and consultants:
`GET /api/engagements/{id}/gap` is described in the spec but is not served by
`staffing-api`.

The service stores documents as they are sent: it applies the defaults described in
each spec (ids, initial status, counters) but does not validate the `required` lists
of the request schemas.

## Sample dataset

Current seed (October 2026), all invented:

- **44 consultants** (`CON-10001..10044`), an international roster with skills,
  certifications, availability and one past engagement each. 29 are available, 15 are
  staffed until a date between December 2026 and January 2027. Skill levels are about
  40% expert / 40% intermediate / 20% junior.
- **15 engagements** (`ENG-2026-001..015`, expected start November 2026 – September
  2027) for fictional clients, across six practice areas.
- **18 courses** with sessions between November 2026 and February 2027.
- **15 open staffing requests** (`SR-2026-001..015`), each tied to an understaffed
  engagement through `engagement_reference`, with a daily-rate range in EUR.
- **96 proposals** (`PROP-2026-NNN`), one for each `proposals_received` declared by the
  requests: 29 internal consultants and 67 external contractors.

Names, client companies and e-mail addresses are fictional (`@example.com`).

### How the staffing coverage is derived

`staffing_coverage` is real, not decorative. A required skill counts as covered when
at least one consultant holds it at `expert` level and is free on or before the
engagement's `expected_start`; `gap_count` is the number of required skills that are
not covered, and `covered` is true when it is zero. With the seeded roster exactly one
engagement is fully covered (`ENG-2026-002`); the first one, `ENG-2026-001`, lacks
Kubernetes (the only expert is staffed until 1 December 2026) and Terraform (nobody
holds it at expert level).

## Regenerating the seed

After editing the `examples` in the specs:

```powershell
cd flask-agent; .\venv\Scripts\Activate.ps1; pip install pyyaml; cd ..
python staffing-api/seed/_extract.py        # rewrites staffing-api/seed/*.json
```

For each entity the script takes the longest array found under its key
(`consultants`, `engagements`, `courses`, `staffing_requests`, `proposals`), and the
output is deterministic: a second run produces identical files. To see the new seed in
`staffing-api` you need an empty DB (delete the `STAFFING_DB_PATH` file or the Docker
volume).

## curl examples

```bash
curl "http://localhost:8080/health"
curl "http://localhost:8080/api/engagements?priority=high"
curl "http://localhost:8080/api/engagements?covered=false"
curl "http://localhost:8080/api/engagements/ENG-2026-001"
curl "http://localhost:8080/api/consultants?skills=Azure,Kubernetes&available=true"
curl "http://localhost:8080/api/consultants/CON-10001"
curl "http://localhost:8080/api/courses?missing_skill=Kubernetes"
curl "http://localhost:8080/api/courses/recommendations?missing_skill=Azure"
curl "http://localhost:8080/api/staffing-requests?urgency=high"
curl "http://localhost:8080/api/staffing-requests/SR-2026-001/proposals"

# Writes need Content-Type: application/json and, when STAFFING_API_TOKEN is set
# (the default in compose and start-demo.ps1), the X-Agent-Token header; otherwise
# 415 or 401. Idempotency-Key is optional: repeating the same key makes staffing-api
# return the stored response without writing again.
curl -X PUT "http://localhost:8080/api/consultants/CON-10001/availability" \
  -H "Content-Type: application/json" \
  -H "X-Agent-Token: crewline-dev-token" \
  -H "Idempotency-Key: demo-1" \
  -d '{"available": false, "available_from": "2027-01-15", "current_engagement": "Cloud Migration Program"}'
```

In normal use writes always go through the tool server after the human confirmation:
calling `:8080` by hand is only useful for tests.

## Tests

- `tests/*.http` — ready-made requests for the VS Code REST Client (one file per
  spec).
- `tests/Test-StaffingApi.ps1` — PowerShell suite against `staffing-api`
  (`powershell -File openapi/tests/Test-StaffingApi.ps1 -StaffingApiUrl http://localhost:8080 -Token crewline-dev-token`).
  POST/PUT write to the DB: use a throwaway DB.

How `staffing-api` fits into the rest: [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md).
