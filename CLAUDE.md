# CLAUDE.md — Crewline

Working guide for this repo, for a human contributor or an AI agent. Read it
before editing or running anything.

## What this is

Crewline is a teaching codebase: a small, complete, framework-free reference
agent (one tool-calling loop with a human-approval gate on every write), meant
to be read, taken apart and rebuilt. Staffing at a consulting firm is the worked
example. A chat UI lets a staffing manager search consultants by skill, analyze
the skill gap of a client engagement, get training recommendations, and
**take actions** (open a staffing request, create an engagement, enroll
consultants in a course, update availability, register a proposal). Every write
goes through a human-in-the-loop confirmation: the model proposes, the server
holds the action, the user confirms, and only then is it executed and written
to the audit log.

It runs on synthetic data and is not a product: no login, one shared dataset,
data seeded from the OpenAPI examples. Keep the docs honest about depth: the
README says which patterns are solid, which are demonstration level and which
are left out as exercises (`docs/EXERCISES.md`). Do not add claims such as
"production-ready" or "follows best practices".

## Architecture

```
Browser (:5000)          vanilla JS, 3 panels: conversations | chat | agent panel
   │  POST /chat/stream (SSE)  ·  cookie crewline_client_id  ·  conversation_id
   ▼
Flask agent (flask-agent/, Python)        one agent loop, LLM client, HITL, audit
   │  GET /list_tools, POST /execute_tool  (HTTP JSON + X-Agent-Token)
   ▼
Tool server (mcp-server/, Go, :8083)      15 tools, per-session tool memory
   │  REST + X-Agent-Token + Idempotency-Key
   ▼
staffing-api (staffing-api/, Go + SQLite, :8080)   the 4 OpenAPI specs, durable writes
```

- The tool server is **MCP-style, not MCP**: it speaks plain HTTP JSON
  (`/list_tools`, `/execute_tool`, `/context`, `/health`), which the Flask agent
  consumes directly. See `.claude/MCP.md` for what it would take to expose it as
  a real MCP server.
- Flask **discovers tools at runtime** from `/list_tools` (cached
  `TOOLS_CACHE_TTL`s) and converts them to OpenAI tool schemas. Tools flagged
  `mutating` need confirmation.
- One agent loop (`_run_turn` in `app.py`) serves both `POST /chat/stream` (SSE)
  and `POST /chat` (JSON). There is no second code path.
- staffing-api seeds an empty SQLite DB from `staffing-api/seed/*.json`
  (extracted from the specs) on first start; after that the DB file
  (`STAFFING_DB_PATH`) is the source of truth and writes persist across restarts.
- The LLM client is **OpenAI-compatible** (`openai` SDK), not Anthropic.
  `LLM_PROVIDER` selects `openai` (OpenAI/Azure/any compatible endpoint) or
  `openrouter` (multi-model gateway, live catalog in the model picker).
- Model and language are runtime choices from the UI. `resolve_model()` refuses
  ids that are not on offer and falls back to the default; `resolve_lang()`
  validates against `SUPPORTED_LANGS` (`en` default, `it`) and picks which
  `SYSTEM_PROMPT.<lang>.md` and which server-side `MESSAGES[lang]` are used.
  The answer itself follows the user's latest message (a rule in both prompts). UI
  chrome is translated client-side in `static/i18n.js`.

Deeper dives: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md),
[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md),
[docs/LEARNING-PATH.md](docs/LEARNING-PATH.md),
[docs/EXERCISES.md](docs/EXERCISES.md),
[docs/SYSTEM-PROMPT.md](docs/SYSTEM-PROMPT.md),
[docs/DEMO-SCRIPT.md](docs/DEMO-SCRIPT.md),
[docs/ROADMAP.md](docs/ROADMAP.md), [docs/adr/](docs/adr/).

## The domain

| Entity | Id | staffing-api path |
|--------|----|-------------------|
| Consultant | `CON-NNNNN` | `/api/consultants` (+ `/{id}/skills`, `/{id}/availability`) |
| Engagement (client engagement in the pipeline) | `ENG-YYYY-NNN` | `/api/engagements` |
| Staffing request (uncovered role on an engagement) | `SR-YYYY-NNN` | `/api/staffing-requests` |
| Proposal (person put forward for a staffing request) | `PROP-YYYY-NNN` | `/api/staffing-requests/{id}/proposals` |
| Course | `COURSE-<TOPIC>-NNN` | `/api/courses` (+ `/recommendations`, `/{id}/enrollments`) |

