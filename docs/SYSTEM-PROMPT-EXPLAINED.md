# System prompt

Come è fatto e perché è esternalizzato per lingua.

## Cos'è

Le istruzioni date al modello *prima* dei messaggi utente: ruolo, quando usare i
tool, come formattare le risposte, esempi di comportamento.

```python
messages = [
    {"role": "system", "content": "Sei un assistente HR..."},  # system prompt
    {"role": "user",   "content": "Dammi info su Mario Rossi"},
]
```

## Esternalizzato per lingua

Il prompt **non** è incollato in `app.py`: vive in file Markdown, uno per lingua —
`flask-agent/SYSTEM_PROMPT.it.md` (default) e `SYSTEM_PROMPT.en.md`.
`load_system_prompt(lang)` ne carica uno per richiesta in base al campo `lang`
della UI (fallback a `.en.md`, poi a un prompt inline minimo).

```python
system_prompt_base = load_system_prompt(lang)
system_prompt = f"{system_prompt_base}{date_context}{context_info}{summary_info}"
```

Vantaggi: diff git leggibili (prompt separato dalla logica), modifica senza
redeploy, versioning per riga (`git blame`), e una lingua = un file. Costo: il
file è letto a ogni richiesta ma è I/O trascurabile. **Tieni i due file in sync**
quando cambi una regola.

## Struttura

1. Ruolo dell'assistente.
2. Regole di formato (conciso, bullet, formato compatto per i dipendenti).
3. Regole di contesto (quando usare il contesto di sessione, quando chiamare i
   tool, quando NON fare domande ridondanti).
4. Esempi di comportamento (il pezzo più importante: pattern concreti).
5. Iniezione dinamica di contesto (indice gare/dipendenti) + eventuale summary di
   compaction — aggiunti a runtime da `app.py`, non nel file.

## Perché il formato compatto conta

Senza regole di formato l'assistente è prolisso; con esse risponde denso.

```
# senza regole (~950 caratteri)
Ecco tutte le informazioni disponibili su Mario Rossi:
- Nome: Mario Rossi
- Email: mario.rossi@example.com
- Competenze principali: Java (livello esperto, 8 anni ...), Azure (...) ...
...

# con regole (~180 caratteri)
Mario Rossi | Senior Developer | Java (esperto), Azure (intermedio) | mario.rossi@example.com | Disponibile ✓
```

Meno token in uscita = risposte più rapide e meno costose, a parità di contenuto.

## Manutenzione

- Aggiungi un esempio quando un errore si ripete o aggiungi un tool MCP; evita
  esempi per edge case rari (aumentano la confusione).
- Dopo una modifica, rigira `tests/test-full-flow.ps1` e controlla nei log che la
  dimensione del prompt resti ragionevole.

## Nota: storage vs API mock

`define_project_requirements` salva in sessione (lato Go), non nelle API: i mock
Microcks sono stateless (una `PUT` torna `200` ma la `GET` successiva restituisce
ancora lo YAML originale). Principio generale: le **API mock** sono dati master
statici (dipendenti, gare, corsi); lo **storage di sessione** tiene i dati
dinamici della conversazione (progetti, contesto, cache).
