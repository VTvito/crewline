# Test Suite Automatizzata per API HR Microcks
# Esegue test su tutte le 4 API e genera report

param(
    [string]$MicrocksUrl = "http://localhost:8080",
    [switch]$Verbose
)

Write-Host "🧪 Test Suite API HR - Microcks" -ForegroundColor Cyan
Write-Host "=================================" -ForegroundColor Cyan
Write-Host ""

# Contatori
$totalTests = 0
$passedTests = 0
$failedTests = 0

# Funzione helper per test
function Test-ApiEndpoint {
    param(
        [string]$Name,
        [string]$Url,
        [string]$Method = "GET",
        [string]$Body = $null,
        [string]$Scenario = "success",
        [int]$ExpectedStatus = 200
    )
    
    $script:totalTests++
    
    try {
        $headers = @{
            "X-Scenario" = $Scenario
            "Content-Type" = "application/json"
        }
        
        $params = @{
            Uri = $Url
            Method = $Method
            Headers = $headers
            ErrorAction = "Stop"
        }
        
        if ($Body) {
            $params.Body = $Body
        }
        
        $response = Invoke-WebRequest @params
        
        if ($response.StatusCode -eq $ExpectedStatus) {
            Write-Host "✅ PASS: $Name" -ForegroundColor Green
            if ($Verbose) {
                Write-Host "   Status: $($response.StatusCode)" -ForegroundColor Gray
                Write-Host "   Response: $($response.Content.Substring(0, [Math]::Min(100, $response.Content.Length)))..." -ForegroundColor Gray
            }
            $script:passedTests++
            return $true
        } else {
            Write-Host "❌ FAIL: $Name (Expected $ExpectedStatus, got $($response.StatusCode))" -ForegroundColor Red
            $script:failedTests++
            return $false
        }
    } catch {
        Write-Host "❌ FAIL: $Name (Error: $($_.Exception.Message))" -ForegroundColor Red
        $script:failedTests++
        return $false
    }
}

Write-Host "📍 Testing Training Catalog API..." -ForegroundColor Yellow
Write-Host ""

$baseUrl = "$MicrocksUrl/rest/Training+Catalog+API/1.0.0"

Test-ApiEndpoint `
    -Name "Lista corsi - success" `
    -Url "$baseUrl/corsi" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Lista corsi con filtri" `
    -Url "$baseUrl/corsi?competenza_richiesta=Azure&durata_max_settimane=4" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Lista corsi - empty" `
    -Url "$baseUrl/corsi?competenza_richiesta=COBOL" `
    -Scenario "empty"

Test-ApiEndpoint `
    -Name "Dettaglio corso - success" `
    -Url "$baseUrl/corsi/CORSO-AZ-001" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Dettaglio corso - notfound" `
    -Url "$baseUrl/corsi/CORSO-999" `
    -Scenario "notfound" `
    -ExpectedStatus 404

$iscrizioneBody = @{
    ids_dipendenti = @("EMP-00123", "EMP-00456")
    note = "Iscrizione test automatico"
} | ConvertTo-Json

Test-ApiEndpoint `
    -Name "Iscrizione multipla - success" `
    -Url "$baseUrl/corsi/CORSO-AZ-001/iscrizioni" `
    -Method "POST" `
    -Body $iscrizioneBody `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Raccomandazioni corsi" `
    -Url "$baseUrl/corsi/raccomandazioni?competenza_mancante=Kubernetes" `
    -Scenario "success"

Write-Host ""
Write-Host "📍 Testing API HR Employees Dipendenti..." -ForegroundColor Yellow
Write-Host ""

# Test 2: API HR Employees Dipendenti
Write-Host "📍 Testing API HR Employees Dipendenti..." -ForegroundColor Yellow
Write-Host ""

$baseUrl = "$MicrocksUrl/rest/HR+Employees+API/1.0.0"

Test-ApiEndpoint `
    -Name "Lista dipendenti - success" `
    -Url "$baseUrl/dipendenti?disponibile=true" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Ricerca multi-filtro dipendenti" `
    -Url "$baseUrl/dipendenti?competenze=Azure,Kubernetes&anni_esperienza_min=3" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Lista dipendenti - empty" `
    -Url "$baseUrl/dipendenti?competenze=COBOL&anni_esperienza_min=20" `
    -Scenario "empty"

Test-ApiEndpoint `
    -Name "Dettaglio dipendente - success" `
    -Url "$baseUrl/dipendenti/EMP-00123" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Dettaglio dipendente - notfound" `
    -Url "$baseUrl/dipendenti/EMP-99999" `
    -Scenario "notfound" `
    -ExpectedStatus 404

