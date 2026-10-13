# Test

Crewline ha tre livelli di test. I primi due girano offline (niente chiave LLM,
niente stack avviato) e sono quelli eseguiti dalla CI (`.github/workflows/ci.yml`);
il terzo usa l'LLM reale e si lancia a mano.

| Livello | Dove | Serve | In CI |
|---|---|---|---|
| 1. Unit offline | `flask-agent/tests/`, `hr-api/*_test.go`, `mcp-server/*_test.go` | Python + Go | si |
| 2. UI con backend finto | `tools/ui-eval/` (`eval.mjs --mock`) | Node + Chromium | si |
| 3. Smoke live | `tests/*.ps1` (questa cartella) | stack avviato + chiave LLM | no |

## 1. Unit offline

**pytest** (Flask agent): un `FakeOpenAI` e un `FakeMCP` (`flask-agent/tests/fakes.py`)
sostituiscono il client LLM e il server tool; `conftest.py` imposta l'ambiente *prima*
di importare `app` (DB SQLite temporaneo, provider `openai` con chiave finta, MCP su una
porta dove non ascolta nessuno) e disattiva `load_dotenv`, quindi il `.env` locale con
la chiave vera non viene mai letto. Nessuna chiamata di rete.

```powershell
cd flask-agent
.\venv\Scripts\python.exe -m pytest tests -q        # Windows
# python -m pytest tests -q                          # Linux/macOS, dopo pip install -r requirements.txt pytest
```

Coperto: sequenza SSE di un turno con tool di lettura (`meta` ... `done`), parita'
`/chat` non-streaming, cap iterazioni e `MAX_TOOL_CALLS_PER_TURN`, troncamento dei
risultati, HITL (token, niente `session_id`, argomenti manomessi ignorati, doppio
confirm 409, scaduto 404, altro client 403, annulla -> audit `cancelled`),
`DISABLE_WRITE_TOOLS`, trace, audit per client, isolamento delle conversazioni,
compattazione, `resolve_model`/`resolve_lang`, rate limit 429, abort con risposta
parziale + marcatore, leak del system prompt sostituito dal rifiuto, guardrail,
conversione schema e header `X-Agent-Token` di `mcp_client`.

`flask-agent/tests/_smoke_fake_llm.py` e' lo smoke script originale (stesso fake LLM,
eseguibile a mano: `.\venv\Scripts\python.exe tests\_smoke_fake_llm.py`); pytest non lo
raccoglie.

**Go** (idempotenza, validazione, token, enum vs seed):

```powershell
cd hr-api;     go build ./...; go vet ./...; go test ./...
cd mcp-server; go build ./...; go vet ./...; go test ./...
gofmt -l hr-api mcp-server      # deve stampare niente
```

`mcp-server` legge `../hr-api/seed/*.json` in `TestEnumsCoverSeedData` (si salta da solo
se la cartella manca).

## 2. UI con backend finto

`tools/ui-eval/mock-server.mjs` serve `flask-agent/static` e simula tutti gli endpoint
(SSE compreso, conferma HITL, conversazioni, trace, audit). `eval.mjs --mock` lo avvia
su una porta libera e guida Chromium con Playwright: ~70 check (Markdown, timeline
agente, card di conferma, Stop, palette `/`, dark mode, drawer mobile, nessun errore in
console) e rigenera gli screenshot `01-08` in `docs/screenshots/` (in inglese; con `--lang it`
la serie italiana in `docs/screenshots/it/`). Esce con 1 se un check fallisce.

```powershell
cd tools/ui-eval
npm ci
npx playwright install chromium     # in CI: --with-deps
node eval.mjs --mock
```

Contro lo stack vero: `$env:BASE_URL="http://localhost:5000"; node eval.mjs` (solo i
check di UI, nessun costo LLM); aggiungere `$env:FULL="1"` per i check di chat, che
fanno chiamate LLM reali.

## 3. Smoke live (questa cartella)

Guidano lo stack avviato via `POST /chat` e `POST /chat/confirm` e **fanno chiamate
LLM reali** (costano credito): servono una chiave valida in `flask-agent/.env` e lo
stack su `:5000` (MCP `:8083`, hr-api `:8080`).

```powershell
docker compose up --build          # dalla root del repo
# oppure: .\start-demo.ps1         # processi locali (Windows)
```

Tutti gli script accettano `-BaseUrl` (default `http://localhost:5000`) e
`-TimeoutSec`, escono con 0 solo se tutti i check passano, e girano sia su **Windows
PowerShell 5.1** sia su **pwsh 7** (file solo ASCII, helper comuni in `_common.ps1`):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-full-flow.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-context-retention.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\test-ui-behavior.ps1
# oppure: pwsh tests/test-full-flow.ps1
```

| Script | Chiamate LLM | Cosa verifica |
|---|---|---|
| `test-full-flow.ps1` | 4 | gare future (ID `TENDER-2026-NNN`), dipendenti per i gap nella stessa conversazione, richiesta di scrittura -> `requires_confirmation` + `pending_action.token` senza `session_id`, `/chat/confirm {token, confirmed:false, lang}` -> `confirmed:false` + `audit_id`, secondo confirm 409, token inventato 404. Con `-ConfirmWrite` conferma davvero e scrive su hr-api (nuova `JP-2026-NNN`). |
| `test-context-retention.ps1` | 6 | riferimenti ordinali, pronomi e entita' tra 6 turni della stessa conversazione. `-ResultsFile <path>` salva i dettagli in JSON. |
| `test-ui-behavior.ps1` | ~9 | tool multipli in un turno, coerenza sui corsi Cloud, context retention, job position lista -> dettagli, `search_employees`, risposta in inglese con `lang=en`. |

Note:
- Una conversazione = stesso cookie `hr_client_id` **e** stesso `conversation_id`
  (`New-CrewlineSession` + `Send-CrewlineChat` in `_common.ps1`); il cookie da solo apre
  una conversazione nuova a ogni turno.
- `/chat/confirm` accetta solo `{token, confirmed, lang?, model?}`: gli argomenti
  eseguiti sono quelli salvati lato server con la pending action.
- Le risposte dell'LLM variano: un FAIL isolato su un pattern di testo va letto nel log
  prima di considerarlo una regressione.

## Test correlati

- `openapi/tests/` - test a livello di spec (`.http` + `Test-ApiHR.ps1`) direttamente
  contro hr-api (`/api/...`).
- [`docs/DEMO-SCRIPT.md`](../docs/DEMO-SCRIPT.md) - il percorso di demo a mano, se
  serve mostrare il flusso invece di verificarlo.
- [`CLAUDE.md`](../CLAUDE.md) - convenzioni e comandi di verifica in breve.
