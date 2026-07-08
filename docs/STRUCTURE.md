# 📁 Project Structure

## Root-level files

### 🚀 Scripts (automation)
- `start-demo.ps1` - Start all services (hr-api + MCP Server + Flask Agent)
- `stop-demo.ps1` - Stop all services gracefully
- `hr-api/seed/_extract.py` - Regenerate the hr-api seed JSON from the OpenAPI examples

### 🐳 Stack
- `docker-compose.yml` - One-command full stack (hr-api + MCP + Flask)

### 🧪 Tests
- `tests/` - App-level PowerShell smoke/behavior tests (run against `:5000`)
- `openapi/tests/` - Spec-level tests (`.http` + `Test-ApiHR.ps1`) against hr-api
- `tools/ui-eval/` - Playwright UI check + README screenshot capture

### 📖 Documentation
- `README.md` - Quick start guide and overview
- `CLAUDE.md` - Architecture, tools & conventions (Claude Code guidance)
- `LICENSE` - MIT license

---

## 📚 `/docs` folder

- **`STACK-EVALUATION.md`** — Stack evaluation, hr-api explained, history/cost trade-offs.
- **`ARCHITETTURA-MEMORIE-E-FLUSSO.md`** (Italian) — The two memories (persistent
  SQLite history + MCP in-memory context) and the `/chat` flow.
- **`SYSTEM-PROMPT-EXPLAINED.md`** — System-prompt design (externalized per language).
- **`DEVELOPMENT-GUIDE.md`** — Contributor workflow.
- **`ROADMAP.md`** — Possible future directions.
- **`STRUCTURE.md`** — This file (project layout).

---

## 📦 Source code

```
flask-agent/          # Python Flask AI agent (orchestrator + web UI)
├── app.py             # Main Flask application (chat loop, conversation routes, compaction)
├── mcp_client.py      # MCP server client
├── chat_store.py      # SQLite persistence for conversations/messages
├── SYSTEM_PROMPT.it.md # LLM system prompt (Italian, default)
├── SYSTEM_PROMPT.en.md # LLM system prompt (English)
├── requirements.txt   # Python dependencies
├── .env.example       # Configuration template
├── data/              # SQLite chat DB (gitignored, created at runtime)
└── static/            # Frontend (HTML/CSS/JS — incl. i18n.js)

├── Dockerfile         # Flask agent container image

mcp-server/           # Go MCP server (business logic / tools)
├── main.go           # Server entry point
├── mcp_hr_server.go  # Tool implementations (10 HR tools)
└── Dockerfile        # MCP server container image

hr-api/               # Stateful HR REST API (Go + SQLite)
├── handlers.go          # REST routes + filters
├── store.go             # SQLite document store
├── seed.go + seed/*.json # data seeded from the OpenAPI examples
└── README.md

openapi/              # API specifications (4 mock HR APIs)
├── hr-employees.yaml     # HR Employees API
├── training-catalog.yaml # Training Catalog API
├── tender-planning.yaml  # Tender Planning API
├── job-positions.yaml    # Job Positions API
└── tests/                # Spec-level tests (.http + Test-ApiHR.ps1)

tests/                # App-level PowerShell smoke/behavior tests
tools/ui-eval/        # Playwright UI check + README screenshot capture
docker-compose.yml    # One-command full stack
```

---

## 🎯 Development workflow

```bash
# Option A — full stack in Docker (cross-platform)
docker compose up --build      # rebuilds and restarts everything
docker compose down            # stop

# Option B — local processes (Windows / PowerShell)
.\start-demo.ps1               # 1. start services
# 2. edit mcp-server/mcp_hr_server.go or flask-agent/app.py
cd mcp-server && go build ./... # 3. rebuild Go  (and/or pip install for Python)
.\stop-demo.ps1; .\start-demo.ps1   # 4. restart
```

---

## 🧩 Architecture at a glance

```
Browser (5000) → Flask Agent (orchestration) → MCP Server (tools) → hr-api (SQLite)
```

The Flask agent discovers tools dynamically from the MCP server and orchestrates an
OpenAI-compatible LLM. It persists chat history in SQLite (`chat_store.py`) while the
MCP server keeps in-memory session context (last queried tenders, last search results)
so the assistant retains context across turns.
