# Test suite per le API HR esposte da hr-api (Go + SQLite).
# Richiede hr-api in ascolto (default http://localhost:8080). Esegue chiamate reali:
# le POST/PUT scrivono nel DB (HR_DB_PATH); usare un DB usa-e-getta per i test.

param(
    [string]$HrApiUrl = "http://localhost:8080",
    [switch]$Verbose
)

Write-Host "Test Suite API HR - hr-api" -ForegroundColor Cyan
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
        [int]$ExpectedStatus = 200
    )

    $script:totalTests++

    try {
        $params = @{
            Uri         = $Url
            Method      = $Method
            Headers     = @{ "Content-Type" = "application/json" }
            ErrorAction = "Stop"
        }

        if ($Body) {
            $params.Body = $Body
        }

        $response = Invoke-WebRequest @params
        $status = $response.StatusCode
        $content = $response.Content
    } catch [System.Net.WebException] {
        # Windows PowerShell 5.1 lancia su 4xx/5xx: recuperiamo comunque lo status.
        if ($_.Exception.Response) {
            $status = [int]$_.Exception.Response.StatusCode
            $content = ""
        } else {
            Write-Host "FAIL: $Name (Error: $($_.Exception.Message))" -ForegroundColor Red
            $script:failedTests++
            return $false
        }
    } catch {
        Write-Host "FAIL: $Name (Error: $($_.Exception.Message))" -ForegroundColor Red
        $script:failedTests++
        return $false
    }

    if ($status -eq $ExpectedStatus) {
        Write-Host "PASS: $Name" -ForegroundColor Green
        if ($Verbose -and $content) {
            Write-Host "   Status: $status" -ForegroundColor Gray
            Write-Host "   Response: $($content.Substring(0, [Math]::Min(100, $content.Length)))..." -ForegroundColor Gray
        }
        $script:passedTests++
        return $true
    }

    Write-Host "FAIL: $Name (Expected $ExpectedStatus, got $status)" -ForegroundColor Red
    $script:failedTests++
    return $false
}

$baseUrl = "$HrApiUrl/api"

# ----------------------------------------------------------------------------
Write-Host "Testing Training Catalog API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "Lista corsi" -Url "$baseUrl/corsi"

Test-ApiEndpoint -Name "Lista corsi con filtri" `
    -Url "$baseUrl/corsi?competenza_mancante=Azure&durata_max_settimane=4"

Test-ApiEndpoint -Name "Lista corsi - nessun risultato (200, lista vuota)" `
    -Url "$baseUrl/corsi?competenza_mancante=COBOL"

Test-ApiEndpoint -Name "Dettaglio corso" -Url "$baseUrl/corsi/CORSO-AZ-101"

Test-ApiEndpoint -Name "Dettaglio corso - non trovato" `
    -Url "$baseUrl/corsi/CORSO-999" -ExpectedStatus 404

$iscrizioneBody = @{
    id_dipendenti = @("EMP-12345", "EMP-34567")
    sessione      = "2026-11-15"
    approvato_da  = "hr.team"
    motivazione   = "Iscrizione test automatico"
} | ConvertTo-Json

Test-ApiEndpoint -Name "Iscrizione multipla" `
    -Url "$baseUrl/corsi/CORSO-AZ-101/iscrizioni" -Method "POST" -Body $iscrizioneBody

Test-ApiEndpoint -Name "Raccomandazioni corsi" `
    -Url "$baseUrl/corsi/raccomandazioni?competenza_mancante=Kubernetes"

# ----------------------------------------------------------------------------
Write-Host ""
Write-Host "Testing HR Employees API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "Lista dipendenti disponibili" -Url "$baseUrl/dipendenti?disponibile=true"

Test-ApiEndpoint -Name "Ricerca multi-filtro dipendenti" `
    -Url "$baseUrl/dipendenti?competenze=Azure,Kubernetes&anni_esperienza_min=3"

Test-ApiEndpoint -Name "Ricerca dipendenti - nessun risultato (200, lista vuota)" `
    -Url "$baseUrl/dipendenti?competenze=COBOL&anni_esperienza_min=20"

Test-ApiEndpoint -Name "Dettaglio dipendente" -Url "$baseUrl/dipendenti/EMP-12345"

Test-ApiEndpoint -Name "Dettaglio dipendente - non trovato" `
    -Url "$baseUrl/dipendenti/EMP-99999" -ExpectedStatus 404

