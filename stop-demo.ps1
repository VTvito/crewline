# Stop Demo - Crewline (Agentic Staffing Copilot): Flask agent, Go tool server, staffing-api

Write-Host "🛑 Stopping Crewline demo..." -ForegroundColor Red
Write-Host "======================================" -ForegroundColor Red
Write-Host ""

# Stop Flask (port 5000)
Write-Host "1️⃣ Stopping Flask Agent..." -ForegroundColor Yellow
$flaskProcesses = Get-NetTCPConnection -LocalPort 5000 -ErrorAction SilentlyContinue | Select-Object -ExpandProperty OwningProcess -Unique
if ($flaskProcesses) {
    foreach ($processId in $flaskProcesses) {
        try {
            Stop-Process -Id $processId -Force
            Write-Host "   ✅ Stopped Flask (PID: $processId)" -ForegroundColor Green
        } catch {
            Write-Host "   ⚠️  Could not stop PID $processId" -ForegroundColor Yellow
        }
    }
} else {
    Write-Host "   ℹ️  Flask not running" -ForegroundColor Gray
}
Write-Host ""

# Stop tool server (port 8083)
Write-Host "2️⃣ Stopping tool server..." -ForegroundColor Yellow
$mcpProcesses = Get-NetTCPConnection -LocalPort 8083 -ErrorAction SilentlyContinue | Select-Object -ExpandProperty OwningProcess -Unique
if ($mcpProcesses) {
    foreach ($processId in $mcpProcesses) {
        try {
            Stop-Process -Id $processId -Force
            Write-Host "   ✅ Stopped tool server (PID: $processId)" -ForegroundColor Green
        } catch {
            Write-Host "   ⚠️  Could not stop PID $processId" -ForegroundColor Yellow
        }
    }
} else {
    Write-Host "   ℹ️  tool server not running" -ForegroundColor Gray
}
Write-Host ""

# Stop staffing-api (port 8080)
Write-Host "3️⃣ Stopping staffing-api..." -ForegroundColor Yellow
$staffingProcesses = Get-NetTCPConnection -LocalPort 8080 -ErrorAction SilentlyContinue | Select-Object -ExpandProperty OwningProcess -Unique
if ($staffingProcesses) {
    foreach ($processId in $staffingProcesses) {
        try {
            Stop-Process -Id $processId -Force
            Write-Host "   ✅ Stopped staffing-api (PID: $processId)" -ForegroundColor Green
        } catch {
            Write-Host "   ⚠️  Could not stop PID $processId" -ForegroundColor Yellow
        }
    }
} else {
    Write-Host "   ℹ️  staffing-api not running" -ForegroundColor Gray
}
Write-Host ""

Write-Host "✅ All services stopped!" -ForegroundColor Green
Write-Host ""
