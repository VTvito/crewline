# Crewline — tool server HR (Go)

Server "MCP-style" di Crewline: espone i tool HR (lettura e scrittura) che l'agente
Flask scopre a runtime e fa chiamare al modello. Parla HTTP JSON (non il protocollo
MCP grezzo), tiene in RAM la memoria di sessione dei tool e inoltra ogni accesso ai
dati all'**hr-api** (REST + SQLite). L'elenco autorevole dei tool e' sempre
`GET /list_tools`; la tabella qui sotto e' una guida.

```
Flask agent ──GET /list_tools, POST /execute_tool──▶ tool server (:8083) ──REST──▶ hr-api (:8080)
```

## Avvio

```powershell
cd mcp-server
go run . hrserver            # porta 8083 (MCP_PORT)
go build ./... ; go vet ./... ; go test ./...
```

Con Docker lo avvia `docker compose up --build` dalla root (immagine distroless, `HR_API_URL`
e `MCP_SHARED_TOKEN` iniettati dal compose).

## I tool

Tutti i tool ricevono `session_id` (iniettato dall'orchestratore, il modello non lo imposta).
I tool di scrittura hanno `mutating: true`: Flask li esegue solo dopo la **conferma umana**
(human-in-the-loop) e aggiunge `idempotency_key`.

| Tool | Tipo | A cosa serve |
|---|---|---|
| `define_project_requirements` | lettura (sessione) | Salva in sessione ruoli e competenze di un progetto, per riferimenti successivi. Non tocca l'hr-api. |
| `search_employees` | lettura | Cerca dipendenti per competenze (basta una qualsiasi), disponibilità e ruolo. Senza filtri: tutti. |
| `get_employee_by_name` | lettura | Trova dipendenti per nome e/o cognome (match esatto, case-insensitive). |
| `analyze_skill_gap` | lettura | Copertura di una gara (`TENDER-YYYY-NNN`): competenze mancanti, fino a 10 dipendenti interni ordinati per competenze possedute, corsi per la prima mancante. |
| `get_course_recommendations` | lettura | Corsi del catalogo che insegnano una competenza. |
| `list_all_tenders` | lettura | Tutte le gare con competenze richieste e stato di copertura; salvate in sessione ("la terza gara"). |
| `list_incomplete_tenders` | lettura | Solo le gare con copertura incompleta (`stato_copertura.coperto = false`). |
| `list_job_positions` | lettura | Posizioni aperte, filtrabili per `stato` (`aperta\|chiusa\|sospesa`) e `urgenza` (`alta\|media\|bassa`). |
| `get_job_position_details` | lettura | Scheda completa di una posizione (`JP-YYYY-NNN`). |
| `list_job_applications` | lettura | Candidature ricevute per una posizione, con match score e stato. |
| `create_job_position` | **scrittura** | Apre una nuova posizione (ruolo, competenze, sede, urgenza, contratto, RAL). |
| `enroll_employees_in_course` | **scrittura** | Iscrive 1-50 dipendenti a un corso (`CORSO-<AREA>-NNN`). |
| `update_employee_availability` | **scrittura** | Segna un dipendente come assegnato/libero, con data e progetto corrente. |
| `create_tender` | **scrittura** | Registra una nuova gara (parte in stato `pianificata`, non coperta). |
| `submit_candidature` | **scrittura** | Registra una candidatura esterna su una posizione esistente (stato iniziale `ricevuta`). |

Gli ID sono assegnati dall'hr-api (`TENDER-2026-016`, `JP-2026-016`, `CAND-2026-097`,
`EMP-NNNNN`): il modello non deve inventarli.

## Contratto HTTP

### `GET /list_tools`

Ogni parametro porta `description` e, dove serve, `enum`, `format`, `example`, `items`
(schema degli array di oggetti). Flask li converte in JSON Schema per il modello.

```json
{
  "tools": [
    {
      "name": "create_tender",
      "description": "Register a new tender (gara) in the planning system ...",
      "mutating": true,
      "parameters": [
        {"name": "session_id", "type": "string", "required": true, "description": "Conversation session id. ..."},
        {"name": "tender_name", "type": "string", "required": true, "description": "Name of the tender. Max 2000 chars.", "example": "Cloud Migration Public Sector"},
        {"name": "data_prevista", "type": "string", "required": false, "description": "Expected start date.", "format": "YYYY-MM-DD", "example": "2027-03-01"},
        {"name": "priorita", "type": "string", "required": false, "description": "Business priority.", "enum": ["alta", "media", "bassa"], "example": "alta"}
      ]
    }
  ]
}
```

### `POST /execute_tool`

Header `X-Agent-Token: <MCP_SHARED_TOKEN>` obbligatorio (lo stesso vale per
`GET /context`). Il server **non parte** senza `MCP_SHARED_TOKEN`: un `:8083`
aperto permetterebbe di eseguire un tool di scrittura scavalcando la conferma
umana. Per forzare la modalità dev senza token: `ALLOW_INSECURE_TOOL_SERVER=true`.
Corpo massimo 1 MiB.

```http
POST /execute_tool
X-Agent-Token: crewline-dev-token
Content-Type: application/json

{"tool": "create_tender",
 "params": {"session_id": "c1f2a7e0-...", "idempotency_key": "4b1d-...",
            "tender_name": "Cloud Migration", "priorita": "alta", "required_skills": ["Azure"]}}
```

Successo:

