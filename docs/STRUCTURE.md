# 📁 Project Structure

## Root-level files

### 🚀 Scripts (automation)
- `start-demo.ps1` - Start all services (Microcks + MCP Server + Flask Agent)
- `stop-demo.ps1` - Stop all services gracefully
- `reimport-apis-clean.ps1` - Re-import the OpenAPI specs into Microcks after updates

### 📖 Documentation
- `README.md` - Quick start guide and overview
- `CLAUDE.md` - Architecture, tools & conventions (Claude Code guidance)
- `LICENSE` - MIT license

---

## 📚 `/docs` folder

- **`STACK-EVALUATION.md`** — Stack evaluation, Microcks explained, history/cost trade-offs.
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

mcp-server/           # Go MCP server (business logic / tools)
├── main.go           # Server entry point
└── mcp_hr_server.go  # Tool implementations (10 HR tools)

microcks/             # Mock API infrastructure
├── docker-compose.yml
└── README.md

openapi/              # API specifications (4 mock HR APIs)
├── hr-employees.yaml   # HR Employees API
├── training-catalog.yaml # Training Catalog API
├── tender-planning.yaml # Tender Planning API
└── job-positions.yaml       # Job Positions API
```

---

## 🎯 Development workflow

```bash
# 1. Start services
.\start-demo.ps1

# 2. Make changes (edit mcp-server/mcp_hr_server.go or flask-agent/app.py)

# 3. Rebuild
cd mcp-server && go build ./...
# and/or
cd flask-agent && pip install -r requirements.txt

# 4. Restart services
.\stop-demo.ps1
.\start-demo.ps1
```

---

## 🧩 Architecture at a glance

```
Browser (5000) → Flask Agent (orchestration) → MCP Server (tools) → Microcks (mock APIs)
```

The Flask agent discovers tools dynamically from the MCP server and orchestrates an
OpenAI-compatible LLM. It persists chat history in SQLite (`chat_store.py`) while the
MCP server keeps in-memory session context (last queried tenders, last search results)
so the assistant retains context across turns.
