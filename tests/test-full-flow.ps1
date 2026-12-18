<#
.SYNOPSIS
Live end-to-end smoke test: engagements -> best consultants -> write action with HITL.

.DESCRIPTION
Drives the running stack (Flask :5000 -> tool server :8083 -> staffing-api :8080) through
POST /chat. It makes real LLM calls (4 turns): a valid key is needed in flask-agent/.env.

  1. "understaffed engagements"   -> the reply cites ENG-2026-NNN ids
  2. "best consultants"           -> same conversation, search tools used
  3. "open a staffing request"    -> requires_confirmation + pending_action.token
  4. /chat/confirm confirmed=false (cancel: nothing is written), then a
     second confirm on the same token -> 409, made-up token -> 404.

With -ConfirmWrite step 4 really confirms (it writes to staffing-api: a new SR-2026-NNN).

Works on Windows PowerShell 5.1 and pwsh 7 (ASCII-only file).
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
    # 1. Understaffed engagements
    Write-Host "`n[1] Upcoming engagements with open gaps" -ForegroundColor Yellow
    $r1 = Send-CrewlineChat -BaseUrl $BaseUrl -Session $s -TimeoutSec $TimeoutSec `
        -Message "Show me all the upcoming engagements that are still understaffed"
    $ids = @([regex]::Matches($r1.response, "ENG-2026-\d{3}") | ForEach-Object { $_.Value } | Select-Object -Unique)
    Write-Host "  tool: $((Get-ToolNames $r1) -join ', ')" -ForegroundColor Gray
    $ok += Write-Check ($ids.Count -gt 0) "reply with ENG-2026-* ids ($($ids.Count) distinct)"
    $ok += Write-Check ([bool]$s.ConversationId) "conversation_id returned"
    $ok += Write-Check ($r1.response -notmatch "ENG-2025-") "no 2025 ids (not in the seed)"

    # 2. Consultants for the gaps, same conversation
    Write-Host "`n[2] Best consultants for the gaps (same conversation)" -ForegroundColor Yellow
    $convId = $s.ConversationId
    $r2 = Send-CrewlineChat -BaseUrl $BaseUrl -Session $s -TimeoutSec $TimeoutSec `
        -Message "For the first of these engagements, who are the best consultants to cover the gaps?"
    $tools2 = Get-ToolNames $r2
    Write-Host "  tool: $($tools2 -join ', ')" -ForegroundColor Gray
    Write-Host "  $(Get-Preview $r2.response)" -ForegroundColor DarkGray
    $ok += Write-Check ($s.ConversationId -eq $convId) "same conversation_id across turns"
    $ok += Write-Check ($tools2.Count -gt 0) "at least one tool used in turn 2"

    # 3. Write action -> confirmation required, nothing executed
    Write-Host "`n[3] Write request (HITL)" -ForegroundColor Yellow
    $r3 = Send-CrewlineChat -BaseUrl $BaseUrl -Session $s -TimeoutSec $TimeoutSec `
        -Message "Open a new staffing request for a DevOps Engineer with skills Kubernetes, Terraform and Azure, linked to engagement ENG-2026-001, high urgency, London office, internal contract."
    $pa = $r3.pending_action
    $ok += Write-Check ([bool]$r3.requires_confirmation) "requires_confirmation = true"
    $ok += Write-Check ($pa -and $pa.token) "pending_action with a token"
    if ($pa) {
        Write-Host "  tool: $($pa.tool) - $($pa.summary)" -ForegroundColor Gray
        $ok += Write-Check ($pa.tool -eq "create_staffing_request") "pending tool = create_staffing_request"
        $ok += Write-Check ($null -eq $pa.arguments.session_id) "session_id not exposed in the arguments"
    }

    # 4. Decision: body {token, confirmed, lang}; the arguments come from the server
    if ($pa -and $pa.token) {
        Write-Host "`n[4] /chat/confirm (confirmed=$([bool]$ConfirmWrite))" -ForegroundColor Yellow
        $r4 = Send-CrewlineConfirm -BaseUrl $BaseUrl -Session $s -Token $pa.token `
            -Confirmed ([bool]$ConfirmWrite) -TimeoutSec $TimeoutSec
        Write-Host "  $(Get-Preview $r4.response)" -ForegroundColor DarkGray
        $ok += Write-Check ($r4.confirmed -eq [bool]$ConfirmWrite) "outcome confirmed = $([bool]$ConfirmWrite)"
        $ok += Write-Check ([bool]$r4.audit_id) "audit_id present"
        if ($ConfirmWrite) {
            $ok += Write-Check ($r4.response -match "SR-2026-\d{3}") "reply cites the new SR-2026-*"
        }

        $again = Get-HttpStatus -Url "$BaseUrl/chat/confirm" -Session $s `
            -Body @{ token = $pa.token; confirmed = $true; lang = "en" }
        $ok += Write-Check ($again -eq 409) "second confirm on the same token -> 409 (got $again)"
    }

    $bogus = Get-HttpStatus -Url "$BaseUrl/chat/confirm" -Session $s `
        -Body @{ token = "does-not-exist"; confirmed = $true; lang = "en" }
    $ok += Write-Check ($bogus -eq 404) "unknown token -> 404 (got $bogus)"
} catch {
    Write-Host "Error: $($_.Exception.Message)" -ForegroundColor Red
    exit 1
}

$passed = @($ok | Where-Object { $_ }).Count
Write-Host "`nResult: $passed/$($ok.Count) checks passed" -ForegroundColor Cyan
if ($passed -eq $ok.Count) { exit 0 } else { exit 1 }
