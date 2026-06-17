# CLAUDE.md — SkillMatch (AI HR Assistant)

Guidance for working in this repo. Read this before editing or running anything.

## What this is

SkillMatch is a demo "AI HR Assistant". A natural-language chat UI lets HR users
plan projects, search employees by skills, analyze tender skill gaps, and get
training recommendations. The LLM reaches business data through an **MCP-style
tool server**, which in turn calls **mock HR REST APIs** served by Microcks.

## Architecture

```
Browser (:5000)
   │  fetch /chat (cookies = session)
   ▼
Flask Agent  (flask-agent/, Python)        ← orchestrator + web UI + LLM client
   │  GET /list_tools, POST /execute_tool   (HTTP JSON, NOT raw MCP protocol)
   ▼
MCP Server   (mcp-server/, Go)             ← tool implementations + session memory
   │  GET <mock HR REST endpoints>
   ▼
Microcks     (:8080, Docker)               ← mocks 4 OpenAPI specs from openapi/
```

- The Flask agent **discovers tools dynamically** from the MCP server at request
  time (`/list_tools`) and converts them to OpenAI tool schemas.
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

## Ports & services

| Service     | Port  | Start                                  |
|-------------|-------|----------------------------------------|
| Flask agent | 5000  | `cd flask-agent && python app.py`      |
| MCP server  | 8083  | `cd mcp-server && go run . hrserver`   |
| Microcks    | 8080  | `cd microcks && docker-compose up -d`  |

One-shot orchestration: `./start-demo.ps1` (starts all three, waits for health,
opens the browser) and `./stop-demo.ps1`.

## Key files

- `flask-agent/app.py` — Flask routes, the multi-tool LLM loop (`/chat`), session
  handling. The tool-call loop is capped by `MAX_TOOL_CALL_ITERATIONS`.
- `flask-agent/mcp_client.py` — HTTP client for the Go server + the
  `convert_to_openai_tools` schema converter.
- `flask-agent/SYSTEM_PROMPT.md` — the LLM system prompt (ranking rules, response
  format). Loaded by `app.py` at request time.
- `mcp-server/mcp_hr_server.go` — **all** tool logic and HTTP routes
  (`/health`, `/context`, `/list_tools`, `/execute_tool`). ~1.7k lines.
- `mcp-server/main.go` — entry point; only subcommand is `hrserver`.
- `openapi/*.yaml` — the 4 mock API specs (employees, training-catalog,
  tender-planning, job-positions). Edit these, then re-import into Microcks.

## Running & developing

```bash
# Full stack (Windows / PowerShell)
./start-demo.ps1
./stop-demo.ps1

# Re-import the OpenAPI specs after editing them in openapi/
./reimport-apis-clean.ps1

# Go MCP server — after editing mcp_hr_server.go
cd mcp-server && go build ./... && go vet ./...

# Python agent — first-time setup
cd flask-agent && python -m venv venv && ./venv/Scripts/Activate.ps1 \
  && pip install -r requirements.txt
```

`flask-agent/.env` is required (copy `.env.example`). At minimum set
`OPENAI_API_KEY` (or `OPENROUTER_API_KEY` with `LLM_PROVIDER=openrouter`). See
that file for `LLM_PROVIDER`, `LLM_MODEL`, `LLM_MODELS`, `OPENROUTER_*`,
`FLASK_SECRET_KEY`, `FLASK_HOST/PORT`, `MCP_SERVER_URL`, `MICROCKS_BASE_URL`.

## Conventions & gotchas

- **The Go server is the single source of tool truth.** To add or change a tool,
  edit its `Tool{...}` definition (param list) AND its handler in
  `mcp_hr_server.go`. The Flask side needs no change — tools are discovered.
- **Array-of-objects params:** the schema converter defaults array params to
  array-of-strings. For structured arrays (e.g. `roles`), set the `Items` JSON
  schema on the Go `Param` so `convert_to_openai_tools` forwards the real shape.
- **Escape untrusted values in URLs.** Microcks query params use
  `url.QueryEscape`; path segments built from tool arguments must use
  `url.PathEscape` (an unescaped id allows path traversal).
- **Guard type assertions on JSON maps.** Always use the comma-ok form
  (`v, ok := m[k].(float64)`); a bare assertion panics the request handler when
  the mock returns an unexpected shape.
- **Sessions are signed client-side cookies.** Don't store unbounded data in the
  Flask session — `conversation_history` is trimmed to `MAX_HISTORY_MESSAGES`
  because a cookie over ~4KB is silently dropped by browsers.
- **Per-user session id is `session['mcp_session_id']`**, not
  `MCPClient.session_id` (which is a single process-wide uuid). Tool context is
  keyed by the former; query it with `get_session_context_by_id(...)`.
- **`response_message.content` can be `None`** when the model ends on a tool call
  (e.g. hitting the iteration cap). Coerce before `len()`/storing.
- Italian appears in code/comments/docs (`gara` = tender, `competenza` = skill,
  `candidature` = applications). Match the surrounding language when editing.

## Tests

PowerShell-based smoke/behavior tests live at the repo root and in
`openapi/tests/`:

- `test-full-flow.ps1`, `test-context-retention.ps1`, `test-ui-behavior.ps1`
- `openapi/tests/*.http` and `openapi/tests/Test-ApiHR.ps1` — exercise the mock
  APIs directly against Microcks.

There is no Go/Python unit-test suite; verify changes by running the stack and
the PowerShell flows. After editing Go, always `go build ./... && go vet ./...`.

## Claude Code helpers in this repo

- **Skills** (`.claude/skills/`): `start-demo`, `stop-demo`, `reimport-apis`,
  `rebuild-mcp`. Invoke with `/start-demo` etc.
- **MCP config** (`.mcp.json`): project-scoped dev MCP servers. See
  `.claude/MCP.md` for what's configured and how to expose the HR server itself
  as a true MCP server.
