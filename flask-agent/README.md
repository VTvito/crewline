# Crewline — Flask agent

Web UI + LLM orchestrator of **Crewline** (Agentic Staffing Copilot). The worked
example is a consulting firm that staffs consultants on client engagements. One
agent loop (`_run_turn`) serves both the SSE stream and the JSON chat; tools are
discovered at runtime from the Go tool server (`mcp-server`, :8083), which in
turn calls `staffing-api` (:8080). Write tools **always** go through a
server-side human confirmation (`pending_actions` + `POST /chat/confirm`).

Provider via `LLM_PROVIDER`: **openai** (OpenAI / Azure / compatible endpoints)
or **openrouter** (multi-model gateway, live catalog in the picker).

## Quick start

```powershell
python -m venv venv; ./venv/Scripts/Activate.ps1
pip install -r requirements.txt
cp .env.example .env   # LLM_PROVIDER + OPENAI_API_KEY or OPENROUTER_API_KEY
python app.py          # http://127.0.0.1:5000
```

Prerequisites: the tool server (:8083) and staffing-api (:8080) running, with the
same `MCP_SHARED_TOKEN` on Flask and on the tool server. Or run
`docker compose up --build` from the repo root.

## Routes

| Route | Description |
|-------|-------------|
| `POST /chat/stream` | Streaming turn (SSE). Body `{message, model?, lang?, conversation_id?}` |
| `POST /chat` | Same turn, not streamed: JSON `done` or `confirmation` (HTTP 200) |
| `POST /chat/confirm` | Decides a pending action: `{token, confirmed, lang?, model?}` → JSON like `done` + `audit_id`. 404 unknown/expired token, 409 already decided, 403 not the owner. Arguments **never** come from the client |
| `GET /conversations/<id>/trace` | Turn trace: `{events:[{turn_id, seq, kind, payload, duration_ms, created_at}]}` (`tool_call`, `tool_result`, `usage`, `confirmation`, `confirm_result`, `error`) |
| `GET /audit?limit=50` | Confirmed/cancelled write actions of the current client only |
| `GET/POST /conversations`, `GET /conversations/<id>/messages`, `PATCH/DELETE /conversations/<id>`, `POST /conversations/<id>/compact` | Persistent history (SQLite) |
| `GET /models`, `POST /model_health` | Selectable models and availability indicator (OpenRouter) |
| `GET /mcp/status`, `GET /mcp/context?conversation_id=` | Tool server status and session context |
| `GET /health` | 200 when the tool server answers, 503 otherwise |

Typing `/compact` in the chat compacts the conversation. Per-browser rate limit
(`RATE_LIMIT_PER_MIN`) on `/chat`, `/chat/stream`, `/chat/confirm`: 429 +
`Retry-After`. Conversations are scoped to the `crewline_client_id` cookie
(there is no login).

## SSE events (`/chat/stream`)

Frames are `event: <kind>\ndata: <json>\n\n`.

| Event | Payload |
|-------|---------|
| `meta` | `{request_id, turn_id, conversation_id, model, provider}` — always first |
| `delta` | `{text}` |
| `tool_call` | `{id, name, args}` — before a read tool runs (never `session_id`) |
| `tool_result` | `{id, name, ok, duration_ms, summary, count, error?, truncated?}` |
| `usage` | `{prompt_tokens, completion_tokens, total_tokens, cost_usd, duration_ms, model, llm_calls}` — just before `done`; a turn that ends on `confirmation` carries the same object inside that event instead |
| `heartbeat` | `{}` every `HEARTBEAT_INTERVAL_S` s of silence |
| `confirmation` | `{response, requires_confirmation, pending_action:{token, tool, arguments, summary, expires_at}, conversation_id, model, function_calls, mcp_enabled, turn_id, usage}` — terminal |
| `error` | `{error, code, request_id, model?}` — terminal; never raw exception text (quote the `request_id` to find it in the log) |
| `done` | `{response, function_calls, mcp_enabled, session_id, conversation_id, model, provider, turn_id, usage}` — terminal; `redacted: true` when the guardrail replaced the answer |

