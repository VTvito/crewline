<#
.SYNOPSIS
  Residue gate: fails if any denylisted term (tools/scrub-denylist.txt) appears in
  the working tree, or — with -History — anywhere in the git history.

.EXAMPLE
  pwsh tools/scrub-check.ps1            # working tree only (fast, used in CI)
  pwsh tools/scrub-check.ps1 -History   # also scans `git log --all -p`
  pwsh tools/scrub-check.ps1 -Allow 'skill\s?match'   # temporarily ignore a term

.NOTES
  Exit code 0 = clean, 1 = residues found, 2 = setup error.
#>
[CmdletBinding()]
param(
    [switch]$History,
    [string[]]$Allow = @(),
    [string]$Denylist = ''
)

$ErrorActionPreference = 'Stop'
# $PSScriptRoot can be empty inside param defaults on Windows PowerShell 5.1.
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
if (-not $Denylist) { $Denylist = Join-Path $scriptDir 'scrub-denylist.txt' }
$root = Split-Path -Parent $scriptDir

if (-not (Test-Path $Denylist)) {
    Write-Host "Denylist not found: $Denylist" -ForegroundColor Red
    exit 2
}

# The public list, plus a private one next to it when present (gitignored, so
# terms that must not be published never reach the repository).
$listFiles = @($Denylist)
$localList = Join-Path (Split-Path -Parent $Denylist) 'scrub-denylist.local.txt'
if (Test-Path $localList) { $listFiles += $localList }

$rawTerms = $listFiles |
    ForEach-Object { Get-Content $_ } |
    ForEach-Object { $_.Trim() } |
    Where-Object { $_ -and -not $_.StartsWith('#') }

$treeTerms = @()
$historyTerms = @()
foreach ($t in $rawTerms) {
    if ($t.StartsWith('tree-only:')) {
        $term = $t.Substring('tree-only:'.Length).Trim()
        if ($Allow -notcontains $term) { $treeTerms += $term }
    } else {
        if ($Allow -notcontains $t) { $treeTerms += $t; $historyTerms += $t }
    }
}
$terms = $treeTerms

if (-not $terms) {
    Write-Host "Denylist is empty after -Allow filtering; nothing to check."
    exit 0
}

$pattern = ($terms | ForEach-Object { "(?:$_)" }) -join '|'
$historyPattern = if ($historyTerms) { ($historyTerms | ForEach-Object { "(?:$_)" }) -join '|' } else { $null }

# Text files only; skip VCS/deps/binaries/local DBs.
$excludeDirs = @('.git', 'node_modules', 'venv', '.venv', '__pycache__', 'data', 'test-results', 'playwright-report')
$excludeExt  = @('.png', '.jpg', '.jpeg', '.gif', '.ico', '.webp', '.db', '.sqlite', '.sqlite3', '.exe', '.pyc', '.lock', '.woff', '.woff2', '.ttf')

# Files that legitimately mention the old name: the denylist itself and the
# internal handoff notes, which are gitignored and never published.
$excludeFiles = @('scrub-denylist.txt', 'scrub-denylist.local.txt', 'HANDOFF.md')

$files = Get-ChildItem -Path $root -Recurse -File | Where-Object {
    $rel = $_.FullName.Substring($root.Length).TrimStart('\', '/')
    $parts = $rel -split '[\\/]'
    -not ($parts | Where-Object { $excludeDirs -contains $_ }) -and
    ($excludeExt -notcontains $_.Extension.ToLower()) -and
    ($excludeFiles -notcontains $_.Name)
}

$hits = @()
foreach ($f in $files) {
    $m = Select-String -Path $f.FullName -Pattern $pattern -AllMatches -ErrorAction SilentlyContinue
    foreach ($x in $m) {
        $rel = $f.FullName.Substring($root.Length).TrimStart('\', '/')
        $hits += "{0}:{1}: {2}" -f $rel, $x.LineNumber, $x.Line.Trim()
    }
}

Write-Host ("Scanned {0} files against {1} terms." -f $files.Count, $terms.Count)

if ($History -and $historyPattern) {
    Write-Host "Scanning git history (git log --all -p)..."
    $log = & git -C $root log --all -p --no-color 2>$null
    $i = 0
    $inDenylistDiff = $false
    foreach ($line in $log) {
        $i++
        # The denylist files legitimately contain the terms; skip their diffs.
        if ($line -match '^\+\+\+ (b/)?(.*)$') {
            $inDenylistDiff = $Matches[2] -match 'scrub-denylist(\.local)?\.txt$'
            continue
        }
        if ($inDenylistDiff) { continue }
        if ($line -match $historyPattern) { $hits += "git-history:${i}: $($line.Trim())" }
    }
}

if ($hits.Count -gt 0) {
    Write-Host ""
    Write-Host ("FOUND {0} residue(s):" -f $hits.Count) -ForegroundColor Red
    $hits | Select-Object -First 200 | ForEach-Object { Write-Host "  $_" }
    if ($hits.Count -gt 200) { Write-Host ("  ... and {0} more" -f ($hits.Count - 200)) }
    exit 1
}

Write-Host "Clean: no denylisted terms found." -ForegroundColor Green
exit 0
