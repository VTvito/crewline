#!/usr/bin/env pwsh
<#
.SYNOPSIS
Test automatizzato end-to-end per verificare UI behavior e fix recenti

.DESCRIPTION
Simula conversazioni realistiche e analizza:
- MCP Tools consolidati (virgole invece di badge multipli)
- Fix contraddizione Cloud Computing courses
- Context retention tra messaggi
- Formattazione output corretta
#>

param(
    [string]$BaseUrl = "http://localhost:5000",
    [int]$TimeoutSeconds = 30
)

# ANSI Colors
$script:GREEN = "`e[32m"
$script:RED = "`e[31m"
$script:YELLOW = "`e[33m"
$script:CYAN = "`e[36m"
$script:GRAY = "`e[90m"
$script:RESET = "`e[0m"

function Write-TestHeader {
    param([string]$Title)
    Write-Host "`n$CYAN━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━$RESET" -NoNewline
    Write-Host "`n$CYAN  TEST: $Title$RESET"
    Write-Host "$CYAN━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━$RESET"
}

function Write-Success {
    param([string]$Message)
    Write-Host "  $GREEN✅ $Message$RESET"
}

function Write-Failure {
    param([string]$Message)
    Write-Host "  $RED❌ $Message$RESET"
}

function Write-Info {
    param([string]$Message)
    Write-Host "  $GRAY   $Message$RESET"
}

