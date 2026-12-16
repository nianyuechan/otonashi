[CmdletBinding()]
param(
    [string]$GoExecutable,
    [string]$CacheRoot,
    [switch]$Race,
    [int]$Parallelism = 1,
    [ValidateSet('Fast', 'Full')]
    [string]$Level = 'Full'
)

$ErrorActionPreference = 'Stop'
if ($Parallelism -lt 1) {
    throw 'Parallelism 必须大于 0。'
}
if ($Level -eq 'Fast' -and $Race) {
    throw 'Fast 门禁不运行 go test，因此不支持 -Race；需要竞态检测请用 -Level Full -Race。'
}
$projectRoot = Split-Path -Parent $PSScriptRoot
$workspaceParent = Split-Path -Parent $projectRoot
# Go 工具链解析顺序：显式参数 > 环境变量 > 本机工作区自带 > PATH。
# 前三档保证本机行为不变；最后一档让 CI（如 GitHub Actions 的 windows-latest）
# 在没有 G 盘、没有 tools\go 的环境里也能直接跑。
if (-not $GoExecutable) { $GoExecutable = $env:YZGO_GO_BIN }
if (-not $GoExecutable) {
    $bundledGo = Join-Path $workspaceParent 'tools\go\bin\go.exe'
    if (Test-Path -LiteralPath $bundledGo -PathType Leaf) { $GoExecutable = $bundledGo }
}
if (-not $GoExecutable) {
    $goOnPath = Get-Command go.exe -ErrorAction SilentlyContinue
    if ($goOnPath) { $GoExecutable = $goOnPath.Source }
}
if (-not $GoExecutable) {
    throw '找不到 Go 工具链：请用 -GoExecutable 或环境变量 YZGO_GO_BIN 指定 go.exe，或确保 go 在 PATH 中。'
}
if (-not (Test-Path -LiteralPath $GoExecutable -PathType Leaf)) {
    throw "指定的 Go 工具链不存在：$GoExecutable"
}
# 缓存根解析顺序：显式参数 > 环境变量 > CI 临时目录 > 本机工作区父目录。
# 本机仍落在 G 盘工作区；CI 落到 RUNNER_TEMP，避免写只读或随机路径。
if (-not $CacheRoot -and $env:YZGO_CACHE_ROOT) { $CacheRoot = $env:YZGO_CACHE_ROOT }
if (-not $CacheRoot -and $env:RUNNER_TEMP) { $CacheRoot = $env:RUNNER_TEMP }
if (-not $CacheRoot) { $CacheRoot = $workspaceParent }
$gofmt = Join-Path (Split-Path -Parent $GoExecutable) 'gofmt.exe'
if (-not (Test-Path -LiteralPath $gofmt -PathType Leaf)) {
    throw 'Go 工具链目录中缺少 gofmt.exe。'
}

$cacheEnvironment = @{
    GOPATH = Join-Path $CacheRoot 'gopath'
    GOCACHE = Join-Path $CacheRoot 'gocache'
    GOMODCACHE = Join-Path $CacheRoot 'gopath\pkg\mod'
    GOTMPDIR = Join-Path $CacheRoot 'gotmp'
    TEMP = Join-Path $CacheRoot 'gotmp'
    TMP = Join-Path $CacheRoot 'gotmp'
}
$previousEnvironment = @{}
foreach ($name in $cacheEnvironment.Keys) {
    $previousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

$head = 'unknown'
$gitCommand = $null
$git = Get-Command git.exe -ErrorAction SilentlyContinue
if ($git) {
    $gitCommand = $git.Source
}
else {
    $gitCandidate = 'C:\Program Files\Git\cmd\git.exe'
    if (Test-Path -LiteralPath $gitCandidate -PathType Leaf) { $gitCommand = $gitCandidate }
}
if ($gitCommand) {
    $head = & $gitCommand -C $projectRoot rev-parse --short HEAD 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $head) { $head = 'unknown' }
}
$verificationStartedAt = Get-Date
Write-Host "验证 Level=$Level HEAD=$head 开始时间=$($verificationStartedAt.ToString('s'))"
if ($Level -eq 'Fast') {
    Write-Host 'Fast 门禁：gofmt + build + vet（不运行 go test；收口请用 -Level Full）'
}

