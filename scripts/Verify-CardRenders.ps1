<#
.SYNOPSIS
Exports real Otonashi card requests, renders all 54 cards with one explicit
local Chromium, validates every PNG, and writes a portable evidence manifest.

.DESCRIPTION
The command is offline: both export tests and TestChromedpSmoke use the real
handlers and the production renderer, but no bot, account, QQ service, or public
network is started.

It fails non-zero for a missing browser, failed Git query, dirty worktree (unless -AllowDirty),
skipped tests, wrong export counts, missing output cards, invalid PNG data,
wrong dimensions, PNGs over 8 MiB, or any child test/tool failure.

.EXAMPLE
pwsh -NoProfile -File <repo>\scripts\Verify-CardRenders.ps1 `
  -ChromiumPath '<chromium-path>' `
  -OutputDirectory <workspace>\verification-logs\otonashi-card-render-acceptance-20261119 `
  -GoExecutable <go-root>\bin\go.exe `
  -CacheRoot <workspace>
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$ChromiumPath,
    [Parameter(Mandatory = $true)]
    [string]$OutputDirectory,
    [string]$GoExecutable,
    [string]$CacheRoot,
    [switch]$AllowDirty
)

$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
$workspaceParent = Split-Path -Parent $projectRoot
$script:ExitCode = 0
$script:Failure = $null
$script:StartedAt = Get-Date
$script:FinishedAt = $null
$script:HelperExe = $null
$script:RunLog = $null
$script:RunJson = $null
$script:ManifestPath = Join-Path $OutputDirectory 'manifest.json'
$script:PreviousEnvironment = @{}

function Resolve-GoExecutable {
    param([string]$Requested)
    if ($Requested) { return $Requested }
    if ($env:YZGO_GO_BIN) { return $env:YZGO_GO_BIN }
    $bundled = Join-Path $workspaceParent 'tools\go\bin\go.exe'
    if (Test-Path -LiteralPath $bundled -PathType Leaf) { return $bundled }
    $goOnPath = Get-Command go.exe -ErrorAction SilentlyContinue
    if ($goOnPath) { return $goOnPath.Source }
    return $null
}

function Write-RunLog {
    param([AllowNull()][string]$Line)
    if ($null -eq $Line) { $Line = '' }
    Write-Host $Line
    if ($script:RunLog) {
        [System.IO.File]::AppendAllText(
            $script:RunLog,
            $Line + [Environment]::NewLine,
            [System.Text.UTF8Encoding]::new($false)
        )
    }
}

function Get-NativeExitCode {
    if ($null -eq $LASTEXITCODE) { return 1 }
    return [int]$LASTEXITCODE
}

function Invoke-GitQuery {
    param(
        [string]$Label,
        [string[]]$Arguments,
        [switch]$RequireOutput
    )
    $diagnosticPath = Join-Path $OutputDirectory ("logs\git-$Label.stderr.log")
    # Keep stderr out of the status output: an empty, successful status is clean.
    $lines = @(& $gitCommand -C $projectRoot @Arguments 2> $diagnosticPath)
    $code = Get-NativeExitCode
    Write-RunLog ("[git query] {0} exit={1} stderr={2}" -f $Label, $code, $diagnosticPath)
    if ($code -ne 0) {
        $diagnostic = [System.IO.File]::ReadAllText($diagnosticPath).Trim()
        throw "Git 查询 $Label 失败，退出码 $code。$diagnostic 日志：$diagnosticPath"
    }
    if ($RequireOutput -and [string]::IsNullOrWhiteSpace(($lines -join [Environment]::NewLine))) {
        throw "Git 查询 $Label 返回空输出（退出码 0）；无法确认仓库元数据。日志：$diagnosticPath"
    }
    return $lines
}

