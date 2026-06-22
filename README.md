# 🤖 SkillMatch — AI HR Assistant (MCP)

A conversational AI assistant for HR resource management, built around the **Model Context
Protocol (MCP)**. It helps managers find the right people for projects and tenders, analyze
skill gaps, and recommend training — using an OpenAI-compatible LLM and realistic mock APIs.

> A personal research project exploring advanced patterns in AI agent design: MCP-based tool
> discovery/execution, server-side session memory, and production-grade LLM orchestration.

---

## 🎯 What it does

| Feature | Capability |
|---------|-----------|
| **Employee search** | Find staff by skills (e.g., "Find Kubernetes experts") |
| **Skill gap analysis** | Analyze gaps for projects/tenders and rank candidates |
| **Training recommendations** | Suggest courses to close skill gaps |
| **Project planning** | Define requirements and reuse them across the conversation |
| **Job positions** | Manage open positions and applications |
| **Conversation history** | Persistent multi-conversation history (sidebar) with `/compact` |

---

## 🏗️ Architecture

```
Browser (5000) → Flask Agent (orchestration) → MCP Server (tools) → Microcks (mock APIs)
```

- **Flask Agent** (Python) — serves the web UI, orchestrates the LLM, discovers/executes
  tools dynamically from the MCP server, and persists chat history (SQLite).
- **MCP Server** (Go) — exposes 10 HR tools and keeps server-side session context
  (last queried tenders, last search results) so the assistant retains context across turns.
- **Microcks** — serves 4 mock HR APIs from OpenAPI specs, so the demo runs without any real
  backend.

**MCP vs. classic function calling:** decoupled, scalable, and context-aware across turns.

---

## ⚡ Quick start (5 min)

### Prerequisites
| Software | Min version | Check |
|----------|-------------|-------|
| Docker | Latest | `docker --version` |
| Python | 3.8+ | `python --version` |
| Go | 1.21+ | `go version` |
| An OpenAI-compatible **or** OpenRouter API key | — | — |

### Setup

**1. Clone & configure**
```pwsh
git clone <YOUR-REPO-URL> && cd skillmatch
cd flask-agent && cp .env.example .env   # then set your provider + API key (see below)
```

The LLM is provider-agnostic. Pick one of the two setups in `flask-agent/.env`:

**OpenAI (or any OpenAI-compatible endpoint)**
```
LLM_PROVIDER=openai
OPENAI_API_KEY=your-api-key-here
# LLM_MODEL=gpt-4o-mini                           # optional, default shown
# OPENAI_BASE_URL=https://your-endpoint/v1/       # optional: Azure OpenAI, local server, etc.
```

**OpenRouter (one key, many models — with a live model picker in the UI)**
```
LLM_PROVIDER=openrouter
OPENROUTER_API_KEY=sk-or-v1-...
# LLM_MODEL=openai/gpt-4o-mini                     # optional default; pick any in the UI
```
With OpenRouter the model picker in the header is populated **live** from the
OpenRouter catalog (searchable). See `.env.example` for all options
(`LLM_MODELS`, `OPENROUTER_LIVE_MODELS`, attribution headers, etc.).

**2. Install Python dependencies**
```pwsh
cd flask-agent
python -m venv venv
.\venv\Scripts\Activate.ps1
pip install -r requirements.txt
cd ..
```

**3. Pull mock API infrastructure**
```pwsh
cd microcks && docker-compose pull && cd ..
```

**4. Launch**
```pwsh
.\start-demo.ps1
```
Opens http://localhost:5000 (Flask), with Microcks @ 8080 and the MCP Server @ 8083.

**Stop services:** `.\stop-demo.ps1`

### Verify
```pwsh
curl http://localhost:5000/health
curl http://localhost:8083/health
# Then try in the UI: "Find employees with Kubernetes skills"
```

---

## 🎬 Demo scenarios

**1. Tender analysis with gap analysis**
```
User: "Show me the available tenders"
AI:   [Lists tenders with priority and status]
User: "Focus on tender 1: who are the best employees?"
AI:   [Analyzes the skill gap, shows partial/perfect matches, suggests courses]
```

**2. Project planning with context retention**
```
User: "I'm planning Project Apollo. I need a Senior Developer with AWS, Go, Kubernetes"
AI:   [Saves the project in session context]
User: "Now find employees for this project"
AI:   [Searches using the saved skills]
```

**3. Specific employee lookup**
```
User: "Give me the details for Mario Rossi"
AI:   [Full profile: skills, availability, contact]
```

**4. Job positions workflow**
```
User: "Are there open job positions for the digital transformation tender?"
AI:   [Lists related open positions]
User: "Show me the first one"
AI:   [Details: salary range, applications, required certifications]
```

