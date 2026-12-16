[CmdletBinding()]
param(
    [string]$GoExecutable,
    [string]$CacheRoot,
    [switch]$Race,
    [int]$Parallelism = 1,
    [string]$LogDirectory,
    [ValidateSet('Fast', 'Full')]
    [string]$Level = 'Full'
)

$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
if (-not $LogDirectory) {
    $LogDirectory = Join-Path $projectRoot 'bench\env\results'
}

function Resolve-GitCommand {
    $git = Get-Command git.exe -ErrorAction SilentlyContinue
    if ($git) { return $git.Source }
    $candidate = 'C:\Program Files\Git\cmd\git.exe'
    if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
    return $null
}

# Mirrors Test-Go.ps1 so the header can name the toolchain even when the caller
# relies on YZGO_GO_BIN, the bundled tools\go or PATH.
function Resolve-GoExecutable {
    param([string]$Requested)
    if ($Requested) { return $Requested }
    if ($env:YZGO_GO_BIN) { return $env:YZGO_GO_BIN }
    $workspaceParent = Split-Path -Parent $projectRoot
    $bundled = Join-Path $workspaceParent 'tools\go\bin\go.exe'
    if (Test-Path -LiteralPath $bundled -PathType Leaf) { return $bundled }
    $goOnPath = Get-Command go.exe -ErrorAction SilentlyContinue
    if ($goOnPath) { return $goOnPath.Source }
    return $null
}

function Get-RepoVerifyState {
    param(
        [string]$GitCommand,
        [string]$ProjectRoot
    )
    $state = @{
        Head = 'unknown'
        ShortHead = 'unknown'
        Branch = 'unknown'
        Worktree = 'unknown'
    }
    if (-not $GitCommand) {
        $state.Worktree = 'unknown (git command not found)'
        return $state
    }
    $headOutput = (& $GitCommand -C $ProjectRoot rev-parse HEAD 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -eq 0 -and $headOutput) {
        $state.Head = $headOutput
        $shortOutput = (& $GitCommand -C $ProjectRoot rev-parse --short HEAD 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -eq 0 -and $shortOutput) { $state.ShortHead = $shortOutput }
        else { $state.ShortHead = $headOutput }
    }
    $branchOutput = (& $GitCommand -C $ProjectRoot rev-parse --abbrev-ref HEAD 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -eq 0 -and $branchOutput) { $state.Branch = $branchOutput }
    $statusLines = @(& $GitCommand -C $ProjectRoot status --porcelain 2>$null)
    if ($LASTEXITCODE -ne 0) {
        $state.Worktree = 'unknown (git status failed)'
    }
    elseif ($statusLines.Count -eq 0) {
        $state.Worktree = 'clean'
    }
    else {
        $state.Worktree = "dirty ($($statusLines.Count) paths): $($statusLines -join '; ')"
    }
    return $state
}

$verificationStartedAt = Get-Date
$gitCommand = Resolve-GitCommand
$startState = Get-RepoVerifyState -GitCommand $gitCommand -ProjectRoot $projectRoot

