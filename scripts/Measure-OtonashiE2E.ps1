[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Renderer,
    [Parameter(Mandatory = $true)][string]$Chromium,
    [Parameter(Mandatory = $true)][int]$Port,
    [Parameter(Mandatory = $true)][string]$Out,
    [Parameter(Mandatory = $true)][string]$Label,
    [string]$Scenarios = 'help_first,help_hit,help_paginated,help_paginated_hit',
    [int]$Samples = 10,
    [int]$SendSamples = 10,
    [int]$Concurrency = 1,
    [int]$Batches = 5,
    [int]$RendererConcurrency = 2,
    [string]$EvidenceDir = '',
    [string]$Head = '',
    [string]$Browser = '',
    [ValidateSet('distinct', 'same', 'paginated', 'mixed', 'pairsign')][string]$MenuMode = 'distinct',
    [string]$MixedCommands = '',
    [switch]$Coalesce,
    [switch]$StageTiming,
    [string]$GoExecutable = '',
    [string]$WorkRoot = '',
    [string]$LogDirectory = '',
    [int]$TimeoutMinutes = 20
)

$ErrorActionPreference = 'Stop'
if (-not $WorkRoot) { $WorkRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot) }
if (-not $GoExecutable) { $GoExecutable = Join-Path $WorkRoot 'tools\go\bin\go.exe' }
$projectRoot = Split-Path -Parent $PSScriptRoot
$module = Join-Path $projectRoot 'Otonashi'
if (-not $LogDirectory) {
    $LogDirectory = Join-Path $WorkRoot 'verification-logs\e2e-perf-20261118\logs'
}
New-Item -ItemType Directory -Force -Path $LogDirectory | Out-Null
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Out) | Out-Null

$env:GOROOT = Join-Path $WorkRoot 'tools\go'
$env:GOPATH = Join-Path $WorkRoot 'gopath'
$env:GOMODCACHE = Join-Path $WorkRoot 'gopath\pkg\mod'
$env:GOCACHE = Join-Path $WorkRoot 'gocache'
$env:GOTMPDIR = Join-Path $WorkRoot 'gotmp'
$env:TEMP = $env:GOTMPDIR
$env:TMP = $env:GOTMPDIR
$env:GOTOOLCHAIN = 'local'

if (Get-NetTCPConnection -LocalPort $Port -ErrorAction SilentlyContinue) {
    throw "port $Port is already in use"
}
if (-not (Test-Path -LiteralPath $Renderer -PathType Leaf)) {
    throw "renderer not found: $Renderer"
}
if (-not (Test-Path -LiteralPath $Chromium -PathType Leaf)) {
    throw "chromium not found: $Chromium"
}

$stdoutLog = Join-Path $LogDirectory "$Label-renderer.stdout.log"
$stderrLog = Join-Path $LogDirectory "$Label-renderer.stderr.log"
$testLog = Join-Path $LogDirectory "$Label-test.log"
$metaPath = Join-Path $LogDirectory "$Label-meta.json"
$rendererArgs = @(
    '-addr', "127.0.0.1:$Port",
    '-chromium', "`"$Chromium`"",
    '-concurrency', "$RendererConcurrency",
    '-queue-size', '64',
    '-max-timeout', '30s',
    '-body-limit', '4194304'
)
$startedAt = Get-Date
if ($StageTiming) {
    $env:OTONASHI_RENDER_STAGE_TIMING = '1'
}
$proc = Start-Process -FilePath $Renderer -ArgumentList $rendererArgs `
    -RedirectStandardOutput $stdoutLog -RedirectStandardError $stderrLog `
    -PassThru -WindowStyle Hidden
$rendererExit = $null
$testExit = $null
try {
    $deadline = (Get-Date).AddSeconds(45)
    $healthy = $false
    while ((Get-Date) -lt $deadline) {
        try {
            $response = Invoke-WebRequest -Uri "http://127.0.0.1:$Port/healthz" -TimeoutSec 2 -UseBasicParsing
            if ($response.StatusCode -eq 200) { $healthy = $true; break }
        }
        catch {}
        if ($proc.HasExited) { break }
        Start-Sleep -Milliseconds 500
    }
    if (-not $healthy) {
        $tail = Get-Content -LiteralPath $stdoutLog -Tail 20 -ErrorAction SilentlyContinue
        throw "renderer did not become healthy: $($tail -join ' ')"
    }

    $env:OTONASHI_PERF_E2E_OUT = $Out
    $env:OTONASHI_PERF_RENDER_URL = "http://127.0.0.1:$Port"
    $env:OTONASHI_PERF_LABEL = $Label
    $env:OTONASHI_PERF_SCENARIOS = $Scenarios
    $env:OTONASHI_PERF_SAMPLES = "$Samples"
    $env:OTONASHI_PERF_SEND_SAMPLES = "$SendSamples"
    $env:OTONASHI_PERF_CONCURRENCY = "$Concurrency"
    $env:OTONASHI_PERF_BATCHES = "$Batches"
    $env:OTONASHI_PERF_EVIDENCE_DIR = $EvidenceDir
    $env:OTONASHI_PERF_BROWSER = $Browser
    $env:OTONASHI_PERF_HEAD = $Head
    $env:OTONASHI_PERF_DPR = '2'
    $env:OTONASHI_PERF_MENU_MODE = $MenuMode
    $env:OTONASHI_PERF_COALESCE = if ($Coalesce) { '1' } else { '0' }
    $env:OTONASHI_PERF_MIXED_COMMANDS = $MixedCommands

    & $GoExecutable -C $module test ./internal/app -run '^TestOtonashiPerfE2E$' `
        -count=1 -p 1 -v -timeout "$($TimeoutMinutes)m" 2>&1 | Tee-Object -FilePath $testLog
    $testExit = $LASTEXITCODE
}
finally {
    if (-not $proc.HasExited) {
        Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        Start-Sleep -Seconds 2
        if (-not $proc.HasExited) {
            Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        }
    }
    $rendererExit = $proc.ExitCode
    $finishedAt = Get-Date
    [ordered]@{
        label = $Label
        head = $Head
        renderer = $Renderer
        chromium = $Chromium
        port = $Port
        pid = $proc.Id
        started_at = $startedAt.ToString('o')
        finished_at = $finishedAt.ToString('o')
        duration_seconds = [math]::Round(($finishedAt - $startedAt).TotalSeconds, 3)
        test_exit = $testExit
        renderer_exit = $rendererExit
        scenarios = $Scenarios
        samples = $Samples
        concurrency = $Concurrency
        renderer_concurrency = $RendererConcurrency
        batches = $Batches
        menu_mode = $MenuMode
        mixed_commands = $MixedCommands
        coalesce = [bool]$Coalesce
        stage_timing = [bool]$StageTiming
        out = $Out
        stdout_log = $stdoutLog
        stderr_log = $stderrLog
        test_log = $testLog
    } | ConvertTo-Json -Depth 3 | Set-Content -LiteralPath $metaPath -Encoding utf8NoBOM
}

if ($testExit -ne 0) {
    exit $testExit
}
exit 0
