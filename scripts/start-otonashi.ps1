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
#   -KeepEnvironmentProxy      保留继承的失效本机回环代理（默认启动前清除不可达的
#                              本机 HTTP_PROXY/HTTPS_PROXY/ALL_PROXY）
#   -DisableDefaultCNNoProxy   不合并默认国内站点 NO_PROXY 直连列表（默认合并到本次
#                              启动子进程的 NO_PROXY/no_proxy）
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
    [switch]$KeepEnvironmentProxy,
    [switch]$DisableDefaultCNNoProxy,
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

function Test-TcpEndpointOpen {
    param([string]$EndpointHost, [int]$Port, [int]$TimeoutMilliseconds = 300)
    $client = $null
    try {
        $client = [System.Net.Sockets.TcpClient]::new()
        $task = $client.ConnectAsync($EndpointHost, $Port)
        if (-not $task.Wait($TimeoutMilliseconds)) {
            return $false
        }
        return $client.Connected
    } catch {
        return $false
    } finally {
        if ($null -ne $client) {
            $client.Dispose()
        }
    }
}

function Get-LoopbackProxyEndpoint {
    param([string]$RawValue)
    if ([string]::IsNullOrWhiteSpace($RawValue)) {
        return $null
    }
    $candidate = $RawValue.Trim()
    if ($candidate -notmatch '^[A-Za-z][A-Za-z0-9+.-]*://') {
        $candidate = 'http://' + $candidate
    }
    $uri = $null
    if (-not [System.Uri]::TryCreate($candidate, [System.UriKind]::Absolute, [ref]$uri)) {
        return $null
    }
    if ($uri.Scheme -notin @('http', 'https', 'socks', 'socks5', 'socks5h')) {
        return $null
    }
    $endpointHost = $uri.DnsSafeHost
    if ($endpointHost -notin @('127.0.0.1', 'localhost', '::1')) {
        return $null
    }
    $defaultPort = switch ($uri.Scheme) {
        'https' { 443 }
        'socks' { 1080 }
        'socks5' { 1080 }
        'socks5h' { 1080 }
        default { 80 }
    }
    $endpointPort = if ($uri.Port -gt 0) { $uri.Port } else { $defaultPort }
    return [pscustomobject]@{
        Host = $endpointHost
        Port = $endpointPort
        Name = "${endpointHost}:${endpointPort}"
    }
}

# Shell/desktop launchers often leave a loopback proxy variable pointing at a
# stopped local proxy process (for example 127.0.0.1:7897). Only reject a
# loopback endpoint that refuses a quick TCP connection: remote proxies and
# locally configured, listening proxies remain untouched.
function Clear-DeadLoopbackProxyEnvironment {
    $deadNames = @()
    $deadEndpoints = @()
    $proxyVariables = [Environment]::GetEnvironmentVariables()
    foreach ($name in @($proxyVariables.Keys)) {
        if ([string]$name -notmatch '^(?i)(http_proxy|https_proxy|all_proxy)$') {
            continue
        }
        $endpoint = Get-LoopbackProxyEndpoint -RawValue ([string]$proxyVariables[$name])
        if ($null -eq $endpoint) {
            continue
        }
        if (Test-TcpEndpointOpen -EndpointHost $endpoint.Host -Port $endpoint.Port) {
            continue
        }
        $deadNames += [string]$name
        $deadEndpoints += $endpoint.Name
    }
    if ($deadNames.Count -eq 0) {
        return
    }
    foreach ($name in ($deadNames | Select-Object -Unique)) {
        Remove-Item -LiteralPath ("Env:" + $name) -ErrorAction SilentlyContinue
    }
    $summary = ($deadEndpoints | Select-Object -Unique) -join ', '
    Write-Host "检测到不可达的本机代理（$summary），已为本次启动清除失效的 HTTP_PROXY/HTTPS_PROXY/ALL_PROXY 环境变量（仅影响当前启动进程，不修改系统设置）。"
}

function Merge-NoProxyEntries {
    param(
        [string[]]$Existing = @(),
        [string[]]$Defaults = @()
    )
    $merged = [System.Collections.Generic.List[string]]::new()
    $seen = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
    foreach ($values in @($Existing, $Defaults)) {
        foreach ($value in $values) {
            if ($null -eq $value) {
                continue
            }
            foreach ($part in ([string]$value -split ',')) {
                $entry = $part.Trim()
                if ($entry.Length -eq 0) {
                    continue
                }
                if ($seen.Add($entry)) {
                    $merged.Add($entry)
                }
            }
        }
    }
    return $merged.ToArray()
}

