# Microcks - Mock API Platform

## 📋 Descrizione

Microcks è una piattaforma open-source per il mocking di API REST/SOAP/GraphQL. In questo progetto utilizziamo Microcks per simulare 4 mock API HR senza dipendere da backend reali.

## 🚀 Avvio

Standalone (solo Microcks):

```powershell
cd microcks
docker-compose up -d
```

**UI Microcks**: http://localhost:8080

> In alternativa, `docker compose up` dalla **root** del repo avvia l'intero stack
> e importa i 4 spec automaticamente (servizio one-shot `microcks-importer`) — non
> serve lanciare `reimport-apis-clean.ps1` a mano.

## 📦 API Mock Disponibili

Le API sono definite in `openapi/*.yaml` e importate automaticamente:

1. **HR Employees API** - `/rest/HR+Employees+API/1.0.0/dipendenti`
2. **Training Catalog API** - `/rest/Training+Catalog+API/1.0.0/corsi`
3. **Tender Planning API** - `/rest/Tender+Planning+API/1.0.0/gare`
4. **Job Positions API** - `/rest/Job+Positions+API/1.0.0/job-positions`

### Import/Reimport API

```powershell
# Da root del progetto
.\reimport-apis-clean.ps1
```

## ⚠️ Limitazioni Importanti

### Microcks è Stateless

**❌ Le operazioni PUT/POST NON persistono dati:**

```http
### Questo NON funziona come ci si aspetta
PUT http://localhost:8080/rest/HR+Employees+API/1.0.0/dipendenti/123
Content-Type: application/json

{
  "nome": "Mario",
  "cognome": "Rossi"
}
```

**Risultato:**
- ✅ Risposta: `200 OK` (o `201 Created`)
- ❌ Dati **NON salvati** - GET successiva restituisce sempre i mock originali YAML

### Perché?

Microcks è progettato per **contract testing**, non come database. I dati sono caricati dagli YAML OpenAPI:

```yaml
# openapi/hr-employees.yaml
examples:
  dipendente1:
    value:
      id: "001"
      nome: "Giuseppe"
      cognome: "Verdi"
      competenze: ["Java", "Spring Boot"]
```

Ogni GET restituisce **sempre** questi dati fissi, indipendentemente da PUT/POST/DELETE precedenti.

## ✅ Workaround - Session Storage MCP

**L'MCP Server implementa storage in-memory per dati dinamici:**

### Tool: `define_project_requirements`

```json
{
  "tool": "define_project_requirements",
  "arguments": {
    "project_name": "Digital Transformation",
    "description": "3 Solution Architect con Cloud Computing...",
    "roles": ["Solution Architect"]
  }
}
```

**Storage:**
- ✅ Salvato in `Session.Projects` (map in-memory, lato Go)
- ✅ Persistenza per tutta la durata della conversazione
- ✅ Context retention: L'AI ricorda progetti definiti nelle query successive
- 🔄 Dati persi al restart del MCP Server

### Architettura

```
User Query → Flask Agent → MCP Server → Session Storage (in-memory)
                           └→ Microcks APIs (stateless, solo GET)
```

**Separazione responsabilità:**
- **Microcks**: Dati master statici (dipendenti, gare, corsi esistenti)
- **MCP Session**: Dati dinamici conversazione (progetti, ricerche, contesto)

## 🔍 Debugging

### Verifica API Mock

```http
### Test disponibilità API
GET http://localhost:8080/rest/HR+Employees+API/1.0.0/dipendenti?disponibile=true
```

### Verifica Session Storage MCP

```http
### Visualizza contesto corrente (include progetti definiti)
GET http://localhost:5000/mcp/context
```

## 📖 Risorse

- [Microcks Documentation](https://microcks.io/documentation/)
- [OpenAPI Examples](https://swagger.io/docs/specification/adding-examples/)
- [MCP Protocol Specification](https://spec.modelcontextprotocol.io/)
