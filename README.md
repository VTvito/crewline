# Crewline

**A small, complete, framework-free reference agent: one tool-calling loop with a human-approval gate on every write, built to be read, taken apart and rebuilt.**

Crewline is a teaching codebase. It shows what the harness around a language model has to do
once the model is allowed to change data: budgets, runtime tool discovery, a server-side
confirmation gate with idempotent writes, a streaming event protocol, a persisted tool trace,
and a bounded context window. It is about 3,200 lines of Python and 3,100 of Go (tests and the
browser code aside), with no agent framework in between, so every moving part is in a file you
can open.

It runs on invented consulting-staffing data and is **not a product**: no login, static shared secrets, one
shared dataset. Do not deploy it.

![The agent proposes a write and waits for confirmation](docs/screenshots/07-agent-panel-hitl.png)

*The scripted demo turn used by the UI check: the model asked for a write, the server stored it
as a pending action, and nothing reaches the database until someone presses Confirm.*

---

## Who this is for

People who can read Python and a little Go and want to see how an agent is put together
without a framework hiding the interesting parts: students, engineers evaluating whether to
build or adopt, anyone who wants a working base to modify.

| To do this | You need |
|---|---|
| Click through the UI with scripted answers | Node 18+ |
| Run the test suite | Python 3.10+ (and Go 1.25 for the Go tests) |
| Run the real agent | Docker and an API key for an OpenAI-compatible provider |

---

## What it is, precisely

- **A single agent with a single loop.** The model picks the next tool, the harness runs it and
  feeds the result back, until the model answers. No planner, no sub-agents, no retrieval.
- **Native function calling, hand-rolled.** The raw `openai` SDK against any OpenAI-compatible
  endpoint. No LangChain, no LangGraph, no agents SDK.
- **Three services.** An orchestrator (Flask), a tool server (Go) and a system of record
  (Go + SQLite), each with one job.
- **An interrupt on writes.** A call to a mutating tool ends the turn. The arguments stay on
  the server, the browser gets a one-time token, and the write runs only on confirmation.

```mermaid
flowchart LR
    B["Browser :5000"] -->|"POST /chat/stream (SSE)"| F["Flask agent<br/>the loop, the gate, the trace"]
    F -->|"/list_tools · /execute_tool<br/>X-Agent-Token"| M["Go tool server :8083<br/>15 tools + session context"]
    M -->|"REST + Idempotency-Key<br/>X-Agent-Token"| K["staffing-api :8080<br/>SQLite, seeded sample data"]
    F -.->|"OpenAI-compatible"| L["LLM provider"]
```

---

## What you can learn from it

| Pattern | Where to read it | How deep it goes |
|---|---|---|
| Agent loop with three budgets (rounds, tool calls, wall clock) | `flask-agent/app.py`: `_run_turn`, `_turn_body` | Solid |
| One loop for streaming and non-streaming | `app.py`: `chat_stream`, `/chat` drains the same generator | Solid |
| Runtime tool discovery and schema conversion | `flask-agent/mcp_client.py`, `toolDefinitions()` in `mcp-server/tool_server.go` | Solid |
| Human-approval gate: pending action, one-time token, atomic claim | `app.py`: `chat_confirm`; `flask-agent/chat_store.py`: `create_pending_action`, `claim_pending_action` | Solid, the centrepiece |
| Idempotent writes end to end | `staffing-api/handlers.go`: `idempotencyMiddleware` | Solid mechanism |
| Audit log of confirmed and cancelled writes | `chat_store.py`: `add_audit_entry` | Partial: "who" is a browser cookie |
| SSE event protocol with heartbeat and cooperative abort | `app.py`: `_llm_stream_call`, `_with_heartbeat` | Solid |
| Two memories: transcript vs tool session context | `chat_store.py`, `Session` in the Go tool server | Solid idea |
| Context window that keeps tool calls and results paired | `chat_store.py`: `normalize_window` | Solid |
| Compaction into a running summary | `app.py`: `maybe_autocompact` | Partial |
| Tool output fenced as data, injection and leak checks | `flask-agent/guardrails.py` | Demonstration level: regex and substring checks |
| Testing a harness with a scripted fake model | `flask-agent/tests/fakes.py`, `conftest.py` | Solid |
| Decisions written down with their trade-offs | [docs/adr/](docs/adr/) | Solid |

The "how deep" column is deliberate. This repo implements a chosen subset of current
agent-engineering practice well, some of it at demonstration level, and leaves the rest out.

---

## What it deliberately leaves out

Each of these is a gap you can close yourself; several are worked into
[docs/EXERCISES.md](docs/EXERCISES.md).

- **Evaluations.** The tests prove the plumbing, not the quality of the answers. There is no
  scenario set and no scoring of tool sequences.
- **Authentication and per-user permissions.** Identity is a durable browser cookie. Reads on
  `staffing-api` are open.
- **The MCP protocol.** The tool server speaks a small MCP-style HTTP contract (dynamic
  discovery, a `mutating` flag, structured errors), not JSON-RPC. The directory is called
  `mcp-server` for that resemblance only. See
  [ADR 0001](docs/adr/0001-http-json-tool-server-vs-native-mcp.md).
- **The gate at the tool boundary.** The confirmation lives in Flask. The tool server runs a
  write for any caller holding the shared token, and the default token is public.
- **Resuming the loop after approval.** After a confirmed write the model gets one call to
  phrase the outcome; it cannot continue with further tools.
- **Pagination of tool results.** Results are cut at a character limit, so a broad search can
  reach the model truncated.