function Invoke-GoTest {
    param(
        [string]$Module,
        [string]$Label,
        [string[]]$Arguments
    )
    $logPath = Join-Path $OutputDirectory ('logs\' + $Label + '.log')
    Write-RunLog ("[go test] {0}: {1} {2}" -f $Label, $Module, ($Arguments -join ' '))
    Push-Location (Join-Path $projectRoot $Module)
    try {
        & $GoExecutable @Arguments *> $logPath
        $code = Get-NativeExitCode
    }
    finally {
        Pop-Location
    }
    Write-RunLog ("[go test] {0} exit={1} log={2}" -f $Label, $code, $logPath)
    if (Test-Path -LiteralPath $logPath) {
        Get-Content -LiteralPath $logPath -Tail 12 | ForEach-Object { Write-RunLog ("  " + $_) }
        $text = Get-Content -LiteralPath $logPath -Raw
        if ($text -match '(?m)^\s*--- SKIP:') {
            throw "阶段 $Label 出现 SKIP；显式离线验收不允许跳过。日志：$logPath"
        }
        if ($text -match '(?m)^testing: warning: no tests to run' -or $text -match '(?m)^no test files') {
            throw "阶段 $Label 没有执行目标测试。日志：$logPath"
        }
    }
    else {
        throw "阶段 $Label 没有生成日志：$logPath"
    }
    if ($code -ne 0) {
        throw "阶段 $Label 失败，退出码 $code。日志：$logPath"
    }
}

function Assert-RequestSet {
    param(
        [string]$Path,
        [int]$Expected,
        [string]$Label
    )
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "$Label 请求文件不存在：$Path"
    }
    try {
        $payload = Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json
    }
    catch {
        throw "$Label 请求 JSON 无法解析：$($_.Exception.Message)"
    }
    $count = @($payload).Count
    if ($count -ne $Expected) {
        throw "$Label 导出 $count 张，期望 $Expected 张（少导出或跳过）"
    }
    Write-RunLog ("[requests] {0}: {1}/{2} {3}" -f $Label, $count, $Expected, $Path)
}