Seed: 44 consultants, 15 engagements, 15 staffing requests, 96 proposals,
18 courses.

## Ports & services

| Service      | Port | Start (local)                       |
|--------------|------|-------------------------------------|
| Flask agent  | 5000 | `cd flask-agent && python app.py`   |
| Tool server  | 8083 | `cd mcp-server && go run . serve`   |
| staffing-api | 8080 | `cd staffing-api && go run .`       |

The tool server needs `MCP_SHARED_TOKEN` in its environment or it exits at once.

One shot on Windows: `./start-demo.ps1` (reads the two tokens from
`flask-agent/.env`, exports them to all three processes, waits for health, then
opens the browser on a keypress — so it is interactive) and `./stop-demo.ps1`.

Cross-platform: `docker compose up --build` from the repo root. The compose
project is named `crewline`, so images and containers are `crewline-*`
(services `staffing-api`, `mcp-server`, `flask-agent`). It requires
`flask-agent/.env` to exist (`env_file`), publishes 5000/8083/8080, and injects
`MCP_SHARED_TOKEN` and `STAFFING_API_TOKEN` into the services that need them.

## The shared-secret chain

Two secrets keep the confirmation gate from being bypassed. Both default to
`crewline-dev-token` in compose and `start-demo.ps1`; change them for anything
that is not localhost.

| Hop | Header | Env var | Behaviour |
|-----|--------|---------|-----------|
| Flask → tool server | `X-Agent-Token` | `MCP_SHARED_TOKEN` | Required on `/execute_tool` and `/context`; wrong or missing → 401 `unauthorized`. The tool server **refuses to start** without it (`ALLOW_INSECURE_TOOL_SERVER=true` forces dev mode). |
| tool server → staffing-api | `X-Agent-Token` | `STAFFING_API_TOKEN` | `writeGuard` in `staffing-api/handlers.go`: POST/PUT/PATCH/DELETE need `Content-Type: application/json` (415 otherwise, which blocks cross-site form posts) and, when the var is set, the token (401 otherwise). Reads stay open so smoke checks work. |

Writes also carry `Idempotency-Key` (the pending-action token): Flask sends it as
`params.idempotency_key`, the tool server strips it from the body and forwards it
as a header, staffing-api replays the stored response instead of writing twice.

## Routes

**Flask** (`flask-agent/app.py`): `POST /chat/stream`, `POST /chat`,
`POST /chat/confirm`, `GET /conversations/<id>/trace`, `GET /audit`,
`GET|POST /conversations`, `GET /conversations/<id>/messages`,
`PATCH|DELETE /conversations/<id>`, `POST /conversations/<id>/compact`,
`GET /models`, `POST /model_health`, `GET /mcp/status`, `GET /mcp/context`,
`GET /health`, plus the static frontend. `/clear` and `/test-session` no longer
exist.

**SSE events** on `/chat/stream`: `meta` (always first) · `delta` · `tool_call` ·
`tool_result` · `usage` (just before the end) · `heartbeat` · `confirmation`
(terminal) · `error` (terminal) · `done` (terminal). `status` and `tools` are
still emitted for legacy clients. `tool_call.args` never contains `session_id`.

**Tool server** (`mcp-server/tool_server.go`): `GET /health`
(`{status, tools_count, sessions}`), `GET /list_tools`, `POST /execute_tool`,
`GET /context?session_id=` (404 for an unknown session, never creates one). The
session JSON carries `projects`, `last_queried_engagements`,
`last_search_results`.

**staffing-api** (`staffing-api/handlers.go`): `GET /health` and
`/api/consultants`, `/api/engagements`, `/api/courses`, `/api/staffing-requests`
(+ `/proposals`), with real query-param filtering.

## Key files

- `flask-agent/app.py` — routes, the single agent loop, HITL pending actions,
  trace/audit, compaction, rate limit, budgets.
- `flask-agent/chat_store.py` — SQLite: `conversations`, `messages`,
  `turn_events`, `pending_actions`, `audit_log`, plus `normalize_window()`.
  `init_db()` runs at import; path from `CHAT_DB_PATH`.
- `flask-agent/mcp_client.py` — HTTP client for the tool server (token, cache,
  `MCPError`) + `convert_to_openai_tools`.
