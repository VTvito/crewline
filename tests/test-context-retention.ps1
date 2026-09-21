<#
.SYNOPSIS
Smoke test live: context retention multi-turno (riferimenti ordinali, pronomi, entita').

.DESCRIPTION
Sei turni nella STESSA conversazione (cookie hr_client_id + conversation_id: la history
vive in SQLite lato Flask e il contesto tool nel server MCP, indicizzato dal
conversation_id). Fa 6 chiamate LLM reali: serve una chiave valida in flask-agent/.env.

Seed atteso (hr-api/seed): TENDER-2026-001 Digital Transformation 2026,
TENDER-2026-002 Cybersecurity 2026 (Security Assessment, Penetration Testing, SIEM),
TENDER-2026-003 Data Analytics 2026. Le job position sono JP-2026-NNN.

Compatibile con Windows PowerShell 5.1 e pwsh 7 (file solo ASCII).
#>
param(
    [string]$BaseUrl = "http://localhost:5000",
    [int]$TimeoutSec = 90,
    [string]$ResultsFile
)

. "$PSScriptRoot\_common.ps1"

Write-Host "Crewline - context retention (6 turni, stessa conversazione)" -ForegroundColor Magenta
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

$results += Test-Turn 1 "Mostrami le prime 3 gare disponibili" "TENDER-2026-\d{3}" "setup: lista gare"
$results += Test-Turn 2 "Dimmi i dettagli della seconda gara" "TENDER-2026-\d{3}|Cybersecurity|Data Analytics" "riferimento ordinale"
$results += Test-Turn 3 "Chi sono i migliori 2 candidati per questa gara?" "Security|SIEM|Penetration|Python|SQL|Power BI|\d+%" "pronome implicito"
$results += Test-Turn 4 "Il primo candidato della lista e' disponibile ora?" "disponibil|stato|allocat|libero|occupat" "entita' dal turno 3"
$results += Test-Turn 5 "Esiste una job position aperta collegata a questa gara?" "JP-2026-\d{3}|posizion|job position" "gara -> job position"
$results += Test-Turn 6 "Quante candidature ha ricevuto quella posizione?" "candidatur|\d+" "riferimento al turno 5"

$passed = @($results | Where-Object { $_.status -eq "PASS" }).Count
$total = $results.Count
Write-Host "`nRisultato: $passed/$total turni passati (conversation_id $($session.ConversationId))" -ForegroundColor Cyan
$results | Where-Object { $_.status -ne "PASS" } | ForEach-Object {
    Write-Host "  turn $($_.turn): $($_.status) - $($_.message)" -ForegroundColor Red
}

if ($ResultsFile) {
    $results | ConvertTo-Json -Depth 6 | Out-File $ResultsFile -Encoding UTF8
    Write-Host "Dettagli salvati in $ResultsFile" -ForegroundColor Gray
}

if ($passed -eq $total) { exit 0 } else { exit 1 }
