# Test suite for the staffing APIs exposed by staffing-api (Go + SQLite).
# Needs staffing-api listening (default http://localhost:8080). The calls are real:
# POST/PUT write to the DB (STAFFING_DB_PATH), so use a throwaway DB for the tests.
# Writes need the shared secret when STAFFING_API_TOKEN is set on the service: pass
# it with -Token (default: the STAFFING_API_TOKEN environment variable).

param(
    [string]$StaffingApiUrl = "http://localhost:8080",
    [string]$Token = $env:STAFFING_API_TOKEN,
    [switch]$Verbose
)

Write-Host "Staffing API test suite - staffing-api" -ForegroundColor Cyan
Write-Host "=================================" -ForegroundColor Cyan
Write-Host ""

# Counters
$totalTests = 0
$passedTests = 0
$failedTests = 0

# Test helper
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
        $headers = @{ "Content-Type" = "application/json" }
        if ($Token) {
            $headers["X-Agent-Token"] = $Token
        }

        # UseBasicParsing: Windows PowerShell 5.1 otherwise needs the IE engine.
        $params = @{
            Uri             = $Url
            Method          = $Method
            Headers         = $headers
            UseBasicParsing = $true
            ErrorAction     = "Stop"
        }

        if ($Body) {
            $params.Body = $Body
        }

        $response = Invoke-WebRequest @params
        $status = $response.StatusCode
        $content = $response.Content
    } catch [System.Net.WebException] {
        # Windows PowerShell 5.1 throws on 4xx/5xx: recover the status anyway.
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

$baseUrl = "$StaffingApiUrl/api"

# ----------------------------------------------------------------------------
Write-Host "Testing Training Catalog API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "List courses" -Url "$baseUrl/courses"

Test-ApiEndpoint -Name "List courses with filters" `
    -Url "$baseUrl/courses?missing_skill=Azure&max_duration_weeks=4"

Test-ApiEndpoint -Name "List courses - no result (200, empty list)" `
    -Url "$baseUrl/courses?missing_skill=COBOL"

Test-ApiEndpoint -Name "Course detail" -Url "$baseUrl/courses/COURSE-AZ-101"

Test-ApiEndpoint -Name "Course detail - not found" `
    -Url "$baseUrl/courses/COURSE-999" -ExpectedStatus 404

$enrollmentBody = @{
    consultants = @("CON-10001", "CON-10003")
    start_date  = "2026-11-15"
} | ConvertTo-Json

Test-ApiEndpoint -Name "Enrollment of two consultants" `
    -Url "$baseUrl/courses/COURSE-AZ-101/enrollments" -Method "POST" -Body $enrollmentBody -ExpectedStatus 201

Test-ApiEndpoint -Name "Course recommendations" `
    -Url "$baseUrl/courses/recommendations?missing_skill=Kubernetes"

# ----------------------------------------------------------------------------
Write-Host ""
Write-Host "Testing Consultants API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "List available consultants" -Url "$baseUrl/consultants?available=true"

Test-ApiEndpoint -Name "Multi-filter consultant search" `
    -Url "$baseUrl/consultants?skills=Azure,Kubernetes&min_years_experience=3"

Test-ApiEndpoint -Name "Consultant search - no result (200, empty list)" `
    -Url "$baseUrl/consultants?skills=COBOL&min_years_experience=20"

Test-ApiEndpoint -Name "Consultant detail" -Url "$baseUrl/consultants/CON-10001"

Test-ApiEndpoint -Name "Consultant detail - not found" `
    -Url "$baseUrl/consultants/CON-99999" -ExpectedStatus 404

$skillsBody = @{
    skills = @(
        @{
            name             = "Azure"
            level            = "expert"
            years_experience = 10
            last_used        = "2026-09"
        },
        @{
            name             = "Kubernetes"
            level            = "intermediate"
            years_experience = 6
            last_used        = "2026-08"
        }
    )
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint -Name "Skills update" `
    -Url "$baseUrl/consultants/CON-10001/skills" -Method "PUT" -Body $skillsBody

$availabilityBody = @{
    available          = $true
    available_from     = "2026-10-01"
    reason             = "Automated test"
    current_engagement = $null
} | ConvertTo-Json

Test-ApiEndpoint -Name "Availability update" `
    -Url "$baseUrl/consultants/CON-10001/availability" -Method "PUT" -Body $availabilityBody

# ----------------------------------------------------------------------------
Write-Host ""
Write-Host "Testing Staffing Requests API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "List staffing requests" -Url "$baseUrl/staffing-requests"

Test-ApiEndpoint -Name "List staffing requests with filters" `
    -Url "$baseUrl/staffing-requests?urgency=high&status=open"

$requestBody = @{
    role                    = "Cloud Architect Test"
    description             = "Automated test request"
    required_skills         = @(
        @{
            name      = "Azure"
            level     = "expert"
            mandatory = $true
        }
    )
    required_certifications = @("AZ-305")
    office                  = "London"
    remote                  = "hybrid"
    daily_rate_min          = 700
    daily_rate_max          = 900
    contract_type           = "internal"
    min_years_experience    = 5
    urgency                 = "high"
    engagement_reference    = "ENG-2026-001"
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint -Name "Staffing request creation" `
    -Url "$baseUrl/staffing-requests" -Method "POST" -Body $requestBody -ExpectedStatus 201

Test-ApiEndpoint -Name "Staffing request detail" -Url "$baseUrl/staffing-requests/SR-2026-001"

Test-ApiEndpoint -Name "Staffing request detail - not found" `
    -Url "$baseUrl/staffing-requests/SR-9999-999" -ExpectedStatus 404

Test-ApiEndpoint -Name "List proposals" -Url "$baseUrl/staffing-requests/SR-2026-001/proposals"

$proposalBody = @{
    full_name        = "Test Contractor"
    email            = "test.contractor@example.com"
    source           = "external"
    match_score      = 80
    years_experience = 8
    skills           = @("Azure", "Kubernetes", "Terraform")
    certifications   = @("AZ-104", "AZ-305")
    cv_url           = "https://files.example.com/cv/test_contractor.pdf"
} | ConvertTo-Json -Depth 5

Test-ApiEndpoint -Name "Proposal creation" `
    -Url "$baseUrl/staffing-requests/SR-2026-001/proposals" -Method "POST" -Body $proposalBody -ExpectedStatus 201

# ----------------------------------------------------------------------------
Write-Host ""
Write-Host "Testing Engagements API..." -ForegroundColor Yellow
Write-Host ""

Test-ApiEndpoint -Name "List engagements" -Url "$baseUrl/engagements"

Test-ApiEndpoint -Name "List engagements with filters" -Url "$baseUrl/engagements?status=planned&priority=high"

$engagementBody = @{
    engagement_name = "Cloud Migration Test"
    client_name     = "Bramblewick Bank"
    expected_start  = "2027-05-03"
    practice_area   = "Cloud & Infrastructure"
    priority        = "high"
    required_skills = @("Azure")
    requirements    = @(
        @{
            role                 = "Cloud Engineer"
            headcount            = 3
            skills               = @(
                @{ name = "Azure"; level = "expert" }
            )
            certifications       = @("AZ-104")
            min_degree           = "Bachelor's degree"
            min_years_experience = 3
        }
    )
} | ConvertTo-Json -Depth 6

Test-ApiEndpoint -Name "Engagement creation" `
    -Url "$baseUrl/engagements" -Method "POST" -Body $engagementBody -ExpectedStatus 201

Test-ApiEndpoint -Name "Engagement detail" -Url "$baseUrl/engagements/ENG-2026-001"

Test-ApiEndpoint -Name "Engagement detail - not found" `
    -Url "$baseUrl/engagements/ENG-9999-999" -ExpectedStatus 404

# Note: the gap analysis (GET /engagements/{id}/gap in the spec) is not implemented by
# staffing-api; the Go tool server computes it (analyze_skill_gap) by crossing
# engagements and consultants.

# Final report
Write-Host ""
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "FINAL REPORT" -ForegroundColor Cyan
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "Total Tests: $totalTests" -ForegroundColor White
Write-Host "Passed:      $passedTests" -ForegroundColor Green
Write-Host "Failed:      $failedTests" -ForegroundColor Red
Write-Host ""

if ($failedTests -eq 0) {
    Write-Host "All tests passed." -ForegroundColor Green
    exit 0
} else {
    Write-Host "Some tests failed: check that staffing-api is running on $StaffingApiUrl" -ForegroundColor Yellow
    exit 1
}
