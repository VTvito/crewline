# Crewline — tool server (Go)

The "MCP-style" server of Crewline. It exposes the staffing tools (read and write)
that the Flask agent discovers at runtime and lets the model call. It speaks plain
HTTP JSON (not the raw MCP protocol), keeps the per-session tool memory in RAM and
forwards every data access to **staffing-api** (REST + SQLite). The authoritative
tool list is always `GET /list_tools`; the table below is a guide.

```
Flask agent ──GET /list_tools, POST /execute_tool──▶ tool server (:8083) ──REST──▶ staffing-api (:8080)
```

## Run

```powershell
cd mcp-server
$env:MCP_SHARED_TOKEN = "crewline-dev-token"      # required: the server refuses to start without it
$env:STAFFING_API_TOKEN = "crewline-dev-token"    # the value staffing-api was started with, or writes get 401
go run . serve               # port 8083 (MCP_PORT)
go build ./... ; go vet ./... ; go test ./...
```

`serve` is the only subcommand (`main.go`). With Docker, `docker compose up --build`
from the repo root starts it (distroless image; `STAFFING_API_URL`,
`STAFFING_API_TOKEN` and `MCP_SHARED_TOKEN` are injected by compose).

## Tools

Every tool takes `session_id` (injected by the orchestrator; the model never sets it).
Write tools carry `mutating: true`: Flask runs them only after the **human
confirmation** (human-in-the-loop) and adds `idempotency_key`.

| Tool | Kind | What it does |
|---|---|---|
| `define_project_requirements` | read (session) | Saves a project's roles and skills in the session for later references. Does not touch staffing-api. |
| `search_consultants` | read | Searches consultants by `skills` (any of them), `available` and `role`. No filters: everyone. |
| `get_consultant_by_name` | read | Finds consultants by `first_name` and/or `last_name` (exact match, case-insensitive). |
| `analyze_skill_gap` | read | Coverage of one engagement (`ENG-YYYY-NNN`): missing skills, up to 10 consultants ranked by required skills held, courses for the first missing skill. |
| `get_course_recommendations` | read | Catalog courses that teach `missing_skill`. |
| `list_all_engagements` | read | Every engagement with required skills and staffing coverage; saved in the session ("the third engagement"). |
| `list_understaffed_engagements` | read | Only the engagements with incomplete coverage (`staffing_coverage.covered = false`). |
| `list_staffing_requests` | read | Staffing requests, filterable by `status` (`open\|closed\|on_hold`) and `urgency` (`high\|medium\|low`). |
| `get_staffing_request_details` | read | Full record of one staffing request (`SR-YYYY-NNN`). |
| `list_staffing_proposals` | read | Proposals received for a staffing request, with match score and status. |
| `create_staffing_request` | **write** | Opens a new staffing request (role, skills, office, urgency, contract type, daily rate range). |
| `enroll_consultants_in_course` | **write** | Enrolls 1-50 consultants in a course (`COURSE-<TOPIC>-NNN`). |
| `update_consultant_availability` | **write** | Marks a consultant as staffed or free, with a date and the current engagement. |
| `create_engagement` | **write** | Registers a new engagement. It starts as `planned` with nobody assigned: every required skill counts as a gap, so it is uncovered unless it lists no skills. |
| `submit_staffing_proposal` | **write** | Proposes a person for an existing staffing request (initial status `submitted`). |

Ids are assigned by staffing-api (`ENG-2026-016`, `SR-2026-016`, `PROP-2026-097`,
`CON-NNNNN`): the model must not invent them.

## HTTP contract

### `GET /list_tools`

Every parameter carries a `description` and, where useful, `enum`, `format`,
`example` and `items` (the schema of array-of-objects parameters). Flask converts
them to JSON Schema for the model.

```json
{
  "tools": [
    {
      "name": "create_engagement",
      "description": "Register a new client engagement in the pipeline ...",
      "mutating": true,
      "parameters": [
        {"name": "session_id", "type": "string", "required": true, "description": "Conversation session id. ..."},
        {"name": "engagement_name", "type": "string", "required": true, "description": "Name of the engagement. Max 2000 chars.", "example": "Payments Platform Modernization"},
        {"name": "expected_start", "type": "string", "required": false, "description": "Expected start date.", "format": "YYYY-MM-DD", "example": "2027-03-15"},
        {"name": "priority", "type": "string", "required": false, "description": "Business priority.", "enum": ["high", "medium", "low"], "example": "high"}
      ]
    }
  ]
}
```

### `POST /execute_tool`

The header `X-Agent-Token: <MCP_SHARED_TOKEN>` is required (the same goes for
`GET /context`). The server **refuses to start** without `MCP_SHARED_TOKEN`: an open
`:8083` would let anyone run a write tool and skip the human confirmation. To force
dev mode without a token: `ALLOW_INSECURE_TOOL_SERVER=true`. Maximum body 1 MiB.