- **Tracing, retries with backoff, model fallback, token-based context budgets, durable
  execution.** Absent or minimal.

Known defects are listed in [docs/ROADMAP.md](docs/ROADMAP.md) rather than hidden; some of them
are good first fixes.

---

## Try it

### 1. The UI in one minute, no key

```bash
git clone https://github.com/VTvito/crewline.git && cd crewline
node tools/ui-eval/mock-server.mjs
```

Open **http://localhost:5055**. This is the real frontend against a scripted backend: the
answers are canned, but the streaming, the tool timeline and the confirmation card behave as
they do with a model. Ask anything, then ask it to open a staffing request.

### 2. The tests, no key

```bash
python -m venv flask-agent/venv
flask-agent/venv/bin/pip install -r flask-agent/requirements.txt pytest   # Windows: flask-agent\venv\Scripts\pip
flask-agent/venv/bin/python -m pytest flask-agent/tests -q                # 130 tests, offline

(cd staffing-api && go test ./...)
(cd mcp-server && go test ./...)
```

The Python suite uses a fake model and a fake tool server and never reads your `.env`.

### 3. The real agent

You need Docker and a key for an OpenAI-compatible provider.

```bash
cp flask-agent/.env.example flask-agent/.env     # then edit it, see below
docker compose up --build
```

In `flask-agent/.env`, set one of the two:

```bash
LLM_PROVIDER=openrouter
OPENROUTER_API_KEY=sk-or-v1-...
# or
LLM_PROVIDER=openai
OPENAI_API_KEY=sk-...
```

Open **http://localhost:5000**. The database is seeded on first start with 44 consultants,
15 client engagements, 15 open staffing requests, 96 proposals and 18 courses.

- With OpenRouter the default is a small free model, `nvidia/nemotron-3.5-lightning:free`, so no
  credit is needed. Free models have request limits and are sometimes overloaded: if that
  happens, pick another one tagged **FREE** in the model picker. Not all of them support tools.
- `OPENAI_BASE_URL` accepts any OpenAI-compatible endpoint, including a local one.
- On macOS, port 5000 may be taken by AirPlay Receiver; turn it off or change the published
  port in `docker-compose.yml`.

Three questions to start with:

```
Show me the understaffed engagements and the 3 best consultants for the first one
Who is available in December with Kubernetes?
Open a staffing request for a DevOps Engineer with Kubernetes and Terraform in London for the first engagement
```

The third one stops at the confirmation card. The interface is in English by
default and the header switches it to Italian; the answers follow the language you write in.

---

## Follow one turn through the code

[docs/LEARNING-PATH.md](docs/LEARNING-PATH.md) walks a single chat turn from the browser to
the database and back in eleven stops, first a read and then a confirmed write, naming the
function to open at each one. It is the recommended way into the code.

Then break something on purpose. [docs/EXERCISES.md](docs/EXERCISES.md) starts with removing a
safeguard and watching a named test fail, and ends with swapping the staffing domain for your own.

---

## The worked example: consulting staffing

The domain is only there to give the agent something real to do: a consulting firm that
staffs its consultants on client engagements. The agent finds people by skill, compares an
engagement's required skills with who is available, suggests courses, and takes five kinds of
write (open a staffing request, create an engagement, enrol consultants on a course, update
availability, register a proposal). There are 15 tools, 10 reads and 5 writes.

Identifiers, API paths, tool parameters and data are in English. Five entities carry the
whole example; you will see their ids in the confirmation card and in the tool timeline:

| Entity | What it is | Id | API |
|---|---|---|---|
| Consultant | a person the firm can staff, with skills, certifications and availability | `CON-10001` | `/api/consultants` |
| Engagement | a client engagement in the pipeline, with required skills and staffing coverage | `ENG-2026-001` | `/api/engagements` |
| Staffing request | an uncovered role on an engagement, with urgency, office and a daily rate range in EUR | `SR-2026-001` | `/api/staffing-requests` |
| Proposal | a person put forward for a staffing request, an internal consultant or an external profile | `PROP-2026-001` | `/api/staffing-requests/{id}/proposals` |
| Course | a training course that closes a missing skill | `COURSE-K8S-201` | `/api/courses` |

---

## Documentation

| Document | What it covers |
|---|---|
| [LEARNING-PATH.md](docs/LEARNING-PATH.md) | One turn end to end, as a reading order through the code |
| [EXERCISES.md](docs/EXERCISES.md) | Graded exercises, each with a way to check the result |
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | Services, the two memories, the event protocol, the write gate, security limits |
| [DEVELOPMENT.md](docs/DEVELOPMENT.md) | Run it, configure it, the tool-server contract, adding a tool, tests |
| [SYSTEM-PROMPT.md](docs/SYSTEM-PROMPT.md) | How the prompt is designed and kept in two languages |
| [DEMO-SCRIPT.md](docs/DEMO-SCRIPT.md) | A five-minute guided run of the live stack |
| [ROADMAP.md](docs/ROADMAP.md) | Known issues and what is worth building next |
| [adr/](docs/adr/) | Why the tool server is HTTP, why there are two memories, why pending actions live server side |

Italian readers: [README.it.md](README.it.md).

`CLAUDE.md` and `.claude/` are the working notes and helpers for an AI coding agent; the
project was built with one, and they are left in as part of the example.

---

## License

MIT, see [LICENSE](LICENSE). Use it as a starting point for your own agent. The data in
`staffing-api/seed/` is invented; any resemblance to real people or companies is accidental.
