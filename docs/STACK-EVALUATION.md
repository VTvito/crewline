# SkillMatch — Valutazione dello stack tecnologico

> Documento di valutazione tecnica dei componenti del progetto, dei loro limiti, e
> in particolare del tema **context / chat / cronologia** e del relativo impatto sui
> costi quando si chiama il modello. Le righe di codice citate si riferiscono allo
> stato del repo al momento della stesura.

## 1. Architettura in breve

```
Browser (:5000)
   │  fetch /chat, /conversations…  (cookie = sessione + client_id)
   ▼
Flask Agent (flask-agent/, Python)   ← orchestratore + UI + client LLM + storage chat
   │  GET /list_tools, POST /execute_tool   (HTTP JSON)
   ▼
MCP Server (mcp-server/, Go)         ← implementazione tool + memoria di sessione (RAM)
   │  GET/POST/PUT <endpoint REST hr-api>
   ▼
hr-api (:8080, Go + SQLite)          ← implementa le 4 spec OpenAPI, seed dagli esempi, durevole
```

Tre livelli ben separati. Il Flask agent **scopre i tool a runtime** dal server Go
(`/list_tools`) e li converte in schema OpenAI; il server Go tiene il **contesto-tool
di sessione** (gare/dipendenti/progetti recenti). Il client LLM è **OpenAI-compatibile**
(`openai` SDK), con due provider: `openai` e `openrouter`.

## 2. Valutazione per componente

| Componente | Verdetto | Perché |
|---|---|---|
| **Flask agent** (`app.py`, `mcp_client.py`) | ✅ Giustificato | Dipendenze minime (`requirements.txt`: Flask 3, `openai` 2.6, requests, pydantic). Nessun ORM, nessun framework pesante. Adatto a un orchestratore single-process. |
| **Go MCP server** (`mcp_hr_server.go`) | ✅ Giustificato | Solo stdlib `net/http`, nessun SDK MCP esterno → single binary, deploy semplice. Sessioni protette da `sync.RWMutex`, eviction TTL. |
| **hr-api** (`hr-api/`) | ✅ Giustificato | Vedi §3. |
| **Frontend** (`static/`) | ✅ Ottimo | Vanilla JS, nessun build step, i18n e model-picker fatti a mano, accessibile (aria-*). |
| **Orchestrazione** | ✅ Migliorata | `docker compose up --build` cross-platform (hr-api + MCP + Flask). Gli script `.ps1` con health-check restano per il dev locale su Windows. |
| **Maturità produzione** | ⚠️ Lacune residue | Dockerfile per servizio + compose unico ora presenti; restano da fare: CI, test solo `.ps1` ad-hoc, immagini su tag mobili. |

### Punti di forza
- **Disaccoppiamento netto** dei tre livelli; i tool sono scopribili dinamicamente,
  quindi aggiungerne uno richiede modifiche solo lato Go.
- **Nessun bloat**: ogni dipendenza ha uno scopo chiaro.
- **Dati mock ricchi** (4 spec OpenAPI, ~44 dipendenti, gare, corsi, posizioni).

### Lacune / rischi da tenere d'occhio
- **Memoria del server Go**: la mappa sessioni ha eviction per TTL (idle 2h) ma
  **nessun cap di dimensione** → con tante sessioni brevi può crescere.
- **`FLASK_SECRET_KEY` opzionale**: se non impostata, chiave random per-processo →
  i cookie di sessione si invalidano a ogni restart (`app.py` avvisa nel log).
- **Nessuna autenticazione**: l'identità è un cookie per-browser (vedi §4).
- **Produzione**: mancano CI e il **pinning delle versioni delle immagini** (tag
  mobili). Le immagini Docker dell'app e il compose unico sono invece presenti.

## 3. Cos'è hr-api (e perché ha sostituito il mock stateless)

**Cosa fa**: è un piccolo **servizio REST stateful** (Go + `net/http` +
`modernc.org/sqlite`, pure-Go) in `hr-api/` che implementa le 4 spec OpenAPI in
`openapi/*.yaml` (employees, training-catalog, tender-planning, job-positions) sotto
path puliti `/api/...`. All'avvio, su DB vuoto, fa **seed** dagli `examples` delle
spec (estratti in `hr-api/seed/*.json`); poi il file SQLite (`HR_DB_PATH`, su volume)
è la **fonte di verità**.

**Perché non più il mock precedente**: il POC ora è *agentico* — espone tool di
**scrittura** (crea posizione/gara, iscrivi a corso, aggiorna disponibilità,
candidatura). Il mock precedente era **stateless**: una `POST`/`PUT` tornava
`200/201` ma non persisteva, quindi il loop "crea → poi compare in lista" non si
chiudeva. Inoltre il suo dispatcher ignorava i query param, costringendo a filtri
client-side nel server Go. `hr-api` **persiste le write** e **filtra lato server**,
eliminando entrambi i problemi.

