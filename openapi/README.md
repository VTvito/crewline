# HR APIs - Gare, Dipendenti, Formazione, Recruiting

4 API OpenAPI per sistema HR. Vedi [README principale](../README.md) per architettura completa.

## API Disponibili

| API | File | Endpoints | Uso | MCP Tools |
|-----|------|-----------|-----|-----------|
| Tender Planning | `tender-planning.yaml` | 5 | Gestione gare + gap analysis | list_all_tenders, list_incomplete_tenders, analyze_skill_gap |
| HR Employees Dipendenti | `hr-employees.yaml` | 5 | Anagrafica + competenze | search_employees, get_employee_by_name |
| Catalogo Formazione | `training-catalog.yaml` | 4 | Corsi + raccomandazioni | get_course_recommendations |
| Job Positions | `job-positions.yaml` | 5 | Recruiting + match scoring | list_job_positions, get_job_position_details, list_job_applications |

## Quick Start

```powershell
# Import automatico (dalla root)
.\reimport-apis-clean.ps1

# Test manuale
curl "http://localhost:8080/rest/Tender+Planning+API/1.0.0/gare" -H "X-Scenario: success"
curl "http://localhost:8080/rest/API+HR Employees+-+Gestione+Dipendenti/1.0.0/dipendenti?disponibile=true" -H "X-Scenario: success"
```

## Test Files

Vedi `openapi/tests/` per file `.http` (VS Code REST Client) e `Test-ApiHR.ps1` (PowerShell).

## ⚠️ Le API mock sono stateless (PUT/POST non persistono)

Microcks fa **contract testing**, non da database: una `PUT`/`POST` torna `200/201`
ma la `GET` successiva restituisce sempre gli `examples` definiti nello YAML. I dati
dinamici della conversazione (progetti, contesto) vivono nello **storage di sessione**
del server Go (`define_project_requirements` → `Session.Projects`).

📖 Dettagli, esempi e workaround: **[`microcks/README.md`](../microcks/README.md)**.
