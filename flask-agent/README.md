# Flask Agent - AI Orchestrator

AI Agent per HR Skills Platform. Orchestrazione the LLM + MCP Server + Microcks.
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
| `GET /health` | Health check |
| `POST /clear` | Reset conversazione/sessione |

**Prerequisiti:** MCP Server (:8083) e Microcks (:8080) devono essere attivi.

Vedi [README principale](../README.md) per documentazione completa.