- `flask-agent/guardrails.py` — injection detection, per-turn nonce fencing of
  tool output, system-prompt leak check.
- `flask-agent/SYSTEM_PROMPT.{en,it}.md` — the system prompt, one file per
  language. Keep them in sync when editing rules.
- `flask-agent/static/` — `index.html`, `style.css`, `i18n.js`, and ES modules in
  `static/js/` (`main`, `chat`, `steps`, `gate`, `agentPanel`, `conversations`,
  `markdown`, `modelPicker`, `api`, `state`, `ui`); `static/vendor/` holds marked,
  DOMPurify and the Barlow font (no build step, no third-party request).
  `gate.js` is the confirmation card: it lives in the chat, holds the write, then
  stays as its receipt. Focus goes to the card, never to its Confirm button.
- `mcp-server/tool_server.go` — every tool definition, handler and HTTP route
  (type `ToolServer`); `mcp-server/main.go` — the `serve` subcommand.
- `staffing-api/` — `handlers.go` (routes, write guard, idempotency), `store.go`
  (SQLite document store), `seed.go` + `seed/*.json` (embedded).
- `openapi/*.yaml` — the 4 specs (`consultants`, `engagements`,
  `staffing-requests`, `training-catalog`): the contract staffing-api implements
  and the source of the seed (`python staffing-api/seed/_extract.py` regenerates
  it).
- `tools/scrub-check.ps1` + `tools/scrub-denylist.txt` — the residue gate.

## Environment

`flask-agent/.env` is required; copy `flask-agent/.env.example`, which documents
every variable. It holds a real key — never print, copy or commit it.

Minimum: `LLM_PROVIDER` plus `OPENAI_API_KEY` or `OPENROUTER_API_KEY`, and
`MCP_SHARED_TOKEN` / `STAFFING_API_TOKEN`.

Worth knowing: `LLM_MODEL`, `LLM_MODELS` (pinning it disables the live catalog),
`MAX_TOOL_CALL_ITERATIONS` (10), `MAX_TOOL_CALLS_PER_TURN` (8),
`TURN_TIME_BUDGET_S` (120), `TOOL_RESULT_MAX_CHARS` (12000), `TOOLS_CACHE_TTL`
(60), `PENDING_ACTION_TTL_S` (600), `RATE_LIMIT_PER_MIN` (30),
`DISABLE_WRITE_TOOLS` (read-only demo mode), `HEARTBEAT_INTERVAL_S` (15),
`MAX_HISTORY_MESSAGES` (20), `COMPACT_THRESHOLD` (30), `CHAT_DB_PATH`,
`APP_DEFAULT_LANG`, `LOG_FORMAT`/`LOG_LEVEL`, `FLASK_HOST`/`FLASK_PORT`.

Tool server: `MCP_PORT`, `STAFFING_API_URL`, `MCP_SHARED_TOKEN`,
`STAFFING_API_TOKEN`, `MAX_SESSIONS` (500), `SESSION_TTL_MIN` (120),
`MAX_SESSION_RESULTS` (50).
staffing-api: `STAFFING_API_PORT`, `STAFFING_DB_PATH`, `STAFFING_API_TOKEN`.

## Tests

```powershell
# Python — offline: fake LLM + fake tool server, no network, .env not read
flask-agent\venv\Scripts\python.exe -m pytest flask-agent\tests -q

# Go — after editing either module
cd staffing-api; go build ./...; go vet ./...; go test ./...
cd mcp-server;   go build ./...; go vet ./...; go test ./...
gofmt -l staffing-api mcp-server  # must print nothing

# UI — Playwright against a mock backend, no Flask, no LLM; also regenerates
# the screenshots in docs/screenshots/ (English; add --lang it for docs/screenshots/it/)
cd tools\ui-eval; npm ci; npx playwright install chromium; node eval.mjs --mock

# Residue gate — must exit 0
powershell -NoProfile -ExecutionPolicy Bypass -File tools\scrub-check.ps1

# Live smoke — needs the stack up and a real LLM key; costs credit
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-full-flow.ps1
```

`.github/workflows/ci.yml` runs the first four (scrub, Go, Python, UI) plus a
`docker compose build`. The PowerShell flows in `tests/` are manual; see
`tests/README.md`. Spec-level checks against staffing-api live in
`openapi/tests/`.

