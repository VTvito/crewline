<#
.SYNOPSIS
Live smoke test of the behaviours visible in the chat (consistency, tools, format, language).

.DESCRIPTION
Every scenario uses a new conversation (New-CrewlineSession). It makes ~9 real
LLM calls: a valid key is needed in flask-agent/.env.

  - Several tools in one turn: function_calls = [{function, arguments}], no
    duplicated "Tools used" text in the reply (the UI shows it).
  - Cloud courses: no contradiction between engagement analysis and course search.
  - Context retention over 3 turns (ENG-2026-001 = Cloud Migration Program).
  - Staffing requests: list -> details of the first one (SR-2026-NNN).
  - Consultant search: uses search_consultants.
  - Language: with lang=it (the second UI language) the reply is in Italian.

Works on Windows PowerShell 5.1 and pwsh 7 (ASCII-only file, no `e escapes).
#>
param(
    [string]$BaseUrl = "http://localhost:5000",
    [int]$TimeoutSec = 90
)

. "$PSScriptRoot\_common.ps1"

function Write-Header([string]$Title) { Write-Host "`n=== $Title" -ForegroundColor Cyan }
function Write-Info([string]$Text) { Write-Host "    $Text" -ForegroundColor Gray }

function Send([object]$Session, [string]$Message, [string]$Lang = "en") {
    Write-Info "user: $Message"
    $r = Send-CrewlineChat -BaseUrl $BaseUrl -Session $Session -Message $Message -Lang $Lang -TimeoutSec $TimeoutSec
    Write-Info "tool: $((Get-ToolNames $r) -join ', ')"
    return $r
}

function Test-MultiToolTurn {
    Write-Header "Several tools in one turn"
    $s = New-CrewlineSession
    $r = Send $s "I want to focus on engagement ENG-2026-001: who are the best consultants for it?"
    $names = Get-ToolNames $r
    $a = Write-Check ($names.Count -gt 0) "function_calls present ($($names.Count))"
    $b = Write-Check (@($r.function_calls | Where-Object { -not $_.function }).Count -eq 0) "every function_call carries the tool name"
    $dup = ([regex]::Matches($r.response, "Tools used")).Count
    $c = Write-Check ($dup -le 1) "no duplicated tool list in the text ($dup)"
    return ($a -and $b -and $c)
}

function Test-CloudCourses {
    Write-Header "Cloud courses: consistency across two turns"
    $s = New-CrewlineSession
    $r1 = Send $s "Analyze the skill gaps of engagement ENG-2026-001"
    Start-Sleep -Seconds 1
    $r2 = Send $s "Do you have any courses available for Cloud Computing?"
    $noCourses1 = $r1.response -match "No courses? (was |were )?found for.*Cloud Computing"
    $azure2 = $r2.response -match "Azure|Cloud"
    if ($noCourses1 -and $azure2) {
        return (Write-Check $false "contradiction: turn 1 says 'no Cloud course', turn 2 finds some")
    }
    return (Write-Check $true "no contradiction (turn 2 mentions Cloud/Azure: $azure2)")
}

function Test-ContextRetention {
    Write-Header "Context retention (3 turns)"
    $s = New-CrewlineSession
    $null = Send $s "show me the engagements in the pipeline"
    Start-Sleep -Seconds 1
    $null = Send $s "I want to focus on engagement 1"
    Start-Sleep -Seconds 1
    $r3 = Send $s "which courses should the consultants take for this engagement?"
    Write-Info (Get-Preview $r3.response 150)
    return (Write-Check ($r3.response -match "ENG-2026-001|Cloud Migration|course|Azure|Kubernetes|Terraform") "turn 3 resolves 'this engagement'")
}

function Test-StaffingRequestWorkflow {
    Write-Header "Staffing requests: list -> details"
    $s = New-CrewlineSession
    $r1 = Send $s "which staffing requests are open for engagement ENG-2026-001?"
    Start-Sleep -Seconds 1
    $r2 = Send $s "show me the details of the first one"
    $a = Write-Check ((Get-ToolNames $r1) -contains "list_staffing_requests") "turn 1 uses list_staffing_requests"
    $b = Write-Check ($r2.response -match "SR-2026-\d{3}|daily rate|proposal|Kubernetes|Terraform") "turn 2 shows the details"
    return ($a -and $b)
}

function Test-ConsultantSearch {
    Write-Header "Consultant search"
    $s = New-CrewlineSession
    $r = Send $s "find consultants with the Azure skill"
    return (Write-Check ((Get-ToolNames $r) -contains "search_consultants") "uses search_consultants")
}

function Test-ItalianReply {
    Write-Header "Language: lang=it"
    $s = New-CrewlineSession
    $r = Send $s "Mostrami i prossimi ingaggi" "it"
    $italian = $r.response -match "\b(ingaggi|ingaggio|priorit|competenze|consulenti|sono|della|degli)"
    $english = $r.response -match "\b(here are|the following|upcoming engagements|required skills)\b"
    return (Write-Check ($italian -and -not $english) "reply in Italian")
}

Write-Host "Crewline - UI behavior smoke test ($BaseUrl)" -ForegroundColor Cyan
if (-not (Test-CrewlineHealth -BaseUrl $BaseUrl)) { exit 1 }

$results = [ordered]@{}
foreach ($name in "Test-MultiToolTurn", "Test-CloudCourses", "Test-ContextRetention",
                  "Test-StaffingRequestWorkflow", "Test-ConsultantSearch", "Test-ItalianReply") {
    try {
        # Only the last value counts: Write-Check prints and returns a bool.
        $results[$name] = [bool](@(& $name) | Select-Object -Last 1)
    } catch {
        Write-Host "    ERROR: $($_.Exception.Message)" -ForegroundColor Red
        $results[$name] = $false
    }
}

Write-Host "`n=== Summary" -ForegroundColor Cyan
$passed = 0
foreach ($k in $results.Keys) {
    $label = if ($results[$k]) { "PASS" } else { "FAIL" }
    $color = if ($results[$k]) { "Green" } else { "Red" }
    Write-Host ("  {0,-30} {1}" -f $k, $label) -ForegroundColor $color
    if ($results[$k]) { $passed++ }
}
Write-Host "Result: $passed/$($results.Count)" -ForegroundColor Cyan
if ($passed -eq $results.Count) { exit 0 } else { exit 1 }