```json
{"success": true, "result": {"message": "Tender 'Cloud Migration' created", "record": {"tender_id": "TENDER-2026-016", "...": "..."}}}
```

Errore (sempre HTTP 200, tranne `unauthorized` che è HTTP 401):

```json
{"success": false, "code": "validation_error",
 "error": "validation failed: data_prevista: must be a date in the format YYYY-MM-DD (got \"2026-13-01\")"}
```

| `code` | Quando |
|---|---|
| `validation_error` | parametri mancanti o non validi (enum, date `YYYY-MM-DD`, e-mail, `ral_min <= ral_max`, `match_score` 0-100, stringhe <= 2000 caratteri, array <= 50 elementi, ID malformati, `session_id` assente), oppure HTTP 400 dall'hr-api. Tutti i campi errati sono elencati nel messaggio. |
| `not_found` | l'entità non esiste (HTTP 404 dall'hr-api o gara sconosciuta). |
| `upstream_error` | hr-api irraggiungibile, risposta non valida o altro status non 2xx (es. 409 ID già esistente, 5xx). |
| `unauthorized` | `X-Agent-Token` assente o errato (HTTP 401). |
| `unknown_tool` | nome del tool inesistente. |
| `internal` | qualsiasi altro errore. |

**Idempotenza.** Per i tool di scrittura Flask manda `params.idempotency_key` (= token
dell'azione in attesa). Il server lo **toglie dal corpo** e lo inoltra all'hr-api come header
`Idempotency-Key` su POST/PUT: un secondo invio con la stessa chiave riceve la stessa risposta
senza una seconda scrittura (tabella `idempotency` dell'hr-api).

**Audit.** Ogni scrittura produce una riga di log `AUDIT {"event":"write_audit", "ts", "session_id",
"tool", "idempotency_key", "hr_api_status", "outcome", "fields", "ids"}`: solo nomi dei campi e ID,
mai nomi di persone o e-mail. Anche il log delle richieste maschera `nome`, `cognome`,
`nome_completo`, `email`, `telefono`.

### `GET /context?session_id=<id>`

Memoria di sessione dei tool (progetti definiti, ultime gare, ultima ricerca dipendenti in
forma condensata). Una sessione sconosciuta risponde **404** `{"error": "unknown session"}`
e **non** viene creata. Senza `session_id`: `{"total_sessions", "sessions": [...]}`.

```json
{"id": "c1f2a7e0-...", "projects": {}, "last_queried_tenders": [{"tender_id": "TENDER-2026-001", "...": "..."}],
 "last_search_results": [{"id": "EMP-12345", "nome": "...", "ruolo": "...", "top_skills": ["Azure", "Kubernetes"]}],
 "created_at": "2026-09-19T10:00:00Z", "last_activity": "2026-09-19T10:05:00Z"}
```

### `GET /health`

```json
{"status": "ok", "tools_count": 15, "sessions": 3}
```

## Sessioni

Le sessioni vivono in RAM, chiave = `conversation_id` di Flask. Limiti:
al raggiungimento di `MAX_SESSIONS` si elimina la sessione inattiva da più tempo (LRU);
le sessioni inattive oltre `SESSION_TTL_MIN` vengono ripulite in background;
le liste salvate (gare, risultati di ricerca) sono troncate a `MAX_SESSION_RESULTS`.
Al riavvio del server la memoria dei tool si perde (i dati di business restano nell'hr-api).

## Variabili d'ambiente

| Variabile | Default | Significato |
|---|---|---|
| `MCP_PORT` | `8083` | Porta HTTP del server. |
| `HR_API_URL` | `http://localhost:8080` | URL base dell'hr-api. |
| `MCP_SHARED_TOKEN` | *(obbligatoria)* | Segreto condiviso con Flask: `/execute_tool` e `/context` richiedono `X-Agent-Token`. Nel compose e in `start-demo.ps1`: `crewline-dev-token`. |
| `ALLOW_INSECURE_TOOL_SERVER` | `false` | `true` fa partire il server senza `MCP_SHARED_TOKEN` (solo sviluppo). |
| `HR_API_TOKEN` | *(vuoto)* | Inoltrato all'hr-api come `X-Agent-Token` sulle write; deve coincidere con `HR_API_TOKEN` dell'hr-api. |
| `MAX_SESSIONS` | `500` | Numero massimo di sessioni in RAM (eviction LRU). |
| `SESSION_TTL_MIN` | `120` | Minuti di inattività dopo cui una sessione è eliminata. |
| `MAX_SESSION_RESULTS` | `50` | Elementi massimi salvati per lista in sessione. |

## Aggiungere o modificare un tool

1. Definizione in `toolDefinitions()` (`mcp_hr_server.go`): nome, descrizione (quando usarlo e
   cosa restituisce), parametri con `Description`/`Enum`/`Format`/`Example`, `Mutating: true`
   per le scritture. Non rinominare tool o parametri esistenti: Flask, prompt e UI li usano.
2. Handler + caso in `dispatch()`. Le scritture validano con `validator` prima di chiamare
   l'hr-api e passano `idempotency_key` a `hrRequest`.
3. `go build ./... && go vet ./... && go test ./...` (i test usano un hr-api finto, vedi
   `mcp_hr_server_test.go`). Flask non va toccato: i tool sono scoperti a runtime.

Contesto generale in [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md), come estendere il
sistema in [docs/DEVELOPMENT.md](../docs/DEVELOPMENT.md), convenzioni in
[CLAUDE.md](../CLAUDE.md).
