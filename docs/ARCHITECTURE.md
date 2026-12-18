# Architecture

Crewline is a reference agent built for study: a chat UI over a single tool-calling loop,
where the worked example is a staffing manager at a consulting firm asking about client
engagements, consultants, skill gaps and training, and **changing** staffing data only after
confirming the change in the interface.

This document describes what the running system does, endpoint by endpoint, and names the
function that does it. For a reading order through the code see
[LEARNING-PATH.md](LEARNING-PATH.md).

Related: [DEVELOPMENT.md](DEVELOPMENT.md) (how to run and extend it),
[SYSTEM-PROMPT.md](SYSTEM-PROMPT.md) (prompt design), [DEMO-SCRIPT.md](DEMO-SCRIPT.md)
(guided demo), [adr/](adr/) (the three decisions worth arguing about).

## 1. Three services

```
Browser (http://localhost:5000)
   |  POST /chat/stream  (SSE)  ·  POST /chat/confirm  ·  GET /conversations, /audit, /trace
   v
Flask agent        flask-agent/      Python      port 5000
   |  the only component that talks to the LLM provider
   |  GET /list_tools · POST /execute_tool   (HTTP JSON + X-Agent-Token)
   v
Tool server        mcp-server/       Go          port 8083
   |  15 tools (10 read, 5 mutating) + in-RAM session context
   |  GET/POST/PUT /api/...   (HTTP JSON + X-Agent-Token on writes)
   v
staffing-api       staffing-api/     Go + SQLite port 8080
   implements the 4 OpenAPI contracts in openapi/, seeded from their examples
```

### Why they are split

