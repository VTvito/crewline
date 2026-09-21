# Crewline

**Chiedi in linguaggio naturale chi può coprire un progetto, lascia che sia l'assistente a
cercare, e non fargli cambiare nulla senza la tua conferma.**

Crewline è un proof of concept funzionante di copilota HR agentico. Fai una domanda, lui
interroga i dati HR attraverso un tool server, mostra ogni chiamata che ha fatto, e si ferma
in attesa della tua approvazione prima di scrivere qualcosa.

![L'assistente propone una scrittura e aspetta la conferma](docs/screenshots/07-agent-panel-hitl.png)

---

## Il lavoro che ti toglie dalla scrivania

**Staffare una gara.** Oggi: apri il file delle competenze, filtri, incroci chi è libero a
novembre, controlli chi ha la certificazione, poi scrivi il riepilogo. Con Crewline: una
domanda, una tabella, con i gap e le persone abbastanza vicine da formare.

**Aprire una posizione.** Oggi: concordi il ruolo, copi i requisiti dalla gara, compili il
form nel gestionale. Con Crewline: dici cosa ti serve, rileggi il riepilogo che ha preparato,
premi Conferma. Il record viene creato con una voce di audit a tuo nome.

**Rispondere a "chi conosce Kubernetes ed è libero a dicembre?"** Oggi: tre strumenti e un
collega da interpellare. Con Crewline: una riga, con la risposta ancorata ai record reali,
non inventata.

È un assistente per chi il mestiere lo sa già: fa le ricerche e la burocrazia, e restituisce
a te il giudizio.

---

## Cosa vedi a schermo

Lo screenshot qui sopra è un turno reale. Tre scelte precise:

- **La risposta è una tabella, non un paragrafo.** Nomi, ruoli, competenze e la data in cui
  ciascuno si libera.
- **Il pannello Agente a destra mostra il lavoro svolto.** Quale strumento è stato chiamato,
  con quali argomenti, quanto è durato, quanti record ha restituito, più token e costo del
  turno. Se l'assistente sbaglia, vedi dove.
- **La scrittura è una card, non una frase.** Ogni argomento è elencato prima che accada
  qualcosa. Confermi o annulli. In mezzo, nel database non arriva niente.

---

## Avvio

Servono Docker e una chiave per un provider compatibile OpenAI
([OpenRouter](https://openrouter.ai/keys) ha un piano gratuito che basta).

```bash
git clone https://github.com/VTvito/crewline.git && cd crewline
cp flask-agent/.env.example flask-agent/.env     # inserisci la chiave
docker compose up --build
```

In `flask-agent/.env` imposta una delle due opzioni:

```bash
LLM_PROVIDER=openrouter
OPENROUTER_API_KEY=sk-or-v1-...
# oppure
LLM_PROVIDER=openai
OPENAI_API_KEY=sk-...
```

Apri **http://localhost:5000**. Al primo avvio il database viene popolato con 44 dipendenti,
15 gare, 15 posizioni aperte, 96 candidature e 18 corsi.

### Le prime tre domande

```
Mostrami le gare con gap di competenze e i 3 dipendenti migliori per la prima
Chi è disponibile a dicembre con Kubernetes?
Apri una posizione per un DevOps Engineer a Milano per la prima gara
```

La terza si ferma sulla card di conferma: è il punto della demo.
Interfaccia e assistente parlano italiano; dall'intestazione si passa all'inglese.

Percorso guidato di cinque minuti: [docs/DEMO-SCRIPT.md](docs/DEMO-SCRIPT.md).

---

## Cosa c'è dentro

| | |
|---|---|
| **15 strumenti, 5 in scrittura** | Ricerca dipendenti, analisi dei gap su una gara, corsi consigliati, gare, posizioni aperte e candidature; in scrittura: crea posizione o gara, iscrivi a un corso, aggiorna disponibilità, registra una candidatura. |
| **Conferma prima di ogni scrittura** | L'azione in attesa è salvata sul server, al browser va solo un token. Gli argomenti non sono manipolabili, un token riusato viene rifiutato, e lo stesso token fa da chiave di idempotenza: un doppio clic non crea due record. |
| **Tracciabilità** | Ogni scrittura confermata o annullata finisce nell'audit con argomenti, esito e decisione. |
| **Ragionamento visibile** | Le chiamate agli strumenti arrivano nell'interfaccia mentre avvengono, con durata e numero di risultati, e si ricaricano riaprendo la conversazione. |
| **Costi sotto controllo** | Token, costo stimato e latenza per turno. Le conversazioni sono persistenti e i turni vecchi vengono riassunti, così una chat lunga non costa di più per messaggio. |
| **Difesa in profondità** | Gli output degli strumenti sono recintati come dati con un nonce per turno, i tentativi di manipolazione vengono segnalati, e la risposta è controllata contro la fuga del prompt di sistema. |
| **Modello e lingua a runtime** | Scegli il modello dall'intestazione, con semaforo di disponibilità per quelli gratuiti. Italiano e inglese. |

---

## Cosa non è

- **Non è collegato ai tuoi sistemi.** Parla con `hr-api`, un servizio Go che implementa quattro
  contratti OpenAPI su SQLite con dati inventati ma realistici. Collegarlo a un sistema vero
  significa implementare quei contratti o scrivere un adapter, non riscrivere l'agente.
- **Non è multiutente.** Non c'è login: l'identità è un cookie persistente.
- **Non è il protocollo MCP.** Il tool server parla un contratto HTTP in stile MCP, con scoperta
  dinamica degli strumenti e flag `mutating`, ma non JSON-RPC.
- **Non è un prodotto finito.** È un proof of concept da portfolio, testato e documentato, con i
  limiti noti scritti in [docs/ROADMAP.md](docs/ROADMAP.md).

---

## Documentazione

Tutta in inglese in [`docs/`](docs/): architettura, script della demo, guida allo sviluppo,
system prompt, roadmap e le decisioni architetturali in [`docs/adr/`](docs/adr/).
Versione inglese di questa pagina: [README.md](README.md).

---

## Licenza

MIT — vedi [LICENSE](LICENSE). I dati in `hr-api/seed/` sono inventati.
