# Helper condivisi dagli smoke test live (dot-source: . "$PSScriptRoot\_common.ps1").
# Compatibili con Windows PowerShell 5.1 e pwsh 7:
#  - il body JSON viene inviato come byte UTF-8 (5.1 altrimenti ricodifica gli accenti);
#  - una "conversazione" = stesso cookie hr_client_id (WebSession) + stesso conversation_id:
#    la history vive in SQLite lato Flask, il cookie da solo NON basta a continuare un thread.

function New-CrewlineSession {
    <# Un "browser": WebSession (cookie hr_client_id) + conversation_id corrente. #>
    [pscustomobject]@{
        Web            = New-Object Microsoft.PowerShell.Commands.WebRequestSession
        ConversationId = $null
    }
}

function Invoke-CrewlineJson {
    param(
        [Parameter(Mandatory)] [string]$Url,
        [Parameter(Mandatory)] [hashtable]$Body,
        [Parameter(Mandatory)] $Session,
        [int]$TimeoutSec = 60
    )
    $json = $Body | ConvertTo-Json -Depth 10 -Compress
    $bytes = [System.Text.Encoding]::UTF8.GetBytes($json)
    Invoke-RestMethod -Uri $Url -Method Post -Body $bytes `
        -ContentType "application/json; charset=utf-8" `
        -WebSession $Session.Web -TimeoutSec $TimeoutSec -ErrorAction Stop
}

function Send-CrewlineChat {
    <# POST /chat (non-streaming). Riusa e aggiorna $Session.ConversationId. #>
    param(
        [Parameter(Mandatory)] [string]$BaseUrl,
        [Parameter(Mandatory)] [string]$Message,
        [Parameter(Mandatory)] $Session,
        [string]$Lang = "it",
        [string]$Model,
        [int]$TimeoutSec = 60
    )
    $body = @{ message = $Message; lang = $Lang }
    if ($Session.ConversationId) { $body.conversation_id = $Session.ConversationId }
    if ($Model) { $body.model = $Model }
    $r = Invoke-CrewlineJson -Url "$BaseUrl/chat" -Body $body -Session $Session -TimeoutSec $TimeoutSec
    if ($r.conversation_id) { $Session.ConversationId = $r.conversation_id }
    return $r
}

function Send-CrewlineConfirm {
    <# POST /chat/confirm {token, confirmed, lang}: il server esegue gli argomenti
       SALVATI con la pending action (quelli inviati dal client sono ignorati). #>
    param(
        [Parameter(Mandatory)] [string]$BaseUrl,
        [Parameter(Mandatory)] [string]$Token,
        [Parameter(Mandatory)] [bool]$Confirmed,
        [Parameter(Mandatory)] $Session,
        [string]$Lang = "it",
        [int]$TimeoutSec = 60
    )
    Invoke-CrewlineJson -Url "$BaseUrl/chat/confirm" -Session $Session -TimeoutSec $TimeoutSec `
        -Body @{ token = $Token; confirmed = $Confirmed; lang = $Lang }
}

function Get-HttpStatus {
    <# Esegue una POST JSON e restituisce solo lo status HTTP (anche 4xx/5xx).
       [int]$_.Exception.Response.StatusCode funziona sia in 5.1 sia in pwsh 7. #>
    param(
        [Parameter(Mandatory)] [string]$Url,
        [Parameter(Mandatory)] [hashtable]$Body,
        [Parameter(Mandatory)] $Session
    )
    try {
        $null = Invoke-CrewlineJson -Url $Url -Body $Body -Session $Session -TimeoutSec 30
        return 200
    } catch {
        if ($_.Exception.Response) { return [int]$_.Exception.Response.StatusCode }
        throw
    }
}

function Write-Check {
    <# Stampa PASS/FAIL (solo ASCII: 5.1 legge gli script senza BOM come ANSI). #>
    param([bool]$Ok, [string]$Label)
    if ($Ok) { Write-Host "  [PASS] $Label" -ForegroundColor Green }
    else { Write-Host "  [FAIL] $Label" -ForegroundColor Red }
    return $Ok
}

function Test-CrewlineHealth {
    param([Parameter(Mandatory)] [string]$BaseUrl)
    try {
        $h = Invoke-RestMethod -Uri "$BaseUrl/health" -TimeoutSec 5 -ErrorAction Stop
        Write-Host "Flask: $($h.status), MCP healthy: $($h.mcp_healthy)" -ForegroundColor Gray
        return $true
    } catch {
        Write-Host "Flask non risponde su $BaseUrl (docker compose up --build, oppure .\start-demo.ps1)" -ForegroundColor Red
        return $false
    }
}

function Get-ToolNames {
    <# function_calls = [{function, arguments}, ...] -> ["list_tenders", ...] #>
    param($Response)
    if (-not $Response -or -not $Response.function_calls) { return @() }
    return @($Response.function_calls | ForEach-Object { $_.function })
}

function Get-Preview {
    param([string]$Text, [int]$Max = 200)
    if (-not $Text) { return "" }
    return $Text.Substring(0, [Math]::Min($Max, $Text.Length))
}