| Boundary | Reason |
|---|---|
| Flask agent vs tool server | The agent owns the conversation, the model and the budget; it must not own business logic. Tools are **discovered** at request time from `/list_tools`, so adding a tool is a Go-only change ([DEVELOPMENT.md](DEVELOPMENT.md#5-adding-a-tool)). |
| Tool server vs staffing-api | The tool server shapes data for a language model (condensed records, ranking, session context). staffing-api is a plain REST service that could be replaced by a real resource-management system without touching the agent. |
| staffing-api vs the OpenAPI specs | `openapi/*.yaml` is the contract; `staffing-api/seed/*.json` is generated from the examples in those specs (`staffing-api/seed/_extract.py`). The demo data and the documented API cannot drift apart. |

The split also draws the security boundary: writes reach the data layer only through the
tool server, and the Flask agent calls a mutating tool only after the user has confirmed
it ([section 4](#4-the-human-in-the-loop-write-flow)). The tool server itself has no
notion of confirmation: it runs a write for any caller that holds the shared token, so
the gate is only as strong as that secret.

## 2. The two memories

Crewline keeps state in two different places, on purpose. They answer different questions.

| | Chat history | Tool session context |
|---|---|---|
| Where | SQLite, `flask-agent/chat_store.py` (`CHAT_DB_PATH`, default `flask-agent/data/chat.db`) | Process RAM, `mcp-server/tool_server.go` (`Session` struct) |
| Keyed by | `conversation_id`, owned by the `crewline_client_id` cookie | `session_id` = the same `conversation_id` |
| Holds | messages (user / assistant / tool), `turn_events`, `pending_actions`, `audit_log`, the compaction summary | defined projects, `last_queried_engagements`, `last_search_results` |
| Written by | every turn, in `_turn_body()` and `chat_confirm()` | the tools themselves (`saveEngagements`, `saveSearchResults`) |
| Read by | the model, as the recent window (`MAX_HISTORY_MESSAGES`) plus the summary | `_fetch_context_info()`, appended to the system prompt as a reference index |
| Survives restart | yes (file on disk / Docker volume) | no |
| Eviction | none; history is never deleted automatically | LRU at `MAX_SESSIONS`, idle cleanup after `SESSION_TTL_MIN`, lists capped at `MAX_SESSION_RESULTS` |
| Purpose | "what did we say" | "what does *the second engagement* refer to" |

Why two: the full transcript is durable and cheap to store but expensive to send to a
model, so only a window of it reaches the LLM. The ordinal resolution ("the second
engagement", "the first consultant") needs the *list the tool actually returned*, not the
prose the model wrote about it — so it lives next to the tool that produced it. Losing
it on restart is acceptable: the business data is in staffing-api, and the next list rebuilds
the index. See [adr/0002-two-memories.md](adr/0002-two-memories.md).

Concretely, `_build_system_prompt()` (`flask-agent/app.py`) assembles, in order:
the per-language system prompt, today's date, the condensed tool context
(`ENGAGEMENT REFERENCE INDEX`, `CONSULTANT REFERENCE INDEX`), and the conversation summary
when one exists.

## 3. One turn, end to end

`POST /chat/stream` returns Server-Sent Events. `POST /chat` consumes the *same*
generator and returns the final JSON, so the two endpoints cannot drift.

Event order for a turn that calls one read tool:

```
meta -> tools -> tool_call -> status -> tool_result -> delta x N -> usage -> done
```

`heartbeat` can appear between any two events. A turn that needs a write ends on
`confirmation` instead of `usage`/`done`. Any fatal error ends the stream with `error`.

| Event | Payload | Produced in `flask-agent/app.py` |
|---|---|---|
| `meta` | `request_id`, `turn_id`, `conversation_id`, `model`, `provider` | `_turn_body()`, always the first event |
| `delta` | `{text}` — one chunk of the answer | `_llm_stream_call()`, yielded as the provider streams |
| `tools` | `{tools: [name, ...]}` — legacy announcement of the round | `_turn_body()`, before the calls run |
| `tool_call` | `{id, name, args}` | `_turn_body()`, immediately before executing a tool |
| `status` | `{tool}` — legacy "running" marker | `_turn_body()`, right after `tool_call` |
| `tool_result` | `{id, name, ok, duration_ms, summary, count, error?, truncated?}` | `_turn_body()`, after `mcp_client.execute_tool()` returns |
| `confirmation` | `{response, requires_confirmation, pending_action:{token, tool, arguments, summary, expires_at}, usage, ...}` | `_turn_body()`, when the model calls a mutating tool |
| `usage` | `{prompt_tokens, completion_tokens, total_tokens, cost_usd, duration_ms, model, llm_calls}` | `_usage_payload()`, emitted before `done` and also on the confirmation path |
| `heartbeat` | `{}` | `_with_heartbeat()`, when nothing arrived for `HEARTBEAT_INTERVAL_S` |
| `done` | `{response, function_calls, conversation_id, model, provider, turn_id, usage, redacted?}` | `_turn_body()`, last event of a completed turn |
| `error` | `{error, code, request_id, model?}` | `_classify_provider_error()` or `_run_turn()`; the SSE frame carries the body, the HTTP status is used by `POST /chat` |

Mechanics worth knowing:

- **The generator runs in a worker thread.** `_with_heartbeat()` starts `_run_turn()` in a
  thread and drains its queue, so a slow provider call still produces heartbeat frames and
  the connection is not treated as dead by proxies.
- **Abort is cooperative.** When the browser aborts the fetch, Flask closes the response
  iterator; the wrapper sets an abort flag and the turn stops at its next checkpoint
  (`_check_abort()`), persisting the partial answer with an interrupted marker. No further
  LLM or tool call is made.
- **Tool output is fenced.** Every tool result is wrapped by `guardrails.wrap_tool_output()`
  with a per-turn nonce before it is appended to the message list
  ([SYSTEM-PROMPT.md](SYSTEM-PROMPT.md#4-the-tool-output-fence)). Two paths are not
  fenced: the tool context index and the compaction summary, both of which contain
  tool-derived text and are placed in the system prompt.
- **Budgets are enforced inside the loop**: `MAX_TOOL_CALL_ITERATIONS` (LLM rounds),
  `MAX_TOOL_CALLS_PER_TURN` (executed tools; extra calls get an error result the model can
  act on), `TURN_TIME_BUDGET_S` (wall clock, checked before every LLM and tool call),
  `TOOL_RESULT_MAX_CHARS` (results truncated with a note carrying the item count).

## 4. The human-in-the-loop write flow

Five tools are marked `Mutating: true` in `toolDefinitions()`: `create_staffing_request`,
`create_engagement`, `enroll_consultants_in_course`, `update_consultant_availability`,
`submit_staffing_proposal`. When the model calls one, the turn **stops**. Nothing is executed.

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser
    participant F as Flask agent
    participant S as chat.db SQLite
    participant T as Tool server Go
    participant H as staffing-api

    B->>F: POST /chat/stream with the user message
    F->>F: the model returns a call to a mutating tool
    F->>S: create_pending_action conv, client_id, tool, args, ttl
    S-->>F: token and expires_at
    F-->>B: SSE confirmation with pending_action: token, tool, arguments, summary, expires_at
    Note over B,F: the turn ends here. Arguments stay server-side, only the token is in the browser

    B->>F: POST /chat/confirm with token and confirmed true
    F->>S: claim_pending_action token, atomic, a replay gets 409
    F->>T: POST /execute_tool, idempotency_key = token, header X-Agent-Token
    T->>H: POST /api/..., JSON content type, X-Agent-Token, Idempotency-Key = token
    H->>H: first use of the key, execute and store status and body
    H-->>T: 201 and the created record
    T->>T: AUDIT write_audit log line, field names and ids only
    T-->>F: success true, result with message and record
    F->>S: add_audit_entry decision confirmed, result_status ok
    F->>F: one LLM call to phrase the outcome
    F-->>B: 200 with response, confirmed true, audit_id, usage
```

The properties this buys:

- **Arguments are never accepted from the client.** `/chat/confirm` takes
  `{token, confirmed, lang?, model?}` only; the executed arguments are the ones stored with
  the pending action. Tampering with the request body changes nothing.
- **The token is the idempotency key.** Flask sends it as `params.idempotency_key`; the tool
  server strips it from the body and forwards it as the `Idempotency-Key` header; staffing-api
  stores status+body on first use and replays them (with `Idempotent-Replayed: true`) for any
  later request with the same key. A double-click, a retry or a replayed request cannot write
  twice.
- **Every decision is audited twice.** `chat_store.add_audit_entry()` records
  decision (`confirmed` / `cancelled`), result status and error in `audit_log`, readable at
  `GET /audit?limit=`. The Go side logs one `AUDIT {"event":"write_audit", ...}` line per
  mutating call with field *names* and ids only — never names or e-mail addresses.
- **Refusals are explicit.** Unknown or expired token: 404. Already decided: 409. Token
  belonging to another browser: 403. Read-only mode (`DISABLE_WRITE_TOOLS=true`): 403
  `write_tools_disabled`, even for a token created before the flag was set.
- **Cancelling is a first-class outcome**: it records a `cancelled` audit entry, writes a
  `cancelled` tool message so the transcript stays coherent, and answers with
  `confirmed:false`.

See [adr/0003-server-side-pending-actions-for-hitl.md](adr/0003-server-side-pending-actions-for-hitl.md).

### The shared-secret chain

The confirmation gate is only worth something if a write cannot go around it. Two hops,
two secrets:

| Hop | Header | Env var | Enforced by |
|---|---|---|---|
| Flask -> tool server | `X-Agent-Token` | `MCP_SHARED_TOKEN` (same value on both sides) | `authorized()` in `tool_server.go`, on `/execute_tool` **and** `/context`; 401 on mismatch |
| Tool server -> staffing-api | `X-Agent-Token` | `STAFFING_API_TOKEN` (same value on both sides) | `writeGuard()` in `staffing-api/handlers.go`, on POST/PUT/PATCH/DELETE; 401 on mismatch |

Plus a content-type rule: staffing-api rejects any mutating request whose `Content-Type` is not
`application/json` with **415**. A cross-site HTML form can only send `text/plain`,
`multipart/form-data` or `application/x-www-form-urlencoded` and is not preflighted, so this
one rule blocks the CSRF shape of the attack even when no token is configured.

Two fail-safes:

- The tool server **refuses to start** without `MCP_SHARED_TOKEN` (`ALLOW_INSECURE_TOOL_SERVER=true`
  forces it, with a loud log line). Without this, `authorized()` would fail open and any local
  process could run a write tool.
- `staffing-api` reads are deliberately open (smoke checks and curl examples use them); only writes
  are guarded.

## 5. Observability

Every turn is traceable without a debugger.

- **`request_id`** — 12 hex chars, generated per HTTP request in `_ensure_client_id()`,
  returned in the `X-Request-Id` response header, present on every log line (including from
  the turn worker thread, via a `threading.local`), and included in error payloads so a user
  can quote it.
- **`turn_id`** — a uuid per turn, in `meta`, in every persisted message and in every trace
  event.
- **Structured logs** — `log_event(kind, **fields)` writes `kind k=v k=v` in text mode or one
  JSON object per line with `LOG_FORMAT=json`. Kinds in use: `turn_start`, `llm_call`,
  `llm_retry`, `tool_call`, `tool_result`, `tool_budget_exceeded`, `time_budget_exceeded`,
  `tool_refused`, `turn_aborted`, `rate_limited`, `hitl` (`stage=pending` /
  `stage=decided`), `usage`, `guardrail`.
- **Personal data stays out of the logs.** `redact_args()` in Flask masks the value of
  personal fields as `<set>`; `redactParams()` in Go logs them as `[redacted]`.
- **Tokens and cost per turn** — the provider is asked for usage on the stream
  (`stream_options.include_usage`); `_usage_payload()` adds `duration_ms`, `llm_calls`,
  `model` and `cost_usd`. Cost is computed from the OpenRouter catalog prices
  (`_estimate_cost()`), and is `null` for providers with no price catalog. The agent panel
  shows the same numbers the `usage` event carries.
- **`GET /conversations/<id>/trace`** — the per-turn event log persisted in `turn_events`:
  `tool_call`, `tool_result`, `usage`, `confirmation`, `confirm_result`, `error`. Scoped to
  the caller's own conversations.
- **`GET /audit?limit=`** — the caller's confirmed and cancelled write actions.
- **Health** — `GET /health` on Flask (200 only when the tool server answers),
  `GET /health` on the tool server (`{"status":"ok","tools_count":15,"sessions":N}`),
  `GET /health` on staffing-api.

## 6. The cost model

Chat history is durable, but **persistence is not context**. Two mechanisms keep the
per-turn token cost flat as a conversation grows:

1. **The window.** Only the last `MAX_HISTORY_MESSAGES` (default 20) messages after the
   summary point are sent to the model (`_history_messages()` +
   `chat_store.get_recent_messages()`). `normalize_window()` guarantees the window is a
   valid transcript: an assistant message whose `tool_calls` fell outside the window is
   stripped of them, and tool results left orphaned are dropped — otherwise the provider
   rejects the request.
2. **Compaction.** Past `COMPACT_THRESHOLD` (default 30) un-summarized messages,
   `compact_conversation()` folds the older turns into a running summary with one cheap LLM
   call; the summary is appended to the system prompt and the raw turns are no longer sent.
   The user can trigger it by typing `/compact`, or via
   `POST /conversations/<id>/compact`.

What this costs in practice: the number of messages sent per turn stops growing, so the
prompt-token count of turn 50 looks like the prompt-token count of turn 5, plus a summary
of a few hundred tokens. Tool results are also capped at `TOOL_RESULT_MAX_CHARS` before
they reach the model.

## 7. Security model, and its limits

What the system actually enforces:

- **Writes need a human.** Mutating tools never run inside a turn; they run in
  `/chat/confirm` with server-stored arguments. This is the control that matters.
- **Writes need both secrets.** `MCP_SHARED_TOKEN` to reach the tool server,
  `STAFFING_API_TOKEN` plus a JSON content type to reach staffing-api.
- **Conversations are scoped.** `_owned_conversation()` checks the `crewline_client_id` cookie
  on every conversation, trace, message and confirm route, so one browser cannot read or
  decide another's.
- **Rate limiting.** `RATE_LIMIT_PER_MIN` per `client_id` on `/chat`, `/chat/stream` and
  `/chat/confirm` (429 with `Retry-After`).
- **Read-only mode.** `DISABLE_WRITE_TOOLS=true` hides mutating tools from the model,
  refuses a hallucinated call to one, and refuses pending tokens at confirm time.
- **Guardrails, as defense in depth.** Tool output is fenced as data with a per-turn nonce
  and forged fences are neutralized; a user message that looks like an injection attempt
  adds a defensive system note; an answer that reproduces a long verbatim chunk of the
  system prompt is replaced by a localized refusal. None of this is a security boundary on
  its own: a model can always be talked into *asking* for a write. The gate is what stops
  the write.
- **No personal data in logs or in the pending-action UI beyond what the user typed**;
  an hourly housekeeping thread deletes pending actions that expired more than a day ago.

What it does **not** do, and you should know before exposing it:

- **No login.** Identity is a durable `crewline_client_id` cookie. Anyone who copies that cookie
  value gets those conversations. Flask binds to `127.0.0.1` by default for this reason.
- **staffing-api reads are open.** Anyone who can reach port 8080 can read the (synthetic)
  staffing dataset. Only writes are guarded.
- **The shared secrets are static strings** in `.env` / compose, the same for every user.
  They separate services, not people.
- **Cookies are not `Secure`** (the demo runs over plain HTTP on localhost); behind HTTPS
  that flag and a real session store are the first things to change.
- **The dataset is synthetic.** Names, e-mail addresses, clients and engagements in
  `staffing-api/seed/` are invented sample data.
- **The tool server is stateful in RAM.** Running more than one replica would split the
  session context; it is a single-process design.

- **The tool server does not verify the confirmation.** It runs a mutating tool for any
  caller with `MCP_SHARED_TOKEN`, and the default token is public.

Next: [DEVELOPMENT.md](DEVELOPMENT.md) to run it, [ROADMAP.md](ROADMAP.md) for what is
missing, [EXERCISES.md](EXERCISES.md) to close some of these gaps yourself.
