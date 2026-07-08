# CLAUDE.md — SkillMatch (AI HR Assistant)

Guidance for working in this repo. Read this before editing or running anything.

## What this is

SkillMatch is a demo "AI HR Assistant". A natural-language chat UI lets HR users
plan projects, search employees by skills, analyze tender skill gaps, get
training recommendations, and **take actions** (open job positions, create
tenders, enroll employees, update availability) with human-in-the-loop
confirmation. The LLM reaches business data through an **MCP-style tool server**,
which in turn calls a **stateful HR REST API (`hr-api`)** backed by SQLite.

## Architecture

```
Browser (:5000)
   │  fetch /chat/stream (SSE) or /chat (cookies = session)
   ▼
Flask Agent  (flask-agent/, Python)        ← orchestrator + web UI + LLM client
   │  GET /list_tools, POST /execute_tool   (HTTP JSON, NOT raw MCP protocol)
   ▼
MCP Server   (mcp-server/, Go)             ← tool implementations + session memory
   │  GET/POST/PUT <hr-api REST endpoints>
   ▼
hr-api       (:8080, Go + SQLite)          ← implements the 4 OpenAPI specs,
                                             seeded from their examples, durable
```

- **hr-api** (`hr-api/`) is a standalone Go REST service backed by SQLite that
  implements the 4 OpenAPI contracts in `openapi/`. On first start it seeds an
  empty DB from the specs' examples (`hr-api/seed/*.json`); thereafter the DB file
  (`HR_DB_PATH`, on a Docker volume) is the source of truth, so **writes persist**
  across restarts. It honours real query-param filtering (no client-side
  workarounds needed). It replaces the former stateless mock.
- The Flask agent **discovers tools dynamically** from the MCP server at request
  time (`/list_tools`) and converts them to OpenAI tool schemas. Tools flagged
  `mutating` (writes) require **human-in-the-loop confirmation** before they run.
- Responses **stream** to the UI over SSE via `POST /chat/stream` (token-by-token);
  the non-streaming `POST /chat` is kept for compatibility/tests.
- The Go MCP server holds **server-side session context** (last queried tenders,
  last search results, defined projects) keyed by a `session_id`, so the
  assistant can resolve references like "the third tender" across turns.
- The LLM client is **OpenAI-compatible** (`openai` SDK), not Anthropic. Two
  providers are supported via `LLM_PROVIDER`: `openai` (OpenAI/Azure/any
  compatible endpoint) and `openrouter` (the OpenRouter multi-model gateway).
- **Model selection** is runtime, via the UI picker. `GET /models` returns the
  selectable models and `/chat` accepts an optional `model`. Two modes:
  - *Static* (OpenAI, or when `LLM_MODELS` is pinned): requests restricted to
    `AVAILABLE_MODELS`.
  - *Live* (OpenRouter, default): `fetch_live_models()` pulls the full catalog
    from OpenRouter (cached `MODEL_CATALOG_TTL`s); any catalogued id is allowed.
  `resolve_model()` enforces this and falls back to `DEFAULT_MODEL` for unknown
  ids, so a client can't bill a model that isn't on offer.
- **Model availability semaphore** (OpenRouter only): the picker shows a
  green/amber/red dot for **free** models so users avoid overloaded ones. The
  frontend lazily calls `POST /model_health {ids:[...]}` for the free rows it
  shows; `get_model_health()` combines OpenRouter's per-model `/endpoints` live
  uptime with an *observed* signal recorded from this app's own `/chat` calls
  (overload/timeout flips a model red instantly via `_record_observed_health()`),
  cached `MODEL_HEALTH_TTL`s. Paid models are shown green without probing.
- **Language** is runtime too, via a UI picker. The browser sends a `lang` field
  (`it` default, `en`) with `/chat` and `/clear`. It selects which
  `SYSTEM_PROMPT.<lang>.md` is loaded (so the assistant *replies* in that
  language) and which `MESSAGES[lang]` server-side error strings are returned.
  `resolve_lang()` validates it against `SUPPORTED_LANGS`, falling back to
  `DEFAULT_LANG` (`APP_DEFAULT_LANG`, default `it`). Italian is the default.
  UI chrome is translated client-side from `flask-agent/static/i18n.js`
  (`data-i18n*` attributes + `t()`).