# Go's net/http uses golang.org/x/net/http/httpproxy: bare domain entries
# match the domain and all subdomains, matching is case-insensitive, and
# multiple entries are comma-separated. Only the current PowerShell process
# environment is updated so this launch's otonashi/go-render children inherit
# it; the parent shell and system/user environment are never modified.
function Merge-DefaultCNNoProxyEnvironment {
    $defaults = @(
        'localhost', '127.0.0.1', '::1',
        'bilibili.com', 'b23.tv', 'bili2233.cn', 'bilivideo.com', 'hdslb.com',
        'xiaoheihe.cn', 'heybox.cn', 'max-c.com',
        'mihoyo.com', 'miyoushe.com', 'kurobbs.com',
        'douyin.com', 'iesdouyin.com', 'douyinpic.com', 'douyinvod.com', 'byteimg.com',
        'xiaohongshu.com', 'xhslink.com', 'xhscdn.com',
        'qq.com', 'qpic.cn', 'gtimg.cn', 'qlogo.cn',
        'weibo.com', 'weibo.cn', 'sinaimg.cn',
        'zhihu.com', 'zhimg.com',
        '163.com', '126.net', '163cn.tv',
        'baidu.com'
    )
    $existingValues = [System.Collections.Generic.List[string]]::new()
    foreach ($name in @('NO_PROXY', 'no_proxy')) {
        $value = [Environment]::GetEnvironmentVariable($name, 'Process')
        if (-not [string]::IsNullOrWhiteSpace($value)) {
            $existingValues.Add($value)
        }
    }
    $merged = @(Merge-NoProxyEntries -Existing $existingValues.ToArray() -Defaults $defaults)
    $joined = $merged -join ','
    [Environment]::SetEnvironmentVariable('NO_PROXY', $joined, 'Process')
    [Environment]::SetEnvironmentVariable('no_proxy', $joined, 'Process')
    Write-Host "已为本次启动合并默认国内 NO_PROXY 直连列表（共 $($merged.Count) 项，仅作用于子进程环境）。"
}

function Initialize-StartupProxyEnvironment {
    param(
        [switch]$KeepEnvironmentProxy,
        [switch]$DisableDefaultCNNoProxy
    )
    if (-not $KeepEnvironmentProxy) {
        Clear-DeadLoopbackProxyEnvironment
    }
    if (-not $DisableDefaultCNNoProxy) {
        Merge-DefaultCNNoProxyEnvironment
    }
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
        Where-Object { $_.Name -match '^(go-render|otonashi|meme-generator)-\d{8}-\d{6}(-\d{3})?(\.err)?\.log$' } |
        Sort-Object LastWriteTime -Descending
    if ($files.Count -le $Keep) {
        return
    }
    $files | Select-Object -Skip $Keep | Remove-Item -Force -ErrorAction SilentlyContinue
}

# Rotate-MemeGeneratorLog 归档超过阈值的托管子进程日志。meme-generator.log 由
# memes.core 托管的 Python 子进程持续追加，不带时间戳，因此不会被 Cleanup-OldLogs
# 匹配到；超过 5 MiB 时按时间戳改名成 meme-generator-yyyyMMdd-HHmmss.log，纳入
# 同一套保留份数管理。归档失败（文件仍被进程占用等）只告警，不阻断启动。
function Rotate-MemeGeneratorLog {
    param([string]$Directory, [int64]$MaxBytes = 5MB)
    if (-not (Test-Path -LiteralPath $Directory)) {
        return
    }
    $path = Join-Path $Directory 'meme-generator.log'
    if (-not (Test-Path -LiteralPath $path)) {
        return
    }
    try {
        $item = Get-Item -LiteralPath $path -ErrorAction Stop
    } catch {
        Write-Warning "土块生成服务日志读取失败，跳过归档：$($_.Exception.Message)"
        return
    }
    if ($item.Length -le $MaxBytes) {
        return
    }
    $archive = Join-Path $Directory ("meme-generator-{0}.log" -f (Get-Date -Format 'yyyyMMdd-HHmmss'))
    try {
        Move-Item -LiteralPath $path -Destination $archive -ErrorAction Stop
        Write-Host "土块生成服务日志已归档：$archive"
    } catch {
        Write-Warning "土块生成服务日志归档失败（可能仍被进程占用），本次保持原文件：$($_.Exception.Message)"
    }
}

