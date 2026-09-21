# Spec OpenAPI — contratto e seed di `hr-api`

Le 4 spec in questa cartella hanno due ruoli:

1. **Contratto**: sono le API che il servizio `hr-api/` (Go + SQLite) implementa sotto
   `http://localhost:8080/api`.
2. **Seed**: gli `examples` più ricchi di ogni spec vengono estratti in
   `hr-api/seed/*.json` e caricati nel DB al primo avvio (DB vuoto). Da quel momento
   il DB (`HR_DB_PATH`) è la fonte di verità e le write (`POST`/`PUT`) persistono.

Il tool server Go (`mcp-server/`) non legge le spec: chiama direttamente le rotte di
`hr-api`. Il contesto di conversazione (progetti definiti, ultime gare, ultimi
risultati) resta nella memoria di sessione del tool server, separata dal datastore.

## Spec → endpoint → tool

| Spec | Endpoint `hr-api` | Tool del server Go |
|------|-------------------|--------------------|
| `tender-planning.yaml` | `GET /api/gare`, `GET /api/gare/{id}`, `POST /api/gare`, `PUT /api/gare/{id}` | `list_all_tenders`, `list_incomplete_tenders`, `analyze_skill_gap`, **`create_tender`** |
| `hr-employees.yaml` | `GET /api/dipendenti`, `GET /api/dipendenti/{id}`, `POST /api/dipendenti`, `PUT /api/dipendenti/{id}/competenze`, `PUT /api/dipendenti/{id}/disponibilita` | `search_employees`, `get_employee_by_name`, **`update_employee_availability`** |
| `training-catalog.yaml` | `GET /api/corsi`, `GET /api/corsi/{id}`, `GET /api/corsi/raccomandazioni`, `POST /api/corsi/{id}/iscrizioni` | `get_course_recommendations`, **`enroll_employees_in_course`** |
| `job-positions.yaml` | `GET /api/job-positions`, `GET /api/job-positions/{id}`, `POST /api/job-positions`, `GET/POST /api/job-positions/{id}/candidature` | `list_job_positions`, `get_job_position_details`, `list_job_applications`, **`create_job_position`**, **`submit_candidature`** |
| — (solo memoria di sessione) | nessuno | `define_project_requirements` |

I tool in **grassetto** sono in scrittura (`mutating`) e richiedono la conferma
dell'utente (human-in-the-loop) prima di essere eseguiti; l'elenco aggiornato lo
restituisce `GET http://localhost:8083/list_tools`. La gap analysis
(`analyze_skill_gap`) è calcolata dal tool server incrociando gare e dipendenti:
`GET /api/gare/{id}/gap` è descritta nella spec ma non è servita da `hr-api`.

## Dataset di esempio

Seed corrente (settembre 2026): 44 dipendenti, 15 gare (`TENDER-2026-001..015`,
date previste nov 2026 – set 2027), 18 corsi con sessioni nov 2026 – feb 2027,
15 posizioni aperte (`JP-2026-001..015`) e 96 candidature (`CAND-2026-NNN`), una
per ogni `candidature_ricevute` dichiarata. Livelli competenza ≈ 40% esperto /
40% intermedio / 20% junior, così la gap analysis mostra gap reali. Nomi e email
sono fittizi (`@example.com`).

## Rigenerare il seed

Dopo aver modificato gli `examples` nelle spec:

```powershell
cd flask-agent; .\venv\Scripts\Activate.ps1; pip install pyyaml; cd ..
python hr-api/seed/_extract.py        # riscrive hr-api/seed/*.json
```

Lo script prende, per ogni entità, l'array più lungo trovato sotto la chiave
(`dipendenti`, `tenders`, `corsi`, `job_positions`, `candidature`). Per vedere il
nuovo seed in `hr-api` serve un DB vuoto (cancellare il file `HR_DB_PATH` o il
volume Docker).

## Esempi con curl

```bash
curl "http://localhost:8080/health"
curl "http://localhost:8080/api/gare?priorita=alta"
curl "http://localhost:8080/api/gare/TENDER-2026-001"
curl "http://localhost:8080/api/dipendenti?competenze=Azure,Kubernetes&disponibile=true"
curl "http://localhost:8080/api/dipendenti/EMP-12345"
curl "http://localhost:8080/api/corsi?competenza_mancante=Kubernetes"
curl "http://localhost:8080/api/corsi/raccomandazioni?competenza_mancante=Azure"
curl "http://localhost:8080/api/job-positions?urgenza=alta"
curl "http://localhost:8080/api/job-positions/JP-2026-001/candidature"

# write: servono Content-Type: application/json e, quando HR_API_TOKEN e'
# impostata (default di compose e start-demo.ps1), l'header X-Agent-Token;
# altrimenti 415 o 401. Idempotency-Key e' opzionale: ripetendo la stessa chiave
# hr-api restituisce la risposta memorizzata senza scrivere di nuovo.
curl -X PUT "http://localhost:8080/api/dipendenti/EMP-12345/disponibilita" \
  -H "Content-Type: application/json" \
  -H "X-Agent-Token: crewline-dev-token" \
  -H "Idempotency-Key: demo-1" \
  -d '{"disponibile": false, "data_disponibilita": "2027-01-15", "progetto_corrente": "Digital Transformation 2026"}'
```

In produzione le write passano sempre dal tool server dopo la conferma umana:
chiamare `:8080` a mano e' utile solo per i test.

## Test

- `tests/*.http` — richieste pronte per VS Code REST Client (una per endpoint).
- `tests/Test-ApiHR.ps1` — suite PowerShell contro `hr-api`
  (`powershell -File openapi/tests/Test-ApiHR.ps1 -HrApiUrl http://localhost:8080`).
  Le POST/PUT scrivono nel DB: usare un DB usa-e-getta.

Come l'hr-api si incastra nel resto: [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md).
