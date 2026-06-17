#!/usr/bin/env pwsh
# Test avanzato per Context Retention multi-turn (simula browser con cookie persistenti)

Write-Host "`n╔═══════════════════════════════════════════════════════════════╗" -ForegroundColor Magenta
Write-Host "║      🎯 TEST CONTEXT RETENTION - Multi-Turn Conversation     ║" -ForegroundColor Magenta
Write-Host "║         (Simula browser con session cookie persistente)     ║" -ForegroundColor Magenta
Write-Host "╚═══════════════════════════════════════════════════════════════╝" -ForegroundColor Magenta

$baseUrl = "http://localhost:5000"
$results = @()

# Crea WebSession per mantenere cookie tra richieste (simula browser)
$session = New-Object Microsoft.PowerShell.Commands.WebRequestSession

function Test-Turn {
    param(
        [int]$turnNumber,
        [string]$message,
        [string]$expectedPattern,
        [string]$description,
        [Microsoft.PowerShell.Commands.WebRequestSession]$webSession
    )
    
    Write-Host "`n━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" -ForegroundColor DarkGray
    Write-Host "🔵 TURN $turnNumber - $description" -ForegroundColor Cyan
    Write-Host "   User: `"$message`"" -ForegroundColor Gray
    
    try {
        $body = @{
            message = $message
        } | ConvertTo-Json
        
        $response = Invoke-RestMethod -Uri "$baseUrl/chat" `
            -Method Post `
            -ContentType "application/json" `
            -Body $body `
            -WebSession $webSession `
            -TimeoutSec 30
        
        $aiResponse = $response.response
        $tools = if ($response.function_calls) { 
            ($response.function_calls | ForEach-Object { $_.function }) -join ", " 
        } else { 
            "none" 
        }
        
        Write-Host "`n   🤖 AI Response:" -ForegroundColor Green
        $preview = $aiResponse.Substring(0, [Math]::Min(200, $aiResponse.Length))
        Write-Host "   $preview..." -ForegroundColor White
        Write-Host "`n   🔧 MCP Tools: $tools" -ForegroundColor Yellow
        
        # Check if response matches expected pattern
        $patternFound = $aiResponse -match $expectedPattern
        
        if ($patternFound) {
            Write-Host "`n   ✅ Context Check: PASSED - Pattern '$expectedPattern' found" -ForegroundColor Green
            return @{
                turn = $turnNumber
                status = "PASS"
                message = $message
                response = $aiResponse
                tools = $tools
            }
        } else {
            Write-Host "`n   ❌ Context Check: FAILED - Pattern '$expectedPattern' NOT found" -ForegroundColor Red
            return @{
                turn = $turnNumber
                status = "FAIL"
                message = $message
                response = $aiResponse
                tools = $tools
                expected = $expectedPattern
            }
        }
    } catch {
        Write-Host "`n   💥 ERROR: $($_.Exception.Message)" -ForegroundColor Red
        return @{
            turn = $turnNumber
            status = "ERROR"
            message = $message
            error = $_.Exception.Message
        }
    }
    
    Start-Sleep -Seconds 2
}

# Health Check
Write-Host "`n🏥 Health Check..." -ForegroundColor Cyan
try {
    $health = Invoke-RestMethod -Uri "$baseUrl/health" -TimeoutSec 5
    Write-Host "   ✅ Flask: Healthy" -ForegroundColor Green
    Write-Host "   ✅ MCP: $($health.mcp_healthy)" -ForegroundColor Green
} catch {
    Write-Host "   ❌ ERROR: Flask non risponde" -ForegroundColor Red
    Write-Host "   Assicurati che Flask sia in esecuzione: ./start-demo.ps1" -ForegroundColor Yellow
    exit 1
}

Write-Host "`n🍪 Session Cookie: Verrà creato al primo turn e mantenuto per tutti i 6 turn" -ForegroundColor Gray
Write-Host "`n🚀 Avvio test multi-turn (6 conversazioni sequenziali)..." -ForegroundColor Cyan

