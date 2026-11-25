<#
.SYNOPSIS
Exercises the card acceptance Git preflight without exporting or rendering cards.
.DESCRIPTION
Git faults are isolated to child process environments. The real repository is
never modified. A tiny local Git shim covers each query independently; an
invalid GOFLAGS sentinel stops cases that successfully pass the Git preflight.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$ChromiumPath,
    [Parameter(Mandatory = $true)][string]$OutputDirectory,
    [string]$GoExecutable,
    [string]$CacheRoot
)

$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
$workspaceParent = Split-Path -Parent $projectRoot
if (-not $GoExecutable) { $GoExecutable = Join-Path $workspaceParent 'tools\go\bin\go.exe' }
if (-not $CacheRoot) { $CacheRoot = $workspaceParent }
if (-not [IO.Path]::IsPathRooted($OutputDirectory)) { throw 'OutputDirectory must be absolute.' }
$OutputDirectory = [IO.Path]::GetFullPath($OutputDirectory)
if ((Test-Path -LiteralPath $OutputDirectory) -and @(Get-ChildItem -LiteralPath $OutputDirectory -Force).Count -gt 0) {
    throw "Refusing to overwrite nonempty evidence: $OutputDirectory"
}
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null
$pwshCommand = (Get-Command pwsh.exe -ErrorAction Stop).Source
$gitCommand = (Get-Command git.exe -ErrorAction Stop).Source
$head = (& $gitCommand -C $projectRoot rev-parse HEAD | Out-String).Trim()
if ($LASTEXITCODE -ne 0 -or -not $head) { throw 'Cannot record real HEAD.' }
$status = @(& $gitCommand -C $projectRoot status --porcelain)
if ($LASTEXITCODE -ne 0) { throw 'Cannot record real worktree state.' }
$environment = @{
    GOROOT = Split-Path -Parent (Split-Path -Parent $GoExecutable)
    GOPATH = Join-Path $CacheRoot 'gopath'
    GOMODCACHE = Join-Path $CacheRoot 'gopath\pkg\mod'
    GOCACHE = Join-Path $CacheRoot 'gocache'
    GOTMPDIR = Join-Path $CacheRoot 'gotmp'
    TEMP = Join-Path $CacheRoot 'gotmp'
    TMP = Join-Path $CacheRoot 'gotmp'
    GOTOOLCHAIN = 'local'
}
foreach ($name in @('GOPATH', 'GOMODCACHE', 'GOCACHE', 'GOTMPDIR')) {
    New-Item -ItemType Directory -Path $environment[$name] -Force | Out-Null
}

function Invoke-Child {
    param([string]$Executable, [string[]]$Arguments, [hashtable]$Overrides, [string]$LogPrefix)
    $start = Get-Date
    $psi = [Diagnostics.ProcessStartInfo]::new($Executable)
    $psi.WorkingDirectory = $projectRoot
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    foreach ($argument in $Arguments) { $psi.ArgumentList.Add($argument) }
    foreach ($name in $environment.Keys) { $psi.Environment[$name] = $environment[$name] }
    foreach ($name in @('GIT_DIR', 'GIT_WORK_TREE', 'GOFLAGS', 'OTONASHI_TEST_GIT_QUERY', 'OTONASHI_TEST_GIT_BEHAVIOR', 'OTONASHI_TEST_GIT_DIRTY')) {
        $psi.Environment.Remove($name) | Out-Null
    }
    foreach ($name in $Overrides.Keys) { $psi.Environment[$name] = $Overrides[$name] }
    $process = [Diagnostics.Process]::Start($psi)
    try {
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        $process.WaitForExit()
        $stdout.GetAwaiter().GetResult() | Set-Content -LiteralPath ($LogPrefix + '.stdout.log') -Encoding utf8
        $stderr.GetAwaiter().GetResult() | Set-Content -LiteralPath ($LogPrefix + '.stderr.log') -Encoding utf8
        $record = [ordered]@{
            executable = $Executable; arguments = $Arguments; environment_overrides = $Overrides
            exit_code = $process.ExitCode; started_at = $start.ToString('o')
            duration_seconds = [math]::Round(((Get-Date) - $start).TotalSeconds, 3)
        }
        $record | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath ($LogPrefix + '.json') -Encoding utf8
        return $record
    }
    finally { $process.Dispose() }
}

$shimSource = @'
package main

import (
    "fmt"
    "os"
)

