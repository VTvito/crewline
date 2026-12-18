# Helpers shared by the live smoke tests (dot-source: . "$PSScriptRoot\_common.ps1").
# They work on Windows PowerShell 5.1 and pwsh 7:
#  - the JSON body is sent as UTF-8 bytes (5.1 would otherwise re-encode non-ASCII text);
#  - a "conversation" = same crewline_client_id cookie (WebSession) + same conversation_id:
#    the history lives in SQLite on the Flask side, the cookie alone is NOT enough to continue a thread.

function New-CrewlineSession {
    <# A "browser": WebSession (crewline_client_id cookie) + current conversation_id. #>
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
    <# POST /chat (non-streaming). Reuses and updates $Session.ConversationId. #>
    param(
        [Parameter(Mandatory)] [string]$BaseUrl,
        [Parameter(Mandatory)] [string]$Message,
        [Parameter(Mandatory)] $Session,
        [string]$Lang = "en",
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
    <# POST /chat/confirm {token, confirmed, lang}: the server executes the arguments
       STORED with the pending action (anything sent by the client is ignored). #>
    param(
        [Parameter(Mandatory)] [string]$BaseUrl,
        [Parameter(Mandatory)] [string]$Token,
        [Parameter(Mandatory)] [bool]$Confirmed,
        [Parameter(Mandatory)] $Session,
        [string]$Lang = "en",
        [int]$TimeoutSec = 60
    )
    Invoke-CrewlineJson -Url "$BaseUrl/chat/confirm" -Session $Session -TimeoutSec $TimeoutSec `
        -Body @{ token = $Token; confirmed = $Confirmed; lang = $Lang }
}

function Get-HttpStatus {
    <# Runs a JSON POST and returns only the HTTP status (4xx/5xx included).
       [int]$_.Exception.Response.StatusCode works on both 5.1 and pwsh 7. #>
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
    <# Prints PASS/FAIL (ASCII only: 5.1 reads scripts without a BOM as ANSI). #>
    param([bool]$Ok, [string]$Label)
    if ($Ok) { Write-Host "  [PASS] $Label" -ForegroundColor Green }
    else { Write-Host "  [FAIL] $Label" -ForegroundColor Red }
    return $Ok
}

function Test-CrewlineHealth {
    param([Parameter(Mandatory)] [string]$BaseUrl)
    try {
        $h = Invoke-RestMethod -Uri "$BaseUrl/health" -TimeoutSec 5 -ErrorAction Stop
        Write-Host "Flask: $($h.status), tool server healthy: $($h.mcp_healthy)" -ForegroundColor Gray
        return $true
    } catch {
        Write-Host "Flask is not answering on $BaseUrl (docker compose up --build, or .\start-demo.ps1)" -ForegroundColor Red
        return $false
    }
}

function Get-ToolNames {
    <# function_calls = [{function, arguments}, ...] -> ["list_all_engagements", ...] #>
    param($Response)
    if (-not $Response -or -not $Response.function_calls) { return @() }
    return @($Response.function_calls | ForEach-Object { $_.function })
}

function Get-Preview {
    param([string]$Text, [int]$Max = 200)
    if (-not $Text) { return "" }
    return $Text.Substring(0, [Math]::Min($Max, $Text.Length))
}
