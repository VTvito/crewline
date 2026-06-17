# Stop Demo - SkillMatch HR Skills Platform with MCP

Write-Host "🛑 Stopping HR Skills Platform Demo..." -ForegroundColor Red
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

# Stop MCP Server (port 8083)
Write-Host "2️⃣ Stopping MCP Server..." -ForegroundColor Yellow
$mcpProcesses = Get-NetTCPConnection -LocalPort 8083 -ErrorAction SilentlyContinue | Select-Object -ExpandProperty OwningProcess -Unique
if ($mcpProcesses) {
    foreach ($processId in $mcpProcesses) {
        try {
            Stop-Process -Id $processId -Force
            Write-Host "   ✅ Stopped MCP Server (PID: $processId)" -ForegroundColor Green
        } catch {
            Write-Host "   ⚠️  Could not stop PID $processId" -ForegroundColor Yellow
        }
    }
} else {
    Write-Host "   ℹ️  MCP Server not running" -ForegroundColor Gray
}
Write-Host ""

# Stop Microcks
Write-Host "3️⃣ Stopping Microcks..." -ForegroundColor Yellow
cd microcks
$microcksRunning = docker ps --filter "name=microcks" --filter "status=running" -q
if ($microcksRunning) {
    docker-compose down
    Write-Host "   ✅ Stopped Microcks" -ForegroundColor Green
} else {
    Write-Host "   ℹ️  Microcks not running" -ForegroundColor Gray
}
cd ..
Write-Host ""

Write-Host "✅ All services stopped!" -ForegroundColor Green
Write-Host ""