## Ports & services

| Service     | Port  | Start                                  |
|-------------|-------|----------------------------------------|
| Flask agent | 5000  | `cd flask-agent && python app.py`      |
| MCP server  | 8083  | `cd mcp-server && go run . hrserver`   |
| hr-api      | 8080  | `cd hr-api && go run .`                 |

One-shot orchestration: `./start-demo.ps1` (starts all three, waits for health,
opens the browser) and `./stop-demo.ps1`.

Cross-platform: `docker compose up --build` from the repo root runs the whole
stack (hr-api + MCP server + Flask) with only Docker installed; service-to-service
URLs are injected via compose env. See `docker-compose.yml` and the per-service
`Dockerfile`s.

> Deeper dives live in `docs/`: [STACK-EVALUATION.md](docs/STACK-EVALUATION.md)
> (per-component verdict, context/cost trade-offs), [ARCHITETTURA-MEMORIE-E-FLUSSO.md](docs/ARCHITETTURA-MEMORIE-E-FLUSSO.md)
> (the two memories + `/chat` flow), [STRUCTURE.md](docs/STRUCTURE.md) (file layout),
> [DEVELOPMENT-GUIDE.md](docs/DEVELOPMENT-GUIDE.md) (how to extend it).

## Key files

- `flask-agent/app.py` — Flask routes, the multi-tool LLM loop (`/chat`), the
  conversation REST routes, and compaction. The tool-call loop is capped by
  `MAX_TOOL_CALL_ITERATIONS`. Other routes: `/health`, `/models`, `/model_health`,
  `/mcp/status`, `/mcp/context`, `/conversations*`, and `/clear` (legacy reset,
  superseded by `POST /conversations`).
- `flask-agent/chat_store.py` — SQLite persistence for conversations/messages
  (durable chat history). `init_db()` runs at import; helpers do CRUD + the
  compaction summary fields. DB path via `CHAT_DB_PATH` (default `data/chat.db`).
- `flask-agent/mcp_client.py` — HTTP client for the Go server + the
  `convert_to_openai_tools` schema converter.
- `flask-agent/SYSTEM_PROMPT.<lang>.md` — the LLM system prompt (ranking rules,
  response format), one fully-translated file per language (`.it.md`, `.en.md`).
  `load_system_prompt(lang)` in `app.py` picks one at request time (falls back to
  `.en.md`, then an inline prompt). Keep both files in sync when editing rules.
- `flask-agent/static/i18n.js` — client-side UI translation dictionary
  (`I18N.{it,en}`) + `t()` / `applyTranslations()`. Loaded before `app.js`.
- `mcp-server/mcp_hr_server.go` — **all** tool logic and HTTP routes
  (`/health`, `/context`, `/list_tools`, `/execute_tool`). ~1.7k lines.
- `mcp-server/main.go` — entry point; only subcommand is `hrserver`.
- `hr-api/` — the stateful HR REST service: `handlers.go` (routes + filters),
  `store.go` (SQLite document store), `seed.go` (+`seed/*.json`, embedded).
- `flask-agent/guardrails.py` — prompt-injection detection + tool-output fencing.
- `openapi/*.yaml` — the 4 API specs (employees, training-catalog,
  tender-planning, job-positions). They are the **contract** `hr-api` implements
  and the **seed** source (`hr-api/seed/_extract.py` regenerates `seed/*.json`).

## Running & developing

```bash
# Full stack (Windows / PowerShell)
./start-demo.ps1
./stop-demo.ps1

# Go services — after editing them
cd hr-api     && go build ./... && go vet ./...
cd mcp-server && go build ./... && go vet ./...

# Regenerate hr-api seed after editing the OpenAPI examples
python hr-api/seed/_extract.py

# Python agent — first-time setup
cd flask-agent && python -m venv venv && ./venv/Scripts/Activate.ps1 \
  && pip install -r requirements.txt
```