```http
POST /execute_tool
X-Agent-Token: crewline-dev-token
Content-Type: application/json

{"tool": "create_engagement",
 "params": {"session_id": "c1f2a7e0-...", "idempotency_key": "4b1d-...",
            "engagement_name": "Cloud Migration", "priority": "high", "required_skills": ["Azure"]}}
```

Success:

```json
{"success": true, "result": {"message": "Engagement 'Cloud Migration' created", "record": {"engagement_id": "ENG-2026-016", "...": "..."}}}
```

Failure (always HTTP 200, except `unauthorized`, which is HTTP 401):

```json
{"success": false, "code": "validation_error",
 "error": "validation failed: expected_start: must be a date in the format YYYY-MM-DD (got \"2026-13-01\")"}
```

| `code` | When |
|---|---|
| `validation_error` | missing or invalid parameters (enum, `YYYY-MM-DD` dates, e-mail, `daily_rate_min <= daily_rate_max`, `match_score` 0-100, strings <= 2000 chars, arrays <= 50 items, malformed ids, missing `session_id`), or HTTP 400 from staffing-api. Every bad field is listed in the message. |
| `not_found` | the entity does not exist (HTTP 404 from staffing-api, or unknown engagement). |
| `upstream_error` | staffing-api unreachable, invalid response, or another non-2xx status (e.g. 409 id already exists, 5xx). |
| `unauthorized` | `X-Agent-Token` missing or wrong (HTTP 401). |
| `unknown_tool` | no tool with that name. |
| `internal` | anything else. |

**Idempotency.** For write tools Flask sends `params.idempotency_key` (the pending
action token). The server **strips it from the body** and forwards it to staffing-api
as the `Idempotency-Key` header on POST/PUT: a second call with the same key gets the
same response without a second write.

**Audit.** Every write produces one log line `AUDIT {"event":"write_audit", "ts",
"session_id", "tool", "idempotency_key", "staffing_api_status", "outcome", "fields",
"ids"}`: field names and ids only, never people's names or e-mails. The request log
also masks `first_name`, `last_name`, `full_name`, `email` and `phone`
(`redactParams()`).

### `GET /context?session_id=<id>`

The session's tool memory (defined projects, last engagement list, last consultant
search in condensed form). An unknown session answers **404**
`{"error": "unknown session"}` and is **not** created. Without `session_id`:
`{"total_sessions", "sessions": [...]}`.

```json
{"id": "c1f2a7e0-...", "projects": {}, "last_queried_engagements": [{"engagement_id": "ENG-2026-001", "...": "..."}],
 "last_search_results": [{"id": "CON-10001", "first_name": "...", "last_name": "...", "role": "...", "top_skills": ["Azure", "Cloud Architecture"]}],
 "created_at": "2026-09-19T10:00:00Z", "last_activity": "2026-09-19T10:05:00Z"}
```

### `GET /health`

```json
{"status": "ok", "tools_count": 15, "sessions": 3}
```

## Sessions

Sessions live in RAM, keyed by Flask's `conversation_id`. Limits: when
`MAX_SESSIONS` is reached the least-recently-active session is evicted (LRU);
sessions idle for longer than `SESSION_TTL_MIN` are cleaned up in the background;
saved lists (engagements, search results) are truncated to `MAX_SESSION_RESULTS`.
A restart loses the tool memory (business data stays in staffing-api).

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `MCP_PORT` | `8083` | HTTP port of the server. |
| `STAFFING_API_URL` | `http://localhost:8080` | Base URL of staffing-api. |
| `MCP_SHARED_TOKEN` | *(required)* | Secret shared with Flask: `/execute_tool` and `/context` require `X-Agent-Token`. In compose and `start-demo.ps1`: `crewline-dev-token`. |
| `ALLOW_INSECURE_TOOL_SERVER` | `false` | `true` starts the server without `MCP_SHARED_TOKEN` (development only). |
| `STAFFING_API_TOKEN` | *(empty)* | Forwarded to staffing-api as `X-Agent-Token`; must match the `STAFFING_API_TOKEN` of staffing-api. |
| `MAX_SESSIONS` | `500` | Maximum sessions in RAM (LRU eviction). |
| `SESSION_TTL_MIN` | `120` | Idle minutes after which a session is dropped. |
| `MAX_SESSION_RESULTS` | `50` | Maximum items saved per list in a session. |

## Adding or changing a tool

1. Definition in `toolDefinitions()` (`tool_server.go`): name, description (when to
   use it and what it returns), parameters with `Description`/`Enum`/`Format`/`Example`,
   `Mutating: true` for writes. Do not rename existing tools or parameters: Flask, the
   prompts and the UI refer to them.
2. Handler plus a case in `dispatch()`. Writes validate with `validator` before
   calling staffing-api and pass `idempotency_key` to `apiRequest`.
3. `go build ./... && go vet ./... && go test ./...` (the tests use a fake
   staffing-api, see `tool_server_test.go`). Flask needs no change: tools are
   discovered at runtime.

Overall context in [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md), how to extend the
system in [docs/DEVELOPMENT.md](../docs/DEVELOPMENT.md), conventions in
[CLAUDE.md](../CLAUDE.md).
