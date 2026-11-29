# Otonashi 一键联调启动脚本（Windows PowerShell）
#
# 用法：在仓库根目录双击 scripts\start-otonashi.bat，或手动运行：
#   powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File .\scripts\start-otonashi.ps1
#   需要网页检查能力时追加 -AllowWebpage；默认不向 go-render 追加 -allow-webpage。
#   需要经本地上游代理出站时追加 -WebpageProxy http://127.0.0.1:7897；
#   仅在 -AllowWebpage 且值非空时向 go-render 追加 -webpage-proxy。
#   -WebpageConcurrency 控制网页池并发；-AllowWebpage 时默认 2。
#
# 行为：先启动 bin\go-render.exe，轮询 /readyz 直至 HTTP 200（最多 15 秒），
# 再启动 bin\otonashi.exe -config Otonashi\config.local.yaml。
# Otonashi 退出或脚本被中断时，会清理本次启动的 go-render 进程树。

param(
    [switch]$AllowWebpage,
    [string]$WebpageProxy = '',
    [int]$WebpageConcurrency = 0
)

$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $root
$renderer = Join-Path $root 'bin\go-render.exe'
$otonashi = Join-Path $root 'bin\otonashi.exe'
$configPath = Join-Path $root 'Otonashi\config.local.yaml'
$renderAddr = '127.0.0.1:18080'
$renderURL = "http://$renderAddr"
$renderLogDir = Join-Path $root 'bin\logs'
$renderStdout = Join-Path $renderLogDir 'go-render.stdout.log'
$renderStderr = Join-Path $renderLogDir 'go-render.stderr.log'

function Find-Chromium {
    if ($env:CHROMIUM_PATH -and (Test-Path -LiteralPath $env:CHROMIUM_PATH)) {
        return $env:CHROMIUM_PATH
    }
    $candidates = @(
        'C:\Program Files\Google\Chrome\Application\chrome.exe',
        'C:\Program Files (x86)\Google\Chrome\Application\chrome.exe',
        'C:\Program Files\Microsoft\Edge\Application\msedge.exe',
        'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe',
        'C:\Program Files\Chromium\Application\chrome.exe'
    )
    foreach ($candidate in $candidates) {
        if (Test-Path -LiteralPath $candidate) {
            return $candidate
        }
    }
    return $null
}

foreach ($path in @($renderer, $otonashi, $configPath)) {
    if (-not (Test-Path -LiteralPath $path)) {
        throw "缺少文件：$path。请先执行 go build 生成 bin 产物并准备 config.local.yaml。"
    }
}

if ((Get-Content -LiteralPath $configPath -Raw) -match 'replace-with-onebot-access-token') {
    Write-Warning 'config.local.yaml 的 access_token 仍是示例占位符；若 OneBot 返回 401，请先替换成本机 SnowLuma 的真实 token。'
}

$listener = Get-NetTCPConnection -State Listen -LocalPort 18080 -ErrorAction SilentlyContinue
if ($listener) {
    throw "端口 18080 已被占用，go-render 无法启动。请先停止占用进程，或修改本脚本与 config.local.yaml 的 render.url。"
}

$chromium = Find-Chromium
if (-not $chromium) {
    throw "未找到 Chromium/Chrome/Edge。请设置 CHROMIUM_PATH，或安装 Chrome/Edge。"
}

New-Item -ItemType Directory -Force -Path $renderLogDir | Out-Null
Remove-Item -LiteralPath $renderStdout, $renderStderr -Force -ErrorAction SilentlyContinue

$renderArguments = @(
    '-addr', $renderAddr,
    '-chromium', "`"$chromium`"",
    '-concurrency', '2',
    '-queue-size', '16'
)
if ($AllowWebpage) {
    $renderArguments += '-allow-webpage'
    if ($WebpageConcurrency -le 0) {
        $WebpageConcurrency = 2
    }
    $renderArguments += @('-webpage-concurrency', "$WebpageConcurrency")
    if (-not [string]::IsNullOrWhiteSpace($WebpageProxy)) {
        $renderArguments += @('-webpage-proxy', $WebpageProxy)
    }
}
$renderProc = Start-Process -FilePath $renderer -ArgumentList $renderArguments `
    -RedirectStandardOutput $renderStdout -RedirectStandardError $renderStderr `
    -WindowStyle Hidden -PassThru

$renderExitCode = 0
try {
    $ready = $false
    for ($attempt = 0; $attempt -lt 30; $attempt++) {
        if ($renderProc.HasExited) {
            Write-Host "go-render 提前退出，退出码 $($renderProc.ExitCode)。"
            break
        }
        try {
            $response = Invoke-WebRequest -Uri "$renderURL/readyz" -UseBasicParsing -TimeoutSec 2
            if ($response.StatusCode -eq 200) {
                $ready = $true
                break
            }
        } catch {
            # 启动期间 503/连接拒绝属于正常状态，继续轮询。
        }
        Start-Sleep -Milliseconds 500
    }

    if (-not $ready) {
        Write-Host "go-render 在 15 秒内未通过 /readyz 检查。日志：$renderStdout"
        if (Test-Path -LiteralPath $renderStdout) {
            Get-Content -LiteralPath $renderStdout -Tail 20
        }
        if (Test-Path -LiteralPath $renderStderr) {
            Get-Content -LiteralPath $renderStderr -Tail 20
        }
        throw "go-render 未就绪，停止启动 Otonashi。"
    }

    Write-Host "go-render 已就绪：$renderURL/readyz"
    Write-Host "启动 Otonashi：$otonashi -config $configPath"
    & $otonashi -config $configPath
    $renderExitCode = $LASTEXITCODE
}
finally {
    if ($renderProc -and -not $renderProc.HasExited) {
        & taskkill.exe /PID $renderProc.Id /T /F 2>$null | Out-Null
    }
}

exit $renderExitCode
