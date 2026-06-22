# Architettura: memorie e flusso delle chiamate

Come SkillMatch ricorda il contesto tra i turni e come scorre una richiesta
`/chat`. Due memorie distinte, con scopi diversi.

## Le due memorie

### 1. Cronologia conversazioni — persistente (SQLite)

- **Dove**: `flask-agent/chat_store.py` (file SQLite, default `data/chat.db`,
  override `CHAT_DB_PATH`).
- **Cosa**: tutte le conversazioni e i loro messaggi (`conversations` /
  `messages`), durevoli tra restart del server e chiusura del browser.
- **Identità**: nessun login → ogni conversazione è legata a un cookie durevole
  `hr_client_id` (un id per-browser). Le route verificano che la conversazione
  appartenga al client che la richiede.
- **Cosa va al modello**: la cronologia *completa* vive su disco e si ricarica
  nella UI, ma a ogni `/chat` al modello si inviano **solo gli ultimi
  `MAX_HISTORY_MESSAGES`** (default 20) — vedi "Costi" sotto.

### 2. Contesto-tool di sessione — in RAM (server Go)

- **Dove**: `mcp-server/mcp_hr_server.go`, mappa sessioni protetta da
  `sync.RWMutex`, eviction per inattività (TTL).
- **Cosa**: stato di breve periodo utile a risolvere riferimenti — ultime gare
  interrogate, ultimi risultati di ricerca, progetti definiti.
- **Chiave**: il `conversation_id` fa anche da `session_id` MCP, quindi riaprire
  una conversazione riusa (finché vivo in RAM) il suo contesto-tool.

### Confronto

| | Cronologia (SQLite) | Contesto-tool (Go, RAM) |
|---|---|---|
| Persistenza | Durevole (disco) | Volatile (persa al restart, TTL) |
| Contenuto | Testo dei messaggi | Gare/dipendenti/progetti recenti |
| Scope | Per `hr_client_id` | Per `conversation_id` |
| Scopo | Ricostruire la chat + memoria LLM | Risolvere "la terza gara", "il primo" |

### Perché servono entrambe

L'indice condensato del contesto-tool (es. `[GARA 3] = TENDER-2025-001`) permette
all'assistente di mappare i riferimenti ordinali senza rispedire al modello tutti
i dettagli grezzi; la cronologia fornisce la continuità testuale. Insieme danno
contesto preciso a costo contenuto.

## Provider LLM e selezione del modello

Client OpenAI-compatibile, due provider via `LLM_PROVIDER`: `openai` e
`openrouter`. Il modello si sceglie a runtime dal picker della UI; su OpenRouter
il catalogo è caricato live e `resolve_model()` accetta solo id offerti (fallback
a `DEFAULT_MODEL`, così un client non può fatturare un modello non in catalogo).
Dettagli in `flask-agent/.env.example`.

## Flusso di una richiesta `/chat`

> Transport: l'agent Flask parla col server Go via **HTTP JSON**, non col
> protocollo MCP raw — `GET /list_tools` (scoperta), `POST /execute_tool`
> (esecuzione), `GET /context` (sessione). Vedi `flask-agent/mcp_client.py`.

1. **Identità**: `before_request` risolve/crea `hr_client_id`.
2. **Conversazione**: si riusa il `conversation_id` inviato (se di proprietà del
   client) o se ne crea uno nuovo; diventa anche il `session_id` MCP.
3. **Tool discovery**: `GET /list_tools` dal server Go → schema OpenAI.
4. **Contesto MCP**: `get_session_context_by_id()` → indice condensato (max 10
   gare/dipendenti) iniettato nel system prompt.
5. **Prompt**: system prompt per lingua + data + contesto + eventuale summary di
   compaction + **finestra recente** dal DB + messaggio corrente.
6. **Loop tool**: il modello può chiamare tool (eseguiti dal server Go contro le
   API mock Microcks); cap a `MAX_TOOL_CALL_ITERATIONS`.
7. **Persistenza**: messaggio utente + risposta salvati su SQLite; titolo
   generato dal primo messaggio; eventuale auto-compaction.
8. **Risposta**: JSON con testo, tool usati e `conversation_id`.

## Costi: persistenza ≠ finestra di contesto

Il costo per messaggio = token inviati al modello = system prompt + indice
contesto MCP + **finestra recente** + messaggio corrente + schema tool. **Non**
dipende da quanto è salvato su disco.

- La finestra è limitata da `MAX_HISTORY_MESSAGES`: anche su conversazioni
  lunghissime al modello vanno solo gli ultimi N messaggi.
- **Compaction**: oltre `COMPACT_THRESHOLD` (default 30) i messaggi più vecchi
  vengono riassunti in un `summary` incrementale (anteposto al prompt) al posto
  dei turni grezzi. Trigger automatico o comando `/compact`. Così la memoria si
  estende ma i token per turno restano piatti (visibile nei log:
  `📤 Sending N messages … summary=yes`).

## Ottimizzazioni di costo già in atto (lato server Go)

- **Filtering client-side**: il dispatcher Microcks per i dipendenti ignora i
  query param, quindi il server Go filtra in locale (skill/disponibilità/ruolo)
  invece di passare al modello tutti i 44 dipendenti.
- **Condensazione del contesto**: in sessione si salvano solo i campi essenziali
  (nome, ruolo, id, top skill), non gli oggetti API completi.

## Riferimenti nel codice

- Persistenza: `flask-agent/chat_store.py`.
- Flusso, finestra, compaction: `flask-agent/app.py` (`chat()`,
  `compact_conversation`, `maybe_autocompact`, route `/conversations*`).
- Contesto-tool e filtering: `mcp-server/mcp_hr_server.go`.
- Valutazione e trade-off di stack: [STACK-EVALUATION.md](STACK-EVALUATION.md).
