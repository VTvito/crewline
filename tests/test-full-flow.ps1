<#
.SYNOPSIS
Smoke test live end-to-end: gare -> dipendenti migliori -> azione di scrittura con HITL.

.DESCRIPTION
Guida lo stack avviato (Flask :5000 -> MCP :8083 -> hr-api :8080) via POST /chat.
Fa chiamate LLM reali (4 turni): serve una chiave valida in flask-agent/.env.

  1. "gare future con gap"       -> la risposta cita ID TENDER-2026-NNN
  2. "dipendenti migliori"        -> stessa conversazione, tool di ricerca usati
  3. "apri una posizione"         -> requires_confirmation + pending_action.token
  4. /chat/confirm confirmed=false (annulla: nessuna scrittura), poi
     secondo confirm sullo stesso token -> 409, token inventato -> 404.

Con -ConfirmWrite il passo 4 conferma davvero (scrive su hr-api: nuova JP-2026-NNN).

Compatibile con Windows PowerShell 5.1 e pwsh 7 (file solo ASCII).
#>
param(
    [string]$BaseUrl = "http://localhost:5000",
    [int]$TimeoutSec = 90,
    [switch]$ConfirmWrite
)

. "$PSScriptRoot\_common.ps1"

Write-Host "Crewline - full flow smoke test ($BaseUrl)" -ForegroundColor Cyan
if (-not (Test-CrewlineHealth -BaseUrl $BaseUrl)) { exit 1 }

$s = New-CrewlineSession
$ok = @()

try {
    # 1. Gare future
    Write-Host "`n[1] Gare future con gap" -ForegroundColor Yellow
    $r1 = Send-CrewlineChat -BaseUrl $BaseUrl -Session $s -TimeoutSec $TimeoutSec `
        -Message "Mostrami tutte le gare future con qualche gap aperto"
    $ids = @([regex]::Matches($r1.response, "TENDER-2026-\d{3}") | ForEach-Object { $_.Value } | Select-Object -Unique)
    Write-Host "  tool: $((Get-ToolNames $r1) -join ', ')" -ForegroundColor Gray
    $ok += Write-Check ($ids.Count -gt 0) "risposta con ID TENDER-2026-* ($($ids.Count) distinti)"
    $ok += Write-Check ([bool]$s.ConversationId) "conversation_id restituito"
    $ok += Write-Check ($r1.response -notmatch "TENDER-2025-") "nessun ID 2025 (seed vecchio)"

    # 2. Dipendenti per i gap, stessa conversazione
    Write-Host "`n[2] Dipendenti migliori per i gap (stessa conversazione)" -ForegroundColor Yellow
    $convId = $s.ConversationId
    $r2 = Send-CrewlineChat -BaseUrl $BaseUrl -Session $s -TimeoutSec $TimeoutSec `
        -Message "Per la prima di queste gare, chi sono i dipendenti migliori per coprire i gap?"
    $tools2 = Get-ToolNames $r2
    Write-Host "  tool: $($tools2 -join ', ')" -ForegroundColor Gray
    Write-Host "  $(Get-Preview $r2.response)" -ForegroundColor DarkGray
    $ok += Write-Check ($s.ConversationId -eq $convId) "stesso conversation_id tra i turni"
    $ok += Write-Check ($tools2.Count -gt 0) "almeno un tool usato nel turno 2"

    # 3. Azione di scrittura -> conferma richiesta, nessuna esecuzione
    Write-Host "`n[3] Richiesta di scrittura (HITL)" -ForegroundColor Yellow
    $r3 = Send-CrewlineChat -BaseUrl $BaseUrl -Session $s -TimeoutSec $TimeoutSec `
        -Message "Apri una nuova posizione di lavoro per un DevOps Engineer collegata alla gara TENDER-2026-001, urgenza alta, sede Milano, contratto a tempo indeterminato."
    $pa = $r3.pending_action
    $ok += Write-Check ([bool]$r3.requires_confirmation) "requires_confirmation = true"
    $ok += Write-Check ($pa -and $pa.token) "pending_action con token"
    if ($pa) {
        Write-Host "  tool: $($pa.tool) - $($pa.summary)" -ForegroundColor Gray
        $ok += Write-Check ($pa.tool -eq "create_job_position") "tool pendente = create_job_position"
        $ok += Write-Check ($null -eq $pa.arguments.session_id) "session_id non esposto negli argomenti"
    }

    # 4. Decisione: body {token, confirmed, lang}; gli argomenti vengono dal server
    if ($pa -and $pa.token) {
        Write-Host "`n[4] /chat/confirm (confirmed=$([bool]$ConfirmWrite))" -ForegroundColor Yellow
        $r4 = Send-CrewlineConfirm -BaseUrl $BaseUrl -Session $s -Token $pa.token `
            -Confirmed ([bool]$ConfirmWrite) -TimeoutSec $TimeoutSec
        Write-Host "  $(Get-Preview $r4.response)" -ForegroundColor DarkGray
        $ok += Write-Check ($r4.confirmed -eq [bool]$ConfirmWrite) "esito confirmed = $([bool]$ConfirmWrite)"
        $ok += Write-Check ([bool]$r4.audit_id) "audit_id presente"
        if ($ConfirmWrite) {
            $ok += Write-Check ($r4.response -match "JP-2026-\d{3}") "risposta cita la nuova JP-2026-*"
        }

        $again = Get-HttpStatus -Url "$BaseUrl/chat/confirm" -Session $s `
            -Body @{ token = $pa.token; confirmed = $true; lang = "it" }
        $ok += Write-Check ($again -eq 409) "secondo confirm sullo stesso token -> 409 (ottenuto $again)"
    }

    $bogus = Get-HttpStatus -Url "$BaseUrl/chat/confirm" -Session $s `
        -Body @{ token = "non-esiste"; confirmed = $true; lang = "it" }
    $ok += Write-Check ($bogus -eq 404) "token sconosciuto -> 404 (ottenuto $bogus)"
} catch {
    Write-Host "Errore: $($_.Exception.Message)" -ForegroundColor Red
    exit 1
}

$passed = @($ok | Where-Object { $_ }).Count
Write-Host "`nRisultato: $passed/$($ok.Count) check passati" -ForegroundColor Cyan
if ($passed -eq $ok.Count) { exit 0 } else { exit 1 }
