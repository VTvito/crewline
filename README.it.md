# Crewline

**Un agente di riferimento piccolo, completo e senza framework: un solo loop di tool-calling con
approvazione umana su ogni scrittura, fatto per essere letto, smontato e ricostruito.**

Crewline è un codice didattico. Mostra cosa deve fare l'infrastruttura attorno a un modello
linguistico quando al modello è permesso modificare dati: budget, scoperta dei tool a runtime,
un cancello di conferma lato server con scritture idempotenti, un protocollo di eventi in
streaming, una traccia persistente delle chiamate e una finestra di contesto limitata. Sono
circa 2.000 righe di Python e 2.000 di Go, senza framework per agenti in mezzo.

Gira su dati HR inventati e **non è un prodotto**: niente login, segreti condivisi statici, un
solo dataset. Non va messo in produzione.

![L'agente propone una scrittura e aspetta la conferma](docs/screenshots/it/07-agent-panel-hitl.png)

*Il turno dimostrativo usato dal controllo della UI: il modello ha chiesto una scrittura, il
server l'ha salvata come azione in sospeso, e nel database non arriva nulla finché qualcuno non
preme Conferma.*

La documentazione completa è in inglese: [README.md](README.md). Qui sotto l'essenziale.

---

## Per chi è

Per chi sa leggere Python e un po' di Go e vuole vedere come è fatto un agente senza un
framework che nasconda le parti interessanti: studenti, ingegneri che valutano se costruire o
adottare, chiunque voglia una base funzionante da modificare.

## Cos'è, con precisione

- **Un agente singolo con un solo loop.** Il modello sceglie il prossimo tool, l'infrastruttura
  lo esegue e gli restituisce il risultato, finché il modello risponde. Niente planner, niente
  sotto-agenti, niente retrieval.
- **Function calling nativo, scritto a mano.** L'SDK `openai` verso qualsiasi endpoint
  compatibile OpenAI. Niente LangChain, LangGraph o SDK per agenti.
- **Tre servizi.** Un orchestratore (Flask), un tool server (Go) e un sistema di record
  (Go + SQLite).
- **Un'interruzione sulle scritture.** La chiamata a un tool che modifica dati chiude il turno.
  Gli argomenti restano sul server, il browser riceve un token monouso, e la scrittura parte
  solo dopo la conferma.

## Cosa lascia fuori, di proposito

Valutazioni delle risposte, autenticazione e permessi per utente, il protocollo MCP vero (il
tool server parla un contratto HTTP in stile MCP), il controllo della conferma sul tool server,
la ripresa del loop dopo l'approvazione, la paginazione dei risultati, tracing e retry. Sono
elencati nel [README inglese](README.md#what-it-deliberately-leaves-out) e diversi sono
esercizi in [docs/EXERCISES.md](docs/EXERCISES.md).

---

## Provalo

**1. La UI in un minuto, senza chiave** (serve Node 18+):

```bash
git clone https://github.com/VTvito/crewline.git && cd crewline
node tools/ui-eval/mock-server.mjs --lang it
```

Apri **http://localhost:5055**: è il frontend vero contro un backend recitato.

**2. I test, senza chiave** (Python 3.10+, Go 1.25 per i test Go):

```bash
python -m venv flask-agent/venv
flask-agent/venv/bin/pip install -r flask-agent/requirements.txt pytest   # Windows: flask-agent\venv\Scripts\pip
flask-agent/venv/bin/python -m pytest flask-agent/tests -q                # 130 test, offline
```

**3. L'agente vero** (Docker e una chiave per un provider compatibile OpenAI):

```bash
cp flask-agent/.env.example flask-agent/.env     # poi inserisci la chiave
docker compose up --build
```

In `flask-agent/.env` imposta `LLM_PROVIDER=openrouter` con `OPENROUTER_API_KEY`, oppure
`LLM_PROVIDER=openai` con `OPENAI_API_KEY`. Apri **http://localhost:5000**. Con OpenRouter senza
credito scegli un modello marcato **FREE** nel selettore prima del primo messaggio.

L'interfaccia parte in inglese; il selettore in alto la porta in italiano, risposte comprese.
Tre domande per cominciare:

```
Mostrami le gare con gap di competenze e i 3 dipendenti migliori per la prima
Chi è disponibile a dicembre con Kubernetes?
Apri una posizione per un DevOps Engineer a Milano per la prima gara
```

La terza si ferma alla card di conferma.

---

## Da dove iniziare a leggere

| Documento | Contenuto |
|---|---|
| [LEARNING-PATH.md](docs/LEARNING-PATH.md) | Un turno dall'inizio alla fine, come ordine di lettura del codice |
| [EXERCISES.md](docs/EXERCISES.md) | Esercizi graduati, ciascuno con un modo per verificare il risultato |
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | Servizi, le due memorie, il protocollo di eventi, il cancello sulle scritture |
| [DEVELOPMENT.md](docs/DEVELOPMENT.md) | Avvio, configurazione, contratto del tool server, test |
| [ROADMAP.md](docs/ROADMAP.md) | Problemi noti e cosa varrebbe la pena costruire |

## Licenza

MIT, vedi [LICENSE](LICENSE). I dati in `hr-api/seed/` sono inventati.