# ═══════════════════════════════════════════════════════════════
# TURN 1: Setup - Mostra prime 3 gare
# ═══════════════════════════════════════════════════════════════
$results += Test-Turn `
    -turnNumber 1 `
    -message "Mostrami le prime 3 gare disponibili" `
    -expectedPattern "TENDER-2025-00[123]" `
    -description "Setup context - Lista gare" `
    -webSession $session

# ═══════════════════════════════════════════════════════════════
# TURN 2: Ordinal Reference - "la seconda"
# ═══════════════════════════════════════════════════════════════
$results += Test-Turn `
    -turnNumber 2 `
    -message "Dimmi i dettagli della seconda gara" `
    -expectedPattern "TENDER-2025-002|Cybersecurity" `
    -description "Ordinal reference test" `
    -webSession $session

# ═══════════════════════════════════════════════════════════════
# TURN 3: Implicit Pronoun - "questa gara"
# ═══════════════════════════════════════════════════════════════
$results += Test-Turn `
    -turnNumber 3 `
    -message "Chi sono i migliori 2 candidati per questa gara?" `
    -expectedPattern "Security|SIEM|Penetration" `
    -description "Implicit pronoun - usa TENDER-002" `
    -webSession $session

# ═══════════════════════════════════════════════════════════════
# TURN 4: Entity Reference - "il primo candidato"
# ═══════════════════════════════════════════════════════════════
$results += Test-Turn `
    -turnNumber 4 `
    -message "Il primo candidato della lista è disponibile ora?" `
    -expectedPattern "disponibil|stato|Sì|No" `
    -description "Entity reference from Turn 3" `
    -webSession $session

# ═══════════════════════════════════════════════════════════════
# TURN 5: Cross-Context - gara + job position
# ═══════════════════════════════════════════════════════════════
$results += Test-Turn `
    -turnNumber 5 `
    -message "C'è una job position aperta collegata a questa gara?" `
    -expectedPattern "job.*position|posizione|JP-" `
    -description "Cross-context gara→job positions" `
    -webSession $session

# ═══════════════════════════════════════════════════════════════
# TURN 6: Previous Response Reference - "quella posizione"
# ═══════════════════════════════════════════════════════════════
$results += Test-Turn `
    -turnNumber 6 `
    -message "Quante candidature ha ricevuto quella posizione?" `
    -expectedPattern "candidatur|numero|\d+" `
    -description "Reference to Turn 5 response" `
    -webSession $session

# ═══════════════════════════════════════════════════════════════
# RESULTS SUMMARY
# ═══════════════════════════════════════════════════════════════
$passed = ($results | Where-Object { $_.status -eq "PASS" }).Count
$failed = ($results | Where-Object { $_.status -eq "FAIL" }).Count
$errors = ($results | Where-Object { $_.status -eq "ERROR" }).Count
$total = $results.Count

Write-Host "`n╔═══════════════════════════════════════════════════════════════╗" -ForegroundColor Cyan
Write-Host "║                    📊 FINAL RESULTS                          ║" -ForegroundColor Cyan
Write-Host "╚═══════════════════════════════════════════════════════════════╝" -ForegroundColor Cyan

Write-Host "`nTotal Tests: $total" -ForegroundColor White
Write-Host "✅ Passed: $passed" -ForegroundColor Green
Write-Host "❌ Failed: $failed" -ForegroundColor $(if ($failed -gt 0) { "Red" } else { "Gray" })
Write-Host "💥 Errors: $errors" -ForegroundColor $(if ($errors -gt 0) { "Red" } else { "Gray" })

if ($failed -gt 0 -or $errors -gt 0) {
    Write-Host "`n⚠️  FAILED TURNS:" -ForegroundColor Yellow
    $results | Where-Object { $_.status -ne "PASS" } | ForEach-Object {
        Write-Host "   Turn $($_.turn): $($_.status) - $($_.message)" -ForegroundColor Red
        if ($_.expected) {
            Write-Host "     Expected pattern: $($_.expected)" -ForegroundColor Gray
        }
        if ($_.error) {
            Write-Host "     Error: $($_.error)" -ForegroundColor Gray
        }
    }
}

# Save detailed results
$results | ConvertTo-Json -Depth 10 | Out-File "test-context-retention-results.json" -Encoding UTF8
Write-Host "`n💾 Risultati dettagliati salvati in: test-context-retention-results.json" -ForegroundColor Green

# Exit code
if ($passed -eq $total) {
    Write-Host "`n🎉 TUTTI I TEST PASSATI!" -ForegroundColor Green
    exit 0
} else {
    Write-Host "`n⚠️  Alcuni test falliti - verifica i log sopra" -ForegroundColor Yellow
    exit 1
}