**5. Training courses**
```
User: "Do you have courses for Cloud Computing?"
AI:   [Azure/AWS courses with dates, costs, duration]
```

---

## 📊 Mock data (4 APIs)

| API | Coverage | Sample data |
|-----|----------|-------------|
| **HR Employees** | Employee profiles | 44 employees + skills |
| **Training Catalog** | Training courses | 18 courses (Azure, K8s, DevOps, Java, Python) |
| **Tender Planning** | Projects/tenders | 15 tenders + skill requirements |
| **Job Positions** | Open positions | 15 positions + applications |

> ℹ️ The mock dataset is Italian-localized: some field names and values (e.g. skill levels)
> appear in Italian. The UI and the assistant default to Italian; a header picker
> switches to English. The chosen language drives both the interface and the
> assistant's reply language.

---

## 📁 Repository structure

```
flask-agent/   # AI orchestrator (Python) — app.py, mcp_client.py, chat_store.py, SYSTEM_PROMPT.{it,en}.md, static/
mcp-server/    # Business-logic server (Go) — main.go, mcp_hr_server.go (10 HR tools)
microcks/      # Mock API server (docker-compose.yml)
openapi/       # API specifications (4 mock HR APIs)
docs/          # Technical documentation
```

---

## 🔧 Configuration & tech stack

- **LLM**: two providers via `LLM_PROVIDER` — `openai` (OpenAI / Azure / any
  compatible endpoint) or `openrouter` (multi-model gateway). The model is
  selectable at runtime from the UI picker; on OpenRouter the picker is loaded
  live from the catalog, and **free models show a live availability dot**
  (🟢/🟡/🔴) so you can avoid overloaded ones. See
  [`flask-agent/.env.example`](flask-agent/.env.example).
- **Language**: bilingual UI and assistant — **Italian by default, English via a
  header picker** (`APP_DEFAULT_LANG` sets the server fallback). The chosen
  language drives the interface, the assistant's replies, and server messages.
- **History**: conversations persist in SQLite (`CHAT_DB_PATH`) and are listed in
  a sidebar. The model only receives the last `MAX_HISTORY_MESSAGES`; past
  `COMPACT_THRESHOLD` (or on `/compact`) older turns are summarized, so token cost
  per turn stays flat as a chat grows.
- **Ports** (configurable via env): Flask `5000` (`FLASK_HOST`/`FLASK_PORT`,
  bound to `127.0.0.1` by default), MCP Server `MCP_PORT` (8083),
  Microcks `MICROCKS_BASE_URL` (8080).
- **Stack**: Python/Flask, Go (stdlib), Microcks, Docker.

---

## 📚 Documentation

- **[docs/STACK-EVALUATION.md](docs/STACK-EVALUATION.md)** — Stack evaluation: per-component
  verdict, what Microcks does, history/cost trade-offs.
- **[docs/ARCHITETTURA-MEMORIE-E-FLUSSO.md](docs/ARCHITETTURA-MEMORIE-E-FLUSSO.md)** — Memories
  (persistent history + MCP context) and the `/chat` flow (Italian).
- **[docs/SYSTEM-PROMPT-EXPLAINED.md](docs/SYSTEM-PROMPT-EXPLAINED.md)** — System-prompt design.
- **[docs/DEVELOPMENT-GUIDE.md](docs/DEVELOPMENT-GUIDE.md)** — Contributor workflow.
- **[docs/ROADMAP.md](docs/ROADMAP.md)** — Possible future directions.
- **[docs/STRUCTURE.md](docs/STRUCTURE.md)** — Project layout.

---

## 🔧 Troubleshooting

| Issue | Solution |
|-------|----------|
| **Docker not started** | Open Docker Desktop, wait for startup, then `.\start-demo.ps1` |
| **Port already in use** | `Get-NetTCPConnection -LocalPort 5000,8080,8083` → find & stop the process |
| **Microcks not responding** | `cd microcks && docker-compose restart && cd .. && .\reimport-apis-clean.ps1` |
| **LLM errors** | Check the key for your `LLM_PROVIDER` (`OPENAI_API_KEY` or `OPENROUTER_API_KEY`), rate limits, and (if used) `OPENAI_BASE_URL`. An auth failure shows a clear in-chat message. |
| **Model picker empty (OpenRouter)** | The catalog is fetched from OpenRouter; check network access. It falls back to the static list and re-tries after `MODEL_CATALOG_TTL`. |
| **Free model slow / overloaded** | Pick a model with a green availability dot 🟢 in the picker (free models often get rate-limited). A model that just failed is flagged red until `MODEL_HEALTH_TTL` elapses. |

---

## 📄 License

Released under the [MIT License](LICENSE).
