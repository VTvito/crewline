# Crewline

**Ask in plain language who can staff a project, and let the assistant do the digging — but never let it change anything without your confirmation.**

Crewline is a working proof of concept of an agentic HR copilot. You type a question, it queries
your HR data through a tool server, shows every call it made, and stops for your approval before
it writes anything back.

![The assistant proposes a write and waits for confirmation](docs/screenshots/07-agent-panel-hitl.png)

---

## The work it takes off your desk

**Staffing a tender.** Today: open the skills sheet, filter, cross-check who is free in November,
check who holds the certification, then write it up. With Crewline: one question, one table,
with the gaps and the people who are close enough to train.

**Opening a position.** Today: agree the role, copy the requirements from the tender, fill the
form in the recruiting tool. With Crewline: say what you need, read the summary it prepared,
press Confirm. The record is created with an audit entry against your name.

**Answering "who knows Kubernetes and is free in December?"** Today: three tools and a colleague
to ask. With Crewline: one line, with the answer grounded in the actual records, not invented.

It is an assistant for people who already know the job. It does the lookups and the paperwork,
and hands the judgement back to you.

---

## What you see on screen

The screenshot above is one real turn. Three things are deliberate:

- **The answer is a table, not a paragraph.** Names, roles, skills and the date each person
  frees up, so you can act on it.
- **The Agent panel on the right shows the work.** Which tool ran, with which arguments, how
  long it took, how many records came back, plus the tokens and the cost of the turn. If the
  assistant is wrong, you can see where it went wrong.
- **The write is a card, not a sentence.** Every argument is listed before anything happens.
  Confirm or cancel. Nothing reaches the database in between.

---

## Run it

You need Docker and an API key for an OpenAI-compatible provider ([OpenRouter](https://openrouter.ai/keys)
has a free tier that works here).

```bash
git clone https://github.com/VTvito/crewline.git && cd crewline
cp flask-agent/.env.example flask-agent/.env     # add your key, see below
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

Open **http://localhost:5000**. The database is seeded on first start with 44 employees,
15 tenders, 15 open positions, 96 applications and 18 courses, so there is something to ask
about immediately.

### The first three questions

```
Mostrami le gare con gap di competenze e i 3 dipendenti migliori per la prima
Chi è disponibile a dicembre con Kubernetes?
Apri una posizione per un DevOps Engineer a Milano per la prima gara
```

The third one stops at the confirmation card. That is the point of the demo.
The interface and the assistant speak Italian by default; the header switches both to English.

A guided five-minute walkthrough is in [docs/DEMO-SCRIPT.md](docs/DEMO-SCRIPT.md).

---

## What is in the box

| | |
|---|---|
| **15 tools, 5 of them writes** | Employee search, gap analysis against a tender, course recommendations, tenders, open positions and applications; writes create a position or a tender, enrol people on a course, update availability, register an application. |
| **Confirmation before every write** | The pending action is stored server side; the browser only gets a token. Arguments cannot be tampered with, a replayed token is refused, and the token doubles as the idempotency key so a double click cannot create two records. |
| **An audit trail** | Every confirmed or cancelled write is recorded with the arguments, the outcome and who decided. `GET /audit`, and visible in the Agent panel. |
| **Visible reasoning** | Tool calls stream to the UI as they happen, with duration and result size, and are replayed from `GET /conversations/<id>/trace` when you reopen a conversation. |
| **Cost you can see** | Tokens in and out, estimated cost and latency per turn. Conversations persist in SQLite and older turns are folded into a running summary, so a long chat does not cost more per message. |
| **Defence in depth** | Tool output is fenced as data with a per-turn nonce, injection patterns are flagged, and the answer is checked for system-prompt leakage. The write gate is the control that actually matters. |
| **Model and language at runtime** | Pick any catalogued model from the header, with a live availability dot for free models. Italian and English, interface and answers. |

---

## What it is not

- **Not connected to your systems.** It talks to `hr-api`, a small Go service that implements
  four OpenAPI contracts over SQLite and ships with realistic but invented data. Swapping in a
  real backend means implementing those contracts or writing an adapter, not rewriting the agent.
- **Not multi-user.** There is no login. Identity is a durable browser cookie, which is enough
  for a demo and not enough for production.
- **Not the MCP protocol.** The tool server speaks an MCP-style HTTP contract — dynamic tool
  discovery, a `mutating` flag, structured errors — but not JSON-RPC over stdio or SSE. A native
  endpoint is on the roadmap. See [ADR 0001](docs/adr/0001-http-json-tool-server-vs-native-mcp.md).
- **Not a finished product.** It is a portfolio-grade proof of concept, tested and documented,
  with the known gaps written down in [docs/ROADMAP.md](docs/ROADMAP.md).

---

## How it is put together

```mermaid
flowchart LR
    B["Browser :5000"] -->|"POST /chat/stream (SSE)"| F["Flask agent<br/>UI + LLM orchestration"]
    F -->|"/list_tools · /execute_tool<br/>X-Agent-Token"| M["Go tool server :8083<br/>15 tools + session context"]
    M -->|"REST + Idempotency-Key<br/>X-Agent-Token"| K["hr-api :8080<br/>SQLite, 4 OpenAPI contracts"]
    F -.->|"OpenAI-compatible"| L["LLM<br/>OpenAI / OpenRouter"]
```

The agent never hardcodes the tool list: it discovers it at request time, and the `mutating`
flag on each tool is what triggers the confirmation gate. A write can only reach the data
through the tool server, which holds a shared secret — calling `hr-api` directly is refused.

Details in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

---

## Connecting it to real data

`hr-api` is the reference implementation of the four contracts in [`openapi/`](openapi/).
To point Crewline at a real HR system you either implement those contracts in front of it, or
write an adapter per domain — employees to your HRIS, courses to your LMS, tenders to your bid
system. The tool server, the confirmation gate and the audit trail stay as they are, which is
the part that makes an agent safe to put in front of real records.

---

## Development and tests

```powershell
docker compose up --build                       # whole stack
.\start-demo.ps1                                # local processes instead (Windows)

flask-agent\venv\Scripts\python.exe -m pytest flask-agent\tests   # 130 offline tests, no key needed
go test ./...                                   # in hr-api\ and mcp-server\
node tools\ui-eval\eval.mjs --mock              # UI checks against a mock backend
```

Everything above runs without an API key and without the stack being up. The live smoke scripts
in [`tests/`](tests/) do need a key. CI runs all of it plus a Docker build on every push.

[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) covers the layout, the environment variables, the
tool-server contract and how to add a tool.

---

## Documentation

| | |
|---|---|
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | Services, the two memories, a turn end to end, the write gate, observability, security limits |
| [DEMO-SCRIPT.md](docs/DEMO-SCRIPT.md) | Five-minute walkthrough, English and Italian |
| [DEVELOPMENT.md](docs/DEVELOPMENT.md) | Run it, extend it, test it |
| [SYSTEM-PROMPT.md](docs/SYSTEM-PROMPT.md) | How the prompt is designed and kept in two languages |
| [ROADMAP.md](docs/ROADMAP.md) | Done, next, and the known gaps |
| [adr/](docs/adr/) | Why the tool server is HTTP, why there are two memories, why pending actions live server side |

Italian readers: [README.it.md](README.it.md).

---

## License

MIT — see [LICENSE](LICENSE). The data in `hr-api/seed/` is invented; any resemblance to real
people is accidental.