**Come gira**: `cd hr-api && go run .` (porta `HR_API_PORT`, default 8080), oppure
come servizio nel `docker-compose.yml` root con volume `hr-api-data`. Nessun import:
le spec sono contratto + seed; il seed si rigenera con `python hr-api/seed/_extract.py`.

**Cosa si è perso**: la UI del vecchio mock e il dispatch per scenario via header
`X-Scenario`. Per questo POC non servono; in cambio si ottengono persistenza reale,
filtri veri e zero dipendenze infrastrutturali pesanti. Per agganciare **sistemi
aziendali reali** si sostituisce/affianca `hr-api` dietro lo stesso contratto OpenAPI
(vedi [ROADMAP.md](ROADMAP.md)).

## 4. Context, chat e cronologia

Questa è l'area che generava più dubbi. Va distinta in due piani.

### 4.1 Stato (dopo l'introduzione della cronologia persistente)

- **Cronologia chat → SQLite** (`flask-agent/chat_store.py`): ogni utente
  (identificato dal cookie durevole `hr_client_id`) ha una **lista di conversazioni**
  persistenti, riapribili dopo restart del server e chiusura del browser. Niente più
  perdita della cronologia passata.
- **Contesto-tool del server Go**: resta in RAM, per `conversation_id`, con eviction a
  idle. È memoria di breve periodo (riferimenti "la terza gara") — separata dalla
  cronologia testuale, che invece è durevole.
- **Cookie di sessione Flask**: non contiene più la cronologia (era il collo di
  bottiglia dei ~4KB); ora porta solo lo stato di sessione minimo.

### 4.2 Il nodo costi (perché "cronologia infinita" ≠ "costi infiniti")

Distinzione cardine: **persistenza ≠ finestra di contesto**.

- **Persistenza** = cosa salvi su disco. In SQLite teniamo la cronologia **completa**.
- **Finestra di contesto** = cosa rispedisci al modello a ogni chiamata = **token =
  costo**.

A ogni `/chat`, i token inviati al modello sono: **system prompt** + **indice di
contesto MCP** (gare/dipendenti condensati, già limitati a max 10 voci) + **finestra
recente** di messaggi + **messaggio corrente** + **schema dei tool**.

La finestra recente è limitata da `MAX_HISTORY_MESSAGES` (default 20, env-configurabile)
in `app.py`: anche su una conversazione lunghissima, **al modello vanno solo gli ultimi
N messaggi**. Riaprire una vecchia chat ricarica *tutta* la cronologia **nella UI**
(gratis, è solo visualizzazione), ma il payload verso il modello resta la finestra.

### 4.3 Compaction (`/compact`) per estendere la memoria a costo controllato

Per ricordare *oltre* la finestra senza far crescere i token in modo lineare:

- Quando i messaggi non ancora riassunti superano `COMPACT_THRESHOLD` (default 30),
  una **compaction** automatica riassume i più vecchi in un **summary incrementale**
  salvato sulla conversazione; il summary viene anteposto al system prompt al posto dei
  turni grezzi. Così il payload resta ~costante: `summary + ultimi N`.
- L'utente può forzarla scrivendo **`/compact`** in chat (oppure via
  `POST /conversations/<id>/compact`).
- Implementazione: `compact_conversation()` / `maybe_autocompact()` in `app.py`,
  campi `summary` / `summary_upto` in `chat_store`. Overhead: una chiamata LLM extra
  occasionale, che a regime **riduce** i token medi per turno.

> Il **RAG semantico** sui messaggi passati è stato valutato e **rinviato**: utile solo
> su conversazioni molto lunghe o ricerca cross-conversazione; per ora la compaction
> copre il bisogno.

## 5. Raccomandazioni prioritizzate

1. **(Fatto)** Cronologia chat persistente multi-conversazione + compaction.
2. **(Fatto)** Dockerfile per servizio + `docker-compose` unico cross-platform.
3. **Sicurezza/identità**: aggiungere autenticazione prima di qualunque deploy
   multi-utente (oggi l'identità è un cookie non autenticato).
4. **Produzione**: **pinnare le versioni delle immagini** (oggi tag mobili) e
   impostare sempre `FLASK_SECRET_KEY`.
5. **Robustezza Go**: aggiungere un cap di dimensione alla mappa sessioni (oltre al TTL).
6. **CI**: una pipeline minima (`go build/vet`, `py_compile`/lint, smoke test) per
   prevenire regressioni.

## 6. Riferimenti rapidi nel codice

- Finestra di contesto e invio al modello: `flask-agent/app.py` (`MAX_HISTORY_MESSAGES`,
  costruzione `messages`, log `📤 Sending N messages…`).
- Persistenza: `flask-agent/chat_store.py` (schema `conversations`/`messages`).
- Compaction: `compact_conversation`, `maybe_autocompact`, `_summarize` in `app.py`.
- Route conversazioni: `GET/POST /conversations`, `…/messages`, `PATCH/DELETE`,
  `…/compact` in `app.py`.
- hr-api: `hr-api/` (Go + SQLite: `handlers.go`, `store.go`, `seed.go`), `openapi/*.yaml` (contratto + seed).
