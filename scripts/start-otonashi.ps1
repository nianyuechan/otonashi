# Otonashi 一键联调启动脚本（Windows PowerShell）
#
# 默认前台启动，行为与历史脚本兼容：
#   scripts\start-otonashi.bat 或
#   powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File .\scripts\start-otonashi.ps1
#
# 常用开关：
#   -Background                启动后退出终端，go-render / Otonashi 独立常驻
#   -LogDirectory <目录>       日志目录，默认 <repoRoot>\logs
#   -StatusAddr 127.0.0.1:6061 覆盖 config.local.yaml 的 observability.status_addr
#   -Config <路径>             Otonashi 配置，默认 Otonashi\config.local.yaml
#   -RenderAddr <host:port>    go-render 监听地址，默认 127.0.0.1:18080，仅允许回环
#   -GoRenderBin <路径>        go-render 可执行文件，默认 bin\go-render.exe
#   -OtonashiBin <路径>        Otonashi 可执行文件，默认 bin\otonashi.exe
#   -SkipBuild                 跳过 go build，直接启动现有二进制
#   -AllowWebpage              为 go-render 启用独立网页池
#   -WebpageConcurrency <N>    网页池并发，-AllowWebpage 时默认 2
#   -WebpageProxy <URL>        网页出站上游代理，仅 -AllowWebpage 时传递
#   -NoRender                  不启动 go-render
#
# 安全约束：
#   - 不打印 -WebpageProxy、OneBot / render token 或 config.local.yaml 正文。
#   - 启动前检测本仓 go-render / Otonashi 的端口或同路径进程，只报 PID，不强杀
#     无关进程，绝不触碰 SnowLuma。
#   - 后台日志写时间戳文件；标准输出与标准错误永远使用不同文件。
#   - -WebpageTimeout 保留为调用兼容参数；go-render 当前没有 -webpage-timeout
#     开关，因此不会向子进程伪造未知参数。

param(
    [switch]$Background,
    [string]$Config = '',
    [string]$RenderAddr = '127.0.0.1:18080',
    [string]$GoRenderBin = 'bin\go-render.exe',
    [string]$OtonashiBin = 'bin\otonashi.exe',
    [switch]$SkipBuild,
    [switch]$AllowWebpage,
    [int]$WebpageConcurrency = 0,
    [string]$WebpageProxy = '',
    [int]$WebpageTimeout = 0,
    [switch]$NoRender,
    [string]$LogDirectory = '',
    [string]$StatusAddr = '',
    [int]$KeepLogFiles = 20
)

$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $root

function Resolve-RepoPath {
    param([string]$Value, [string]$DefaultValue)
    $candidate = if ([string]::IsNullOrWhiteSpace($Value)) { $DefaultValue } else { $Value }
    if ([System.IO.Path]::IsPathRooted($candidate)) {
        return [System.IO.Path]::GetFullPath($candidate)
    }
    return [System.IO.Path]::GetFullPath((Join-Path $root $candidate))
}

function ConvertTo-LoopbackEndpoint {
    param([string]$Address, [string]$Label)
    $Address = $Address.Trim()
    if ($Address -match '^\[([0-9a-fA-F:]+)\]:(\d{1,5})$') {
        $hostName = $Matches[1]
        $port = [int]$Matches[2]
    } elseif ($Address -match '^([^:]+):(\d{1,5})$') {
        $hostName = $Matches[1]
        $port = [int]$Matches[2]
    } else {
        throw "$Label 必须是回环 host:port，实际为 '$Address'。"
    }
    if ($hostName -notin @('127.0.0.1', 'localhost', '::1')) {
        throw "$Label 只允许回环地址 127.0.0.1 / localhost / ::1，实际为 '$hostName'。"
    }
    if ($port -lt 1 -or $port -gt 65535) {
        throw "$Label 端口必须在 1..65535，实际为 $port。"
    }
    $urlHost = if ($hostName -eq '::1') { '[::1]' } else { $hostName }
    return [pscustomobject]@{
        Host     = $hostName
        Listen   = if ($hostName -eq '::1') { '[::1]' } else { $hostName }
        Port     = $port
        URLHost  = $urlHost
        URL      = "http://${urlHost}:$port"
    }
}