$competenzeBody = @{
    competenze = @(
        @{
            nome = "Azure"
            livello = "avanzato"
            anni_esperienza = 5
            certificazioni = @("AZ-104", "AZ-305")
        }
    )
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint `
    -Name "Aggiornamento competenze - success" `
    -Url "$baseUrl/dipendenti/EMP-00123/competenze" `
    -Method "PUT" `
    -Body $competenzeBody `
    -Scenario "success"

Write-Host ""
Write-Host "📍 Testing Job Positions API..." -ForegroundColor Yellow
Write-Host ""

$baseUrl = "$MicrocksUrl/rest/Job+Positions+API/1.0.0"

Test-ApiEndpoint `
    -Name "Lista job positions - success" `
    -Url "$baseUrl/job-positions" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Lista job positions con filtri" `
    -Url "$baseUrl/job-positions?urgente=true&sede=Roma" `
    -Scenario "success"

$jobBody = @{
    titolo = "Cloud Architect Test"
    descrizione = "Posizione test automatico"
    required_skills = @(
        @{
            nome = "Azure"
            livello_minimo = "avanzato"
            anni_esperienza_richiesti = 5
        }
    )
    sede = "Roma"
    ral_min = 45000
    ral_max = 65000
    tipo_contratto = "indeterminato"
    anni_esperienza_min = 5
    urgente = $true
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint `
    -Name "Creazione job position - success" `
    -Url "$baseUrl/job-positions" `
    -Method "POST" `
    -Body $jobBody `
    -Scenario "success" `
    -ExpectedStatus 201

Test-ApiEndpoint `
    -Name "Dettaglio job position - success" `
    -Url "$baseUrl/job-positions/JP-2024-001" `
    -Scenario "success"

$candidaturaBody = @{
    nome = "Laura"
    cognome = "Bianchi"
    email = "laura.bianchi@test.com"
    telefono = "+39 333 9876543"
    competenze = @(
        @{
            nome = "Azure"
            livello = "avanzato"
            anni_esperienza = 6
            certificazioni = @("AZ-104", "AZ-305")
        }
    )
    anni_esperienza_totali = 8
    cv_url = "https://example.com/cv/test.pdf"
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint `
    -Name "Aggiunta candidatura - success" `
    -Url "$baseUrl/job-positions/JP-2024-001/candidature" `
    -Method "POST" `
    -Body $candidaturaBody `
    -Scenario "success" `
    -ExpectedStatus 201

Write-Host ""
Write-Host "📍 Testing Tender Planning API..." -ForegroundColor Yellow
Write-Host ""

$baseUrl = "$MicrocksUrl/rest/Tender+Planning+API/1.0.0"

Test-ApiEndpoint `
    -Name "Lista gare - success" `
    -Url "$baseUrl/gare" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Lista gare con filtri" `
    -Url "$baseUrl/gare?stato=aperta&priorita=alta" `
    -Scenario "success"

$garaBody = @{
    titolo = "Migrazione Cloud Test"
    descrizione = "Test automatico gara"
    cliente = "Cliente Test"
    data_prevista = "2025-12-01"
    durata_mesi = 12
    budget_stimato = 500000
    priorita = "alta"
    stato = "in_pianificazione"
    requisiti = @(
        @{
            competenza = "Azure"
            livello_richiesto = "avanzato"
            numero_risorse = 3
            certificazioni_richieste = @("AZ-104")
        }
    )
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint `
    -Name "Creazione gara - success" `
    -Url "$baseUrl/gare" `
    -Method "POST" `
    -Body $garaBody `
    -Scenario "success" `
    -ExpectedStatus 201

Test-ApiEndpoint `
    -Name "Dettaglio gara - success" `
    -Url "$baseUrl/gare/TENDER-2024-001" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Analisi gap competenze - success" `
    -Url "$baseUrl/gare/TENDER-2024-001/gap" `
    -Scenario "success"

Test-ApiEndpoint `
    -Name "Analisi gap - critical" `
    -Url "$baseUrl/gare/TENDER-2024-001/gap" `
    -Scenario "gap_critical"

# Report finale
Write-Host ""
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "📊 REPORT FINALE" -ForegroundColor Cyan
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "Total Tests: $totalTests" -ForegroundColor White
Write-Host "Passed:      $passedTests" -ForegroundColor Green
Write-Host "Failed:      $failedTests" -ForegroundColor Red
Write-Host ""

if ($failedTests -eq 0) {
    Write-Host "✅ Tutti i test sono passati!" -ForegroundColor Green
    Write-Host "🎉 Le API sono pronte per l'uso!" -ForegroundColor Green
    exit 0
} else {
    Write-Host "⚠️  Alcuni test sono falliti" -ForegroundColor Yellow
    Write-Host "Verifica la configurazione di Microcks e le API importate" -ForegroundColor Yellow
    exit 1
}