function Invoke-GoCheck {
    param([string[]]$Arguments)
    & $GoExecutable @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Go 验证失败：$($Arguments -join ' ')，退出码 $LASTEXITCODE"
    }
}

# 只回收本次验证独占的构建输出目录：目标必须恰好位于指定父目录下一层，父目录
# 与目标都不能是重解析点。任何一项不满足就拒绝删除并抛错，宁可留下现场也不穿过
# junction 误删别的目录。
function Remove-BuildOutputDirectory {
    param([string]$Directory, [string]$Root)
    $fullDirectory = [IO.Path]::GetFullPath($Directory)
    $fullRoot = [IO.Path]::GetFullPath($Root)
    $parent = Split-Path -Parent $fullDirectory
    if (-not $parent -or -not ($parent.TrimEnd('\') -ieq $fullRoot.TrimEnd('\'))) {
        throw "拒绝回收：$fullDirectory 不是 $fullRoot 的直接子目录。"
    }
    if ((Split-Path -Leaf $fullDirectory) -notmatch '^build-\d{8}-\d{6}-[0-9a-f]{8}$') {
        throw "拒绝回收：$fullDirectory 不符合本次验证的运行目录命名。"
    }
    foreach ($path in @($fullRoot, $fullDirectory)) {
        if (-not (Test-Path -LiteralPath $path)) { continue }
        $item = Get-Item -LiteralPath $path -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw "拒绝回收：$path 是重解析点。"
        }
    }
    # 目标目录由本脚本创建、只应包含 go build 写出的可执行文件；若出现子级
    # 重解析点（例如别的进程放进来的 junction），递归删除可能穿过它，直接拒绝。
    foreach ($child in @(Get-ChildItem -LiteralPath $fullDirectory -Force)) {
        if ($child.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw "拒绝回收：$($child.FullName) 是重解析点。"
        }
    }
    Remove-Item -LiteralPath $fullDirectory -Recurse -Force
}

$failureCode = 0
$failureMessage = $null
$cleanupFailure = $null
$buildOutputRoot = $null
$buildOutputDirectory = $null
$verificationFinishedAt = $null
try {
    foreach ($name in $cacheEnvironment.Keys) {
        New-Item -ItemType Directory -Path $cacheEnvironment[$name] -Force | Out-Null
        [Environment]::SetEnvironmentVariable($name, $cacheEnvironment[$name], 'Process')
    }
    # 每轮验证使用一次性输出目录，所有 go build 产物只落在
    # gotmp\build-output\<runId>。以前直接 `go build ./...` 会把 bench 的
    # sqlite-diag.exe 写回源码目录，每次门禁都得人工清理，还会让工作区变脏。
    $buildOutputRoot = Join-Path $cacheEnvironment['GOTMPDIR'] 'build-output'
    $runId = 'build-' + $verificationStartedAt.ToString('yyyyMMdd-HHmmss') + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
    $buildOutputDirectory = Join-Path $buildOutputRoot $runId
    New-Item -ItemType Directory -Path $buildOutputDirectory -Force | Out-Null
    Write-Host "构建输出目录：$buildOutputDirectory（验证结束后回收）"
    foreach ($module in @('Otonashi', 'go-render', 'bench', 'bench/tools/sqlite-diag')) {
        Write-Host "正在验证 $module"
        Push-Location (Join-Path $projectRoot $module)
        try {
            $sourceFiles = @(Get-ChildItem -Recurse -File -Filter '*.go' | ForEach-Object { $_.FullName })
            $unformatted = @()
            # A repository-wide gofmt call can exceed the Windows 32K command
            # line once the module grows; keep each native invocation bounded.
            for ($offset = 0; $offset -lt $sourceFiles.Count; $offset += 200) {
                $end = [Math]::Min($offset + 199, $sourceFiles.Count - 1)
                $batch = @($sourceFiles[$offset..$end])
                $batchUnformatted = @(& $gofmt -l @batch)
                if ($LASTEXITCODE -ne 0) {
                    throw '格式检查执行失败。'
                }
                $unformatted += $batchUnformatted
            }
            if ($unformatted.Count -gt 0) {
                throw "存在未格式化的 Go 文件：$($unformatted -join ', ')"
            }
            # 包级期限 120s：本机存在 ~30s 机器级 IO 停滞，60s 对 app/storage 等
            # 已知 ~30-40s 的并行测试包余量不足；应用预算与测试自身期限不变。
            if ($Level -eq 'Full') {
                Invoke-GoCheck -Arguments @('test', '-p', "$Parallelism", './...', '-count=1', '-timeout=120s')
            }
            # 有 main 包才需要 -o 目录；纯库模块传 -o 会被 go 以
            # “no main packages to build”拒绝。四模块当前都有 main 包，
            # 这里仍显式判断，避免以后模块调整时门禁莫名失败。
            $mainPackages = @(& $GoExecutable list -f '{{if eq .Name "main"}}{{.ImportPath}}{{end}}' ./...)
            if ($LASTEXITCODE -ne 0) {
                throw "go list 失败，退出码 $LASTEXITCODE"
            }
            if ($mainPackages.Count -gt 0) {
                Invoke-GoCheck -Arguments @('build', '-p', "$Parallelism", '-o', $buildOutputDirectory, './...')
            }
            else {
                Invoke-GoCheck -Arguments @('build', '-p', "$Parallelism", './...')
            }
            Invoke-GoCheck -Arguments @('vet', '-p', "$Parallelism", './...')
            if ($Race) {
                Invoke-GoCheck -Arguments @('test', '-race', '-p', "$Parallelism", './...', '-count=1', '-timeout=120s')
            }
        }
        finally {
            Pop-Location
        }
    }
}
catch {
    # 原生命令的退出码优先于统一的 1：重定向、管道和后续 Write-Host 都不能
    # 覆盖它，这样 Verify-All 可以把子脚本的非零状态原样传给调用方。
    $failureCode = 1
    if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) {
        $failureCode = [int]$LASTEXITCODE
    }
    $failureMessage = $_.Exception.Message
}
finally {
    $verificationFinishedAt = Get-Date
    # 回收只针对本次创建的目录：成功、编译失败、其他阶段失败都执行；清理失败
    # 只记录，不改写上面的原始失败码，但也绝不让本轮显示为 PASS。
    try {
        if ($buildOutputDirectory -and (Test-Path -LiteralPath $buildOutputDirectory)) {
            Remove-BuildOutputDirectory -Directory $buildOutputDirectory -Root $buildOutputRoot
            Write-Host "构建输出已回收：$buildOutputDirectory"
        }
        elseif ($buildOutputDirectory) {
            Write-Host "构建输出目录不存在，无需回收：$buildOutputDirectory"
        }
    }
    catch {
        $cleanupFailure = $_.Exception.Message
        Write-Host "构建输出回收失败：$cleanupFailure"
    }
    finally {
        foreach ($name in $previousEnvironment.Keys) {
            [Environment]::SetEnvironmentVariable($name, $previousEnvironment[$name], 'Process')
        }
    }
}
if ($failureCode -ne 0) {
    $suffix = ''
    if ($cleanupFailure) { $suffix = "；构建输出回收失败：$cleanupFailure" }
    Write-Host "验证失败：$failureMessage 退出码=$failureCode$suffix"
}
elseif ($cleanupFailure) {
    $failureCode = 1
    Write-Host "验证失败：构建输出回收失败：$cleanupFailure 退出码=1"
}
else {
    $elapsed = [math]::Round(($verificationFinishedAt - $verificationStartedAt).TotalSeconds, 2)
    Write-Host "$Level 门禁通过（Otonashi、go-render、bench、bench/tools/sqlite-diag）。HEAD=$head 用时=${elapsed}s 退出码=0"
}
exit $failureCode