function Get-ConfigStatusAddr {
    param([string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) {
        return ''
    }
    $match = Select-String -LiteralPath $Path -Encoding UTF8 -Pattern '^\s*status_addr:\s*(?:"([^"]*)"|''([^'']*)''|([^\s#]+))' |
        Select-Object -First 1
    if (-not $match -or $match.Matches.Count -eq 0) {
        return ''
    }
    $groups = $match.Matches[0].Groups
    foreach ($index in 1, 2, 3) {
        if ($groups.Count -gt $index -and $groups[$index].Value) {
            return $groups[$index].Value.Trim()
        }
    }
    return ''
}

function Find-RepositoryProcesses {
    param([string]$Name, [string]$Executable)
    $result = @()
    $processes = Get-CimInstance Win32_Process -Filter "Name = '$Name'" -ErrorAction SilentlyContinue
    foreach ($process in $processes) {
        if ([string]::IsNullOrWhiteSpace($process.ExecutablePath)) {
            continue
        }
        try {
            $actual = [System.IO.Path]::GetFullPath($process.ExecutablePath)
        } catch {
            continue
        }
        if ([StringComparer]::OrdinalIgnoreCase.Equals($actual, $Executable)) {
            $result += $process
        }
    }
    return $result
}

function Get-PortListeners {
    param([int]$Port)
    try {
        return @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction Stop)
    } catch {
        return @()
    }
}

function Format-Pids {
    param($Processes)
    $formatted = foreach ($process in $Processes) {
        $processID = if ($null -ne $process.ProcessId) { $process.ProcessId } else { $process.Id }
        "$($process.Name)(PID $processID)"
    }
    return ($formatted -join ', ')
}

function Stop-ProcessTree {
    param($Process)
    if ($Process -and -not $Process.HasExited) {
        & taskkill.exe /PID $Process.Id /T /F 2>$null | Out-Null
    }
}

function Wait-Http200 {
    param(
        [string]$URL,
        [int]$TimeoutSeconds,
        $Process,
        [string]$Label
    )
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        if ($Process -and $Process.HasExited) {
            return $false
        }
        try {
            $response = Invoke-WebRequest -Uri $URL -UseBasicParsing -TimeoutSec 2
            if ($response.StatusCode -eq 200) {
                return $true
            }
        } catch {
            # 启动期间的连接拒绝与 503 都是预期状态，继续轮询。
        }
        Start-Sleep -Milliseconds 500
    }
    return $false
}

function Cleanup-OldLogs {
    param([string]$Directory, [int]$Keep)
    if ($Keep -lt 1 -or -not (Test-Path -LiteralPath $Directory)) {
        return
    }
    $files = Get-ChildItem -LiteralPath $Directory -File -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '^(go-render|otonashi)-\d{8}-\d{6}(-\d{3})?(\.err)?\.log$' } |
        Sort-Object LastWriteTime -Descending
    if ($files.Count -le $Keep) {
        return
    }
    $files | Select-Object -Skip $Keep | Remove-Item -Force -ErrorAction SilentlyContinue
}