$resolvedGo = Resolve-GoExecutable -Requested $GoExecutable
$goVersion = 'unknown (toolchain not resolved)'
if ($resolvedGo -and (Test-Path -LiteralPath $resolvedGo -PathType Leaf)) {
    $versionOutput = @(& $resolvedGo version 2>&1 | ForEach-Object { "$_" })
    if ($LASTEXITCODE -eq 0) {
        $goVersion = ($versionOutput -join ' ').Trim()
    }
    else {
        $goVersion = "unavailable: $($versionOutput -join ' ')"
    }
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
New-Item -ItemType Directory -Path $LogDirectory -Force | Out-Null
$logPath = Join-Path $LogDirectory "verify-$($startState.ShortHead)-$stamp-$($Level.ToLower()).log"

# Verify-All is the only writer of this file; Test-Go never receives a log path.
# A single StreamWriter keeps ordering independent of Tee buffering and survives
# an early exit because every line is flushed immediately.
$utf8 = New-Object System.Text.UTF8Encoding($false)
$writer = New-Object System.IO.StreamWriter($logPath, $false, $utf8)

function Write-VerifyLog {
    param([AllowNull()][object]$Value)
    if ($null -eq $Value) {
        $text = ''
    }
    elseif ($Value -is [string]) {
        $text = $Value
    }
    else {
        $text = $Value | Out-String -Width 4096
    }
    $text = $text.TrimEnd("`r", "`n")
    $writer.WriteLine($text)
    $writer.Flush()
    Write-Host $text
}

$testArguments = @{}
if ($GoExecutable) { $testArguments['GoExecutable'] = $GoExecutable }
if ($CacheRoot) { $testArguments['CacheRoot'] = $CacheRoot }
if ($Race) { $testArguments['Race'] = $true }
$testArguments['Parallelism'] = $Parallelism
$testArguments['Level'] = $Level

$childExitCode = 0
$failureMessage = $null
$exitCode = 1
try {
    Write-VerifyLog '===== 统一验证 ====='
    Write-VerifyLog "仓库：$projectRoot"
    Write-VerifyLog "HEAD：$($startState.Head)"
    Write-VerifyLog "分支：$($startState.Branch)"
    Write-VerifyLog "工作区：$($startState.Worktree)"
    Write-VerifyLog "Level：$Level"
    Write-VerifyLog "Parallelism：$Parallelism"
    Write-VerifyLog "GoExecutable：$resolvedGo"
    Write-VerifyLog "Go 工具链：$goVersion"
    Write-VerifyLog "PowerShell：$($PSVersionTable.PSVersion)"
    Write-VerifyLog "开始时间：$($verificationStartedAt.ToString('o'))"
    Write-VerifyLog "日志文件：$logPath"
    Write-VerifyLog '===== Test-Go 输出开始 ====='

    $global:LASTEXITCODE = 0
    try {
        & (Join-Path $PSScriptRoot 'Test-Go.ps1') @testArguments *>&1 |
            ForEach-Object { Write-VerifyLog $_ }
        if ($null -ne $LASTEXITCODE) { $childExitCode = [int]$LASTEXITCODE }
    }
    catch {
        $failureMessage = $_.Exception.Message
        Write-VerifyLog "Test-Go 异常：$failureMessage"
    }
}
catch {
    $failureMessage = $_.Exception.Message
    try { Write-VerifyLog "验证入口异常：$failureMessage" } catch { }
}
finally {
    $verificationFinishedAt = Get-Date
    $duration = [math]::Round(($verificationFinishedAt - $verificationStartedAt).TotalSeconds, 2)
    $endState = Get-RepoVerifyState -GitCommand $gitCommand -ProjectRoot $projectRoot
    $stateFailures = @()
    if ($startState.Head -eq 'unknown' -or $endState.Head -eq 'unknown') {
        $stateFailures += "无法确认 Git HEAD（开始=$($startState.Head)；结束=$($endState.Head)）"
    }
    elseif ($endState.Head -ne $startState.Head) {
        $stateFailures += "HEAD 在验证期间发生变化（$($startState.ShortHead) -> $($endState.ShortHead)）"
    }
    if ($endState.Worktree -like 'unknown*') {
        $stateFailures += "无法确认验证结束后的工作区状态：$($endState.Worktree)"
    }
    elseif ($startState.Worktree -eq 'clean' -and $endState.Worktree -ne 'clean') {
        $stateFailures += "验证结束后工作区不再 clean：$($endState.Worktree)"
    }
    if ($stateFailures.Count -gt 0) {
        $stateText = $stateFailures -join '；'
        if ($failureMessage) { $failureMessage = "$failureMessage；$stateText" }
        else { $failureMessage = $stateText }
    }
    $passed = ($null -eq $failureMessage -and $childExitCode -eq 0)
    if ($passed) {
        $exitCode = 0
    }
    elseif ($childExitCode -ne 0) {
        $exitCode = $childExitCode
    }
    else {
        $exitCode = 1
    }
    try {
        Write-VerifyLog "开始状态：HEAD=$($startState.ShortHead) 工作区=$($startState.Worktree)"
        Write-VerifyLog "结束状态：HEAD=$($endState.ShortHead) 工作区=$($endState.Worktree)"
        Write-VerifyLog '===== 统一验证结果 ====='
        if ($passed) {
            Write-VerifyLog "PASS Level=$Level HEAD=$($endState.ShortHead) 结束工作区=$($endState.Worktree) 开始HEAD=$($startState.ShortHead) 开始工作区=$($startState.Worktree) exit=0 开始=$($verificationStartedAt.ToString('s')) 结束=$($verificationFinishedAt.ToString('s')) 用时=${duration}s"
        }
        else {
            $detail = if ($failureMessage) { " 原因=$failureMessage" } else { ' 原因=Test-Go 非零退出（见上方输出）' }
            Write-VerifyLog "FAIL Level=$Level HEAD=$($endState.ShortHead) 结束工作区=$($endState.Worktree) 开始HEAD=$($startState.ShortHead) 开始工作区=$($startState.Worktree) exit=$exitCode 开始=$($verificationStartedAt.ToString('s')) 结束=$($verificationFinishedAt.ToString('s')) 用时=${duration}s$detail"
        }
        $writer.Flush()
    }
    finally {
        $writer.Dispose()
    }
}

Write-Host "统一验证$(if ($exitCode -eq 0) { '通过' } else { '失败' })（Level=$Level）；日志=$logPath；exit=$exitCode"
exit $exitCode