Legacy events still emitted: `status {tool}`, `tools {tools}`.

**Heartbeat:** the turn generator runs in a thread that writes to a queue; the
request thread drains it and emits `heartbeat` when nothing arrives.
**Abort:** when the browser aborts the fetch, the turn stops at its next
checkpoint (no further LLM/tool calls) and saves the partial text with
` [interrupted]` / ` [interrotto]`.

## Guardrails

A per-turn nonce (`guardrails.new_nonce()`) fences every tool output as untrusted
data; a suspicious user message adds a system note; a final answer that
reproduces the system prompt is replaced by `guardrails.refusal_message()`.

## Environment variables

The full list, with defaults and comments, is in [`.env.example`](.env.example):
that file is the source of truth; below are only the ones needed to start.

| Var | Default | Purpose |
|-----|---------|---------|
| `LLM_PROVIDER` | `openai` | `openai` or `openrouter` |
| `OPENAI_API_KEY` / `OPENROUTER_API_KEY` | — | provider key (required) |
| `LLM_MODEL` / `LLM_MODELS` | `gpt-4o-mini`, or `nvidia/nemotron-3.5-lightning:free` with OpenRouter / — | default model / fixed list (disables the live catalog) |
| `MCP_SERVER_URL`, `MCP_SHARED_TOKEN` | `http://localhost:8083`, — | tool server and `X-Agent-Token` value (same value on the tool server) |
| `CHAT_DB_PATH` | `data/chat.db` | chat history SQLite file |
| `APP_DEFAULT_LANG` | `en` | fallback language (`en`/`it`) |
| `FLASK_HOST`, `FLASK_PORT` | `127.0.0.1`, `5000` | server bind |

`STAFFING_API_TOKEN` and `STAFFING_API_URL` are also listed in `.env.example`,
but Flask does not read them: they configure the two Go services.
`start-demo.ps1` takes `MCP_SHARED_TOKEN` and `STAFFING_API_TOKEN` from this
file and exports them to all three processes; compose injects its own values
(from the host environment, default `crewline-dev-token`). Nothing loads
`STAFFING_API_URL` from this file: the tool server reads it from its own
environment and defaults to `http://localhost:8080`.

Per-turn budgets and limits (`MAX_TOOL_CALL_ITERATIONS`,
`MAX_TOOL_CALLS_PER_TURN`, `TURN_TIME_BUDGET_S`, `TOOL_RESULT_MAX_CHARS`,
`RATE_LIMIT_PER_MIN`, `PENDING_ACTION_TTL_S`, `DISABLE_WRITE_TOOLS`), generation
parameters, compaction and logging: see `.env.example`.

## Files

- `app.py` — routes, the single agent loop, HITL, trace/audit, compaction, rate limit.
- `chat_store.py` — SQLite: conversations, messages (including `tool_calls` and tool results), `turn_events`, `pending_actions`, `audit_log`.
- `mcp_client.py` — HTTP client for the tool server (token, cache, `MCPError`) + schema → OpenAI conversion.
- `guardrails.py` — injection detection, fencing of tool output, prompt-leak check.
- `SYSTEM_PROMPT.{en,it}.md` — the system prompt, one file per language (keep them in sync).
- `static/` — frontend.

## Checks

```powershell
./venv/Scripts/python.exe -m pytest tests -q
./venv/Scripts/python.exe tests/_smoke_fake_llm.py   # fake LLM and tool server, no network
```

Overall architecture in [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md), how to
extend the system in [docs/DEVELOPMENT.md](../docs/DEVELOPMENT.md), prompt
choices in [docs/SYSTEM-PROMPT.md](../docs/SYSTEM-PROMPT.md), conventions in
[CLAUDE.md](../CLAUDE.md).
