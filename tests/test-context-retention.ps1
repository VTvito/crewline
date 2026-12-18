<#
.SYNOPSIS
Live smoke test: multi-turn context retention (ordinal references, pronouns, entities).

.DESCRIPTION
Six turns in the SAME conversation (crewline_client_id cookie + conversation_id: the
history lives in SQLite on the Flask side and the tool context in the tool server,
keyed by the conversation_id). It makes 6 real LLM calls: a valid key is needed in
flask-agent/.env.

Expected seed (staffing-api/seed): ENG-2026-001 Cloud Migration Program,
ENG-2026-002 Security Posture Assessment, ENG-2026-003 Customer Analytics Dashboards
(Power BI, SQL, Python), which has the open staffing request SR-2026-003. Staffing
requests are SR-2026-NNN.

Works on Windows PowerShell 5.1 and pwsh 7 (ASCII-only file).
#>
param(
    [string]$BaseUrl = "http://localhost:5000",
    [int]$TimeoutSec = 90,
    [string]$ResultsFile
)

. "$PSScriptRoot\_common.ps1"

Write-Host "Crewline - context retention (6 turns, same conversation)" -ForegroundColor Magenta
if (-not (Test-CrewlineHealth -BaseUrl $BaseUrl)) { exit 1 }

$session = New-CrewlineSession
$results = @()

function Test-Turn {
    param([int]$N, [string]$Message, [string]$Pattern, [string]$Description)
    Write-Host "`n--- TURN $N - $Description" -ForegroundColor Cyan
    Write-Host "    user: $Message" -ForegroundColor Gray
    try {
        $r = Send-CrewlineChat -BaseUrl $BaseUrl -Session $session -Message $Message -TimeoutSec $TimeoutSec
        $tools = (Get-ToolNames $r) -join ", "
        if (-not $tools) { $tools = "none" }
        Write-Host "    tool: $tools" -ForegroundColor Yellow
        Write-Host "    $(Get-Preview $r.response)..." -ForegroundColor DarkGray
        $pass = [bool]($r.response -match $Pattern)
        $null = Write-Check $pass "pattern '$Pattern'"
        return [pscustomobject]@{ turn = $N; status = $(if ($pass) { "PASS" } else { "FAIL" });
            message = $Message; expected = $Pattern; tools = $tools; response = $r.response }
    } catch {
        Write-Host "    ERROR: $($_.Exception.Message)" -ForegroundColor Red
        return [pscustomobject]@{ turn = $N; status = "ERROR"; message = $Message; error = $_.Exception.Message }
    } finally {
        Start-Sleep -Seconds 1
    }
}

$results += Test-Turn 1 "Show me the first 3 engagements in the pipeline" "ENG-2026-\d{3}" "setup: engagement list"
$results += Test-Turn 2 "Give me the details of the third engagement" "ENG-2026-003|Customer Analytics|Quillhaven|Power BI" "ordinal reference"
$results += Test-Turn 3 "Who are the 2 best consultants for this engagement?" "Power BI|SQL|Python|Kowalski|Demir|\d+%" "implicit pronoun"
$results += Test-Turn 4 "Is the first consultant in that list available right now?" "availab|staffed|free|engaged|assigned" "entity from turn 3"
$results += Test-Turn 5 "Is there an open staffing request linked to this engagement?" "SR-2026-\d{3}|staffing request" "engagement -> staffing request"
$results += Test-Turn 6 "How many proposals has that staffing request received?" "proposal|\d+" "reference to turn 5"

$passed = @($results | Where-Object { $_.status -eq "PASS" }).Count
$total = $results.Count
Write-Host "`nResult: $passed/$total turns passed (conversation_id $($session.ConversationId))" -ForegroundColor Cyan
$results | Where-Object { $_.status -ne "PASS" } | ForEach-Object {
    Write-Host "  turn $($_.turn): $($_.status) - $($_.message)" -ForegroundColor Red
}

if ($ResultsFile) {
    $results | ConvertTo-Json -Depth 6 | Out-File $ResultsFile -Encoding UTF8
    Write-Host "Details saved to $ResultsFile" -ForegroundColor Gray
}

if ($passed -eq $total) { exit 0 } else { exit 1 }