function Start-LoggedProcess {
    param(
        [string]$FilePath,
        [string[]]$Arguments,
        [string]$StdoutPath,
        [string]$StderrPath
    )
    return Start-Process -FilePath $FilePath -ArgumentList $Arguments `
        -WorkingDirectory $root `
        -RedirectStandardOutput $StdoutPath -RedirectStandardError $StderrPath `
        -WindowStyle Hidden -PassThru
}

function Find-VersionedChromium {
    param([string]$Base)
    if (-not (Test-Path -LiteralPath $Base)) {
        return $null
    }
    $directories = Get-ChildItem -LiteralPath $Base -Directory -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '^\d+(\.\d+)+$' } |
        Sort-Object { [version]$_.Name } -Descending
    foreach ($directory in $directories) {
        $candidate = Join-Path $directory.FullName 'msedge.exe'
        if (Test-Path -LiteralPath $candidate) {
            return $candidate
        }
    }
    return $null
}

function Find-Chromium {
    if ($env:CHROMIUM_PATH -and (Test-Path -LiteralPath $env:CHROMIUM_PATH)) {
        return $env:CHROMIUM_PATH
    }
    $candidates = @(
        'C:\Program Files\Google\Chrome\Application\chrome.exe',
        'C:\Program Files (x86)\Google\Chrome\Application\chrome.exe',
        'C:\Program Files\Microsoft\Edge\Application\msedge.exe',
        'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe',
        'C:\Program Files\Chromium\Application\chrome.exe',
        'D:\Program Files\Tabbit Browser\Application\Tabbit Browser.exe',
        'F:\Program Files\Tabbit Browser\Application\Tabbit Browser.exe'
    )
    foreach ($candidate in $candidates) {
        if (Test-Path -LiteralPath $candidate) {
            return $candidate
        }
    }
    foreach ($base in @(
        'C:\Program Files (x86)\Microsoft\EdgeCore',
        'C:\Program Files\Microsoft\EdgeCore',
        'C:\Program Files (x86)\Microsoft\EdgeWebView\Application',
        'C:\Program Files\Microsoft\EdgeWebView\Application'
    )) {
        $candidate = Find-VersionedChromium -Base $base
        if ($candidate) {
            return $candidate
        }
    }
    return $null
}

$configPath = Resolve-RepoPath -Value $Config -DefaultValue 'Otonashi\config.local.yaml'
$renderer = Resolve-RepoPath -Value $GoRenderBin -DefaultValue 'bin\go-render.exe'
$otonashi = Resolve-RepoPath -Value $OtonashiBin -DefaultValue 'bin\otonashi.exe'
$logDir = Resolve-RepoPath -Value $LogDirectory -DefaultValue 'logs'
$renderEndpoint = ConvertTo-LoopbackEndpoint -Address $RenderAddr -Label '-RenderAddr'
$renderURL = $renderEndpoint.URL

if (-not (Test-Path -LiteralPath $configPath)) {
    throw "缺少配置文件：$configPath。"
}
if ($WebpageTimeout -gt 0) {
    Write-Warning '-WebpageTimeout 为兼容参数；当前 go-render 没有 -webpage-timeout 开关，本次不向子进程传递。'
}

# 先做冲突检测，避免 go build 覆盖正在运行的同路径二进制。
if (-not $NoRender) {
    $listeners = Get-PortListeners -Port $renderEndpoint.Port
    if ($listeners.Count -gt 0) {
        $owners = @()
        foreach ($listener in $listeners) {
            $owner = Get-Process -Id $listener.OwningProcess -ErrorAction SilentlyContinue
            if ($owner) {
                $owners += $owner
            }
        }
        $detail = if ($owners.Count -gt 0) { Format-Pids $owners } else { '未知进程' }
        throw "go-render 端口 $($renderEndpoint.Port) 已被占用：$detail。请先停止占用进程。"
    }
    $rendererInstances = @(Find-RepositoryProcesses -Name 'go-render.exe' -Executable $renderer)
    if ($rendererInstances.Count -gt 0) {
        throw "本仓 go-render.exe 已在运行：$(Format-Pids $rendererInstances)。请先停止。"
    }
}
$otonashiInstances = @(Find-RepositoryProcesses -Name 'otonashi.exe' -Executable $otonashi)
if ($otonashiInstances.Count -gt 0) {
    throw "本仓 otonashi.exe 已在运行：$(Format-Pids $otonashiInstances)。请先停止。"
}

New-Item -ItemType Directory -Force -Path (Split-Path -Parent $renderer), (Split-Path -Parent $otonashi) | Out-Null
if (-not $SkipBuild) {
    $goExecutable = if ($env:GOROOT -and (Test-Path -LiteralPath (Join-Path $env:GOROOT 'bin\go.exe'))) {
        Join-Path $env:GOROOT 'bin\go.exe'
    } else {
        $command = Get-Command go -ErrorAction SilentlyContinue
        if ($command) { $command.Source } else { $null }
    }
    if (-not $goExecutable) {
        throw '未找到 Go 工具链。请设置 GOROOT 或把 go.exe 加入 PATH，或使用 -SkipBuild。'
    }
    if (-not $NoRender) {
        Push-Location -LiteralPath (Join-Path $root 'go-render')
        try {
            & $goExecutable build -o $renderer ./cmd/renderer
            if ($LASTEXITCODE -ne 0) {
                throw "go-render 构建失败，退出码 $LASTEXITCODE。"
            }
        } finally {
            Pop-Location
        }
    }
    Push-Location -LiteralPath (Join-Path $root 'Otonashi')
    try {
        & $goExecutable build -o $otonashi ./cmd/Otonashi
        if ($LASTEXITCODE -ne 0) {
            throw "Otonashi 构建失败，退出码 $LASTEXITCODE。"
        }
    } finally {
        Pop-Location
    }
}

$requiredBins = @($otonashi)
if (-not $NoRender) {
    $requiredBins += $renderer
}
foreach ($path in $requiredBins) {
    if (-not (Test-Path -LiteralPath $path)) {
        throw "缺少可执行文件：$path。请先构建，或去掉 -SkipBuild。"
    }
}

$chromium = $null
if (-not $NoRender) {
    $chromium = Find-Chromium
    if (-not $chromium) {
        throw '未找到 Chromium/Chrome/Edge。请设置 CHROMIUM_PATH，或安装 Chrome/Edge。'
    }
}

New-Item -ItemType Directory -Force -Path $logDir | Out-Null
if ($KeepLogFiles -ge 1) {
    Cleanup-OldLogs -Directory $logDir -Keep $KeepLogFiles
}

$statusEndpoint = $null
$statusToUse = ''
if (-not [string]::IsNullOrWhiteSpace($StatusAddr)) {
    $statusToUse = $StatusAddr
} elseif (-not [string]::IsNullOrWhiteSpace($env:OTONASHI_STATUS_ADDR)) {
    $statusToUse = $env:OTONASHI_STATUS_ADDR
} else {
    $statusToUse = Get-ConfigStatusAddr -Path $configPath
}
if (-not [string]::IsNullOrWhiteSpace($statusToUse)) {
    $statusEndpoint = ConvertTo-LoopbackEndpoint -Address $statusToUse -Label 'observability.status_addr'
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$renderStdout = Join-Path $logDir "go-render-$stamp.log"
$renderStderr = Join-Path $logDir "go-render-$stamp.err.log"
$otonashiStdout = Join-Path $logDir "otonashi-$stamp.log"
$otonashiStderr = Join-Path $logDir "otonashi-$stamp.err.log"

$renderArguments = @(
    '-addr', ($renderEndpoint.Listen + ':' + $renderEndpoint.Port),
    '-chromium', "`"$chromium`"",
    '-concurrency', '2',
    '-queue-size', '16'
)
if (-not $NoRender -and $AllowWebpage) {
    if ($WebpageConcurrency -le 0) {
        $WebpageConcurrency = 2
    }
    $renderArguments += @('-allow-webpage', '-webpage-concurrency', "$WebpageConcurrency")
    if (-not [string]::IsNullOrWhiteSpace($WebpageProxy)) {
        $renderArguments += @('-webpage-proxy', $WebpageProxy)
    }
}

