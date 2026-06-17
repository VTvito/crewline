#!/usr/bin/env pwsh
# Re-import API HR in Microcks

Write-Host "Importing APIs into Microcks..." -ForegroundColor Cyan

$microcksUrl = "http://localhost:8080"
# Resolve paths relative to this script so it works from any working directory.
$base = if ($PSScriptRoot) { $PSScriptRoot } else { (Get-Location).Path }
$files = @(
    (Join-Path $base "openapi\hr-employees.yaml"),
    (Join-Path $base "openapi\training-catalog.yaml"),
    (Join-Path $base "openapi\tender-planning.yaml"),
    (Join-Path $base "openapi\job-positions.yaml")
)

# Verifica che Microcks sia attivo
try {
    $health = Invoke-RestMethod -Uri "$microcksUrl/api/health" -Method GET -ErrorAction Stop
    Write-Host "✅ Microcks is running" -ForegroundColor Green
} catch {
    Write-Host "❌ Microcks is not running" -ForegroundColor Red
    exit 1
}

$imported = 0
foreach ($file in $files) {
    if (-not (Test-Path $file)) {
        Write-Host "⚠️  File not found: $file" -ForegroundColor Yellow
        continue
    }
    
    Write-Host "📤 Importing $file..." -ForegroundColor White
    
    try {
        # Upload the OpenAPI spec as a Microcks artifact (multipart form, field "file").
        $response = Invoke-RestMethod -Uri "$microcksUrl/api/artifact/upload" `
            -Method Post `
            -Form @{ file = Get-Item -LiteralPath $file } `
            -ErrorAction Stop

        Write-Host "✅ Imported: $response" -ForegroundColor Green
        $imported++
    } catch {
        Write-Host "❌ Failed to import $file : $_" -ForegroundColor Red
    }
}

Write-Host ""
Write-Host "✅ Import complete: $imported/$($files.Count) files" -ForegroundColor Green
