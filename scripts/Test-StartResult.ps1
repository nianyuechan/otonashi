# Offline self-test for scripts/start-otonashi.ps1 start-result.json.
#
# Covers the missing-config and port-conflict failure paths (no service is
# started) and, when a Go toolchain is available, a harmless background stub
# that only sleeps so the -Background success path writes exit_code=0.
# No real QQ connection, config.local.yaml or live process is touched; tokens
# placed in the temporary config must never appear in output or the result.
$ErrorActionPreference = 'Stop'

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$startScript = Join-Path $scriptDir 'start-otonashi.ps1'
$pwshExe = Join-Path $PSHOME 'pwsh.exe'
if (-not (Test-Path -LiteralPath $pwshExe)) {
    $pwshExe = 'pwsh'
}

$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("start-result-selftest-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $tempRoot | Out-Null
$failures = New-Object System.Collections.Generic.List[string]
$results = New-Object System.Collections.Generic.List[string]

function Assert-True {
    param([bool]$Condition, [string]$Message)
    if (-not $Condition) {
        $script:failures.Add($Message)
    }
}

function Quote-Arg {
    param([string]$Value)
    if ($Value -match '[\s"]') {
        return '"' + ($Value -replace '"', '\"') + '"'
    }
    return $Value
}

function Read-TextShared {
    param([string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    try {
        $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
        try {
            $bytes = New-Object byte[] $stream.Length
            [void]$stream.Read($bytes, 0, $bytes.Length)
            $encoding = [Console]::OutputEncoding
            if ($null -eq $encoding) { $encoding = [System.Text.Encoding]::UTF8 }
            return $encoding.GetString($bytes)
        } finally {
            $stream.Dispose()
        }
    } catch {
        return ''
    }
}

function Invoke-StartScript {
    param([string[]]$Arguments)
    $stamp = [Guid]::NewGuid().ToString('N')
    $stdoutPath = Join-Path $tempRoot ("run-" + $stamp + ".out.log")
    $stderrPath = Join-Path $tempRoot ("run-" + $stamp + ".err.log")
    $line = ((@('-NoProfile', '-File', $startScript) + $Arguments) | ForEach-Object { Quote-Arg $_ }) -join ' '
    $process = Start-Process -FilePath $pwshExe -ArgumentList $line -PassThru -WindowStyle Hidden `
        -RedirectStandardOutput $stdoutPath -RedirectStandardError $stderrPath
    if (-not $process.WaitForExit(60000)) {
        $process.Kill()
        $script:failures.Add('start script did not exit within 60s')
    }
    # A detached background child may briefly keep the redirected file handle
    # open; share-read so the self-test can still inspect the script output.
    $output = (Read-TextShared $stdoutPath) + (Read-TextShared $stderrPath)
    return [pscustomobject]@{ ExitCode = $process.ExitCode; Output = $output }
}

function Read-ResultJson {
    param([string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) {
        $script:failures.Add("missing result file: $Path")
        return $null
    }
    $bytes = [System.IO.File]::ReadAllBytes($Path)
    $hasBom = $bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF
    Assert-True (-not $hasBom) "result file has UTF-8 BOM: $Path"
    $text = [System.Text.Encoding]::UTF8.GetString($bytes)
    try {
        return $text | ConvertFrom-Json
    } catch {
        $script:failures.Add("invalid JSON in $Path")
        return $null
    }
}

try {
    # 1. Missing config: nonzero exit and a failure result without PIDs.
    $log1 = Join-Path $tempRoot 'logs1'
    $missingConfig = Join-Path $tempRoot 'missing.yaml'
    $run1 = Invoke-StartScript -Arguments @('-Config', $missingConfig, '-LogDirectory', $log1, '-SkipBuild')
    Assert-True ($run1.ExitCode -ne 0) "missing-config exit code = $($run1.ExitCode), want nonzero"
    Assert-True ($run1.Output -match '缺少配置文件') 'missing-config message changed'
    $json1 = Read-ResultJson (Join-Path $log1 'start-result.json')
    if ($json1) {
        Assert-True ($json1.exit_code -eq $run1.ExitCode) "missing-config result exit_code=$($json1.exit_code) != process exit $($run1.ExitCode)"
        Assert-True ($null -eq $json1.otonashi_pid -and $null -eq $json1.go_render_pid) 'missing-config result recorded PIDs'
        Assert-True ($null -eq $json1.status_url) 'missing-config result recorded status_url'
        Assert-True ($null -ne $json1.timestamp) 'missing-config result missing timestamp'
        Assert-True (-not $json1.success) 'missing-config result marked success'
    }
    $results.Add("missing_config exit=$($run1.ExitCode)")

    # 2. Render port conflict: message unchanged, nonzero exit, token not leaked.
    $log2 = Join-Path $tempRoot 'logs2'
    $cfg2 = Join-Path $tempRoot 'config-selftest.yaml'
    $secretToken = 'SELFTEST-SECRET-TOKEN'
    $configText = @"
onebot:
  access_token: "$secretToken"
  url: "ws://127.0.0.1:9/"
storage:
  backend: sqlite
  path: "$(Join-Path $tempRoot 'state.sqlite')"
"@
    [System.IO.File]::WriteAllText($cfg2, $configText, [System.Text.UTF8Encoding]::new($false))
    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    try {
        $port = ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
        $run2 = Invoke-StartScript -Arguments @('-Config', $cfg2, '-LogDirectory', $log2, '-RenderAddr', "127.0.0.1:$port", '-SkipBuild')
    } finally {
        $listener.Stop()
    }
    Assert-True ($run2.ExitCode -ne 0) "port-conflict exit code = $($run2.ExitCode), want nonzero"
    Assert-True ($run2.Output -match '已被占用') 'port-conflict message changed'
    Assert-True (-not ($run2.Output -match [regex]::Escape($secretToken))) 'port-conflict output leaked config token'
    $resultPath2 = Join-Path $log2 'start-result.json'
    $json2 = Read-ResultJson $resultPath2
    if ($json2) {
        Assert-True ($json2.exit_code -eq $run2.ExitCode) "port-conflict result exit_code=$($json2.exit_code) != process exit $($run2.ExitCode)"
        Assert-True (-not $json2.success) 'port-conflict result marked success'
        Assert-True ($null -eq $json2.otonashi_pid -and $null -eq $json2.go_render_pid) 'port-conflict result recorded PIDs'
        Assert-True ($null -eq $json2.status_url) 'port-conflict result recorded status_url'
    }
    if (Test-Path -LiteralPath $resultPath2) {
        $rawResult2 = [System.IO.File]::ReadAllText($resultPath2)
        Assert-True (-not ($rawResult2 -match [regex]::Escape($secretToken))) 'result json leaked config token'
    }
    $results.Add("port_conflict exit=$($run2.ExitCode)")

    # 3. Optional background success path with a sleeping stub binary.
    $goExe = $null
    if ($env:GOROOT) {
        $candidate = Join-Path $env:GOROOT 'bin\go.exe'
        if (Test-Path -LiteralPath $candidate) { $goExe = $candidate }
    }
    if (-not $goExe) {
        $command = Get-Command go -ErrorAction SilentlyContinue
        if ($command) { $goExe = $command.Source }
    }
    if (-not $goExe) {
        $candidate = Join-Path (Split-Path -Parent (Split-Path -Parent $scriptDir)) 'tools\go\bin\go.exe'
        if (Test-Path -LiteralPath $candidate) { $goExe = $candidate }
    }
    if ($goExe) {
        $stubDir = Join-Path $tempRoot 'stub'
        New-Item -ItemType Directory -Force -Path $stubDir | Out-Null
        $stubSource = Join-Path $stubDir 'main.go'
        $stubExe = Join-Path $stubDir 'otonashi.exe'
        $stubText = "package main`n`nimport `"time`"`n`nfunc main() { time.Sleep(6 * time.Second) }`n"
        [System.IO.File]::WriteAllText($stubSource, $stubText, [System.Text.UTF8Encoding]::new($false))
        $previousModuleMode = $env:GO111MODULE
        $buildOutput = ''
        Push-Location -LiteralPath $stubDir
        try {
            $env:GO111MODULE = 'off'
            $buildOutput = & $goExe build -o $stubExe main.go 2>&1 | Out-String
        } finally {
            Pop-Location
            if ($null -eq $previousModuleMode) {
                Remove-Item Env:GO111MODULE -ErrorAction SilentlyContinue
            } else {
                $env:GO111MODULE = $previousModuleMode
            }
        }
        if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $stubExe)) {
            $results.Add('background_success SKIP (stub build failed)')
        } else {
            $log3 = Join-Path $tempRoot 'logs3'
            $run3 = Invoke-StartScript -Arguments @('-Background', '-NoRender', '-SkipBuild', '-OtonashiBin', $stubExe, '-Config', $cfg2, '-LogDirectory', $log3)
            $json3 = Read-ResultJson (Join-Path $log3 'start-result.json')
            try {
                Assert-True ($run3.ExitCode -eq 0) "background stub exit code = $($run3.ExitCode), want 0"
                if ($json3) {
                    Assert-True ($json3.exit_code -eq 0) "background exit_code=$($json3.exit_code), want 0"
                    Assert-True ([bool]$json3.success) 'background success flag false'
                    Assert-True ($null -eq $json3.go_render_pid) 'background -NoRender recorded go_render_pid'
                    Assert-True ($null -ne $json3.otonashi_pid) 'background result missing otonashi_pid'
                    if ($json3.otonashi_pid) {
                        $stubProcess = Get-Process -Id ([int]$json3.otonashi_pid) -ErrorAction SilentlyContinue
                        Assert-True ($null -ne $stubProcess) 'background result PID is not running'
                    }
                }
            } finally {
                if ($json3 -and $json3.otonashi_pid) {
                    Stop-Process -Id ([int]$json3.otonashi_pid) -Force -ErrorAction SilentlyContinue
                }
            }
            $results.Add("background_success exit=$($run3.ExitCode)")
        }
    } else {
        $results.Add('background_success SKIP (no Go toolchain found)')
    }
} finally {
    Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
}

if ($failures.Count -gt 0) {
    foreach ($failure in $failures) {
        [Console]::Error.WriteLine("FAIL: $failure")
    }
    [Console]::Error.WriteLine('start-result self-test FAILED')
    exit 1
}
foreach ($line in $results) {
    Write-Host "PASS: $line"
}
Write-Host 'start-result self-test PASSED'
exit 0
