# Start Demo - Crewline (Agentic Staffing Copilot): staffing-api + Go tool server + Flask agent
# Runs the three services as local processes (no Docker needed; for Docker use
# `docker compose up --build` from the repo root).

Write-Host "🚀 Starting Crewline demo..." -ForegroundColor Cyan
Write-Host "=====================================" -ForegroundColor Cyan
Write-Host ""

# Check prerequisites
Write-Host "📋 Checking prerequisites..." -ForegroundColor Yellow

# Check Python
try {
    python --version | Out-Null
    Write-Host "✅ Python installed" -ForegroundColor Green
} catch {
    Write-Host "❌ Python not found. Please install Python 3.10+." -ForegroundColor Red
    exit 1
}

# Check uv (optional but recommended)
$uvAvailable = $false
try {
    uv --version | Out-Null
    $uvAvailable = $true
    Write-Host "✅ uv installed (fast package manager)" -ForegroundColor Green
} catch {
    Write-Host "⚠️  uv not found (optional - using pip instead)" -ForegroundColor Yellow
    Write-Host "   Tip: Install uv for 10x faster setup: https://docs.astral.sh/uv/" -ForegroundColor Gray
}

# Shared secrets. The tool server refuses to start without MCP_SHARED_TOKEN (an
# unauthenticated :8083 would let anything run a write tool without the
# confirmation gate), and staffing-api rejects writes that do not carry STAFFING_API_TOKEN.
# Values are taken from flask-agent/.env when present so the Flask agent, the
# tool server and staffing-api always agree; otherwise the compose default is used.
function Get-EnvValue([string]$File, [string]$Key, [string]$Fallback) {
    if (Test-Path $File) {
        $line = Select-String -Path $File -Pattern "^\s*$Key\s*=\s*(.+)$" -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($line) { return $line.Matches[0].Groups[1].Value.Trim().Trim('"').Trim("'") }
    }
    return $Fallback
}
$envFile = Join-Path $PWD 'flask-agent\.env'
$mcpToken = Get-EnvValue $envFile 'MCP_SHARED_TOKEN' 'crewline-dev-token'
$staffingToken = Get-EnvValue $envFile 'STAFFING_API_TOKEN' 'crewline-dev-token'
$env:MCP_SHARED_TOKEN = $mcpToken
$env:STAFFING_API_TOKEN = $staffingToken
$tokenPrelude = "`$env:MCP_SHARED_TOKEN='$mcpToken'; `$env:STAFFING_API_TOKEN='$staffingToken'; "
Write-Host "🔒 Shared tokens set for all three services" -ForegroundColor Green

# Check Go (on PATH, or in the default Windows install folder)
$goCmd = Get-Command go -ErrorAction SilentlyContinue
if (-not $goCmd -and (Test-Path "C:\Program Files\Go\bin\go.exe")) {
    $env:Path = "C:\Program Files\Go\bin;$env:Path"
    $goCmd = Get-Command go -ErrorAction SilentlyContinue
}
if ($goCmd) {
    $goVersion = (& go version) -replace '^go version ', ''
    Write-Host "✅ Go installed ($goVersion)" -ForegroundColor Green
} else {
    Write-Host "❌ Go not found. Please install Go 1.25+ (https://go.dev/dl/)." -ForegroundColor Red
    exit 1
}

Write-Host ""

# Step 1: Start staffing-api (stateful staffing REST API backed by SQLite)
Write-Host "1️⃣ Starting staffing-api (staffing REST API + SQLite)..." -ForegroundColor Yellow
Write-Host "   Port: :8080" -ForegroundColor Gray

try {
    $null = Invoke-RestMethod -Uri "http://localhost:8080/health" -Method Get -TimeoutSec 2 -ErrorAction SilentlyContinue
    Write-Host "   ⚠️  staffing-api already running" -ForegroundColor Yellow
} catch {
    Write-Host "   Starting staffing-api in background..." -ForegroundColor Gray
    $staffingProcess = Start-Process powershell -ArgumentList "-NoExit", "-Command", "$tokenPrelude cd '$PWD\staffing-api'; go run ." -PassThru -WindowStyle Normal
    Start-Sleep -Seconds 3

    $maxAttempts = 12
    $attempt = 0
    $healthy = $false
    Write-Host "   Waiting for staffing-api to be healthy..." -ForegroundColor Gray
    while ($attempt -lt $maxAttempts -and -not $healthy) {
        try {
            $null = Invoke-RestMethod -Uri "http://localhost:8080/health" -Method Get -TimeoutSec 2 -ErrorAction SilentlyContinue
            $healthy = $true
            Write-Host "   ✅ staffing-api is healthy (seeded from the OpenAPI examples)" -ForegroundColor Green
        } catch {
            $attempt++
            Write-Host "   ⏳ Attempt $attempt/$maxAttempts..." -ForegroundColor Gray
            Start-Sleep -Seconds 2
        }
    }

    if (-not $healthy) {
        Write-Host "   ❌ staffing-api failed to start" -ForegroundColor Red
        exit 1
    }
}
Write-Host ""

