# Development

How to run Crewline, how to extend it, and the conventions that keep the three services in
agreement. Architecture and reasoning: [ARCHITECTURE.md](ARCHITECTURE.md).

## 1. Repo layout

```
flask-agent/            Python: web UI, LLM orchestration, chat persistence
  app.py                routes, the single agent loop, HITL, trace/audit, compaction
  chat_store.py         SQLite: conversations, messages, turn_events, pending_actions, audit_log
  mcp_client.py         HTTP client for the tool server + tool-schema converter
  guardrails.py         injection detection, tool-output fence, prompt-leak check
  SYSTEM_PROMPT.it.md   system prompt, Italian   (see SYSTEM-PROMPT.md)
  SYSTEM_PROMPT.en.md   system prompt, English
  static/               UI: index.html, style.css, i18n.js, js/*.js (ES modules, no build)
  tests/                pytest, offline (fake LLM + fake tool server)
mcp-server/             Go: the tool server (15 tools) + in-RAM session context
  tool_server.go        tool definitions, handlers, HTTP routes
  main.go               entry point; the only subcommand is `serve`
staffing-api/           Go + SQLite: the stateful staffing REST service
  handlers.go           routes, write guard, idempotency middleware, query filters
  store.go              document store
  seed.go, seed/*.json  first-boot seed, generated from the OpenAPI examples
openapi/                the 4 API contracts + spec-level tests
tests/                  live smoke tests (PowerShell, real LLM calls)
tools/ui-eval/          Playwright UI check + mock backend + screenshot capture
tools/scrub-check.ps1   residue gate (see section 8)
docs/                   this documentation
```

## 2. Running

### Docker (all three services)

```bash
cp flask-agent/.env.example flask-agent/.env   # Windows: copy; then set your API key
docker compose up --build
# http://localhost:5000
```

Compose publishes 5000 (Flask), 8083 (tool server) and 8080 (staffing-api), injects the two
shared secrets into the right containers, and keeps the chat DB and the staffing DB on named
volumes. Stop with `docker compose down`, or `down -v` to discard the data.

### Local processes (Windows)

```powershell
.\start-demo.ps1     # starts staffing-api, the tool server and Flask, waits for health
.\stop-demo.ps1
```

`start-demo.ps1` reads `MCP_SHARED_TOKEN` and `STAFFING_API_TOKEN` from `flask-agent/.env`
(default `crewline-dev-token`) and passes them to the three child processes.

### Local processes, by hand

```powershell
cd staffing-api; go build ./...; $env:STAFFING_API_TOKEN="crewline-dev-token"; go run .
cd mcp-server;   go build ./...; $env:MCP_SHARED_TOKEN="crewline-dev-token"; $env:STAFFING_API_TOKEN="crewline-dev-token"; go run . serve
cd flask-agent;  python -m venv venv; .\venv\Scripts\Activate.ps1; pip install -r requirements.txt; python app.py
```