## Conventions & gotchas

- **The Go tool server is the single source of tool truth.** To add or change a
  tool, edit its `Tool{...}` definition and its handler in `tool_server.go`,
  and add it to `dispatch()`. Flask discovers it without changes; a write tool
  also needs a confirmation sentence in `_summarize_action()` (`app.py`) and an
  entry in both system prompts (see the `add-tool` skill). Do not rename an existing
  tool or parameter: the prompts and the UI refer to them.
- Every parameter needs a `Description`; add `Enum`, `Format`, `Example` where
  they help the model. For array-of-objects params set `Items` on the `Param`,
  otherwise the converter defaults to array-of-strings.
- **Writes need `Mutating: true`.** That flag is what makes Flask hold the call
  as a pending action instead of running it.
- **Arguments never come from the client on confirm.** `/chat/confirm` takes
  `{token, confirmed, lang?, model?}` and executes the arguments stored
  server-side with the pending action. 404 unknown/expired, 409 already decided,
  403 another client, 403 `write_tools_disabled` in read-only mode.
- **Escape untrusted values in URLs.** Query params use `url.QueryEscape`; path
  segments built from tool arguments must use `url.PathEscape`.
- **Guard type assertions on JSON maps** with the comma-ok form
  (`v, ok := m[k].(float64)`); a bare assertion panics the handler when the API
  returns an unexpected shape.
- **No personal data in logs.** `redactParams()` in Go and `redact_args()` in
  `app.py` mask the name, e-mail and phone fields (`first_name`, `last_name`,
  `full_name`, `email`, `phone`); the `AUDIT` line logs field names and ids
  only. Keep it that way when adding a tool.
- **Tool output is untrusted.** It is fenced with a per-turn nonce by
  `guardrails.wrap_tool_output` before going back to the model, and the final
  answer is checked for system-prompt leaks.
- **Chat history is persistent (SQLite), not in the cookie**, scoped to the
  durable `crewline_client_id` cookie (there is no login). Persistence is not
  the context window: the model gets the last `MAX_HISTORY_MESSAGES` plus a
  compaction summary, so per-turn cost stays bounded.
- **`conversation_id` doubles as the tool-server `session_id`.** Tool context is
  keyed by it, lives in RAM and is TTL-evicted; business data lives in
  staffing-api.
- **`normalize_window()` must keep `tool_calls` and `tool` messages paired.**
  An orphan on either side makes the provider reject the whole request.
- **`response_message.content` can be `None`** when a turn ends on a tool call.
  Coerce before `len()` or storing.
- ES modules must be served as `text/javascript`; `app.py` calls
  `mimetypes.add_type` because the Windows registry can say otherwise.
- **Identifiers, API paths, tool parameters, enum values and seed data are
  English.** Italian is only the second UI language: `MESSAGES["it"]` in
  `app.py`, `I18N.it` in `static/i18n.js`, `SYSTEM_PROMPT.it.md` and
  `README.it.md` (consulente = consultant, ingaggio = engagement, richiesta di
  staffing = staffing request, proposta = proposal, corso = course). A
  user-facing string added in one language belongs in the other; enum values are
  never translated. Docs are English, `README.it.md` aside. English is the
  default UI and server language; tool-server messages and errors are English.
- **Never write a term from `tools/scrub-denylist.txt`** anywhere in the repo,
  and do not quote the list itself. The gate runs in CI.

## Claude Code helpers in this repo

- Skills (`.claude/skills/`): `start-demo`, `stop-demo`, `rebuild-mcp`,
  `run-e2e`, `add-tool`. Invoke with `/start-demo` and so on.
- `.claude/agents/hitl-reviewer.md` — read-only subagent that reviews a change
  against the confirmation-gate, token, idempotency and redaction rules.
- `.claude/MCP.md` — why the repo ships no project `.mcp.json`, and how the Go
  tool server would be exposed as a real MCP server.
- `.claude/hooks/go_check.py` — `PostToolUse` hook: after an edit to a `.go`
  file it runs `go build`/`go vet` in the module that owns it (`staffing-api/`
  or `mcp-server/`), checks gofmt, and reports any error back.
- `.claude/hooks/commit_gate.py` — `PreToolUse` hook: runs the residue gate
  before a `git commit` and blocks the commit if it finds something.
- `.claude/settings.json` also denies Claude access to `flask-agent/.env`.
