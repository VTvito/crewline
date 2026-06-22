# 🤖 SkillMatch — AI HR Assistant (MCP)

![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)
![Stack](https://img.shields.io/badge/stack-Flask%20%2B%20Go%20%2B%20Microcks-4f46e5)
![LLM](https://img.shields.io/badge/LLM-OpenAI%20%7C%20OpenRouter-10a37f)
![Run with Docker](https://img.shields.io/badge/run-docker%20compose-2496ed)

A conversational AI assistant for HR resource management, built around the **Model Context
Protocol (MCP)**. It helps managers find the right people for projects and tenders, analyze
skill gaps, and recommend training — using an OpenAI-compatible LLM and realistic mock APIs.

> A personal research project exploring advanced patterns in AI agent design: MCP-based tool
> discovery/execution, server-side session memory, and production-grade LLM orchestration.

![SkillMatch chat UI](docs/screenshots/01-home.png)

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
| **In-app guide** | A `?` button opens a built-in guide (capabilities + one-click example prompts), plus a one-time onboarding hint for first-time users |

---

## 📸 Screenshots

| One-time onboarding hint | In-app guide (`?`) |
|---|---|
| ![Onboarding hint](docs/screenshots/02-onboarding-hint.png) | ![Guide](docs/screenshots/03-help-guide.png) |

| Live model picker (OpenRouter) | Mobile |
|---|---|
| ![Model picker](docs/screenshots/04-model-picker.png) | ![Mobile](docs/screenshots/05-home-mobile.png) |

---

## 🏗️ Architecture

```
Browser (5000) → Flask Agent (orchestration) → MCP Server (tools) → Microcks (mock APIs)
```

```mermaid
flowchart LR
    B["🌐 Browser<br/>:5000"] -->|"/chat (cookies)"| F["🐍 Flask Agent<br/>web UI + LLM orchestrator"]
    F -->|"/list_tools · /execute_tool"| M["⚙️ MCP Server (Go)<br/>10 HR tools + session memory"]
    M -->|"REST"| K["🧪 Microcks<br/>:8080 — 4 mock HR APIs"]
    F -.->|"OpenAI-compatible"| L["🧠 LLM<br/>OpenAI / OpenRouter"]
```

- **Flask Agent** (Python) — serves the web UI, orchestrates the LLM, discovers/executes
  tools dynamically from the MCP server, and persists chat history (SQLite).
- **MCP Server** (Go) — exposes 10 HR tools and keeps server-side session context
  (last queried tenders, last search results) so the assistant retains context across turns.
- **Microcks** — serves 4 mock HR APIs from OpenAPI specs, so the demo runs without any real
  backend.

**MCP vs. classic function calling:** decoupled, scalable, and context-aware across turns.

---

## ⚡ Quick start

The LLM is provider-agnostic. First configure your key, then pick **Docker**
(recommended, cross-platform) or **local processes**.

### 1. Configure your API key

```bash
git clone https://github.com/VTvito/skillmatch.git && cd skillmatch
cp flask-agent/.env.example flask-agent/.env   # then edit it (see below)
```

Pick one of the two setups in `flask-agent/.env`:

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

### 2a. Run with Docker (recommended)

Only **Docker** is required — no local Python/Go toolchain. From the repo root:

```bash
docker compose up --build
```

This starts all four pieces (Microcks, an importer that auto-loads the 4 mock
specs, the Go MCP server, and the Flask agent) and serves the UI at
**http://localhost:5000**. First boot pulls images and may take a couple of
minutes; subsequent starts are fast. Stop with `Ctrl-C`, or:

```bash
docker compose down          # stop
docker compose down -v       # stop and wipe the chat-history volume
```

### 2b. Run locally (alternative)

Needs **Python 3.8+**, **Go 1.21+**, and **Docker** (for Microcks only).

```pwsh
# Windows / PowerShell — starts all three services and opens the browser
.\start-demo.ps1
.\stop-demo.ps1               # stop
```

<details>
<summary>Manual steps (any OS)</summary>

```bash
# 1. Python deps
cd flask-agent && python -m venv venv
.\venv\Scripts\Activate.ps1        # (Linux/Mac: source venv/bin/activate)
pip install -r requirements.txt && cd ..

# 2. Microcks + import the mock specs
cd microcks && docker-compose up -d && cd ..
./reimport-apis-clean.ps1          # uploads the 4 OpenAPI specs

# 3. MCP server (own terminal) and Flask agent (own terminal)
cd mcp-server && go run . hrserver
cd flask-agent && python app.py
```
</details>

### Verify
```bash
curl http://localhost:5000/health     # Flask (also checks MCP reachability)
curl http://localhost:8083/health     # MCP server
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
flask-agent/        # AI orchestrator (Python) — app.py, mcp_client.py, chat_store.py, SYSTEM_PROMPT.{it,en}.md, static/, Dockerfile
mcp-server/         # Business-logic server (Go) — main.go, mcp_hr_server.go (10 HR tools), Dockerfile
microcks/           # Mock API server (standalone docker-compose.yml)
openapi/            # API specifications (4 mock HR APIs) + spec-level tests/
tests/              # App-level PowerShell smoke/behavior tests (against :5000)
tools/ui-eval/      # Playwright UI quality check + README screenshot capture
docs/               # Technical documentation + screenshots/
docker-compose.yml  # One-command full stack (Microcks + importer + MCP + Flask)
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