# Step 2: Start tool server
Write-Host "2️⃣ Starting tool server (Go)..." -ForegroundColor Yellow
Write-Host "   Port: :8083" -ForegroundColor Gray

# Check if already running
try {
    $mcpHealth = Invoke-RestMethod -Uri "http://localhost:8083/health" -Method Get -TimeoutSec 2 -ErrorAction SilentlyContinue
    Write-Host "   ⚠️  tool server already running" -ForegroundColor Yellow
    Write-Host "   Session ID: $($mcpHealth.server)" -ForegroundColor Gray
} catch {
    Write-Host "   Starting tool server in background..." -ForegroundColor Gray
    
    # Start in new PowerShell window
    $mcpProcess = Start-Process powershell -ArgumentList "-NoExit", "-Command", "$tokenPrelude cd '$PWD\mcp-server'; go run . serve" -PassThru -WindowStyle Normal
    
    if (-not $mcpProcess) {
        Write-Host "   ❌ Failed to start tool server process" -ForegroundColor Red
        exit 1
    }
    
    Write-Host "   Started process PID: $($mcpProcess.Id)" -ForegroundColor Gray
    Start-Sleep -Seconds 3
    
    # Verify tool server is running
    $maxAttempts = 10
    $attempt = 0
    $healthy = $false
    
    while ($attempt -lt $maxAttempts -and -not $healthy) {
        try {
            $mcpHealth = Invoke-RestMethod -Uri "http://localhost:8083/health" -Method Get -TimeoutSec 2 -ErrorAction SilentlyContinue
            $healthy = $true
            Write-Host "   ✅ tool server is healthy" -ForegroundColor Green
            Write-Host "   Tools: $($mcpHealth.tools_count)" -ForegroundColor Gray
        } catch {
            $attempt++
            Write-Host "   ⏳ Attempt $attempt/$maxAttempts..." -ForegroundColor Gray
            Start-Sleep -Seconds 2
        }
    }
    
    if (-not $healthy) {
        Write-Host "   ❌ tool server failed to start" -ForegroundColor Red
        exit 1
    }
    
    # Verify tools are loaded
    Write-Host "   Verifying MCP tools..." -ForegroundColor Gray
    try {
        $tools = Invoke-RestMethod -Uri "http://localhost:8083/list_tools" -Method Get -TimeoutSec 3 -ErrorAction SilentlyContinue
        $toolCount = $tools.tools.Count
        
        if ($toolCount -lt 15) {
            Write-Host "   ⚠️  Only $toolCount tools loaded (expected 15)" -ForegroundColor Yellow
        } else {
            Write-Host "   ✅ All $toolCount tools loaded" -ForegroundColor Green
        }
    } catch {
        Write-Host "   ❌ tool server tools not available" -ForegroundColor Red
        Write-Host "   Check tool server window for errors" -ForegroundColor Yellow
        exit 1
    }
}
Write-Host ""

# Step 3: Start Flask Agent
Write-Host "3️⃣ Starting Flask Agent (Python)..." -ForegroundColor Yellow
Write-Host "   Port: :5000" -ForegroundColor Gray

# Check if .env exists
if (-not (Test-Path "flask-agent\.env")) {
    Write-Host "   ⚠️  .env file not found!" -ForegroundColor Red
    Write-Host "   Please create flask-agent\.env with:" -ForegroundColor Yellow
    Write-Host "   OPENAI_API_KEY=... or OPENROUTER_API_KEY=... (see flask-agent/.env.example)" -ForegroundColor Yellow
    exit 1
}

