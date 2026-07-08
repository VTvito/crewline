# MCP Server - HR Tools (Go)

Server MCP per HR Skills Platform. Espone **10 tools** per gestione risorse umane e job positions.

## Quick Start

```powershell
go run . hrserver  # Porta 8083 (default)
```

## Tools Disponibili (10)

### Employee Management
1. **`search_employees`** - Cerca dipendenti per skills/disponibilità (skills opzionale)
2. **`get_employee_by_name`** - Ricerca dipendente per nome/cognome

### Skill Gap Analysis
3. **`analyze_skill_gap`** - Analisi gap competenze per gara
4. **`get_course_recommendations`** - Suggerimenti corsi formativi

### Project/Gare Management
5. **`define_project_requirements`** - Salva requisiti progetto in sessione
6. **`list_all_tenders`** - Lista tutte le gare pianificate
7. **`list_incomplete_tenders`** - Filtra gare con gap (coperto=false)

### Job Positions Management
8. **`list_job_positions`** - Lista posizioni lavorative aperte (filtri: stato, urgenza)
9. **`get_job_position_details`** - Dettagli completi job position per ID (es. JP-2025-042)
10. **`list_job_applications`** - Candidature ricevute per job position (con match score)

## Session Management

Il server mantiene **sessioni in-memory** con:
- `LastQueriedTenders` - Ultime gare consultate (context retention)
- `LastSearchResults` - Ultimi dipendenti trovati (evita re-query)
- **`Projects`** - Requisiti progetti definiti via `define_project_requirements`
- Session auto-creation (no "Session not found" errors)

### Persistenza Dati Dinamici

**Storage in-memory vs. API Mock:**

```go
// Session struct (mcp_hr_server.go)
type Session struct {
    ID                string
    LastQueriedTenders  []Gara      // Context retention
    LastSearchResults []Dipendente // Cache ricerche
    Projects          map[string]Project // ✅ DATI DINAMICI
}
```

**Due livelli di stato:**
- 🗄️ **hr-api** (SQLite): i dati di business (dipendenti, gare, corsi, posizioni);
  le write (`POST`/`PUT`) **persistono** in modo durevole.
- ✅ **MCP Session** (in-memory): dati dinamici della conversazione (progetti,
  cache ricerche), persistono per la durata della conversazione.

**Esempio uso:**
```json
// 1. Definisci progetto (salvato in Session.Projects)
{"tool": "define_project_requirements", 
 "arguments": {"project_name": "Cloud Migration", "roles": ["DevOps Engineer"]}}

// 2. Successiva query ricorda il progetto
{"tool": "analyze_skill_gap", "arguments": {"gara_id": "G001"}}
// → Usa requirements da Session.Projects[project_name]
```

**Limitazioni:**
- 🔄 Dati persi al **restart del server** (no database, solo RAM)
- 📦 Per persistenza cross-session: considera Redis/PostgreSQL

Vedi [README principale](../README.md) per architettura completa.