$competenzeBody = @{
    competenze = @(
        @{
            nome                      = "Java"
            livello                   = "esperto"
            anni_esperienza_specifica = 8
            ultimo_utilizzo           = "2026-09"
        },
        @{
            nome                      = "Azure"
            livello                   = "intermedio"
            anni_esperienza_specifica = 3
            ultimo_utilizzo           = "2026-08"
        }
    )
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint -Name "Aggiornamento competenze" `
    -Url "$baseUrl/dipendenti/EMP-12345/competenze" -Method "PUT" -Body $competenzeBody

$disponibilitaBody = @{
    disponibile        = $true
    data_disponibilita = "2026-10-01"
    motivo             = "Test automatico"
    progetto_corrente  = $null
} | ConvertTo-Json

Test-ApiEndpoint -Name "Aggiornamento disponibilita" `
    -Url "$baseUrl/dipendenti/EMP-12345/disponibilita" -Method "PUT" -Body $disponibilitaBody

# ----------------------------------------------------------------------------
Write-Host ""
Write-Host "Testing Job Positions API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "Lista job positions" -Url "$baseUrl/job-positions"

Test-ApiEndpoint -Name "Lista job positions con filtri" `
    -Url "$baseUrl/job-positions?urgenza=alta&stato=aperta"

$jobBody = @{
    ruolo                    = "Cloud Architect Test"
    descrizione              = "Posizione test automatico"
    required_skills          = @(
        @{
            nome        = "Azure"
            livello     = "esperto"
            obbligatoria = $true
        }
    )
    certificazioni_richieste = @("AZ-305")
    sede                     = "Roma"
    remote                   = "ibrido"
    ral_min                  = 45000
    ral_max                  = 65000
    contratto                = "tempo_indeterminato"
    anni_esperienza_min      = 5
    urgenza                  = "alta"
    tender_reference         = "TENDER-2026-001"
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint -Name "Creazione job position" `
    -Url "$baseUrl/job-positions" -Method "POST" -Body $jobBody -ExpectedStatus 201

Test-ApiEndpoint -Name "Dettaglio job position" -Url "$baseUrl/job-positions/JP-2026-001"

Test-ApiEndpoint -Name "Dettaglio job position - non trovata" `
    -Url "$baseUrl/job-positions/JP-9999-999" -ExpectedStatus 404

Test-ApiEndpoint -Name "Lista candidature" -Url "$baseUrl/job-positions/JP-2026-001/candidature"

$candidaturaBody = @{
    nome            = "Laura"
    cognome         = "Bianchi"
    email           = "laura.bianchi@example.com"
    telefono        = "+39 333 9876543"
    anni_esperienza = 8
    competenze      = @("Azure", "Kubernetes", "Terraform")
    certificazioni  = @("AZ-104", "AZ-305")
    cv_url          = "https://storage.example.com/cv/laura_bianchi.pdf"
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint -Name "Aggiunta candidatura" `
    -Url "$baseUrl/job-positions/JP-2026-001/candidature" -Method "POST" -Body $candidaturaBody -ExpectedStatus 201

# ----------------------------------------------------------------------------
Write-Host ""
Write-Host "Testing Tender Planning API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "Lista gare" -Url "$baseUrl/gare"

Test-ApiEndpoint -Name "Lista gare con filtri" -Url "$baseUrl/gare?stato=pianificata&priorita=alta"

$garaBody = @{
    tender_name   = "Migrazione Cloud Test"
    data_prevista = "2027-05-03"
    ambito        = "IT Infrastructure"
    priorita      = "alta"
    requisiti     = @(
        @{
            ruolo                = "Cloud Engineer"
            numero_risorse       = 3
            competenze           = @(
                @{ nome = "Azure"; livello = "esperto" }
            )
            certificazioni       = @("AZ-104")
            titolo_studio_minimo = "Laurea Triennale"
            anni_esperienza_min  = 3
        }
    )
} | ConvertTo-Json -Depth 6

Test-ApiEndpoint -Name "Creazione gara" `
    -Url "$baseUrl/gare" -Method "POST" -Body $garaBody -ExpectedStatus 201

Test-ApiEndpoint -Name "Dettaglio gara" -Url "$baseUrl/gare/TENDER-2026-001"

Test-ApiEndpoint -Name "Dettaglio gara - non trovata" `
    -Url "$baseUrl/gare/TENDER-9999-999" -ExpectedStatus 404

# Nota: la gap analysis (GET /gare/{id}/gap nella spec) non e' implementata da hr-api;
# la calcola il tool server Go (analyze_skill_gap) incrociando gare e dipendenti.

# Report finale
Write-Host ""
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "REPORT FINALE" -ForegroundColor Cyan
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "Total Tests: $totalTests" -ForegroundColor White
Write-Host "Passed:      $passedTests" -ForegroundColor Green
Write-Host "Failed:      $failedTests" -ForegroundColor Red
Write-Host ""

if ($failedTests -eq 0) {
    Write-Host "Tutti i test sono passati." -ForegroundColor Green
    exit 0
} else {
    Write-Host "Alcuni test sono falliti: verificare che hr-api sia avviato su $HrApiUrl" -ForegroundColor Yellow
    exit 1
}
