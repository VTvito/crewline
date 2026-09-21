<#
.SYNOPSIS
Smoke test live sui comportamenti visibili in chat (coerenza, tool, formato, lingua).

.DESCRIPTION
Ogni scenario usa una conversazione nuova (New-CrewlineSession). Fa ~9 chiamate
LLM reali: serve una chiave valida in flask-agent/.env.

  - Tool multipli in un turno: function_calls = [{function, arguments}], nessun
    testo "MCP Tools utilizzati" duplicato nella risposta (lo mostra la UI).
  - Corsi Cloud: nessuna contraddizione tra analisi gara e ricerca corsi.
  - Context retention su 3 turni (TENDER-2026-001 = Digital Transformation 2026).
  - Job position: lista -> dettagli della prima (JP-2026-NNN).
  - Ricerca dipendenti: usa search_employees.
  - Lingua: con lang=en la risposta e' in inglese.

Compatibile con Windows PowerShell 5.1 e pwsh 7 (file solo ASCII, niente escape `e).
#>
param(
    [string]$BaseUrl = "http://localhost:5000",
    [int]$TimeoutSec = 90
)

. "$PSScriptRoot\_common.ps1"

function Write-Header([string]$Title) { Write-Host "`n=== $Title" -ForegroundColor Cyan }
function Write-Info([string]$Text) { Write-Host "    $Text" -ForegroundColor Gray }

function Send([object]$Session, [string]$Message, [string]$Lang = "it") {
    Write-Info "user: $Message"
    $r = Send-CrewlineChat -BaseUrl $BaseUrl -Session $Session -Message $Message -Lang $Lang -TimeoutSec $TimeoutSec
    Write-Info "tool: $((Get-ToolNames $r) -join ', ')"
    return $r
}

function Test-MultiToolTurn {
    Write-Header "Tool multipli in un turno"
    $s = New-CrewlineSession
    $r = Send $s "voglio concentrarmi sulla gara TENDER-2026-001: chi sono i dipendenti migliori?"
    $names = Get-ToolNames $r
    $a = Write-Check ($names.Count -gt 0) "function_calls presenti ($($names.Count))"
    $b = Write-Check (@($r.function_calls | Where-Object { -not $_.function }).Count -eq 0) "ogni function_call ha il nome del tool"
    $dup = ([regex]::Matches($r.response, "MCP Tools utilizzati")).Count
    $c = Write-Check ($dup -le 1) "nessun elenco tool duplicato nel testo ($dup)"
    return ($a -and $b -and $c)
}

function Test-CloudCourses {
    Write-Header "Corsi Cloud: coerenza tra due turni"
    $s = New-CrewlineSession
    $r1 = Send $s "Analizza i gap di competenze della gara TENDER-2026-001"
    Start-Sleep -Seconds 1
    $r2 = Send $s "Hai corsi disponibili per il Cloud Computing?"
    $noCourses1 = $r1.response -match "Nessun corso trovato per.*Cloud Computing"
    $azure2 = $r2.response -match "Azure|Cloud"
    if ($noCourses1 -and $azure2) {
        return (Write-Check $false "contraddizione: turno 1 dice 'nessun corso Cloud', turno 2 li trova")
    }
    return (Write-Check $true "nessuna contraddizione (turno 2 cita Cloud/Azure: $azure2)")
}

function Test-ContextRetention {
    Write-Header "Context retention (3 turni)"
    $s = New-CrewlineSession
    $null = Send $s "mostrami le gare disponibili"
    Start-Sleep -Seconds 1
    $null = Send $s "voglio concentrarmi sulla gara 1"
    Start-Sleep -Seconds 1
    $r3 = Send $s "che corsi dovrei far fare ai dipendenti per questa gara?"
    Write-Info (Get-Preview $r3.response 150)
    return (Write-Check ($r3.response -match "TENDER-2026-001|Digital Transformation|corso|Azure|Kubernetes|DevOps") "il turno 3 risolve 'questa gara'")
}

function Test-JobPositionWorkflow {
    Write-Header "Job position: lista -> dettagli"
    $s = New-CrewlineSession
    $r1 = Send $s "quali job position sono aperte per la gara TENDER-2026-001?"
    Start-Sleep -Seconds 1
    $r2 = Send $s "mostrami i dettagli della prima"
    $a = Write-Check ((Get-ToolNames $r1) -contains "list_job_positions") "turno 1 usa list_job_positions"
    $b = Write-Check ($r2.response -match "JP-2026-\d{3}|RAL|candidatur|Azure|Kubernetes") "turno 2 mostra i dettagli"
    return ($a -and $b)
}

function Test-EmployeeSearch {
    Write-Header "Ricerca dipendenti"
    $s = New-CrewlineSession
    $r = Send $s "cerca dipendenti con competenza Azure"
    return (Write-Check ((Get-ToolNames $r) -contains "search_employees") "usa search_employees")
}

function Test-EnglishReply {
    Write-Header "Lingua: lang=en"
    $s = New-CrewlineSession
    $r = Send $s "Show me the upcoming tenders" "en"
    $english = $r.response -match "\b(tender|tenders|priority|skills|the)\b"
    $italian = $r.response -match "\b(gara|gare|priorita|competenze)\b"
    return (Write-Check ($english -and -not $italian) "risposta in inglese")
}

Write-Host "Crewline - UI behavior smoke test ($BaseUrl)" -ForegroundColor Cyan
if (-not (Test-CrewlineHealth -BaseUrl $BaseUrl)) { exit 1 }

$results = [ordered]@{}
foreach ($name in "Test-MultiToolTurn", "Test-CloudCourses", "Test-ContextRetention",
                  "Test-JobPositionWorkflow", "Test-EmployeeSearch", "Test-EnglishReply") {
    try {
        # Solo l'ultimo valore conta: Write-Check stampa e restituisce bool.
        $results[$name] = [bool](@(& $name) | Select-Object -Last 1)
    } catch {
        Write-Host "    ERROR: $($_.Exception.Message)" -ForegroundColor Red
        $results[$name] = $false
    }
}

Write-Host "`n=== Riepilogo" -ForegroundColor Cyan
$passed = 0
foreach ($k in $results.Keys) {
    $label = if ($results[$k]) { "PASS" } else { "FAIL" }
    $color = if ($results[$k]) { "Green" } else { "Red" }
    Write-Host ("  {0,-28} {1}" -f $k, $label) -ForegroundColor $color
    if ($results[$k]) { $passed++ }
}
Write-Host "Risultato: $passed/$($results.Count)" -ForegroundColor Cyan
if ($passed -eq $results.Count) { exit 0 } else { exit 1 }
