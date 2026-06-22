# Flask Agent - AI Orchestrator

AI Agent per HR Skills Platform. Orchestra LLM + MCP Server + Microcks.
Supporta due provider via `LLM_PROVIDER`: **openai** (OpenAI / Azure / endpoint
compatibili) e **openrouter** (gateway multi-modello con model picker live in UI).

## Quick Start

```powershell
pip install -r requirements.txt
cp .env.example .env  # Configura LLM_PROVIDER + OPENAI_API_KEY o OPENROUTER_API_KEY
python app.py         # http://127.0.0.1:5000
```

## Endpoint principali

| Endpoint | Descrizione |
|----------|-------------|
| `POST /chat` | Conversazione; accetta `{message, model?}` (model opzionale dal picker) |
| `GET /models` | Provider, modello di default e lista modelli (live su OpenRouter) |
| `GET /mcp/status` | Stato MCP server + tool scoperti |
| `GET /mcp/context` | Contesto della sessione utente corrente |
| `GET /health` | Health check (verifica anche la raggiungibilità dell'MCP server) |
| `GET/POST/PATCH/DELETE /conversations…` | Storico conversazioni persistenti (+ `/compact`) |
| `POST /clear` | Reset (legacy, sostituito da `POST /conversations`) |

**Prerequisiti:** MCP Server (:8083) e Microcks (:8080) devono essere attivi.

## Variabili d'ambiente (estratto)

Configurate in `.env` (vedi `.env.example` per l'elenco completo):

| Var | Default | Scopo |
|-----|---------|-------|
| `LLM_PROVIDER` | `openai` | `openai` o `openrouter` |
| `OPENAI_API_KEY` / `OPENROUTER_API_KEY` | — | chiave del provider scelto |
| `LLM_MODEL` | `gpt-4o-mini` | modello di default |
| `MAX_HISTORY_MESSAGES` | `20` | finestra inviata al modello |
| `COMPACT_THRESHOLD` | `30` | soglia di compaction |
| `APP_DEFAULT_LANG` | `it` | lingua di fallback (`it`/`en`) |
| `CHAT_DB_PATH` | `data/chat.db` | file SQLite dello storico |
| `MCP_SERVER_URL` | `http://localhost:8083` | endpoint del server Go |

## File chiave

- `app.py` — route Flask, loop multi-tool `/chat`, route conversazioni, compaction.
- `chat_store.py` — persistenza SQLite (conversazioni/messaggi + summary).
- `mcp_client.py` — client HTTP del server Go + converter schema tool → OpenAI.
- `SYSTEM_PROMPT.{it,en}.md` — system prompt per lingua (tenerli in sync).
- `static/` — frontend (HTML/CSS/JS, incl. `i18n.js`).

Vedi [README principale](../README.md) per architettura e [CLAUDE.md](../CLAUDE.md)
per convenzioni.
