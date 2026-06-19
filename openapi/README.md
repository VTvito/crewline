# HR APIs - Gare, Dipendenti, Formazione, Recruiting

4 API OpenAPI per sistema HR. Vedi [README principale](../README.md) per architettura completa.

## API Disponibili

| API | File | Endpoints | Uso | MCP Tools |
|-----|------|-----------|-----|-----------|
| Tender Planning | `tender-planning.yaml` | 5 | Gestione gare + gap analysis | list_all_tenders, list_incomplete_tenders, analyze_skill_gap |
| HR Employees Dipendenti | `hr-employees.yaml` | 5 | Anagrafica + competenze | search_employees, get_employee_by_name |
| Catalogo Formazione | `training-catalog.yaml` | 4 | Corsi + raccomandazioni | get_course_recommendations |
| Job Positions | `job-positions.yaml` | 5 | Recruiting + match scoring | list_job_positions, get_job_position_details, list_job_applications ⭐ |

⭐ **NEW (Nov 7, 2025)**: 3 nuovi MCP tools per Job Positions management

## Quick Start

```powershell
# Import automatico (dalla root)
.\reimport-apis-clean.ps1

# Test manuale
curl "http://localhost:8080/rest/Tender+Planning+API/1.0.0/gare" -H "X-Scenario: success"
curl "http://localhost:8080/rest/API+HR Employees+-+Gestione+Dipendenti/1.0.0/dipendenti?disponibile=true" -H "X-Scenario: success"
```

## Test Files

Vedi cartella `tests/` per file .http (VS Code REST Client) e `Test-ApiHR.ps1` (PowerShell).

## ⚠️ Nota Importante: Operazioni di Scrittura (PUT/POST)

**Le API mock NON supportano persistenza dati:**

```http
### ❌ Questo restituisce 200 OK ma NON salva i dati
PUT http://localhost:8080/rest/HR Employees+Dipendenti/1.0.0/dipendenti/123
Content-Type: application/json

{
  "nome": "Mario",
  "competenze": ["Python", "Azure"]
}

### ✅ GET successiva restituisce sempre i dati YAML originali
GET http://localhost:8080/rest/HR Employees+Dipendenti/1.0.0/dipendenti/123
# Risultato: dati originali dell'example YAML, NON "Mario"
```

**Motivo:** Microcks è progettato per **contract testing** (validazione schemi OpenAPI), non come database. I dati sono caricati dagli `examples` negli YAML e restano immutabili a runtime.

**Alternative per dati dinamici:**
- ✅ Usa `define_project_requirements` (MCP tool) per salvare requisiti progetti in sessione
- ✅ MCP Server ha storage in-memory (`Session.Projects`, `Session.LastSearchResults`)
- 📖 Vedi `microcks/README.md` per dettagli architettura

**Per sviluppo futuro:** Considera Redis/PostgreSQL per persistenza cross-session.
