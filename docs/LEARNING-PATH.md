# Learning path

A reading order through the code that follows one chat turn from the browser to the database
and back. Stops 1 to 8 are a turn that only reads; stops 9 and 10 are a turn that writes;
stop 11 is the tests that pin both.

Functions are named rather than given line numbers, because lines move. Search for the name.

Before reading, watch a turn happen. Either start the scripted UI
(`node tools/ui-eval/mock-server.mjs`, then http://localhost:5055) or the real stack
([DEMO-SCRIPT.md](DEMO-SCRIPT.md)), ask a question, and keep the **Behind the scenes** panel open. Everything
that panel shows is produced by the code below.

## Part 1: a turn that reads

### 1. The browser sends the message

- `flask-agent/static/js/chat.js`: `sendMessage()`
- `flask-agent/static/js/api.js`: `streamChat()`, `parseSSEFrame()`

The client posts to `/chat/stream` and reads Server-Sent Events from the response body. Note
what it sends: the text, a `conversation_id`, the model and the language. It never sends tool
arguments.

### 2. Flask accepts the turn

- `flask-agent/app.py`: `chat_stream()`, then `_prepare_turn()`

Rate limit, client identity from the `crewline_client_id` cookie, language and model validation, and
the tool list for this turn. `POST /chat` goes through the same preparation and drains the
same generator, which is why there is no second code path.

### 3. Tools are discovered, not hardcoded

- `flask-agent/mcp_client.py`: `discover_tools()`, `convert_to_openai_tools()`
- `mcp-server/tool_server.go`: `toolDefinitions()`

The Go file is the single source of truth for tools. Flask fetches the list (cached for
`TOOLS_CACHE_TTL` seconds) and converts each definition into an OpenAI tool schema. This is
where the `mutating` flag originates; remember it for stop 9.

### 4. The context is assembled: two memories

- `app.py`: `_build_system_prompt()`, `_fetch_context_info()`, `_history_messages()`
- `flask-agent/chat_store.py`: `get_recent_messages()`, `normalize_window()`

The model does not get the whole transcript. It gets the system prompt, a compaction summary
if one exists, the last `MAX_HISTORY_MESSAGES` messages, and a short index of what the tools
returned recently, fetched from the tool server. `normalize_window()` is worth reading
slowly: cutting a window in the wrong place leaves a tool result without its call, and the
provider rejects the whole request. [ADR 0002](adr/0002-two-memories.md) explains why the
index lives next to the tools and not in the transcript.

### 5. The loop

- `app.py`: `_run_turn()`, `_turn_body()`, `_llm_stream_call()`
- wrappers: `_with_heartbeat()`, `_sse()`

`_turn_body()` is the agent: call the model, run the tools it asked for, append the results,
repeat until it answers. Find the three budgets (LLM rounds, executed tool calls, wall clock)
and what happens when each one runs out. The generator yields `(kind, payload)` events;
`_with_heartbeat()` runs it in a worker thread so a slow provider still produces frames.

### 6. A read tool runs

- `mcp_client.py`: `execute_tool()`
- `tool_server.go`: `handleToolExecution()`, `authorized()`, `dispatch()`, `toolSearchConsultants()`, `apiRequest()`
- `staffing-api/handlers.go`: `listConsultants()`

Three hops. Note that `session_id` is set by Flask, never taken from the model, and that the
tool server returns the matching records and keeps a condensed copy of them in its session
context (`condenseConsultants()`): shaping and remembering data for a model is its job, which
is the reason it is a separate service from `staffing-api`.

### 7. The result goes back to the model as data

- `app.py`: `_serialize_tool_result()`, `_fence()`
- `flask-agent/guardrails.py`: `wrap_tool_output()`

The result is truncated to `TOOL_RESULT_MAX_CHARS` and wrapped in a fence carrying a nonce
generated for this turn, so text inside a record cannot pose as an instruction. Read the
comments in `guardrails.py`: this is a mitigation, not a boundary, and the code says so.
The truncation is a plain character cut; exercise 6 in [EXERCISES.md](EXERCISES.md) is about
what that does to a large result.

### 8. The turn ends

- `app.py`: `_guard_answer()`, `maybe_autocompact()`, the `usage` and `done` events
- `guardrails.py`: `output_leaks_system_prompt()`

The answer is checked for system-prompt leakage, the messages and the trace events are
persisted, usage is reported, and a long conversation is folded into a summary.

## Part 2: a turn that writes

### 9. The model asks for a write and the turn stops

- `app.py`: the mutating branch inside `_turn_body()`
- `chat_store.py`: `create_pending_action()`
- `static/js/chat.js`: `finishConfirmation()`
- `static/js/gate.js`: `createGate()`

When the requested tool is `mutating`, nothing is executed. The call and its arguments are
stored in SQLite with an owner and an expiry, and the stream ends with a `confirmation` event
that carries a token. The browser renders the arguments for review but does not get to send
them back. [ADR 0003](adr/0003-server-side-pending-actions-for-hitl.md) covers the reasoning.

### 10. The user confirms

- `app.py`: `chat_confirm()`
- `chat_store.py`: `claim_pending_action()`, `add_audit_entry()`
- `tool_server.go`: `toolCreateStaffingRequest()`, `newValidator()`, `auditWrite()`
- `staffing-api/handlers.go`: `writeGuard()`, `idempotencyMiddleware()`, `createStaffingRequest()`

`/chat/confirm` takes a token and a decision. The claim is atomic, so a second click gets a
409. The stored arguments are executed, with the token forwarded as `Idempotency-Key` so that
`staffing-api` replays its first response instead of writing twice. Both a confirmation and a
cancellation produce an audit row. Then the model gets one call, with tools disabled, to
phrase the outcome: the loop does not resume.

### 11. The tests that pin all of this

- `flask-agent/tests/fakes.py`, `conftest.py`: a scripted model and a fake tool server
- `tests/test_app_turn.py::test_sse_read_tool_turn_sequence`
- `tests/test_app_hitl.py::test_confirm_executes_stored_arguments`
- `tests/test_chat_store_window.py`
- `mcp-server/tool_server_test.go`: `TestIdempotencyKeyForwardedAndStripped`
- `staffing-api/handlers_test.go`: `TestCreateEngagementIdempotencyReplay`

`fakes.py` is the part most worth copying into your own project: it lets you test every
branch of a harness without a model, a network or a key.

## Concept to code

| Concept | Where |
|---|---|
| Agent loop | `app.py`: `_turn_body()` |
| Tool schema | `tool_server.go`: `toolDefinitions()`; `mcp_client.py`: `convert_to_openai_tools()` |
| Human in the loop | `app.py`: `chat_confirm()`; `chat_store.py`: `create_pending_action()`, `claim_pending_action()` |
| Idempotency | `staffing-api/handlers.go`: `idempotencyMiddleware()` |
| Short-term memory | `chat_store.py`: `get_recent_messages()`, `normalize_window()` |
| Compaction | `app.py`: `maybe_autocompact()` |
| Tool session context | `tool_server.go`: `Session`; `app.py`: `_fetch_context_info()` |
| Streaming protocol | `app.py`: `_llm_stream_call()`, `_sse()`; [ARCHITECTURE.md](ARCHITECTURE.md#3-one-turn-end-to-end) |
| Trace | `chat_store.py`: `turn_events`; `GET /conversations/<id>/trace` |
| Prompt-injection defence | `guardrails.py` |
| System prompt | `flask-agent/SYSTEM_PROMPT.en.md`; [SYSTEM-PROMPT.md](SYSTEM-PROMPT.md) |

Next: [EXERCISES.md](EXERCISES.md).
