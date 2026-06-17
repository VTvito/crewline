#!/usr/bin/env pwsh
<#
Full test: Get all future gares and show candidates
#>

$baseUrl = "http://localhost:5000"

Write-Host "🧪 Full Integration Test: Future Gares + Best Employees" -ForegroundColor Cyan
Write-Host "========================================================`n" -ForegroundColor Cyan

# Query 1: Get future gares
Write-Host "📝 QUERY 1: Get all future gares with gaps" -ForegroundColor Yellow
$body = @{
    message = "Mostrami tutte le gare future con qualche gap aperto"
} | ConvertTo-Json

try {
    $response = Invoke-WebRequest -Uri "$baseUrl/chat" `
        -Method Post `
        -ContentType "application/json" `
        -Body $body `
        -Timeout 30 `
        -ErrorAction Stop
    
    $result = $response.Content | ConvertFrom-Json
    Write-Host "✅ Got $(($result.response | Select-String -Pattern "GARA-" | Measure-Object).Count) gares" -ForegroundColor Green
} catch {
    Write-Host "❌ Error: $_" -ForegroundColor Red
    exit 1
}

Start-Sleep -Seconds 2

# Query 2: Get candidates for gaps
Write-Host "`n📝 QUERY 2: Get best employees for gaps" -ForegroundColor Yellow
$body = @{
    message = "Mostrami i dipendenti migliori che potrebbero coprire la posizione ed i gap"
} | ConvertTo-Json

try {
    $response = Invoke-WebRequest -Uri "$baseUrl/chat" `
        -Method Post `
        -ContentType "application/json" `
        -Body $body `
        -Timeout 30 `
        -ErrorAction Stop
    
    $result = $response.Content | ConvertFrom-Json
    
    # Count match results
    $perfetti = ($result.response | Select-String -Pattern "MATCH PERFETTI \((\d+)\)" -AllMatches | ForEach-Object {$_.Matches.Groups[1].Value} | Measure-Object -Sum).Sum
    $parziali = ($result.response | Select-String -Pattern "MATCH PARZIALI \((\d+)\)" -AllMatches | ForEach-Object {$_.Matches.Groups[1].Value} | Measure-Object -Sum).Sum
    
    Write-Host "✅ Got response" -ForegroundColor Green
    Write-Host "   📊 Total MATCH PERFETTI: $perfetti" -ForegroundColor Cyan
    Write-Host "   📊 Total MATCH PARZIALI: $parziali" -ForegroundColor Cyan
    
    if ($parziali -gt 0) {
        Write-Host "`n🎉 SUCCESS! Ranking logic is working - showing candidates!" -ForegroundColor Green
    } else {
        Write-Host "`n⚠️  No partial matches found (might be OK if data doesn't match)" -ForegroundColor Yellow
    }
} catch {
    Write-Host "❌ Error: $_" -ForegroundColor Red
    exit 1
}

Write-Host "`n✅ Test complete!" -ForegroundColor Green
