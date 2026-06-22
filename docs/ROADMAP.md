# Roadmap

Direzioni possibili per il progetto. È una demo/ricerca personale, non un piano
con scadenze: la lista sotto è priorità, non calendario.

## Fatto

- 10 tool MCP (dipendenti, gare, formazione, posizioni) con discovery dinamica.
- UI bilingue IT/EN (prompt + dizionario client `i18n.js`, picker lingua).
- Provider LLM `openai`/`openrouter` con picker modelli e semaforo disponibilità.
- **Cronologia chat persistente** multi-conversazione (SQLite) con sidebar.
- **Compaction** (`/compact` + automatica) per estendere la memoria a costo piatto.
- Contesto-tool di sessione lato Go (riferimenti ordinali, filtering client-side).

## Prossimi passi sensati

- **Autenticazione**: oggi l'identità è un cookie non autenticato (`hr_client_id`);
  serve un login prima di qualunque uso multi-utente reale.
- **Hardening produzione**: Dockerfile per Flask/Go + compose unico; pinnare la
  versione dell'immagine Microcks; imporre `FLASK_SECRET_KEY`.
- **CI minima**: `go build/vet`, `py_compile`/lint, smoke test sulle route.
- **Cap dimensione** sulla mappa sessioni Go (oltre al TTL) per evitare crescita.

## Idee future (non pianificate)

- Backend dati reale (PostgreSQL) al posto dei mock Microcks.
- RAG semantico sui messaggi passati (design in
  [ARCHITETTURA-MEMORIE-E-FLUSSO.md](ARCHITETTURA-MEMORIE-E-FLUSSO.md); rinviato
  finché la compaction basta).
- Lingue aggiuntive (DE/FR): una entry in `i18n.js` + un `SYSTEM_PROMPT.<lang>.md`.
- Integrazioni bot (Slack/Teams), export, analytics.

## Documenti correlati

- [STACK-EVALUATION.md](STACK-EVALUATION.md) — valutazione e trade-off dello stack.
- [DEVELOPMENT-GUIDE.md](DEVELOPMENT-GUIDE.md) — come implementare le feature.
