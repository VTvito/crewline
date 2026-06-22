# Test

Smoke/behavior test a livello applicativo: guidano lo stack già avviato via
`POST /chat` su `http://localhost:5000`. **Non** sono unit test.

## Prerequisiti

Lo stack deve essere attivo su `:5000` (e quindi MCP `:8083` + Microcks `:8080`):

```powershell
docker compose up --build      # dalla root del repo
# oppure: .\start-demo.ps1     # processi locali (Windows)
```

I test eseguono chiamate `/chat` reali, quindi serve una chiave valida del
provider LLM in `flask-agent/.env`.

## Script

| Script | Cosa verifica |
|--------|---------------|
| `test-full-flow.ps1` | flusso chat + tool end-to-end (gare future → candidati), contesto condiviso tra i turni |
| `test-context-retention.ps1` | context retention multi-turno con cookie di sessione |
| `test-ui-behavior.ps1` | comportamenti UI (consolidamento tool, coerenza output, formattazione) |

```powershell
pwsh tests/test-full-flow.ps1
pwsh tests/test-context-retention.ps1
pwsh tests/test-ui-behavior.ps1
```

## Test correlati

- `openapi/tests/` — test a livello di spec (`.http` + `Test-ApiHR.ps1`) contro Microcks.
- `tools/ui-eval/eval.mjs` — check UI con Playwright + cattura screenshot del README
  (`node tools/ui-eval/eval.mjs`, richiede `npm install` in `tools/ui-eval/`).
