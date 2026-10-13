# Crewline — Flask agent

Web UI + orchestratore LLM di **Crewline** (Copilot HR agentico). Un unico loop
agente (`_run_turn`) serve sia lo streaming SSE sia la chat JSON; i tool vengono
scoperti a runtime dal tool server Go (`mcp-server`, :8083) che a sua volta chiama
`hr-api` (:8080). I tool di scrittura passano **sempre** da una conferma umana
lato server (`pending_actions` + `POST /chat/confirm`).

Provider via `LLM_PROVIDER`: **openai** (OpenAI / Azure / endpoint compatibili) o
**openrouter** (gateway multi-modello, catalogo live nel picker).

## Avvio rapido

```powershell
python -m venv venv; ./venv/Scripts/Activate.ps1
pip install -r requirements.txt
cp .env.example .env   # LLM_PROVIDER + OPENAI_API_KEY oppure OPENROUTER_API_KEY
python app.py          # http://127.0.0.1:5000
```

Prerequisiti: tool server (:8083) e hr-api (:8080) attivi, con lo stesso
`MCP_SHARED_TOKEN` su Flask e tool server. In alternativa `docker compose up --build`
dalla root del repo.

## Route

| Route | Descrizione |
|-------|-------------|
| `POST /chat/stream` | Turno in streaming (SSE). Body `{message, model?, lang?, conversation_id?}` |
| `POST /chat` | Stesso turno, non streaming: JSON `done` oppure `confirmation` (HTTP 200) |
| `POST /chat/confirm` | Decide un'azione in attesa: `{token, confirmed, lang?, model?}` → JSON come `done` + `audit_id`. 404 token ignoto/scaduto, 409 già deciso, 403 non proprietario. Gli argomenti **non** arrivano mai dal client |
| `GET /conversations/<id>/trace` | Trace del turno: `{events:[{turn_id, seq, kind, payload, duration_ms, created_at}]}` (`tool_call`, `tool_result`, `usage`, `confirmation`, `confirm_result`, `error`) |
| `GET /audit?limit=50` | Azioni di scrittura confermate/annullate del solo client corrente |
| `GET/POST /conversations`, `GET /conversations/<id>/messages`, `PATCH/DELETE /conversations/<id>`, `POST /conversations/<id>/compact` | Storico persistente (SQLite) |
| `GET /models`, `POST /model_health` | Modelli selezionabili e semaforo di disponibilità (OpenRouter) |
| `GET /mcp/status`, `GET /mcp/context?conversation_id=` | Stato del tool server e contesto di sessione |
| `GET /health` | 200 se il tool server risponde, altrimenti 503 |

Scrivere `/compact` in chat compatta la conversazione. Rate limit per browser
(`RATE_LIMIT_PER_MIN`) su `/chat`, `/chat/stream`, `/chat/confirm`: 429 + `Retry-After`.

## Eventi SSE (`/chat/stream`)

Frame `event: <kind>\ndata: <json>\n\n`.

| Evento | Payload |
|--------|---------|
| `meta` | `{request_id, turn_id, conversation_id, model, provider}` — sempre il primo |
| `delta` | `{text}` |
| `tool_call` | `{id, name, args}` — prima di eseguire un tool di lettura (mai `session_id`) |
| `tool_result` | `{id, name, ok, duration_ms, summary, count, error?}` |
| `usage` | `{prompt_tokens, completion_tokens, total_tokens, cost_usd, duration_ms, model, llm_calls}` — subito prima di `done` |
| `heartbeat` | `{}` ogni `HEARTBEAT_INTERVAL_S` s di silenzio |
| `confirmation` | `{response, requires_confirmation, pending_action:{token, tool, arguments, summary, expires_at}, conversation_id, model, function_calls}` — terminale |
| `error` | `{error, code?, model?}` — terminale; mai testo grezzo di eccezioni (solo `request_id`) |
| `done` | `{response, function_calls, mcp_enabled, session_id, conversation_id, model, provider, turn_id, usage}` — terminale; `redacted: true` se il guardrail ha sostituito la risposta |

Eventi legacy ancora emessi: `status {tool}`, `tools {tools}`.

**Heartbeat:** il generatore del turno gira in un thread che scrive su una coda; il
thread della richiesta la svuota ed emette `heartbeat` quando non arriva nulla.
**Abort:** se il browser interrompe il fetch, il turno si ferma al checkpoint
successivo (nessuna ulteriore chiamata LLM/tool) e salva il testo parziale con
` [interrotto]` / ` [interrupted]`.

## Guardrail

Un nonce per turno (`guardrails.new_nonce()`) recinta ogni output dei tool come dato
non fidato; un messaggio utente sospetto aggiunge una nota di sistema; una risposta
finale che riproduce il system prompt viene sostituita da `guardrails.refusal_message()`.

## Variabili d'ambiente

Elenco completo, con default e commenti, in [`.env.example`](.env.example): e' la
fonte di verita', qui solo le variabili che servono per partire.

| Var | Default | Scopo |
|-----|---------|-------|
| `LLM_PROVIDER` | `openai` | `openai` o `openrouter` |
| `OPENAI_API_KEY` / `OPENROUTER_API_KEY` | — | chiave del provider (obbligatoria) |
| `LLM_MODEL` / `LLM_MODELS` | `gpt-4o-mini` / — | modello di default / lista fissa (disattiva il catalogo live) |
| `MCP_SERVER_URL`, `MCP_SHARED_TOKEN` | `http://localhost:8083`, — | tool server e token `X-Agent-Token` (lo stesso valore sul tool server) |
| `CHAT_DB_PATH` | `data/chat.db` | SQLite dello storico |
| `APP_DEFAULT_LANG` | `en` | lingua di fallback (`it`/`en`) |
| `FLASK_HOST`, `FLASK_PORT` | `127.0.0.1`, `5000` | bind del server |

Budget e limiti di un turno (`MAX_TOOL_CALL_ITERATIONS`, `MAX_TOOL_CALLS_PER_TURN`,
`TURN_TIME_BUDGET_S`, `TOOL_RESULT_MAX_CHARS`, `RATE_LIMIT_PER_MIN`,
`PENDING_ACTION_TTL_S`, `DISABLE_WRITE_TOOLS`), parametri di generazione,
compaction e logging: stessa tabella in `.env.example`.

## File

- `app.py` — route, loop agente unico, HITL, trace/audit, compaction, rate limit.
- `chat_store.py` — SQLite: conversazioni, messaggi (anche `tool_calls` e risultati tool), `turn_events`, `pending_actions`, `audit_log`.
- `mcp_client.py` — client HTTP del tool server (token, cache, `MCPError`) + conversione schema → OpenAI.
- `guardrails.py` — rilevamento injection, recinzione output dei tool, controllo leak del prompt.
- `SYSTEM_PROMPT.{it,en}.md` — system prompt per lingua (tenerli allineati).
- `static/` — frontend.

## Verifica

```powershell
./venv/Scripts/python.exe -m pytest tests -q
./venv/Scripts/python.exe tests/_smoke_fake_llm.py   # LLM e tool server finti, nessuna rete
```

Architettura generale in [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md), come
estendere il sistema in [docs/DEVELOPMENT.md](../docs/DEVELOPMENT.md), scelte di
prompt in [docs/SYSTEM-PROMPT.md](../docs/SYSTEM-PROMPT.md), convenzioni in
[CLAUDE.md](../CLAUDE.md).