`flask-agent/.env` is required (copy `.env.example`). At minimum set
`OPENAI_API_KEY` (or `OPENROUTER_API_KEY` with `LLM_PROVIDER=openrouter`). See
that file for `LLM_PROVIDER`, `LLM_MODEL`, `LLM_MODELS`, `OPENROUTER_*`,
`APP_DEFAULT_LANG`, `FLASK_SECRET_KEY`, `FLASK_HOST/PORT`, `MCP_SERVER_URL`.
The MCP server reads `HR_API_URL` (default `http://localhost:8080`); `hr-api`
reads `HR_API_PORT` and `HR_DB_PATH`.

## Conventions & gotchas

- **The Go server is the single source of tool truth.** To add or change a tool,
  edit its `Tool{...}` definition (param list) AND its handler in
  `mcp_hr_server.go`. The Flask side needs no change — tools are discovered.
- **Array-of-objects params:** the schema converter defaults array params to
  array-of-strings. For structured arrays (e.g. `roles`), set the `Items` JSON
  schema on the Go `Param` so `convert_to_openai_tools` forwards the real shape.
- **Write tools need a `Mutating: true` flag.** The MCP server exposes it via
  `/list_tools`; Flask uses it to require **human-in-the-loop confirmation**
  (`/chat/confirm`) before the tool runs. Tool output is fenced as untrusted data
  by `guardrails.wrap_tool_output` before being fed back to the model.
- **Escape untrusted values in URLs.** hr-api query params use `url.QueryEscape`;
  path segments built from tool arguments must use `url.PathEscape` (an unescaped
  id allows path traversal).
- **Guard type assertions on JSON maps.** Always use the comma-ok form
  (`v, ok := m[k].(float64)`); a bare assertion panics the request handler when
  the API returns an unexpected shape.
- **Chat history is persistent (SQLite), not in the cookie.** The full history
  lives in `chat_store` and is scoped to a durable `hr_client_id` cookie (there is
  no login). Each `/chat` carries an optional `conversation_id`; a fresh one is
  created if absent. **Persistence ≠ context window:** the model still only gets the
  last `MAX_HISTORY_MESSAGES` (plus a compaction `summary` once `COMPACT_THRESHOLD`
  is exceeded), so per-turn token cost stays flat regardless of history length.
- **The `conversation_id` doubles as the MCP `session_id`.** Tool context in the Go
  server is keyed by it (query with `get_session_context_by_id(...)`); reopening a
  conversation reuses its (RAM, TTL-evicted) tool context. `MCPClient.session_id`
  is a single process-wide uuid no tool call uses.
- **`/compact`** (typed in chat) or `POST /conversations/<id>/compact` folds older
  turns into a running summary; auto-compaction triggers past `COMPACT_THRESHOLD`.
- **`response_message.content` can be `None`** when the model ends on a tool call
  (e.g. hitting the iteration cap). Coerce before `len()`/storing.
- Italian appears in code/comments/docs (`gara` = tender, `competenza` = skill,
  `candidature` = applications). Match the surrounding language when editing.

## Tests

PowerShell-based smoke/behavior tests live in `tests/` (app-level, against
`:5000`) and in `openapi/tests/` (spec-level, against `hr-api`):

- `tests/test-full-flow.ps1`, `tests/test-context-retention.ps1`,
  `tests/test-ui-behavior.ps1` — drive the running stack via `/chat`. See
  `tests/README.md`.
- `tools/ui-eval/eval.mjs` — Playwright UI check + README screenshot capture.
- `openapi/tests/*.http` and `openapi/tests/Test-ApiHR.ps1` — exercise the
  `hr-api` REST endpoints directly (`/api/...`).

There is no Go/Python unit-test suite; verify changes by running the stack and
the PowerShell flows. After editing Go, always `go build ./... && go vet ./...`.

## Claude Code helpers in this repo

- **Skills** (`.claude/skills/`): `start-demo`, `stop-demo`, `rebuild-mcp`.
  Invoke with `/start-demo` etc.
- **MCP config** (`.mcp.json`): project-scoped dev MCP servers. See
  `.claude/MCP.md` for what's configured and how to expose the HR server itself
  as a true MCP server.
