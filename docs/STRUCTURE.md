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

- **`DEVELOPMENT-GUIDE.md`** — Contributor workflow.
- **`ROADMAP.md`** — Possible future directions.
- **`STRUCTURE.md`** — This file (project layout).
- **`ARCHITETTURA-MEMORIE-E-FLUSSO.md`** ⭐ — Deep dive (in Italian) on session
  management, data flow, and performance optimizations.
- **`SYSTEM-PROMPT-EXPLAINED.md`** — Prompt-engineering notes: candidate ranking rules,
  response formatting, proactive execution.

---

## 📦 Source code

```
flask-agent/          # Python Flask AI agent (orchestrator + web UI)
├── app.py            # Main Flask application
├── mcp_client.py     # MCP server client
├── SYSTEM_PROMPT.md  # LLM system prompt
├── requirements.txt  # Python dependencies
├── .env.example      # Configuration template
└── static/           # Frontend (HTML/CSS/JS)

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
OpenAI-compatible LLM. The MCP server keeps server-side session context (last queried
tenders, last search results) so the assistant retains context across turns.