$renderProc = $null
$otonashiProc = $null
$success = $false
$exitCode = 0
$previousStatusEnv = $env:OTONASHI_STATUS_ADDR
try {
    if (-not $NoRender) {
        $renderProc = Start-LoggedProcess -FilePath $renderer -Arguments $renderArguments `
            -StdoutPath $renderStdout -StderrPath $renderStderr
        if (-not (Wait-Http200 -URL "$renderURL/healthz" -TimeoutSeconds 30 -Process $renderProc -Label 'go-render /healthz')) {
            throw "go-render /healthz 未在 30 秒内返回 200。日志：$renderStdout / $renderStderr"
        }
        if (-not (Wait-Http200 -URL "$renderURL/readyz" -TimeoutSeconds 30 -Process $renderProc -Label 'go-render /readyz')) {
            throw "go-render /readyz 未在 30 秒内返回 200。日志：$renderStdout / $renderStderr"
        }
    }

    if (-not [string]::IsNullOrWhiteSpace($StatusAddr)) {
        $env:OTONASHI_STATUS_ADDR = $StatusAddr
    }
    # 土块表情生成服务：默认随音无托管启动（memes.core 拉起 Python 子进程）。
    # 仅在本机 tools 目录存在时启用；已设置的环境变量优先，便于其他部署覆盖。
    $memeToolsRoot = Join-Path (Split-Path -Parent $root) 'tools'
    $memeServerScript = Join-Path $memeToolsRoot 'meme-server\official_server.py'
    $memeServerWorkDir = Join-Path $memeToolsRoot 'meme-generator-src'
    if ((Test-Path -LiteralPath $memeServerScript) -and (Test-Path -LiteralPath $memeServerWorkDir)) {
        if (-not $env:OTONASHI_MEMES_EMBED_SERVER) { $env:OTONASHI_MEMES_EMBED_SERVER = '1' }
        if (-not $env:OTONASHI_MEMES_SERVER_SCRIPT) { $env:OTONASHI_MEMES_SERVER_SCRIPT = $memeServerScript }
        if (-not $env:OTONASHI_MEMES_SERVER_WORKDIR) { $env:OTONASHI_MEMES_SERVER_WORKDIR = $memeServerWorkDir }
        if (-not $env:OTONASHI_MEMES_BASE_URL) { $env:OTONASHI_MEMES_BASE_URL = 'http://127.0.0.1:8000/memes/' }
        Write-Host "土块生成服务：随音无托管启动（$memeServerWorkDir）"
    }
    $otonashiArguments = @('-config', "`"$configPath`"")

    if ($Background) {
        $otonashiProc = Start-LoggedProcess -FilePath $otonashi -Arguments $otonashiArguments `
            -StdoutPath $otonashiStdout -StderrPath $otonashiStderr
        Start-Sleep -Milliseconds 1000
        if ($otonashiProc.HasExited) {
            throw "otonashi 启动后立即退出，退出码 $($otonashiProc.ExitCode)。日志：$otonashiStdout / $otonashiStderr"
        }
        if ($statusEndpoint) {
            if (-not (Wait-Http200 -URL "$($statusEndpoint.URL)/status" -TimeoutSeconds 30 -Process $otonashiProc -Label 'Otonashi /status')) {
                throw "Otonashi /status 未在 30 秒内返回 200。日志：$otonashiStdout / $otonashiStderr"
            }
        }
        $success = $true
        if ($renderProc) {
            Write-Host "go-render PID: $($renderProc.Id)"
            Write-Host "go-render stdout: $renderStdout"
            Write-Host "go-render stderr: $renderStderr"
        } else {
            Write-Host 'go-render: 已按 -NoRender 禁用'
        }
        Write-Host "otonashi PID: $($otonashiProc.Id)"
        Write-Host "otonashi stdout: $otonashiStdout"
        Write-Host "otonashi stderr: $otonashiStderr"
        if ($statusEndpoint) {
            Write-Host "status: $($statusEndpoint.URL)/status"
        }
        exit 0
    }

    if (-not $NoRender) {
        Write-Host "go-render 已就绪：$renderURL/readyz"
    }
    Write-Host "启动 Otonashi：$otonashi -config $configPath"
    & $otonashi -config $configPath
    $exitCode = $LASTEXITCODE
    $success = $true
}
finally {
    if (-not [string]::IsNullOrWhiteSpace($StatusAddr)) {
        if ($null -eq $previousStatusEnv) {
            Remove-Item Env:OTONASHI_STATUS_ADDR -ErrorAction SilentlyContinue
        } else {
            $env:OTONASHI_STATUS_ADDR = $previousStatusEnv
        }
    }
    if ($Background) {
        if (-not $success) {
            Stop-ProcessTree -Process $otonashiProc
            Stop-ProcessTree -Process $renderProc
        }
    } else {
        Stop-ProcessTree -Process $renderProc
    }
}

exit $exitCode