The tool server refuses to start without `MCP_SHARED_TOKEN` (see
[ARCHITECTURE.md](ARCHITECTURE.md#the-shared-secret-chain)).

## 3. Environment reference

### flask-agent (`flask-agent/.env`, copy from `.env.example`)

| Variable | Default | Meaning |
|---|---|---|
| `LLM_PROVIDER` | `openai` | `openai` (OpenAI/Azure/any compatible endpoint) or `openrouter` |
| `OPENAI_API_KEY` | — | Key for the `openai` provider |
| `OPENAI_BASE_URL` | provider default | Point at any OpenAI-compatible endpoint |
| `OPENROUTER_API_KEY` | — | Key for the `openrouter` provider |
| `OPENROUTER_BASE_URL` | `https://openrouter.ai/api/v1` | Rarely changed |
| `OPENROUTER_SITE_URL`, `OPENROUTER_APP_NAME` | — | Attribution headers sent to OpenRouter |
| `LLM_MODEL` | `gpt-4o-mini` (openai), `nvidia/nemotron-3.5-lightning:free` (openrouter) | Model used when the UI picker does not override it |
| `LLM_MODELS` | unset | Comma-separated fixed list; pins the picker and restricts requests to those ids |
| `OPENROUTER_LIVE_MODELS` | `true` | Populate the picker from the live OpenRouter catalog |
| `MODEL_CATALOG_TTL` | `3600` | Seconds the fetched catalog is cached |
| `MODEL_HEALTH_TTL` | `120` | Seconds each model's availability state is cached |
| `OPENAI_REQUEST_TIMEOUT` | `30` | Per-call provider timeout (seconds); one retry on 429/502/503 |
| `LLM_TEMPERATURE` | `0.2` | Sampling temperature |
| `LLM_MAX_TOKENS` | unset | Max completion tokens; unset = provider default |
| `STRICT_TOOL_SCHEMAS` | `false` | Send tool schemas with `strict:true` (many OpenRouter backends reject it) |
| `MAX_TOOL_CALL_ITERATIONS` | `10` | LLM rounds per turn |
| `MAX_TOOL_CALLS_PER_TURN` | `8` | Tool calls actually executed per turn |
| `TURN_TIME_BUDGET_S` | `120` | Wall-clock budget per turn |
| `TOOL_RESULT_MAX_CHARS` | `12000` | Tool results are truncated to this before reaching the model |
| `TOOLS_CACHE_TTL` | `60` | Seconds the discovered tool list is cached |
| `DISABLE_WRITE_TOOLS` | `false` | Read-only demo mode: mutating tools are hidden and refused |
| `PENDING_ACTION_TTL_S` | `600` | How long a confirmation stays valid |
| `HEARTBEAT_INTERVAL_S` | `15` | Seconds between SSE heartbeat frames |
| `MCP_SERVER_URL` | `http://localhost:8083` | Tool server base URL |
| `MCP_SHARED_TOKEN` | `crewline-dev-token` in compose | Sent as `X-Agent-Token`; must match the tool server |
| `STAFFING_API_TOKEN` | `crewline-dev-token` in compose | Documented here because compose injects it; only the Go services use it |
| `RATE_LIMIT_PER_MIN` | `30` | Requests per minute per browser on the chat routes; 0 disables |
| `LOG_FORMAT` | `text` | `text` or `json` (one JSON object per line) |
| `LOG_LEVEL` | `INFO` | Standard Python levels |
| `CHAT_DB_PATH` | `./data/chat.db` | Chat history database |
| `MAX_HISTORY_MESSAGES` | `20` | Messages sent to the model per turn |
| `COMPACT_THRESHOLD` | `30` | Un-summarized messages before auto-compaction; 0 disables |
| `APP_DEFAULT_LANG` | `en` | Server fallback language (`en` or `it`) |
| `FLASK_SECRET_KEY` | random per process | Set it explicitly outside a demo |
| `FLASK_HOST` | `127.0.0.1` | Set `0.0.0.0` only when you mean to expose the app |
| `FLASK_PORT` | `5000` | |

### mcp-server

| Variable | Default | Meaning |
|---|---|---|
| `MCP_PORT` | `8083` | HTTP port |
| `STAFFING_API_URL` | `http://localhost:8080` | staffing-api base URL |
| `MCP_SHARED_TOKEN` | — | Required to start; `X-Agent-Token` on `/execute_tool` and `/context` |
| `ALLOW_INSECURE_TOOL_SERVER` | `false` | `true` starts without a token (unauthenticated writes) |
| `STAFFING_API_TOKEN` | — | Sent to staffing-api as `X-Agent-Token` on every call; staffing-api checks it on writes |
| `MAX_SESSIONS` | `500` | In-RAM session cap; least-recently-active is evicted |
| `SESSION_TTL_MIN` | `120` | Idle minutes before a session is cleaned up |
| `MAX_SESSION_RESULTS` | `50` | Max items kept per cached list |

### staffing-api

| Variable | Default | Meaning |
|---|---|---|
| `STAFFING_API_PORT` | `8080` | HTTP port |
| `STAFFING_DB_PATH` | `data/staffing.db` | SQLite file; seeded on first boot if empty |
| `STAFFING_API_TOKEN` | unset | When set, mutating requests must carry `X-Agent-Token` |

## 4. The tool-server HTTP contract

Four endpoints, JSON over HTTP. This is what Flask speaks; it is not the MCP wire protocol
(see [adr/0001-http-json-tool-server-vs-native-mcp.md](adr/0001-http-json-tool-server-vs-native-mcp.md)).

### `GET /health`

```json
{"status": "ok", "tools_count": 15, "sessions": 3}
```

### `GET /list_tools`

No token required. Returns every tool with its parameters; each parameter carries
`description` and, where useful, `enum`, `format`, `example`, `items`.

```json
{"tools": [
  {"name": "create_engagement",
   "description": "Register a new client engagement ...",
   "mutating": true,
   "parameters": [
     {"name": "session_id", "type": "string", "required": true, "description": "..."},
     {"name": "engagement_name", "type": "string", "required": true, "description": "...", "example": "Payments Platform Modernization"},
     {"name": "priority", "type": "string", "required": false, "description": "...", "enum": ["high", "medium", "low"], "example": "high"}
   ]}
]}
```

`mcp_client.convert_to_openai_tools()` turns this into OpenAI function schemas: it drops
`session_id` (injected server-side), sets `additionalProperties: false`, and forwards
`description` / `enum` / `format` / `example` / `items` as-is.

### `POST /execute_tool`

Requires `X-Agent-Token: <MCP_SHARED_TOKEN>`. Request body max 1 MiB.

```http
POST /execute_tool
X-Agent-Token: crewline-dev-token
Content-Type: application/json

{"tool": "create_engagement",
 "params": {"session_id": "c1f2...", "idempotency_key": "4b1d...",
            "engagement_name": "Payments Platform Modernization", "priority": "high"}}
```

Success (the record is the one staffing-api stored; this request named no required skills, so
it starts as covered):

```json
{"success": true,
 "result": {"message": "Engagement 'Payments Platform Modernization' created",
            "record": {"engagement_id": "ENG-2026-016", "engagement_name": "Payments Platform Modernization",
                       "priority": "high", "status": "planned",
                       "staffing_coverage": {"covered": true, "gap_count": 0}}}}
```

Failure — always HTTP 200 with `success:false`, except a bad token which is HTTP 401:

```json
{"success": false, "code": "validation_error",
 "error": "validation failed: expected_start: must be a date in the format YYYY-MM-DD (got \"15/03/2027\")"}
```

| `code` | When |
|---|---|
| `validation_error` | missing or invalid parameters (enum, `YYYY-MM-DD` dates, e-mail, `daily_rate_min <= daily_rate_max`, string and array limits, malformed ids, missing `session_id`), or HTTP 400 from staffing-api. All offending fields are listed in the message. |
| `not_found` | the entity does not exist (404 from staffing-api, unknown engagement) |
| `upstream_error` | staffing-api unreachable, invalid response, or another non-2xx status (409, 5xx) |
| `unauthorized` | missing or wrong `X-Agent-Token` (HTTP 401) |
| `unknown_tool` | no tool with that name |
| `internal` | anything else |

`params.idempotency_key`, when present, is removed from the body and forwarded to staffing-api as
the `Idempotency-Key` header.

### `GET /context?session_id=<id>`

Requires the same token. Returns the session memory; an unknown session answers **404**
`{"error":"unknown session"}` and is *not* created. Without `session_id`:
`{"total_sessions", "sessions":[ids]}`.

```json
{"id": "c1f2...", "projects": {},
 "last_queried_engagements": [{"engagement_id": "ENG-2026-001", "engagement_name": "Cloud Migration Program", "...": "..."}],
 "last_search_results": [{"id": "CON-10001", "first_name": "Amara", "last_name": "Okafor",
                          "role": "Cloud Architect", "top_skills": ["Azure", "Cloud Architecture"]}],
 "created_at": "...", "last_activity": "..."}
```

`last_queried_engagements` holds the full engagement records of the last list;
`last_search_results` holds a condensed copy of the last consultant search.

## 5. Adding a tool

Everything happens in `mcp-server/tool_server.go`. Flask needs no change: tools are
discovered at request time.

1. **Definition** — add a `Tool{}` to `toolDefinitions()`:

```go
{
    Name:        "list_certifications",
    Description: "List the certifications held by consultants. Use it when the user asks who holds a certification.",
    Parameters: []Param{
        sessionParam(),
        {Name: "certification", Type: "string", Required: true,
         Description: "Certification name, case-insensitive substring match.", Example: "CKA"},
        {Name: "min_level", Type: "string", Required: false,
         Description: "Minimum skill level of the holder.", Enum: []string{"junior", "intermediate", "expert"},
         Example: "intermediate"},
    },
},
```

   The `Description` is prompt text: say *when* to use the tool and *what it returns*.
   `Enum`, `Format` (for example `YYYY-MM-DD`) and `Example` reach the model through the
   schema converter and help the model produce valid calls. For an array of objects set
   `Items` to the real element schema, otherwise the converter defaults to
   array-of-strings.

2. **Write tools take `Mutating: true`.** That flag is the only thing that puts the tool
   behind the confirmation gate. A write handler validates with `newValidator(params)`
   before calling staffing-api and passes `v.idempotencyKey()` to `apiRequest`, then calls
   `auditWrite(...)`.

3. **Handler + dispatch** — write `func (s *ToolServer) toolListCertifications(params map[string]interface{}) ToolResponse`
   and add its `case` to `dispatch()`.

4. **Update the tests.** `TestListToolsShape` and `TestHealth` pin the tool count at 15,
   and the shape test requires an `Example` on every parameter.

5. **Build and test**:

```powershell
cd mcp-server; go build ./...; go vet ./...; go test ./...
```

Do not rename existing tools or parameters: the system prompts and the UI refer to them by
name.

## 6. staffing-api routes

| Method and path | Purpose |
|---|---|
| `GET /health` | liveness |
| `GET /api/consultants` | consultants, with query filters (`skills`, `skill_level`, `role`, `available`, `certifications`, `min_years_experience`) |
| `GET /api/consultants/{id}` | one consultant |
| `POST /api/consultants` | create a consultant |
| `PUT /api/consultants/{id}/skills` | replace a consultant's skills and certifications |
| `PUT /api/consultants/{id}/availability` | update availability |
| `GET /api/engagements`, `GET /api/engagements/{id}` | client engagements (filters: `status`, `priority`, `start_from`, `start_to`, `covered`) |
| `POST /api/engagements`, `PUT /api/engagements/{id}` | create / update an engagement |
| `GET /api/courses`, `GET /api/courses/{id}` | training catalog |
| `GET /api/courses/recommendations` | courses recommended for a missing skill (`missing_skill`) |
| `POST /api/courses/{id}/enrollments` | enroll consultants |
| `GET /api/staffing-requests`, `GET /api/staffing-requests/{id}` | staffing requests (filters: `status`, `urgency`) |
| `POST /api/staffing-requests` | open a staffing request |
| `GET /api/staffing-requests/{id}/proposals` | proposals for a staffing request |
| `POST /api/staffing-requests/{id}/proposals` | submit a proposal |

List responses are wrapped as `{"<entity>": [...], "total": N}` and errors as
`{"error": "<message>"}`.

**Write guard.** POST/PUT/PATCH/DELETE must carry `Content-Type: application/json` (415
otherwise) and, when `STAFFING_API_TOKEN` is set, a matching `X-Agent-Token` (401 otherwise).
Reads are open.

**Idempotency-Key.** On POST and PUT, a request carrying the header is executed once; its
status and body are stored, and any later request with the same key replays them with
`Idempotent-Replayed: true` without touching the data. Keys longer than 200 characters are
rejected with 400. Responses with status >= 500 are not stored, so a transient failure can
be retried. Flask uses the pending-action token as the key, so a confirmed write is
applied at most once.

**Seed.** On first boot an empty DB is filled from `staffing-api/seed/*.json`: 44 consultants
(`CON-10001`..`CON-10044`), 15 engagements (`ENG-2026-001`..`015`, expected starts from
2026-11-16 to 2027-09-27), 18 courses (`COURSE-*`), 15 staffing requests (`SR-2026-001`..`015`),
96 proposals (`PROP-2026-*`). Afterwards the DB file is the source of truth. Regenerate
the seed from the OpenAPI examples with `python staffing-api/seed/_extract.py` (it needs
PyYAML).

## 7. Tests

Three levels. The first two are offline and run in CI (`.github/workflows/ci.yml`); the
third calls a real LLM and is run by hand. Details: [../tests/README.md](../tests/README.md).

```powershell
# 1a. Python, offline (fake LLM + fake tool server, no network)
#     pytest is not in requirements.txt: pip install pytest into the venv first
cd flask-agent
.\venv\Scripts\python.exe -m pytest tests -q

# 1b. Go
cd staffing-api; go build ./...; go vet ./...; go test -count=1 ./...
cd mcp-server;   go build ./...; go vet ./...; go test -count=1 ./...
gofmt -l staffing-api mcp-server  # must print nothing

# 2. UI against a mock backend (no Flask, no LLM); also regenerates docs/screenshots/
cd tools\ui-eval
npm ci
npx playwright install chromium
node eval.mjs --mock              # English set, docs/screenshots/
node eval.mjs --mock --lang it    # Italian set, docs/screenshots/it/

# 3. Live smoke (needs the stack running and a real API key; costs credit)
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-full-flow.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-context-retention.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-ui-behavior.ps1
```

The pytest suite sets its environment before importing `app` (temporary SQLite DB, fake
key, a port where nothing listens) and disables `load_dotenv`, so your real `.env` is never
read. `tools/ui-eval/mock-server.mjs` serves `flask-agent/static` and simulates every
endpoint including SSE and the confirmation flow, so the UI can be checked without a key.

Spec-level checks against staffing-api live in `openapi/tests/` (`.http` files and
`Test-StaffingApi.ps1`).

## 8. The residue gate

`tools/scrub-denylist.txt` lists terms that must not appear anywhere in the working tree
(and, for most of them, in git history). The gate runs in CI and must stay green:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools\scrub-check.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tools\scrub-check.ps1 -History
```

Exit code 0 means clean, 1 means residues were found, 2 a setup error. Do not add
denylisted terms to new files, including in examples or comments.

## 9. Conventions and gotchas

- **The Go tool server is the single source of tool truth.** Changing a tool means editing
  its `Tool{}` definition *and* its handler. Nothing changes on the Python side.
- **Guard type assertions on JSON maps.** Always use the comma-ok form
  (`v, ok := m[k].(float64)`); a bare assertion panics the whole request handler the first
  time the upstream returns an unexpected shape.
- **Escape untrusted values in URLs.** Query parameters use `url.QueryEscape`; path
  segments built from tool arguments must use `url.PathEscape`, otherwise an id can walk
  out of its path.
- **Never trust model-supplied `session_id` or `idempotency_key`.** `_turn_body()` pops
  both from the parsed arguments; the server sets them.
- **Keep both system prompts in sync.** `SYSTEM_PROMPT.it.md` and `SYSTEM_PROMPT.en.md`
  have the same sections in the same order; a rule added to one belongs in the other.
  See [SYSTEM-PROMPT.md](SYSTEM-PROMPT.md).
- **`response_message.content` can be `None`** when the model ends on a tool call; coerce
  before measuring or storing it.
- **Identifiers and data are English; Italian is only the second UI language.** It lives in
  `MESSAGES["it"]` in `app.py`, `I18N.it` in `static/i18n.js`, `SYSTEM_PROMPT.it.md` and
  `README.it.md`. A user-facing string added in one language belongs in the other, and enum
  values (`high`, `open`, `expert`) are never translated.
- **Tool results are untrusted data.** Anything new that feeds model context must go
  through `guardrails.wrap_tool_output()`.
- **The UI has no build step.** `flask-agent/static/js/*.js` are ES modules loaded
  directly; `marked` and `DOMPurify` are vendored in `static/vendor/`.
