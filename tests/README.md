# Tests

Crewline has three levels of tests. The first two run offline (no LLM key, no
running stack) and are the ones CI runs (`.github/workflows/ci.yml`); the third
uses the real LLM and is launched by hand.

| Level | Where | Needs | In CI |
|---|---|---|---|
| 1. Offline unit tests | `flask-agent/tests/`, `staffing-api/*_test.go`, `mcp-server/*_test.go` | Python + Go | yes |
| 2. UI against a fake backend | `tools/ui-eval/` (`eval.mjs --mock`) | Node + Chromium | yes |
| 3. Live smoke tests | `tests/*.ps1` (this folder) | running stack + LLM key | no |

## 1. Offline unit tests

**pytest** (Flask agent): a `FakeOpenAI` and a `FakeMCP` (`flask-agent/tests/fakes.py`)
replace the LLM client and the tool server; `conftest.py` sets the environment *before*
importing `app` (temporary SQLite DB, `openai` provider with a fake key, tool server on
a port nobody listens on) and disables `load_dotenv`, so the local `.env` with the real
key is never read. No network calls.

```powershell
cd flask-agent
.\venv\Scripts\python.exe -m pytest tests -q        # Windows
# python -m pytest tests -q                          # Linux/macOS, after pip install -r requirements.txt pytest
```

Covered: the SSE sequence of a turn with a read tool (`meta` ... `done`), parity of the
non-streaming `/chat`, the iteration cap and `MAX_TOOL_CALLS_PER_TURN`, truncation of
tool results, HITL (token, no `session_id`, tampered arguments ignored, double confirm
409, expired 404, another client 403, cancel -> audit `cancelled`),
`DISABLE_WRITE_TOOLS`, trace, per-client audit, conversation isolation, compaction,
`resolve_model`/`resolve_lang`, rate limit 429, abort with a partial reply + marker,
a system-prompt leak replaced by the refusal, guardrails, schema conversion and the
`X-Agent-Token` header of `mcp_client`.

`flask-agent/tests/_smoke_fake_llm.py` is the original smoke script (same fake LLM,
runnable by hand: `.\venv\Scripts\python.exe tests\_smoke_fake_llm.py`); pytest does not
collect it.

**Go** (idempotency, validation, tokens, enums vs seed):

```powershell
cd staffing-api; go build ./...; go vet ./...; go test ./...
cd mcp-server;   go build ./...; go vet ./...; go test ./...
gofmt -l staffing-api mcp-server      # must print nothing
```

`mcp-server` reads `../staffing-api/seed/*.json` in `TestEnumsCoverSeedData` (it skips
itself when the folder is missing).

## 2. UI against a fake backend

`tools/ui-eval/mock-server.mjs` serves `flask-agent/static` and simulates every endpoint
(SSE included, HITL confirmation, conversations, trace, audit). `eval.mjs --mock` starts
it on a free port and drives Chromium with Playwright: ~85 checks (Markdown, steps,
timeline, the gate that holds a write, Stop, `/` palette, dark mode, mobile drawer, no console
errors) and regenerates screenshots `01-08` in `docs/screenshots/` (in English; with
`--lang it` the Italian set in `docs/screenshots/it/`). It exits 1 when a check fails.

```powershell
cd tools/ui-eval
npm ci
npx playwright install chromium     # in CI: --with-deps
node eval.mjs --mock
```

Against the real stack: `$env:BASE_URL="http://localhost:5000"; node eval.mjs` (UI
checks only, no LLM cost); add `$env:FULL="1"` for the chat checks, which make real LLM
calls.

## 3. Live smoke tests (this folder)

They drive the running stack through `POST /chat` and `POST /chat/confirm` and **make
real LLM calls** (they cost credit): they need a valid key in `flask-agent/.env` and the
stack on `:5000` (tool server `:8083`, staffing-api `:8080`).

```powershell
docker compose up --build          # from the repo root
# or: .\start-demo.ps1             # local processes (Windows)
```

Every script takes `-BaseUrl` (default `http://localhost:5000`) and `-TimeoutSec`, exits
0 only when all checks pass, and runs on both **Windows PowerShell 5.1** and **pwsh 7**
(ASCII-only files, shared helpers in `_common.ps1`). Prompts are in English and `lang`
defaults to `en`:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-full-flow.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-context-retention.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-ui-behavior.ps1
# or: pwsh tests/test-full-flow.ps1
```

| Script | Chat turns | What it checks |
|---|---|---|
| `test-full-flow.ps1` | 3 (+1 LLM call with `-ConfirmWrite`) | understaffed engagements (`ENG-2026-NNN` ids), consultants for the gaps in the same conversation, a write request -> `requires_confirmation` + `pending_action.token` without `session_id`, `/chat/confirm {token, confirmed:false, lang}` -> `confirmed:false` + `audit_id`, second confirm 409, made-up token 404. With `-ConfirmWrite` it really confirms and writes to staffing-api (a new `SR-2026-NNN`). |
| `test-context-retention.ps1` | 6 | ordinal references, pronouns and entities across 6 turns of the same conversation (engagement -> consultants -> staffing request -> proposals). `-ResultsFile <path>` saves the details as JSON. |
| `test-ui-behavior.ps1` | 10 | several tools in one turn, consistency on Cloud courses, context retention, staffing requests list -> details, `search_consultants`, a reply in Italian with `lang=it`. |

Notes:
- A chat turn is one `POST /chat`; it costs one LLM call per round of the agent loop, so
  a turn that uses tools makes at least two. Cancelling a pending action makes none.
- A conversation = same `crewline_client_id` cookie **and** same `conversation_id`
  (`New-CrewlineSession` + `Send-CrewlineChat` in `_common.ps1`); the cookie alone opens
  a new conversation on every turn.
- `/chat/confirm` only takes `{token, confirmed, lang?, model?}`: the arguments that
  get executed are the ones stored server-side with the pending action.
- LLM replies vary: read the log before treating an isolated FAIL on a text pattern as
  a regression.
- The expected ids and names come from the seed in `staffing-api/seed/`. A stack that
  kept its data volume from earlier runs can hold extra records.

## Related tests

- `openapi/tests/` - spec-level tests (`.http` files + `Test-StaffingApi.ps1`) straight
  against staffing-api (`/api/...`).
- [`docs/DEMO-SCRIPT.md`](../docs/DEMO-SCRIPT.md) - the manual demo walkthrough, for
  when the flow has to be shown rather than verified.
- [`CLAUDE.md`](../CLAUDE.md) - conventions and verification commands in short.
