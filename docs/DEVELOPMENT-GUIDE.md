# Development guide

Come estendere SkillMatch. Per setup e avvio vedi il [README](../README.md);
per architettura e convenzioni vedi [CLAUDE.md](../CLAUDE.md).

## Prima di iniziare

1. Leggi `CLAUDE.md` (architettura, tool, convenzioni, gotcha).
2. Avvia lo stack (`./start-demo.ps1` o `docker compose up --build`) e verifica la
   baseline con `tests/test-full-flow.ps1` e `tests/test-context-retention.ps1`.

## Aggiungere un tool MCP

Il server Go è l'unica fonte di verità per i tool; il lato Flask li scopre, non
serve modificarlo.

1. **Definisci** il `Tool{...}` (nome, descrizione, `Param`) nella lista in
   `mcp-server/mcp_hr_server.go`. Per array di oggetti, imposta `Items` sul
   `Param` (vedi convenzione in `CLAUDE.md`).
2. **Implementa** l'handler e collegalo nello switch di `/execute_tool`. Valida
   gli argomenti con la forma comma-ok (`v, ok := m[k].(...)`) ed escapa i valori
   non fidati nelle URL (`url.PathEscape` / `url.QueryEscape`).
3. **Ricostruisci**: `go build ./... && go vet ./...` (o `/rebuild-mcp`).
4. **Testa** via `POST http://localhost:8083/execute_tool` con
   `{"tool":"...","params":{...}}`, poi conversazionalmente nella UI.
5. **Documenta** il tool in `CLAUDE.md`.

## Modificare il system prompt

Vive in `flask-agent/SYSTEM_PROMPT.it.md` e `SYSTEM_PROMPT.en.md` (uno per
lingua). **Modifica entrambi** tenendoli in sync; dettagli in
[SYSTEM-PROMPT-EXPLAINED.md](SYSTEM-PROMPT-EXPLAINED.md). Dopo, rigira
`tests/test-full-flow.ps1`.

## Cronologia chat e conversazioni

La persistenza è in `flask-agent/chat_store.py` (SQLite); le route
`/conversations*` e il loop in `chat()` stanno in `app.py`. La finestra inviata
al modello è limitata da `MAX_HISTORY_MESSAGES`; oltre `COMPACT_THRESHOLD` scatta
la compaction. Vedi [ARCHITETTURA-MEMORIE-E-FLUSSO.md](ARCHITETTURA-MEMORIE-E-FLUSSO.md).

## Test

| Test | Scopo |
|------|-------|
| `tests/test-full-flow.ps1` | flusso chat + tool end-to-end |
| `tests/test-context-retention.ps1` | conversazioni multi-turno |
| `tests/test-ui-behavior.ps1` | comportamenti UI |
| `tools/ui-eval/eval.mjs` | check UI (Playwright) + screenshot |

Se falliscono: verifica che i servizi rispondano
(`/health` su 5000/8083, `/api/health` su 8080), guarda i log, poi
`./stop-demo.ps1 && ./start-demo.ps1`.

## Qualità del codice

- **Python**: `black .`, `pylint *.py --exit-zero`, `mypy . --ignore-missing-imports`.
- **Go**: `go fmt ./...`, `go vet ./...`, `go build ./...`.

## Deployment (checklist produzione)

- [ ] `FLASK_SECRET_KEY` impostata (random) e `SESSION_COOKIE_SECURE=True` (HTTPS).
- [ ] `MCP_SERVER_URL`/`MICROCKS_BASE_URL` puntati agli ambienti reali.
- [ ] Chiavi API da un secret store, non da `.env` in chiaro.
- [ ] Immagine Microcks pinnata a una versione; monitoring/log attivi.
- [ ] Backup del file SQLite (`CHAT_DB_PATH`) se la cronologia va conservata.

## Formato dei commit

```
type(scope): descrizione breve
```
Tipi: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `chore`.
Esempio: `feat(chat): persist conversations in SQLite + compaction`.

## File chiave

| File | Quando toccarlo |
|------|-----------------|
| `mcp-server/mcp_hr_server.go` | aggiungere/modificare tool |
| `flask-agent/app.py` | endpoint, loop chat, compaction |
| `flask-agent/chat_store.py` | persistenza conversazioni |
| `flask-agent/SYSTEM_PROMPT.{it,en}.md` | comportamento dell'assistente |
| `flask-agent/static/` | UI (incl. `i18n.js`) |