# Check if already running
try {
    # Try root endpoint first, then mcp/status
    $null = Invoke-RestMethod -Uri "http://localhost:5000/" -Method Get -TimeoutSec 2 -ErrorAction SilentlyContinue
    $flaskHealth = Invoke-RestMethod -Uri "http://localhost:5000/mcp/status" -Method Get -TimeoutSec 2 -ErrorAction SilentlyContinue
    Write-Host "   ⚠️  Flask already running" -ForegroundColor Yellow
    Write-Host "   Tools available: $($flaskHealth.tools_count)" -ForegroundColor Gray
} catch {
    Write-Host "   Starting Flask in background..." -ForegroundColor Gray
    
    # Check for either .venv (uv) or venv (standard Python)
    $venvPath = if (Test-Path "$PWD\flask-agent\.venv") {
        "$PWD\flask-agent\.venv"
    } elseif (Test-Path "$PWD\flask-agent\venv") {
        "$PWD\flask-agent\venv"
    } else {
        $null
    }
    
    if (-not $venvPath) {
        Write-Host "   ⚠️  Virtual environment not found. Creating..." -ForegroundColor Yellow
        
        if ($uvAvailable) {
            Write-Host "   Using uv (fast) ⚡" -ForegroundColor Cyan
            cd flask-agent
            uv venv
            uv pip install -r requirements.txt
            cd ..
            $venvPath = "$PWD\flask-agent\.venv"
        } else {
            Write-Host "   Using pip (standard)" -ForegroundColor Gray
            cd flask-agent
            python -m venv venv
            .\venv\Scripts\Activate.ps1
            pip install -r requirements.txt
            cd ..
            $venvPath = "$PWD\flask-agent\venv"
        }
        
        Write-Host "   ✅ Dependencies installed" -ForegroundColor Green
    }
    
    # Determine activation script path based on venv location (.venv vs venv)
    $activateScript = if ($venvPath -like "*\.venv") {
        ".\.venv\Scripts\Activate.ps1"
    } else {
        ".\venv\Scripts\Activate.ps1"
    }
    
    # Start in new PowerShell window with correct venv path
    $flaskProcess = Start-Process powershell -ArgumentList "-NoExit", "-Command", "$tokenPrelude cd '$PWD\flask-agent'; $activateScript; python app.py" -PassThru -WindowStyle Normal
    
    if (-not $flaskProcess) {
        Write-Host "   ❌ Failed to start Flask process" -ForegroundColor Red
        exit 1
    }
    
    Write-Host "   Started process PID: $($flaskProcess.Id)" -ForegroundColor Gray
    Write-Host "   ⚠️  Flask is starting (may take 20-30 seconds to initialize)" -ForegroundColor Yellow
    Write-Host "   Check the Flask window for startup logs" -ForegroundColor Gray
}
Write-Host ""

# Final status
Write-Host "✅ All services are running!" -ForegroundColor Green
Write-Host ""
Write-Host "📊 Service Status:" -ForegroundColor Cyan
Write-Host "   🗄️  staffing-api: http://localhost:8080" -ForegroundColor White
Write-Host "   🔧 tool server:  http://localhost:8083" -ForegroundColor White
Write-Host "   🌐 Flask Agent: http://localhost:5000" -ForegroundColor White
Write-Host ""
Write-Host "🎬 Crewline demo is ready!" -ForegroundColor Green
Write-Host "   Open your browser: http://localhost:5000" -ForegroundColor Yellow
Write-Host ""
Write-Host "💡 Demo Scenarios:" -ForegroundColor Cyan
Write-Host "   1. 'Plan Project Apollo: Senior Developer with AWS and Kubernetes'" -ForegroundColor Gray
Write-Host "   2. 'Find available consultants with Azure skills'" -ForegroundColor Gray
Write-Host "   3. 'Analyze engagement ENG-2026-001 and suggest courses'" -ForegroundColor Gray
Write-Host "   4. 'Which courses do you recommend for Kubernetes?'" -ForegroundColor Gray
Write-Host ""
Write-Host "🛑 To stop all services, run: .\stop-demo.ps1" -ForegroundColor Yellow
Write-Host ""
Write-Host "Press any key to open browser..." -ForegroundColor Cyan
$null = $Host.UI.RawUI.ReadKey("NoEcho,IncludeKeyDown")
Write-Host ""

# Open browser
Start-Process "http://localhost:5000"