function Send-ChatMessage {
    param(
        [string]$Message,
        [string]$SessionId
    )
    
    try {
        $headers = @{
            "Content-Type" = "application/json"
        }
        
        $body = @{
            message = $Message
            session_id = $SessionId
        } | ConvertTo-Json
        
        $response = Invoke-RestMethod -Uri "$BaseUrl/chat" `
            -Method Post `
            -Headers $headers `
            -Body $body `
            -TimeoutSec $TimeoutSeconds `
            -ErrorAction Stop
        
        return $response
    }
    catch {
        Write-Failure "HTTP Error: $_"
        return $null
    }
}

function Test-HealthCheck {
    Write-TestHeader "Health Check"
    
    try {
        $response = Invoke-RestMethod -Uri "$BaseUrl/health" -TimeoutSec 5
        if ($response.status -eq "healthy") {
            Write-Success "Flask server is healthy"
            Write-Info "MCP Server: $($response.mcp_server)"
            return $true
        }
    }
    catch {
        Write-Failure "Server not reachable at $BaseUrl"
        return $false
    }
}

function Test-MCPToolsConsolidation {
    Write-TestHeader "MCP Tools Consolidation (Multiple Tool Calls)"
    
    $sessionId = [guid]::NewGuid().ToString()
    
    # Query che dovrebbe triggerare multiple tool calls
    $message = "voglio concentrarmi sulla gara 1: chi sono i dipendenti migliori?"
    Write-Info "Query: $message"
    
    $response = Send-ChatMessage -Message $message -SessionId $sessionId
    
    if (-not $response) {
        Write-Failure "No response received"
        return $false
    }
    
    Write-Info "Response length: $($response.response.Length) chars"
    
    # Check se ci sono tool calls
    if ($response.function_calls -and $response.function_calls.Count -gt 0) {
        Write-Success "Tool calls detected: $($response.function_calls.Count) tools"
        Write-Info "Tools: $($response.function_calls -join ', ')"
        
        # Verifica che nel response text non ci siano duplicati "MCP Tools utilizzati:"
        # (questo sarebbe il vecchio comportamento con badge multipli)
        $mcpToolsCount = ([regex]::Matches($response.response, "MCP Tools utilizzati:")).Count
        
        if ($mcpToolsCount -le 1) {
            Write-Success "UI consolidation working: single MCP Tools badge expected"
            return $true
        }
        else {
            Write-Failure "Found $mcpToolsCount 'MCP Tools utilizzati:' strings (should be ≤1)"
            return $false
        }
    }
    else {
        Write-Failure "No tool calls in response"
        return $false
    }
}

function Test-CloudComputingCourses {
    Write-TestHeader "Cloud Computing Courses - Contraddizione Fix"
    
    $sessionId = [guid]::NewGuid().ToString()
    
    # Step 1: Analisi gap gara (dovrebbe mostrare corsi Azure per Cloud Computing)
    Write-Info "Step 1: Analisi skill gap TENDER-2025-001"
    $message1 = "voglio concentrarmi sulla gara 1: chi sono i dipendenti migliori?"
    $response1 = Send-ChatMessage -Message $message1 -SessionId $sessionId
    
    if (-not $response1) {
        Write-Failure "Step 1 failed: No response"
        return $false
    }
    
    Start-Sleep -Seconds 2
    
    # Step 2: Query diretta su Cloud Computing
    Write-Info "Step 2: Query esplicita corsi Cloud Computing"
    $message2 = "Hai corsi disponibili per il Cloud Computing?"
    $response2 = Send-ChatMessage -Message $message2 -SessionId $sessionId
    
    if (-not $response2) {
        Write-Failure "Step 2 failed: No response"
        return $false
    }
    
    # Analisi risposte
    $foundCloudInStep1 = $response1.response -match "(Azure|Cloud)"
    $foundCloudInStep2 = $response2.response -match "Azure"
    
    $noCoursesStep1 = $response1.response -match "Nessun corso trovato per.*Cloud Computing"
    $noCoursesStep2 = $response2.response -match "Nessun corso trovato"
    
    Write-Info "Step 1 mentions Cloud/Azure: $foundCloudInStep1"
    Write-Info "Step 2 mentions Azure: $foundCloudInStep2"
    Write-Info "Step 1 says 'no courses': $noCoursesStep1"
    Write-Info "Step 2 says 'no courses': $noCoursesStep2"
    
    # Verifica contraddizione
    if ($noCoursesStep1 -and $foundCloudInStep2) {
        Write-Failure "CONTRADDIZIONE: Step 1 dice 'no corsi Cloud', Step 2 trova corsi Azure"
        Write-Info "Response 1 snippet: $($response1.response.Substring(0, [Math]::Min(200, $response1.response.Length)))"
        Write-Info "Response 2 snippet: $($response2.response.Substring(0, [Math]::Min(200, $response2.response.Length)))"
        return $false
    }
    
    if ($foundCloudInStep1 -and $foundCloudInStep2) {
        Write-Success "COERENZA: Entrambe le risposte menzionano corsi Cloud/Azure"
        return $true
    }
    
    if (-not $foundCloudInStep1 -and -not $foundCloudInStep2) {
        Write-Info "Nessun corso Cloud trovato in entrambi i casi (coerente ma inatteso)"
        return $true
    }
    
    Write-Failure "Comportamento unclear"
    return $false
}

function Test-ContextRetention {
    Write-TestHeader "Context Retention (Multi-Turn Conversation)"
    
    $sessionId = [guid]::NewGuid().ToString()
    
    # Turn 1
    Write-Info "Turn 1: Mostra gare disponibili"
    $response1 = Send-ChatMessage -Message "mostrami le gare disponibili" -SessionId $sessionId
    if (-not $response1) { return $false }
    Start-Sleep -Seconds 2
    
    # Turn 2 - riferimento a "gara 1" senza ripeterne l'ID
    Write-Info "Turn 2: Riferimento contestuale 'gara 1'"
    $response2 = Send-ChatMessage -Message "voglio concentrarmi sulla gara 1" -SessionId $sessionId
    if (-not $response2) { return $false }
    Start-Sleep -Seconds 2
    
    # Turn 3 - pronome implicito
    Write-Info "Turn 3: Pronome implicito 'questa gara'"
    $response3 = Send-ChatMessage -Message "che corsi dovrei far fare ai dipendenti per questa gara?" -SessionId $sessionId
    if (-not $response3) { return $false }
    
    # Verifica che turn 3 abbia capito il contesto
    if ($response3.response -match "(TENDER-2025-001|gara 1|Digital Transformation|corso|Azure|skill)") {
        Write-Success "Context retention working: Turn 3 understood implicit reference"
        Write-Info "Turn 3 snippet: $($response3.response.Substring(0, [Math]::Min(150, $response3.response.Length)))"
        return $true
    }
    else {
        Write-Failure "Context lost: Turn 3 didn't understand 'questa gara'"
        return $false
    }
}

function Test-JobPositionWorkflow {
    Write-TestHeader "Job Position Workflow (List → Details)"
    
    $sessionId = [guid]::NewGuid().ToString()
    
    # Step 1: List job positions
    Write-Info "Step 1: List job positions"
    $response1 = Send-ChatMessage -Message "ho job position aperte per la gara trasformazione digitale?" -SessionId $sessionId
    if (-not $response1) { return $false }
    Start-Sleep -Seconds 2
    
    # Step 2: Details on specific position
    Write-Info "Step 2: Richiesta dettagli 1a posizione"
    $response2 = Send-ChatMessage -Message "mostrami la prima" -SessionId $sessionId
    if (-not $response2) { return $false }
    
    # Verifica tool calls progression
    $hasListTool = $response1.function_calls -contains "list_job_positions"
    $hasDetailTool = $response2.function_calls -contains "get_job_position_details"
    
    if ($hasListTool) {
        Write-Success "Step 1 used list_job_positions"
    }
    
    if ($hasDetailTool) {
        Write-Success "Step 2 used get_job_position_details"
    }
    
    # Verifica contenuto dettagli
    if ($response2.response -match "(JP-\d{4}-\d{3}|RAL|candidature|Azure|Kubernetes)") {
        Write-Success "Step 2 shows detailed job position info"
        return $true
    }
    else {
        Write-Failure "Step 2 missing expected job position details"
        return $false
    }
}

function Test-EmployeeSearchFormatting {
    Write-TestHeader "Employee Search - Vertical Formatting"
    
    $sessionId = [guid]::NewGuid().ToString()
    
    $message = "cerca dipendenti con competenza Azure"
    Write-Info "Query: $message"
    
    $response = Send-ChatMessage -Message $message -SessionId $sessionId
    
    if (-not $response) {
        Write-Failure "No response received"
        return $false
    }
    
    # Verifica formato verticale (dovrebbe avere "- Ruolo:", "- Disponibilità:", "- Competenze:")
    $hasVerticalFormat = $response.response -match "- Ruolo:" -and 
                         $response.response -match "- Competenze:"
    
    # Verifica stelle per skill level
    $hasStars = $response.response -match "⭐"
    
    if ($hasVerticalFormat) {
        Write-Success "Vertical multi-line format detected"
    }
    else {
        Write-Info "No vertical format (might be compact gara format)"
    }
    
    if ($hasStars) {
        Write-Success "Skill stars (⭐) present"
    }
    
    # Verifica tool usage
    if ($response.function_calls -contains "search_employees") {
        Write-Success "Used search_employees tool"
        return $true
    }
    else {
        Write-Info "Tool calls: $($response.function_calls -join ', ')"
        Write-Info "Expected: search_employees"
        # Se ha usato altri tool ma ha comunque formattato correttamente, OK
        if ($hasVerticalFormat -and $hasStars) {
            Write-Success "Formatting correct even without search_employees"
            return $true
        }
    }
    
    return $false
}

# ============================================================================
# MAIN TEST EXECUTION
# ============================================================================

Write-Host ""
Write-Host "$CYAN╔════════════════════════════════════════════════════════════╗$RESET"
Write-Host "$CYAN║  UI BEHAVIOR TEST SUITE - End-to-End Validation           ║$RESET"
Write-Host "$CYAN╚════════════════════════════════════════════════════════════╝$RESET"
Write-Host "$GRAY  Target: $BaseUrl$RESET"
Write-Host "$GRAY  Timeout: $TimeoutSeconds seconds$RESET"
Write-Host ""

# Health check first
if (-not (Test-HealthCheck)) {
    Write-Host "`n$RED╔════════════════════════════════════════════════════════════╗$RESET"
    Write-Host "$RED║  ABORTED: Server not reachable                            ║$RESET"
    Write-Host "$RED╚════════════════════════════════════════════════════════════╝$RESET"
    exit 1
}

# Run test suite
$results = @{
    "MCP Tools Consolidation" = Test-MCPToolsConsolidation
    "Cloud Computing Courses" = Test-CloudComputingCourses
    "Context Retention" = Test-ContextRetention
    "Job Position Workflow" = Test-JobPositionWorkflow
    "Employee Search Formatting" = Test-EmployeeSearchFormatting
}

# Summary
Write-Host "`n$CYAN╔════════════════════════════════════════════════════════════╗$RESET"
Write-Host "$CYAN║  TEST SUMMARY                                              ║$RESET"
Write-Host "$CYAN╚════════════════════════════════════════════════════════════╝$RESET"

$passed = 0
$failed = 0

foreach ($test in $results.GetEnumerator()) {
    $status = if ($test.Value) { "$GREEN✅ PASS$RESET" } else { "$RED❌ FAIL$RESET" }
    Write-Host "  $($test.Key.PadRight(40)) $status"
    if ($test.Value) { $passed++ } else { $failed++ }
}

$total = $passed + $failed
$passRate = [math]::Round(($passed / $total) * 100, 1)

Write-Host ""
Write-Host "$CYAN  Results: $passed/$total passed ($passRate%)$RESET"

if ($failed -eq 0) {
    Write-Host "`n$GREEN╔════════════════════════════════════════════════════════════╗$RESET"
    Write-Host "$GREEN║  ALL TESTS PASSED! 🎉                                     ║$RESET"
    Write-Host "$GREEN╚════════════════════════════════════════════════════════════╝$RESET"
    exit 0
}
else {
    Write-Host "`n$YELLOW╔════════════════════════════════════════════════════════════╗$RESET"
    Write-Host "$YELLOW║  SOME TESTS FAILED - Review output above                  ║$RESET"
    Write-Host "$YELLOW╚════════════════════════════════════════════════════════════╝$RESET"
    exit 1
}