func main() {
    args := os.Args[1:]
    if len(args) < 3 || args[0] != "-C" { os.Exit(91) }
    args = args[2:]
    query := ""
    switch {
    case len(args) == 2 && args[0] == "rev-parse" && args[1] == "HEAD": query = "head"
    case len(args) == 3 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" && args[2] == "HEAD": query = "branch"
    case len(args) == 2 && args[0] == "status" && args[1] == "--porcelain": query = "status"
    default: os.Exit(92)
    }
    if query == os.Getenv("OTONASHI_TEST_GIT_QUERY") {
        switch os.Getenv("OTONASHI_TEST_GIT_BEHAVIOR") {
        case "fail": fmt.Fprintln(os.Stderr, "simulated Git", query, "failure"); os.Exit(128)
        case "silent-fail": os.Exit(128)
        case "empty": return
        }
    }
    switch query {
    case "head": fmt.Println(os.Getenv("OTONASHI_TEST_GIT_HEAD"))
    case "branch": fmt.Println("fixture-branch")
    case "status": if os.Getenv("OTONASHI_TEST_GIT_DIRTY") == "1" { fmt.Println(" M fixture.txt") }
    }
}
'@
$shimSourcePath = Join-Path $OutputDirectory 'git-shim.go'
[IO.File]::WriteAllText($shimSourcePath, $shimSource, [Text.UTF8Encoding]::new($false))
$temporaryRoot = [IO.Path]::GetFullPath((Join-Path $environment['GOTMPDIR'] ('card-git-test-' + [guid]::NewGuid().ToString('N'))))
$cases = [Collections.Generic.List[object]]::new()
$started = Get-Date
$failure = $null
$cleanup = $null
try {
    New-Item -ItemType Directory -Path $temporaryRoot -ErrorAction Stop | Out-Null
    $build = Invoke-Child -Executable $GoExecutable -Arguments @('build', '-p', '1', '-o', (Join-Path $temporaryRoot 'git.exe'), $shimSourcePath) -Overrides @{} -LogPrefix (Join-Path $OutputDirectory 'shim-build')
    if ($build.exit_code -ne 0) { throw 'Git shim build failed; see shim-build logs.' }
    $specs = [Collections.Generic.List[object]]::new()
    foreach ($allow in @($false, $true)) {
        $suffix = if ($allow) { '-allow-dirty' } else { '' }
        $specs.Add(@{name="real-invalid-git-dir$suffix"; real=$true; allow=$allow; query='head'; behavior='fail'; expected_exit=128})
        foreach ($query in @('head', 'branch', 'status')) {
            $specs.Add(@{name="$query-failure$suffix"; allow=$allow; query=$query; behavior='fail'; expected_exit=128})
        }
        foreach ($query in @('head', 'branch')) {
            $specs.Add(@{name="$query-empty$suffix"; allow=$allow; query=$query; behavior='empty'; expected_exit=1})
        }
    }
    $specs.Add(@{name='status-silent-failure'; allow=$true; query='status'; behavior='silent-fail'; expected_exit=128})
    $specs.Add(@{name='clean-preflight'; continue=$true; expected_state='clean'})
    $specs.Add(@{name='dirty-rejected'; dirty=$true; expected_exit=1; expected_state='dirty (1 paths)'})
    $specs.Add(@{name='dirty-allowed'; dirty=$true; allow=$true; continue=$true; expected_state='dirty (1 paths)'})
    foreach ($spec in $specs) {
        $caseRoot = Join-Path $OutputDirectory $spec.name
        New-Item -ItemType Directory -Path $caseRoot -ErrorAction Stop | Out-Null
        $overrides = @{GOFLAGS='-otonashi-stop-before-tests'}
        if ($spec.real) {
            $overrides['GIT_DIR'] = Join-Path $caseRoot 'nonexistent.git'
        }
        else {
            $overrides['PATH'] = $temporaryRoot + [IO.Path]::PathSeparator + $env:PATH
            $overrides['OTONASHI_TEST_GIT_HEAD'] = $head
            $overrides['OTONASHI_TEST_GIT_QUERY'] = [string]$spec.query
            $overrides['OTONASHI_TEST_GIT_BEHAVIOR'] = [string]$spec.behavior
            $overrides['OTONASHI_TEST_GIT_DIRTY'] = if ($spec.dirty) { '1' } else { '0' }
        }
        $arguments = @('-NoProfile', '-File', (Join-Path $PSScriptRoot 'Verify-CardRenders.ps1'), '-ChromiumPath', $ChromiumPath, '-OutputDirectory', (Join-Path $caseRoot 'acceptance'), '-GoExecutable', $GoExecutable, '-CacheRoot', $CacheRoot)
        if ($spec.allow) { $arguments += '-AllowDirty' }
        $child = Invoke-Child -Executable $pwshCommand -Arguments $arguments -Overrides $overrides -LogPrefix (Join-Path $caseRoot 'external')
        $record = Get-Content -LiteralPath (Join-Path $caseRoot 'acceptance\run.json') -Raw | ConvertFrom-Json
        $log = Get-Content -LiteralPath (Join-Path $caseRoot 'acceptance\logs\run.log') -Raw
        if ($child.exit_code -eq 0 -or $record.status -ne 'FAIL' -or $child.exit_code -ne $record.exit_code) { throw "$($spec.name): expected recorded nonzero child exit." }
        if ($spec.expected_exit -and $child.exit_code -ne $spec.expected_exit) { throw "$($spec.name): exit=$($child.exit_code), expected=$($spec.expected_exit)." }
        if ($spec.continue) {
            if ($log -notmatch '\[go test\]' -or $record.failure -notmatch 'export-logier-help') { throw "$($spec.name): did not reach the deliberate Go sentinel." }
            $goLog = Get-Content -LiteralPath (Join-Path $caseRoot 'acceptance\logs\export-logier-help.log') -Raw
            if ($goLog -notmatch 'otonashi-stop-before-tests') { throw "$($spec.name): Go sentinel missing." }
        }
        elseif ($log -match '\[go test\]') { throw "$($spec.name): entered Go test after rejected preflight." }
        if ($spec.query) {
            if ($record.worktree -ne 'unknown' -or $record.failure -notmatch ("Git 查询 " + $spec.query)) { throw "$($spec.name): Git failure did not retain unknown worktree and query diagnosis." }
            $diagnostic = Join-Path $caseRoot ("acceptance\logs\git-$($spec.query).stderr.log")
            if (-not (Test-Path -LiteralPath $diagnostic)) { throw "$($spec.name): missing stderr evidence." }
            if ($spec.behavior -eq 'fail' -and (Get-Item -LiteralPath $diagnostic).Length -eq 0) { throw "$($spec.name): missing Git stderr diagnostic." }
            $order = @('head', 'branch', 'status')
            foreach ($later in $order) {
                if ($order.IndexOf($later) -gt $order.IndexOf($spec.query) -and (Test-Path -LiteralPath (Join-Path $caseRoot "acceptance\logs\git-$later.stderr.log"))) { throw "$($spec.name): continued Git queries after failure." }
            }
        }
        if ($spec.expected_state -and $record.worktree -ne $spec.expected_state) { throw "$($spec.name): state=$($record.worktree), expected=$($spec.expected_state)." }
        $cases.Add([ordered]@{name=$spec.name; result='PASS'; child_exit=$child.exit_code; duration_seconds=$child.duration_seconds; worktree=$record.worktree; failure=$record.failure})
        Write-Host ("PASS {0} child_exit={1} duration={2}s" -f $spec.name, $child.exit_code, $child.duration_seconds)
    }
}
catch { $failure = $_.Exception.Message }
finally {
    if (Test-Path -LiteralPath $temporaryRoot) {
        $tempParent = [IO.Path]::GetFullPath($environment['GOTMPDIR']).TrimEnd('\')
        if ((Split-Path -Parent $temporaryRoot).TrimEnd('\') -ine $tempParent -or (Split-Path -Leaf $temporaryRoot) -notmatch '^card-git-test-[0-9a-f]{32}$') { throw 'Unsafe temporary cleanup target.' }
        $items = @(Get-Item -LiteralPath $tempParent) + @(Get-Item -LiteralPath $temporaryRoot) + @(Get-ChildItem -LiteralPath $temporaryRoot -Force)
        if (@($items | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint }).Count -gt 0) { throw 'Refusing to clean a reparse point.' }
        if (@(Get-ChildItem -LiteralPath $temporaryRoot -Force -Directory).Count -gt 0) { throw 'Unexpected directory in exclusive Git shim output.' }
        $files = @($items | Where-Object { -not $_.PSIsContainer })
        $cleanup = [ordered]@{path=$temporaryRoot; files=$files.Count; bytes=($files | Measure-Object -Property Length -Sum).Sum; action='deleted'; reason='Exclusive test Git shim; all child processes exited.'}
        Remove-Item -LiteralPath $temporaryRoot -Recurse -Force
    }
    [ordered]@{
        status=if ($failure) {'FAIL'} else {'PASS'}; head=$head; original_worktree=$status
        started_at=$started.ToString('o'); duration_seconds=[math]::Round(((Get-Date)-$started).TotalSeconds,3)
        cases=$cases; failure=$failure; cleanup=$cleanup
    } | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $OutputDirectory 'summary.json') -Encoding utf8
}
if ($failure) { throw $failure }
Write-Host ("PASS Git preflight cases={0}; evidence={1}" -f $cases.Count, $OutputDirectory)
