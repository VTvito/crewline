# Roadmap

Direzioni possibili per il progetto. È una demo/ricerca personale, non un piano
con scadenze: la lista sotto è priorità, non calendario.

## Fatto

- 15 tool MCP (dipendenti, gare, formazione, posizioni) con discovery dinamica,
  di cui 5 **tool di scrittura** (crea posizione/gara, iscrivi a corso, aggiorna
  disponibilità, candidatura).
- **Backend dati stateful `hr-api`** (Go + SQLite) che implementa le 4 spec
  OpenAPI, seedato dai loro esempi e **durevole** su volume: le write persistono.
  Ha sostituito il mock stateless precedente; filtri lato server reali.
- **Human-in-the-loop** sulle write: il gate di conferma (`/chat/confirm`) blocca
  ogni tool mutante finché l'utente non conferma.
- **Streaming** delle risposte token-by-token via SSE (`/chat/stream`).
- **Guardrail anti prompt-injection**: rilevamento sull'input + fencing degli
  output dei tool come "dati, non istruzioni" (`flask-agent/guardrails.py`).
- UI bilingue IT/EN, provider `openai`/`openrouter` con picker modelli e semaforo.
- Cronologia chat persistente (SQLite) + **compaction** a costo piatto.
- **Stack one-command** `docker compose` (hr-api + MCP + Flask), Dockerfile per
  servizio, cross-platform.

## Prossimi passi sensati

- **Autenticazione**: oggi l'identità è un cookie non autenticato (`hr_client_id`);
  serve un login prima di qualunque uso multi-utente reale.
- **CI minima**: `go build/vet`, `py_compile`/lint, smoke test sulle route.
- **Hardening produzione**: imporre `FLASK_SECRET_KEY`, immagini pinnate, log.
- **Cap dimensione** sulla mappa sessioni Go (oltre al TTL) per evitare crescita.

## Idee future (non pianificate)

Queste sono le direzioni "ambiziose" emerse in fase di design ma non implementate
ora — tracciate qui per riprenderle. Per ognuna: *motivazione · valore · sforzo*.

1. **Connettori verso sistemi esterni aziendali** — `hr-api` è l'implementazione
   di riferimento dietro il contratto OpenAPI: in produzione si sostituisce o si
   affianca con un **base URL per dominio** (employees→Workday, corsi→LMS,
   gare→sistema interno) o un adapter contratto→API reale (auth OAuth2/SAML,
   paginazione, field-mapping). Il gate HITL diventa salvaguardia sulle write reali.
   *Valore alto; sforzo medio-alto.*
2. **Aggregazione multi-MCP / MCP protocol nativo** — registrare più server MCP
   (inclusi quelli dei vendor) e aggregarne i tool nella discovery dinamica;
   esporre l'HR server come vero MCP server (stdio/SSE/streamable-HTTP) oltre allo
   shim HTTP attuale. *Valore alto; sforzo alto.*
3. **Bridge OpenAPI→MCP** — generare automaticamente i tool MCP da qualunque spec
   OpenAPI (di `hr-api` o di un'API esterna), validati contro l'endpoint live.
   Meccanismo plug-and-play per agganciare API descritte da OpenAPI. *Sforzo alto;
   richiede un parser OpenAPI Go.*
4. **Osservabilità + cost tracking** — tracing strutturato (OpenTelemetry/Langfuse),
   token/costo per conversazione e per tool call. *Rende il POC production-credible.*
5. **RAG + eval + structured output** — retrieval semantico al posto dell'index in
   prompt, mini-suite di eval su scenari noti, output strutturato con grounding.
- Lingue aggiuntive (DE/FR): una entry in `i18n.js` + un `SYSTEM_PROMPT.<lang>.md`.
- Integrazioni bot (Slack/Teams), export, analytics.

## Documenti correlati

- [STACK-EVALUATION.md](STACK-EVALUATION.md) — valutazione e trade-off dello stack.
- [DEVELOPMENT-GUIDE.md](DEVELOPMENT-GUIDE.md) — come implementare le feature.