# ConvertTo-ProcessArgument quotes one argument with the Windows command-line
# rules (backslash-doubling before a quote and at the closing quote). This keeps
# paths with spaces independent of how Start-Process happens to join string[].
function ConvertTo-ProcessArgument {
    param([string]$Value)
    if ([string]::IsNullOrEmpty($Value)) {
        return '""'
    }
    if ($Value -notmatch '[\s"]') {
        return $Value
    }
    $builder = [System.Text.StringBuilder]::new()
    [void]$builder.Append('"')
    $backslashes = 0
    foreach ($character in $Value.ToCharArray()) {
        if ($character -eq [char]'\') {
            $backslashes++
            continue
        }
        if ($character -eq [char]'"') {
            [void]$builder.Append(('\' * (($backslashes * 2) + 1)))
            [void]$builder.Append('"')
            $backslashes = 0
            continue
        }
        if ($backslashes -gt 0) {
            [void]$builder.Append(('\' * $backslashes))
            $backslashes = 0
        }
        [void]$builder.Append($character)
    }
    if ($backslashes -gt 0) {
        [void]$builder.Append(('\' * ($backslashes * 2)))
    }
    [void]$builder.Append('"')
    return $builder.ToString()
}

function Join-ProcessArguments {
    param([string[]]$ArgumentList)
    $quoted = foreach ($argument in $ArgumentList) {
        ConvertTo-ProcessArgument -Value $argument
    }
    return ($quoted -join ' ')
}

# Ensure-BreakawayInterop 编译一次 CreateProcessW 启动器：用
# CREATE_BREAKAWAY_FROM_JOB 拉起子进程，使其脱离宿主（例如桌面应用）的
# Job Object，宿主退出或自动更新时不会被级联终止。仅当宿主 Job 禁止
# breakaway 时 CreateProcessW 才返回 ERROR_ACCESS_DENIED，调用方再回退到
# 原有 Start-Process 路径。
function Ensure-BreakawayInterop {
    if ('OtonashiBreakawayLauncher' -as [type]) {
        return
    }
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
using Microsoft.Win32.SafeHandles;

public static class OtonashiBreakawayLauncher
{
    private const uint CREATE_BREAKAWAY_FROM_JOB = 0x01000000;
    private const uint CREATE_NEW_PROCESS_GROUP = 0x00000200;
    private const uint CREATE_NO_WINDOW = 0x08000000;
    private const uint STARTF_USESTDHANDLES = 0x00000100;
    private const uint GENERIC_WRITE = 0x40000000;
    private const uint GENERIC_READ = 0x80000000;
    private const uint FILE_SHARE_ALL = 0x00000001 | 0x00000002 | 0x00000004;
    private const uint CREATE_ALWAYS = 2;
    private const uint OPEN_EXISTING = 3;
    private const uint FILE_ATTRIBUTE_NORMAL = 0x80;

    [StructLayout(LayoutKind.Sequential)]
    private struct SECURITY_ATTRIBUTES
    {
        public int nLength;
        public IntPtr lpSecurityDescriptor;
        public bool bInheritHandle;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct STARTUPINFO
    {
        public int cb;
        public string lpReserved;
        public string lpDesktop;
        public string lpTitle;
        public int dwX;
        public int dwY;
        public int dwXSize;
        public int dwYSize;
        public int dwXCountChars;
        public int dwYCountChars;
        public int dwFillAttribute;
        public int dwFlags;
        public short wShowWindow;
        public short cbReserved2;
        public IntPtr lpReserved2;
        public IntPtr hStdInput;
        public IntPtr hStdOutput;
        public IntPtr hStdError;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct PROCESS_INFORMATION
    {
        public IntPtr hProcess;
        public IntPtr hThread;
        public int dwProcessId;
        public int dwThreadId;
    }

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern bool CreateProcessW(
        string lpApplicationName,
        StringBuilder lpCommandLine,
        IntPtr lpProcessAttributes,
        IntPtr lpThreadAttributes,
        bool bInheritHandles,
        uint dwCreationFlags,
        IntPtr lpEnvironment,
        string lpCurrentDirectory,
        ref STARTUPINFO lpStartupInfo,
        out PROCESS_INFORMATION lpProcessInformation);

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern SafeFileHandle CreateFileW(
        string lpFileName,
        uint dwDesiredAccess,
        uint dwShareMode,
        ref SECURITY_ATTRIBUTES lpSecurityAttributes,
        uint dwCreationDisposition,
        uint dwFlagsAndAttributes,
        IntPtr hTemplateFile);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool CloseHandle(IntPtr hObject);

    // Start 返回 Win32 错误码（0 表示成功）。日志句柄以 ReadWrite|Delete 共享
    // 模式打开，避免锁死日志读取与轮转；using 块在 CreateProcessW 返回后
    // 立即关闭父进程持有的句柄副本。
    public static int Start(string applicationName, string commandLine, string workingDirectory, string stdoutPath, string stderrPath, out int processId)
    {
        processId = 0;
        SECURITY_ATTRIBUTES security;
        security.nLength = Marshal.SizeOf(typeof(SECURITY_ATTRIBUTES));
        security.lpSecurityDescriptor = IntPtr.Zero;
        security.bInheritHandle = true;
        using (SafeFileHandle standardOutput = CreateFileW(stdoutPath, GENERIC_WRITE, FILE_SHARE_ALL, ref security, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, IntPtr.Zero))
        using (SafeFileHandle standardError = CreateFileW(stderrPath, GENERIC_WRITE, FILE_SHARE_ALL, ref security, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, IntPtr.Zero))
        using (SafeFileHandle standardInput = CreateFileW("NUL", GENERIC_READ, FILE_SHARE_ALL, ref security, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, IntPtr.Zero))
        {
            if (standardOutput.IsInvalid || standardError.IsInvalid || standardInput.IsInvalid)
            {
                int openError = Marshal.GetLastWin32Error();
                return openError == 0 ? -1 : openError;
            }
            STARTUPINFO startup = new STARTUPINFO();
            startup.cb = Marshal.SizeOf(typeof(STARTUPINFO));
            startup.dwFlags = (int)STARTF_USESTDHANDLES;
            startup.hStdInput = standardInput.DangerousGetHandle();
            startup.hStdOutput = standardOutput.DangerousGetHandle();
            startup.hStdError = standardError.DangerousGetHandle();
            PROCESS_INFORMATION info;
            bool ok = CreateProcessW(
                applicationName,
                new StringBuilder(commandLine),
                IntPtr.Zero,
                IntPtr.Zero,
                true,
                CREATE_BREAKAWAY_FROM_JOB | CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW,
                IntPtr.Zero,
                workingDirectory,
                ref startup,
                out info);
            if (!ok)
            {
                int launchError = Marshal.GetLastWin32Error();
                return launchError == 0 ? -1 : launchError;
            }
            processId = info.dwProcessId;
            CloseHandle(info.hThread);
            CloseHandle(info.hProcess);
            return 0;
        }
    }
}
'@
}

function Start-LoggedProcess {
    param(
        [string]$FilePath,
        [string[]]$Arguments,
        [string]$StdoutPath,
        [string]$StderrPath
    )
    # Build one command line explicitly. Passing a string[] to Start-Process
    # relies on its implicit join and embedded-quote handling, which is exactly
    # where a Chromium path containing spaces can lose its quoting boundary.
    $argumentLine = Join-ProcessArguments -ArgumentList $Arguments

    # 优先走 CreateProcessW + CREATE_BREAKAWAY_FROM_JOB：服务进程脱离父 Job
    # Object，宿主应用退出/自动更新时不会被级联终止。
    Ensure-BreakawayInterop
    $resolvedFilePath = [System.IO.Path]::GetFullPath($FilePath)
    $commandLine = '"' + $resolvedFilePath + '"'
    if (-not [string]::IsNullOrEmpty($argumentLine)) {
        $commandLine = $commandLine + ' ' + $argumentLine
    }
    $launchedProcessId = 0
    $launchError = [OtonashiBreakawayLauncher]::Start(
        $resolvedFilePath, $commandLine, $root, $StdoutPath, $StderrPath, [ref]$launchedProcessId)
    if ($launchError -eq 0) {
        return [System.Diagnostics.Process]::GetProcessById($launchedProcessId)
    }
    if ($launchError -ne 5) {
        throw "CreateProcessW 启动 $resolvedFilePath 失败，Win32 错误码 $launchError。"
    }
    # ERROR_ACCESS_DENIED：当前宿主 Job Object 禁止 breakaway（或其它权限
    # 限制），回退到原来的 Start-Process 路径，保证任何宿主环境下都能启动。
    Write-Warning "CreateProcessW 脱离 Job Object 被拒绝（Win32 5），回退到 Start-Process：$FilePath"
    return Start-Process -FilePath $FilePath -ArgumentList $argumentLine `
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

function Write-StartResult {
    param(
        [string]$Path,
        [int]$ExitCode,
        $OtonashiProcess,
        $GoRenderProcess,
        [string]$StatusURL,
        [bool]$Succeeded
    )
    if ([string]::IsNullOrWhiteSpace($Path)) {
        return
    }
    try {
        $directory = Split-Path -Parent $Path
        if ($directory -and -not (Test-Path -LiteralPath $directory)) {
            New-Item -ItemType Directory -Force -Path $directory | Out-Null
        }
        $otonashiPid = if ($OtonashiProcess) { $OtonashiProcess.Id } else { $null }
        $goRenderPid = if ($GoRenderProcess) { $GoRenderProcess.Id } else { $null }
        $statusValue = if ([string]::IsNullOrWhiteSpace($StatusURL)) { $null } else { $StatusURL }
        $payload = [ordered]@{
            exit_code     = $ExitCode
            success       = $Succeeded
            otonashi_pid  = $otonashiPid
            go_render_pid = $goRenderPid
            status_url    = $statusValue
            timestamp     = (Get-Date).ToString('yyyy-MM-ddTHH:mm:ssK')
        }
        $json = $payload | ConvertTo-Json -Depth 3
        [System.IO.File]::WriteAllText($Path, $json + [Environment]::NewLine, [System.Text.UTF8Encoding]::new($false))
    } catch {
        Write-Warning "写入启动结果失败：$($_.Exception.Message)"
    }
}

$logDir = Resolve-RepoPath -Value $LogDirectory -DefaultValue 'logs'
$resultPath = Join-Path $logDir 'start-result.json'
$renderProc = $null
$otonashiProc = $null
$statusEndpoint = $null
$statusURLValue = ''
$script:startResultWritten = $false

# Any terminating error (missing config, port conflict, health timeout, build
# failure) lands here after the main finally block has cleaned up. Record a
# nonzero result when the main finally did not already write one, then exit 1.
trap {
    $failureMessage = $_.Exception.Message
    if (-not $script:startResultWritten) {
        Write-StartResult -Path $resultPath -ExitCode 1 -OtonashiProcess $otonashiProc -GoRenderProcess $renderProc -StatusURL $statusURLValue -Succeeded $false
        $script:startResultWritten = $true
    }
    [Console]::Error.WriteLine($failureMessage)
    exit 1
}

$configPath = Resolve-RepoPath -Value $Config -DefaultValue 'Otonashi\config.local.yaml'
$renderer = Resolve-RepoPath -Value $GoRenderBin -DefaultValue 'bin\go-render.exe'
$otonashi = Resolve-RepoPath -Value $OtonashiBin -DefaultValue 'bin\otonashi.exe'
$renderEndpoint = ConvertTo-LoopbackEndpoint -Address $RenderAddr -Label '-RenderAddr'
$renderURL = $renderEndpoint.URL

if (-not (Test-Path -LiteralPath $configPath)) {
    throw "缺少配置文件：$configPath。"
}
if ($WebpageTimeout -gt 0) {
    Write-Warning '-WebpageTimeout 为兼容参数；当前 go-render 没有 -webpage-timeout 开关，本次不向子进程传递。'
}
Initialize-StartupProxyEnvironment -KeepEnvironmentProxy:$KeepEnvironmentProxy -DisableDefaultCNNoProxy:$DisableDefaultCNNoProxy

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
Rotate-MemeGeneratorLog -Directory $logDir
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
    $statusURLValue = "$($statusEndpoint.URL)/status"
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$renderStdout = Join-Path $logDir "go-render-$stamp.log"
$renderStderr = Join-Path $logDir "go-render-$stamp.err.log"
$otonashiStdout = Join-Path $logDir "otonashi-$stamp.log"
$otonashiStderr = Join-Path $logDir "otonashi-$stamp.err.log"

$renderArguments = @(
    '-addr', ($renderEndpoint.Listen + ':' + $renderEndpoint.Port),
    '-chromium', $chromium,
    '-concurrency', '2',
    '-queue-size', '16',
    # 保留历史大文档的兼容余量；音无原生 miao 玻璃卡只内联必要素材，
    # 独立满足 go-render 默认 4 MiB 请求预算，不依赖这个提升值。
    '-body-limit', '33554432'
)
# 保留 ADR 0017 的可选 file:// 能力：白名单根使受信静态文档及其
# 子资源都合法；原生 miao 卡片不再依赖临时 file:// 文档。
$miaoTempHtml = Join-Path $root 'mysy2\mysy2\home\SERVER2\TRSS_AllBot\TRSS-Yunzai'
if (Test-Path -LiteralPath $miaoTempHtml) {
    $renderArguments += @('-render-file-root', $miaoTempHtml)
}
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
    # 喵喵面板：资源根只读引用原 TRSS 角色元数据与图片（不修改 mysy2）。
    # 仅在本机元数据完整时启用；已设置的环境变量优先，便于其他部署覆盖。
    $miaoResourceRoot = Join-Path $root 'mysy2\mysy2\home\SERVER2\TRSS_AllBot\TRSS-Yunzai'
    $miaoMetadata = Join-Path $miaoResourceRoot 'plugins\miao-plugin\resources\meta-gs\character\data.json'
    $miaoMetadataSR = Join-Path $miaoResourceRoot 'plugins\miao-plugin\resources\meta-sr\character\data.json'
    $miaoLiangshiCalc = Join-Path $miaoResourceRoot 'plugins\liangshi-calc\package.json'
    if ((Test-Path -LiteralPath $miaoMetadata) -and (Test-Path -LiteralPath $miaoMetadataSR)) {
        if (-not $env:OTONASHI_MIAO_RESOURCE_ROOT) { $env:OTONASHI_MIAO_RESOURCE_ROOT = $miaoResourceRoot }
        Write-Host "喵喵面板：资源根 $miaoResourceRoot（音无原生玻璃卡与轻量内联渲染）"
        # Go 源码默认关闭 liangshi-calc；仅当本机存在只读规则且调用方未显式
        # 设置（'0'/'false' 等非空值均视为显式覆盖）时由启动脚本注入 1。
        if ((Test-Path -LiteralPath $miaoLiangshiCalc) -and -not $env:OTONASHI_MIAO_LIANGSHI_CALC) {
            $env:OTONASHI_MIAO_LIANGSHI_CALC = '1'
            Write-Host '喵喵面板：检测到本机 liangshi-calc，已自动设置 OTONASHI_MIAO_LIANGSHI_CALC=1（显式环境变量优先）'
        }
    }
    $otonashiArguments = @('-config', $configPath)

    if ($Background) {
        $otonashiProc = Start-LoggedProcess -FilePath $otonashi -Arguments $otonashiArguments `
            -StdoutPath $otonashiStdout -StderrPath $otonashiStderr
        Start-Sleep -Milliseconds 1000
        if ($otonashiProc.HasExited) {
            # GetProcessById 得到的 Process 在 .NET/PowerShell 上 ExitCode 可能为空；
            # 此处只影响报错文案，启动判定仍以 HasExited 为准。
            $earlyExitCode = $otonashiProc.ExitCode
            if ($null -eq $earlyExitCode) { $earlyExitCode = '未知' }
            throw "otonashi 启动后立即退出，退出码 $earlyExitCode。日志：$otonashiStdout / $otonashiStderr"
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
        Write-StartResult -Path $resultPath -ExitCode 0 -OtonashiProcess $otonashiProc -GoRenderProcess $renderProc -StatusURL $statusURLValue -Succeeded $true
        $script:startResultWritten = $true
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
    if (-not $script:startResultWritten) {
        $finalExit = $exitCode
        if (-not $success) {
            $finalExit = if ($exitCode -ne 0) { $exitCode } else { 1 }
        }
        Write-StartResult -Path $resultPath -ExitCode $finalExit -OtonashiProcess $otonashiProc -GoRenderProcess $renderProc -StatusURL $statusURLValue -Succeeded ($finalExit -eq 0)
        $script:startResultWritten = $true
    }
}

exit $exitCode