try {
    $resolvedOutput = [System.IO.Path]::GetFullPath($OutputDirectory)
    if (-not [System.IO.Path]::IsPathRooted($OutputDirectory)) {
        throw 'OutputDirectory 必须是绝对路径。'
    }
    $OutputDirectory = $resolvedOutput
    if (Test-Path -LiteralPath $OutputDirectory) {
        $existing = @(Get-ChildItem -LiteralPath $OutputDirectory -Force)
        if ($existing.Count -gt 0) {
            throw "OutputDirectory 已存在且非空，拒绝覆盖：$OutputDirectory"
        }
    }
    foreach ($name in @('logs', 'requests', 'png')) {
        New-Item -ItemType Directory -Path (Join-Path $OutputDirectory $name) -Force | Out-Null
    }
    $script:RunLog = Join-Path $OutputDirectory 'logs\run.log'
    $script:RunJson = Join-Path $OutputDirectory 'run.json'
    Write-RunLog '===== Otonashi card render acceptance ====='
    Write-RunLog ("开始：{0}" -f $script:StartedAt.ToString('o'))

    if (-not $ChromiumPath -or -not [System.IO.Path]::IsPathRooted($ChromiumPath)) {
        throw 'ChromiumPath 必须是非空绝对路径。'
    }
    if (-not (Test-Path -LiteralPath $ChromiumPath -PathType Leaf)) {
        throw "ChromiumPath 不存在或不是文件：$ChromiumPath"
    }
    $chromiumItem = Get-Item -LiteralPath $ChromiumPath -ErrorAction Stop
    if ($chromiumItem.PSIsContainer -or $chromiumItem.Extension -ine '.exe') {
        throw "ChromiumPath 不是 .exe 文件：$ChromiumPath"
    }
    $chromiumHash = (Get-FileHash -LiteralPath $chromiumItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    Write-RunLog ("[browser] path={0}" -f $chromiumItem.FullName)
    Write-RunLog ("[browser] bytes={0} sha256={1}" -f $chromiumItem.Length, $chromiumHash)

    $GoExecutable = Resolve-GoExecutable -Requested $GoExecutable
    if (-not $GoExecutable -or -not (Test-Path -LiteralPath $GoExecutable -PathType Leaf)) {
        throw "找不到 Go 工具链：$GoExecutable"
    }
    $GoExecutable = (Get-Item -LiteralPath $GoExecutable).FullName
    Write-RunLog ("[go] {0}" -f $GoExecutable)

    if (-not $CacheRoot) { $CacheRoot = $workspaceParent }
    $CacheRoot = [System.IO.Path]::GetFullPath($CacheRoot)
    foreach ($name in @('gopath', 'gocache', 'gopath\pkg\mod', 'gotmp')) {
        New-Item -ItemType Directory -Path (Join-Path $CacheRoot $name) -Force | Out-Null
    }
    $cacheEnvironment = @{
        GOPATH = Join-Path $CacheRoot 'gopath'
        GOCACHE = Join-Path $CacheRoot 'gocache'
        GOMODCACHE = Join-Path $CacheRoot 'gopath\pkg\mod'
        GOTMPDIR = Join-Path $CacheRoot 'gotmp'
        TEMP = Join-Path $CacheRoot 'gotmp'
        TMP = Join-Path $CacheRoot 'gotmp'
    }
    foreach ($name in $cacheEnvironment.Keys) {
        $script:PreviousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
        [Environment]::SetEnvironmentVariable($name, $cacheEnvironment[$name], 'Process')
    }
    $script:PreviousEnvironment['GOTOOLCHAIN'] = [Environment]::GetEnvironmentVariable('GOTOOLCHAIN', 'Process')
    [Environment]::SetEnvironmentVariable('GOTOOLCHAIN', 'local', 'Process')

    $git = Get-Command git.exe -ErrorAction SilentlyContinue
    $gitCommand = if ($git) { $git.Source } else { $null }
    $head = 'unknown'
    $branch = 'unknown'
    $worktree = 'unknown'
    if (-not $gitCommand) {
        throw '找不到 git.exe；无法确认 HEAD、分支和工作区状态。'
    }
    $head = ((Invoke-GitQuery -Label 'head' -Arguments @('rev-parse', 'HEAD') -RequireOutput) | Out-String).Trim()
    $branch = ((Invoke-GitQuery -Label 'branch' -Arguments @('rev-parse', '--abbrev-ref', 'HEAD') -RequireOutput) | Out-String).Trim()
    $statusLines = @(Invoke-GitQuery -Label 'status' -Arguments @('status', '--porcelain'))
    if ($statusLines.Count -eq 0) { $worktree = 'clean' } else { $worktree = "dirty ($($statusLines.Count) paths)" }
    Write-RunLog ("[git] head={0} branch={1} worktree={2}" -f $head, $branch, $worktree)
    if ($worktree -ne 'clean' -and -not $AllowDirty) {
        throw "工作区不是 clean（$worktree）；正式验收请先提交，或开发调试时显式加 -AllowDirty。"
    }

    $requests = @{
        logier = Join-Path $OutputDirectory 'requests\logier.json'
        deer = Join-Path $OutputDirectory 'requests\deer.json'
        help = Join-Path $OutputDirectory 'requests\help.json'
        'help-account' = Join-Path $OutputDirectory 'requests\help-account.json'
        'plugin-help' = Join-Path $OutputDirectory 'requests\plugin-help.json'
        'rconsole-help' = Join-Path $OutputDirectory 'requests\rconsole-help.json'
    }
    $pngDir = Join-Path $OutputDirectory 'png'
    foreach ($name in @('LOGIER_RENDER_SMOKE_REQUESTS', 'DEER_RENDER_SMOKE_REQUESTS', 'HELP_RENDER_SMOKE_REQUESTS',
            'HELP_ACCOUNT_RENDER_SMOKE_REQUESTS', 'PLUGIN_HELP_RENDER_SMOKE_REQUESTS', 'RCONSOLE_RENDER_SMOKE_REQUESTS', 'RENDER_SMOKE_CHROMIUM',
            'RENDER_SMOKE_LOGIER_REQUESTS',
            'RENDER_SMOKE_DEER_REQUESTS', 'RENDER_SMOKE_HELP_REQUESTS', 'RENDER_SMOKE_HELP_ACCOUNT_REQUESTS',
            'RENDER_SMOKE_PLUGIN_HELP_REQUESTS', 'RENDER_SMOKE_RCONSOLE_REQUESTS', 'RENDER_SMOKE_OUTPUT')) {
        $script:PreviousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
    }
    $env:LOGIER_RENDER_SMOKE_REQUESTS = $requests.logier
    $env:DEER_RENDER_SMOKE_REQUESTS = $requests.deer
    $env:HELP_RENDER_SMOKE_REQUESTS = $requests.help
    $env:HELP_ACCOUNT_RENDER_SMOKE_REQUESTS = $requests['help-account']
    $env:PLUGIN_HELP_RENDER_SMOKE_REQUESTS = $requests['plugin-help']
    $env:RCONSOLE_RENDER_SMOKE_REQUESTS = $requests['rconsole-help']
    $env:RENDER_SMOKE_CHROMIUM = $chromiumItem.FullName
    $env:RENDER_SMOKE_LOGIER_REQUESTS = $requests.logier
    $env:RENDER_SMOKE_DEER_REQUESTS = $requests.deer
    $env:RENDER_SMOKE_HELP_REQUESTS = $requests.help
    $env:RENDER_SMOKE_HELP_ACCOUNT_REQUESTS = $requests['help-account']
    $env:RENDER_SMOKE_PLUGIN_HELP_REQUESTS = $requests['plugin-help']
    $env:RENDER_SMOKE_RCONSOLE_REQUESTS = $requests['rconsole-help']
    $env:RENDER_SMOKE_OUTPUT = $pngDir

    Invoke-GoTest -Module 'Otonashi' -Label 'export-logier-help' -Arguments @(
        'test', '-p', '1', '-count=1', '-v', '-timeout=10m',
        '-run', '^(TestCaptureLogierRenderRequests|TestCaptureHelpRenderRequests|TestCaptureAccountHelpRenderRequests|TestCapturePluginHelpRenderRequests)$',
        './plugins/logier'
    )
    Invoke-GoTest -Module 'Otonashi' -Label 'export-rconsole-help' -Arguments @(
        'test', '-p', '1', '-count=1', '-v', '-timeout=10m',
        '-run', '^TestCaptureRConsoleHelpRenderRequests$', './plugins/rconsole'
    )
    Invoke-GoTest -Module 'Otonashi' -Label 'export-deer' -Arguments @(
        'test', '-p', '1', '-count=1', '-v', '-timeout=10m',
        '-run', '^TestCaptureDeerRenderRequests$', './plugins/deer'
    )
    Assert-RequestSet -Path $requests.logier -Expected 24 -Label 'logier'
    Assert-RequestSet -Path $requests.deer -Expected 12 -Label 'deer'
    Assert-RequestSet -Path $requests.help -Expected 7 -Label 'help'
    Assert-RequestSet -Path $requests['help-account'] -Expected 5 -Label 'help-account'
    Assert-RequestSet -Path $requests['plugin-help'] -Expected 4 -Label 'plugin-help'
    Assert-RequestSet -Path $requests['rconsole-help'] -Expected 2 -Label 'rconsole-help'

    Invoke-GoTest -Module 'go-render' -Label 'render-chromedp' -Arguments @(
        'test', '-p', '1', '-count=1', '-v', '-timeout=10m',
        '-run', '^TestChromedpSmoke$', './internal/renderer'
    )

    $helperSource = Join-Path $PSScriptRoot 'card-render-evidence\main.go'
    if (-not (Test-Path -LiteralPath $helperSource -PathType Leaf)) {
        throw "缺少验收清单工具源码：$helperSource"
    }
    $helperBuildLog = Join-Path $OutputDirectory 'logs\helper-build.log'
    $script:HelperExe = Join-Path $cacheEnvironment['GOTMPDIR'] ('card-render-evidence-' + [guid]::NewGuid().ToString('N').Substring(0, 8) + '.exe')
    Write-RunLog ("[helper] build source={0} output={1}" -f $helperSource, $script:HelperExe)
    & $GoExecutable build -o $script:HelperExe $helperSource *> $helperBuildLog
    $helperBuildCode = Get-NativeExitCode
    if ($helperBuildCode -ne 0) {
        Get-Content -LiteralPath $helperBuildLog -Tail 20 | ForEach-Object { Write-RunLog ("  " + $_) }
        throw "验收清单工具编译失败，退出码 $helperBuildCode。日志：$helperBuildLog"
    }

    $helperLog = Join-Path $OutputDirectory 'logs\manifest.log'
    $helperArgs = @(
        '-output', $OutputDirectory,
        '-logier', $requests.logier,
        '-deer', $requests.deer,
        '-help', $requests.help,
        '-account-help', $requests['help-account'],
        '-plugin-help', $requests['plugin-help'],
        '-rconsole-help', $requests['rconsole-help'],
        '-head', $head,
        '-branch', $branch,
        '-worktree', $worktree,
        '-chromium', $chromiumItem.FullName,
        '-chromium-sha256', $chromiumHash,
        '-chromium-bytes', [string]$chromiumItem.Length
    )
    & $script:HelperExe @helperArgs *> $helperLog
    $helperCode = Get-NativeExitCode
    Get-Content -LiteralPath $helperLog | ForEach-Object { Write-RunLog $_ }
    if ($helperCode -ne 0) {
        throw "54 张 PNG 清单校验失败，退出码 $helperCode。日志：$helperLog"
    }
    if (-not (Test-Path -LiteralPath $script:ManifestPath)) {
        throw "验收清单未生成：$($script:ManifestPath)"
    }
    $manifest = Get-Content -LiteralPath $script:ManifestPath -Raw | ConvertFrom-Json
    if ($manifest.cards -ne 54 -or -not $manifest.all_checks_pass) {
        throw "验收清单未通过：cards=$($manifest.cards) all_checks_pass=$($manifest.all_checks_pass)"
    }
    $script:ExitCode = 0
}
catch {
    $script:Failure = $_.Exception.Message
    $script:ExitCode = 1
    if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) {
        $script:ExitCode = [int]$LASTEXITCODE
    }
    if ($script:RunLog) { Write-RunLog ("FAIL: " + $script:Failure) }
}
finally {
    $script:FinishedAt = Get-Date
    if ($script:HelperExe -and (Test-Path -LiteralPath $script:HelperExe)) {
        Remove-Item -LiteralPath $script:HelperExe -Force -ErrorAction SilentlyContinue
    }
    foreach ($name in $script:PreviousEnvironment.Keys) {
        [Environment]::SetEnvironmentVariable($name, $script:PreviousEnvironment[$name], 'Process')
    }
    if ($script:RunJson) {
        $record = [ordered]@{
            status = if ($script:ExitCode -eq 0) { 'PASS' } else { 'FAIL' }
            exit_code = $script:ExitCode
            started_at = $script:StartedAt.ToString('o')
            finished_at = $script:FinishedAt.ToString('o')
            duration_seconds = [math]::Round(($script:FinishedAt - $script:StartedAt).TotalSeconds, 2)
            project_root = $projectRoot
            head = $head
            branch = $branch
            worktree = $worktree
            chromium_path = if ($chromiumItem) { $chromiumItem.FullName } else { $ChromiumPath }
            chromium_sha256 = $chromiumHash
            chromium_bytes = if ($chromiumItem) { $chromiumItem.Length } else { $null }
            go_executable = $GoExecutable
            output_directory = $OutputDirectory
            manifest = if (Test-Path -LiteralPath $script:ManifestPath) { $script:ManifestPath } else { $null }
            failure = $script:Failure
        }
        $json = $record | ConvertTo-Json -Depth 6
        [System.IO.File]::WriteAllText($script:RunJson, $json + [Environment]::NewLine, [System.Text.UTF8Encoding]::new($false))
    }
}
if ($script:ExitCode -eq 0) {
    Write-Host ("PASS cards=54 head={0} output={1} exit=0" -f $head, $OutputDirectory)
}
else {
    Write-Host ("FAIL head={0} output={1} exit={2} reason={3}" -f $head, $OutputDirectory, $script:ExitCode, $script:Failure)
}
exit $script:ExitCode
