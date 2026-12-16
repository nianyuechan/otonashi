[CmdletBinding()]
param(
    [string]$RoundDirectory = '',
    [string]$OutDirectory = '',
    [string]$SummaryName = 'summary-corrected',
    [int]$RendererPages = 2,
    [string[]]$NormalFiles = @('edge-r1-normal.json', 'edge-r4-normal.json'),
    [string[]]$FastFiles = @('edge-r2-fast.json', 'edge-r3-fast.json'),
    [string[]]$ConcurrencyRounds = @('edge-concurrent-2.json', 'edge-concurrent-4.json')
)

$ErrorActionPreference = 'Stop'
if (-not $RoundDirectory -or -not $OutDirectory) {
    $workspace = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
    if (-not $RoundDirectory) { $RoundDirectory = Join-Path $workspace 'verification-logs\e2e-perf-20261118\rounds' }
    if (-not $OutDirectory) { $OutDirectory = Join-Path $workspace 'verification-logs\e2e-perf-20261118' }
}
New-Item -ItemType Directory -Force -Path $OutDirectory | Out-Null

# Median/p95 are computed the same way as the Go harness. The previous script
# cast $n/2 to [int], which rounds 3.5 up to 4 and turned a 7-sample median into
# the 5th value. Both parities are asserted below so the bug cannot come back
# silently.
function Get-PerfStat {
    param([double[]]$Values)
    if (-not $Values -or $Values.Count -eq 0) {
        return [ordered]@{ n = 0; median_ms = 0.0; p95_ms = 0.0; min_ms = 0.0; max_ms = 0.0; mean_ms = 0.0 }
    }
    $sorted = @($Values | Sort-Object)
    $n = $sorted.Count
    $half = [int][math]::Floor($n / 2)
    $median = if ($n % 2 -eq 1) {
        [double]$sorted[$half]
    }
    else {
        ([double]$sorted[($half - 1)] + [double]$sorted[$half]) / 2
    }
    $index = [int][math]::Ceiling(0.95 * $n) - 1
    if ($index -lt 0) { $index = 0 }
    $sum = 0.0
    foreach ($value in $sorted) { $sum += $value }
    return [ordered]@{
        n         = $n
        median_ms = [math]::Round($median, 3)
        p95_ms    = [math]::Round([double]$sorted[$index], 3)
        min_ms    = [math]::Round([double]$sorted[0], 3)
        max_ms    = [math]::Round([double]$sorted[($n - 1)], 3)
        mean_ms   = [math]::Round($sum / $n, 3)
    }
}

function Assert-PerfStatSelfCheck {
    $odd = Get-PerfStat -Values @(1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0)
    if ($odd.median_ms -ne 4.0) {
        throw "median self-check failed for 7 samples: got $($odd.median_ms), want 4"
    }
    $even = Get-PerfStat -Values @(1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0)
    if ($even.median_ms -ne 4.5) {
        throw "median self-check failed for 8 samples: got $($even.median_ms), want 4.5"
    }
    $three = Get-PerfStat -Values @(30.0, 10.0, 20.0)
    if ($three.median_ms -ne 20.0) {
        throw "median self-check failed for 3 samples: got $($three.median_ms), want 20"
    }
    $seven = Get-PerfStat -Values @(1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0)
    if ($seven.p95_ms -ne 7.0) {
        throw "p95 self-check failed for 7 samples: got $($seven.p95_ms), want 7"
    }
}

Assert-PerfStatSelfCheck

function Read-Round {
    param([string]$Path)
    $full = Join-Path $RoundDirectory $Path
    if (-not (Test-Path -LiteralPath $full)) { throw "round not found: $full" }
    return Get-Content -LiteralPath $full -Raw | ConvertFrom-Json
}

function Get-ScenarioSamples {
    param([string[]]$Files, [string]$Name)
    $samples = @()
    foreach ($file in $Files) {
        $report = Read-Round -Path $file
        $scenario = $report.scenarios | Where-Object { $_.name -eq $Name }
        if (-not $scenario) { throw "scenario $Name not found in $file" }
        $samples += @($scenario.samples)
    }
    return $samples
}

function Get-LaneAvailability {
    param([object[]]$Samples)
    $availability = [ordered]@{}
    foreach ($lane in @('first_echo_ms', 'last_echo_ms', 'first_ack_ms', 'last_ack_ms', 'first_send_return_ms', 'last_send_return_ms', 'send_count')) {
        $present = $false
        foreach ($sample in $Samples) {
            if ($sample.PSObject.Properties.Name -contains $lane) { $present = $true; break }
        }
        $availability[$lane] = $present
    }
    return $availability
}

function Get-SendProbeSummary {
    param([object[]]$Probes, [int]$ExpectedPages)
    if (-not $Probes -or $Probes.Count -eq 0) { return $null }
    $roundMedians = @($Probes | ForEach-Object { [double]$_.median_ms })
    $roundP95 = @($Probes | ForEach-Object { [double]$_.p95_ms })
    $perPage = @{}
    foreach ($probe in $Probes) {
        foreach ($page in @($probe.per_page)) {
            if (-not $page) { continue }
            $number = [int]$page.page
            if (-not $perPage.ContainsKey($number)) { $perPage[$number] = @() }
            $perPage[$number] += [double]$page.median_ms
        }
    }
    $perPageRows = @()
    $perPageSum = 0.0
    foreach ($number in ($perPage.Keys | Sort-Object)) {
        $stat = Get-PerfStat -Values @($perPage[$number])
        $perPageSum += $stat.median_ms
        $perPageRows += [ordered]@{
            page            = $number
            rounds          = $stat.n
            median_of_round_medians_ms = $stat.median_ms
            min_ms          = $stat.min_ms
            max_ms          = $stat.max_ms
        }
    }
    # Raw per-call samples are only present when the round JSON carries them.
    # Without raw samples a pooled p95 cannot be computed, and the per-round
    # summaries must not be re-aggregated as if they were one sample.
    $rawSamples = @()
    foreach ($probe in $Probes) {
        if ($probe.PSObject.Properties.Name -contains 'raw_samples') {
            $rawSamples += @($probe.raw_samples | ForEach-Object { [double]$_ })
        }
    }
    $pooled = $null
    $pooledStatus = 'unavailable_no_raw_samples'
    if ($rawSamples.Count -gt 0) {
        $pooled = Get-PerfStat -Values $rawSamples
        $pooledStatus = 'computed_from_raw_samples'
    }
    $medianSummary = Get-PerfStat -Values $roundMedians
    return [ordered]@{
        rounds                     = $Probes.Count
        pages                      = $ExpectedPages
        samples_per_round          = ($Probes | ForEach-Object { [int]$_.samples } | Measure-Object -Sum).Sum
        median_of_round_medians_ms = $medianSummary.median_ms
        round_medians_ms           = $roundMedians
        min_round_median_ms        = $medianSummary.min_ms
        max_round_median_ms        = $medianSummary.max_ms
        max_of_round_p95_ms        = [math]::Round((($roundP95 | Measure-Object -Maximum).Maximum), 3)
        round_p95_ms               = $roundP95
        pooled_p95_ms              = if ($pooled) { $pooled.p95_ms } else { $null }
        pooled_p95_status          = $pooledStatus
        per_page_sum_of_medians_ms = [math]::Round($perPageSum, 3)
        per_page                   = $perPageRows
        frame_bytes                = [int](($Probes | ForEach-Object { [int]$_.frame_bytes } | Measure-Object -Maximum).Maximum)
        message_bytes              = [int](($Probes | ForEach-Object { [int]$_.message_bytes } | Measure-Object -Maximum).Maximum)
        png_bytes                  = [int](($Probes | ForEach-Object { [int]$_.png_bytes } | Measure-Object -Maximum).Maximum)
    }
}

function Get-EncodingSummary {
    param([string]$Encoding, [string[]]$Files)
    $scenarios = [ordered]@{}
    foreach ($name in @('help_first', 'help_hit', 'help_paginated', 'help_paginated_hit')) {
        $samples = Get-ScenarioSamples -Files $Files -Name $name
        if ($samples.Count -eq 0) { throw "scenario $name has no samples" }
        $headlineMetric = if ($name -in @('help_paginated', 'help_paginated_hit')) { 'all_replies_ms' } else { 'first_reply_ms' }
        $availability = Get-LaneAvailability -Samples $samples
        $lanes = [ordered]@{
            first_frame    = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.first_reply_ms })
            all_frames     = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.all_replies_ms })
            first_echo     = if ($availability.first_echo_ms) { Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.first_echo_ms }) } else { $null }
            last_echo      = if ($availability.last_echo_ms) { Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.last_echo_ms }) } else { $null }
            first_ack      = if ($availability.first_ack_ms) { Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.first_ack_ms }) } else { $null }
            last_ack       = if ($availability.last_ack_ms) { Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.last_ack_ms }) } else { $null }
            first_send_return = if ($availability.first_send_return_ms) { Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.first_send_return_ms }) } else { $null }
            last_send_return  = if ($availability.last_send_return_ms) { Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.last_send_return_ms }) } else { $null }
            drain          = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.drain_ms })
            at_reply       = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.at_reply_ms })
            render_service = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.render_service_ms })
            render_queue   = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.render_queue_ms })
            render_exec    = Get-PerfStat -Values @($samples | ForEach-Object { [double]$_.render_exec_ms })
        }
        $renderCalls = @($samples | ForEach-Object { [int]$_.render_client_calls })
        $fallbacks = @($samples | ForEach-Object { [int]$_.render_fallbacks })
        $failures = @($samples | ForEach-Object { [int]$_.render_failures })
        $pngBytes = @($samples | ForEach-Object { [int]$_.png_bytes })
        $frameBytes = @($samples | ForEach-Object { [int]$_.frame_bytes })
        $messageBytes = @($samples | ForEach-Object { [int]$_.message_bytes })

        $probes = @()
        foreach ($file in $Files) {
            $report = Read-Round -Path $file
            $scenario = $report.scenarios | Where-Object { $_.name -eq $name }
            if ($scenario.send_probe) { $probes += $scenario.send_probe }
        }
        $pages = if ($name -in @('help_paginated', 'help_paginated_hit')) { 2 } else { 1 }
        $sendProbe = Get-SendProbeSummary -Probes $probes -ExpectedPages $pages

        $scenarios[$name] = [ordered]@{
            scenario           = $name
            headline_metric    = $headlineMetric
            n                  = $samples.Count
            headline           = if ($headlineMetric -eq 'all_replies_ms') { $lanes.all_frames } else { $lanes.first_frame }
            lanes              = $lanes
            lane_availability  = $availability
            renders_per_sample = if ($renderCalls.Count -gt 0) { ($renderCalls | Measure-Object -Average).Average } else { 0 }
            fallbacks_total    = ($fallbacks | Measure-Object -Sum).Sum
            failures_total     = ($failures | Measure-Object -Sum).Sum
            png_bytes          = if ($pngBytes.Count -gt 0) { ($pngBytes | Measure-Object -Maximum).Maximum } else { 0 }
            frame_bytes        = if ($frameBytes.Count -gt 0) { ($frameBytes | Measure-Object -Maximum).Maximum } else { 0 }
            message_bytes      = if ($messageBytes.Count -gt 0) { ($messageBytes | Measure-Object -Maximum).Maximum } else { 0 }
            send_probe         = $sendProbe
        }
    }
    return [ordered]@{ encoding = $Encoding; files = $Files; scenarios = $scenarios }
}

function Get-ConcurrencySummary {
    param([string]$File, [int]$Concurrency, [int]$Pages)
    $report = Read-Round -Path $File
    if (-not $report.concurrent) { throw "round $File has no concurrent section" }
    $batches = @($report.concurrent.batches)
    $rows = @()
    $queueAll = @()
    $queueWaiting = @()
    $totals = @()
    $walls = @()
    $throughputs = @()
    $sendPerCall = @()
    $sendConcurrent = @()
    foreach ($batch in $batches) {
        $requests = [int]$batch.requests
        $queueSum = [double]$batch.render_queue_ms
        $queueAllMean = if ($requests -gt 0) { $queueSum / $requests } else { 0 }
        # The waiting subset is the measured bucket count when the round carries
        # it; otherwise it is the requests that could not get one of the fixed
        # page slots at the same moment (requests - pages). Both paths are
        # labelled in the output.
        $waitingCount = 0
        $waitingSource = 'model_requests_minus_pages'
        if ($batch.PSObject.Properties.Name -contains 'render_queue_waiting_count') {
            $waitingCount = [int][math]::Round([double]$batch.render_queue_waiting_count)
            $waitingSource = 'measured_queue_wait_bucket'
        }
        else {
            $waitingCount = [math]::Max(0, $requests - $Pages)
        }
        $waitingMean = if ($waitingCount -gt 0) { $queueSum / $waitingCount } else { 0 }
        $row = [ordered]@{
            batch                = [int]$batch.batch
            requests             = $requests
            wall_ms              = [double]$batch.wall_ms
            batch_total_ms       = [double]$batch.drain_ms
            throughput_rps       = [double]$batch.throughput_rps
            queue_total_ms       = $queueSum
            queue_all_mean_ms    = [math]::Round($queueAllMean, 3)
            queue_waiting_count  = $waitingCount
            queue_waiting_source = $waitingSource
            queue_waiting_mean_ms = [math]::Round($waitingMean, 3)
            render_service_ms    = [double]$batch.render_service_ms
            render_exec_ms       = [double]$batch.render_exec_ms
            render_exec_mean_ms  = if ($requests -gt 0) { [math]::Round(([double]$batch.render_exec_ms) / $requests, 3) } else { 0 }
            send_per_call_median_ms = [double]$batch.send_per_call_median_ms
            send_concurrent_ms   = [double]$batch.send_concurrent_ms
        }
        $rows += $row
        $totals += $row.batch_total_ms
        $walls += $row.wall_ms
        $throughputs += $row.throughput_rps
        $queueAll += $row.queue_all_mean_ms
        $queueWaiting += $row.queue_waiting_mean_ms
        $sendPerCall += $row.send_per_call_median_ms
        $sendConcurrent += $row.send_concurrent_ms
    }
    $sortedWalls = @($walls | Sort-Object)
    $medianBatchIndex = if ($sortedWalls.Count -gt 0) { [int][math]::Floor(($sortedWalls.Count - 1) / 2) } else { 0 }
    $medianWall = if ($sortedWalls.Count -gt 0) { $sortedWalls[$medianBatchIndex] } else { 0 }
    $selected = $rows | Where-Object { $_.wall_ms -eq $medianWall } | Select-Object -First 1
    return [ordered]@{
        concurrency         = $Concurrency
        renderer_pages      = $Pages
        batches             = $batches.Count
        requests            = @($report.concurrent.requests).Count
        batch_total_ms      = Get-PerfStat -Values $totals
        batch_wall_ms       = Get-PerfStat -Values $walls
        throughput_rps      = Get-PerfStat -Values $throughputs
        queue_all_mean_ms   = Get-PerfStat -Values $queueAll
        queue_waiting_mean_ms = Get-PerfStat -Values $queueWaiting
        send_probe_per_call_ms = Get-PerfStat -Values $sendPerCall
        send_probe_concurrent_ms = Get-PerfStat -Values $sendConcurrent
        selected_median_wall_batch = $selected
        batches_detail      = $rows
        notes               = @(
            'page pool is fixed at the value recorded in renderer_pages; only inbound concurrency changed',
            'queue_all_mean_ms = render_queue_ms / requests (every request)',
            'queue_waiting_mean_ms = render_queue_ms / waiting count (waiting subset only)'
        )
    }
}

$normal = Get-EncodingSummary -Encoding 'normal' -Files $NormalFiles
$fast = Get-EncodingSummary -Encoding 'fast' -Files $FastFiles

$comparison = [ordered]@{}
foreach ($name in @('help_first', 'help_hit', 'help_paginated', 'help_paginated_hit')) {
    $n = $normal.scenarios[$name]
    $f = $fast.scenarios[$name]
    $delta = [math]::Round($f.headline.median_ms - $n.headline.median_ms, 3)
    $percent = if ($n.headline.median_ms -ne 0) { [math]::Round(($delta / $n.headline.median_ms) * 100, 2) } else { 0 }
    $comparison[$name] = [ordered]@{
        normal_median_ms     = $n.headline.median_ms
        fast_median_ms       = $f.headline.median_ms
        delta_ms             = $delta
        delta_percent        = $percent
        normal_p95_ms        = $n.headline.p95_ms
        fast_p95_ms          = $f.headline.p95_ms
        normal_exec_ms       = $n.lanes.render_exec.median_ms
        fast_exec_ms         = $f.lanes.render_exec.median_ms
        exec_delta_ms        = [math]::Round($f.lanes.render_exec.median_ms - $n.lanes.render_exec.median_ms, 3)
        normal_png_bytes     = $n.png_bytes
        fast_png_bytes       = $f.png_bytes
        png_delta_bytes      = $f.png_bytes - $n.png_bytes
        normal_frame_bytes   = $n.frame_bytes
        fast_frame_bytes     = $f.frame_bytes
        frame_delta_bytes    = $f.frame_bytes - $n.frame_bytes
    }
}

$concurrent = [ordered]@{}
foreach ($file in $ConcurrencyRounds) {
    $report = Read-Round -Path $file
    if (-not $report.concurrent) { continue }
    $concurrency = [int]$report.concurrent.concurrency
    $key = "$($concurrency)"
    $concurrent[$key] = Get-ConcurrencySummary -File $file -Concurrency $concurrency -Pages $RendererPages
}

$summary = [ordered]@{
    generated_at    = (Get-Date).ToString('o')
    source_rounds   = [ordered]@{ normal = $NormalFiles; fast = $FastFiles; concurrency = $ConcurrencyRounds }
    renderer_pages  = $RendererPages
    median_self_check = 'odd(1..7)=4.0, even(1..8)=4.5, p95(1..7)=7.0'
    metric_semantics = [ordered]@{
        first_reply_ms        = 'fake protocol end fully read the first send_msg frame'
        all_replies_ms        = 'fake protocol end fully read the last send_msg frame of the post-drain sample'
        first_echo_ms         = 'fake protocol end finished writing its echo'
        last_echo_ms          = 'fake protocol end finished writing its echo for the last frame'
        first_ack_ms          = 'application read the matching echo frame'
        last_ack_ms           = 'application read the matching echo frame for the last send'
        first_send_return_ms  = 'first send_msg call returned to the plugin'
        last_send_return_ms   = 'last send_msg call returned to the plugin; pagination sends pages in order'
        drain_ms              = 'Dispatcher.WaitContext returned after every accepted event finished'
        render_service_ms     = 'go-render render_duration histogram sum, includes queue wait'
        render_queue_ms       = 'go-render render_queue_wait histogram sum'
        render_exec_ms        = 'render_service_ms - render_queue_ms'
        send_probe            = 'same App SendMessage probe, outside the end-to-end interval; per-round summaries only unless raw samples exist'
    }
    normal          = $normal
    fast            = $fast
    comparison      = $comparison
    concurrent      = $concurrent
}

$summaryPath = Join-Path $OutDirectory "$SummaryName.json"
$summary | ConvertTo-Json -Depth 14 | Set-Content -LiteralPath $summaryPath -Encoding utf8NoBOM

$lines = @()
$lines += '# Otonashi help first-image end-to-end summary (corrected)'
$lines += ''
$lines += 'All times are milliseconds. Median and p95 use the same index arithmetic as the Go harness; the old PowerShell median rounded an odd sample count up one slot and is fixed here.'
$lines += ''
$lines += '| scenario | encoding | n | headline metric | median | p95 | all-frames median | last-send-return median | drain median | render exec median |'
$lines += '|---|---:|---:|---|---:|---:|---:|---:|---:|---:|'
foreach ($name in @('help_first', 'help_hit', 'help_paginated', 'help_paginated_hit')) {
    foreach ($encoding in @($normal, $fast)) {
        $item = $encoding.scenarios[$name]
        $allFrames = $item.lanes.all_frames.median_ms
        $lastSend = if ($item.lanes.last_send_return) { $item.lanes.last_send_return.median_ms } else { '' }
        $lines += "| $name | $($encoding.encoding) | $($item.n) | $($item.headline_metric) | $($item.headline.median_ms) | $($item.headline.p95_ms) | $allFrames | $lastSend | $($item.lanes.drain.median_ms) | $($item.lanes.render_exec.median_ms) |"
    }
}
$lines += ''
$lines += '| scenario | normal median | fast median | delta | delta % | normal p95 | fast p95 | exec delta | PNG delta | frame delta |'
$lines += '|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|'
foreach ($name in @('help_first', 'help_hit', 'help_paginated', 'help_paginated_hit')) {
    $c = $comparison[$name]
    $lines += "| $name | $($c.normal_median_ms) | $($c.fast_median_ms) | $($c.delta_ms) | $($c.delta_percent)% | $($c.normal_p95_ms) | $($c.fast_p95_ms) | $($c.exec_delta_ms) | $($c.png_delta_bytes) | $($c.frame_delta_bytes) |"
}
$lines += ''
$lines += '## Send probe (per-round summaries; pooled p95 only with raw samples)'
$lines += ''
$lines += '`per-page sum of medians` is the number the old report printed as "单图发送探针每页中位 31.53 → 44.31": the median of each page''s per-round medians. `median of round medians` aggregates the per-sample combined probe (all pages of one sample in one interval) and can be pulled up by one slow round, so both are kept instead of collapsing them into one number. A pooled p95 is only emitted when the round JSON carries individual send samples.'
$lines += ''
$lines += '| scenario | encoding | rounds | samples | median of round medians | max of round p95 | pooled p95 | per-page sum of medians |'
$lines += '|---|---:|---:|---:|---:|---:|---:|---:|'
foreach ($name in @('help_first', 'help_hit', 'help_paginated', 'help_paginated_hit')) {
    foreach ($encoding in @($normal, $fast)) {
        $item = $encoding.scenarios[$name]
        if (-not $item.send_probe) { continue }
        $pooled = if ($item.send_probe.pooled_p95_status -eq 'computed_from_raw_samples') { $item.send_probe.pooled_p95_ms } else { 'n/a (no raw samples)' }
        $lines += "| $name | $($encoding.encoding) | $($item.send_probe.rounds) | $($item.send_probe.samples_per_round) | $($item.send_probe.median_of_round_medians_ms) | $($item.send_probe.max_of_round_p95_ms) | $pooled | $($item.send_probe.per_page_sum_of_medians_ms) |"
    }
}
$lines += ''
$lines += '## Concurrency batches'
$lines += ''
$lines += 'The page pool is fixed at the value in `renderer_pages`; only inbound concurrency changed. Queue numbers are reported twice: the mean over every request in the batch and the mean over the waiting subset. No stage percentages are produced, because queue, render and send overlap in a concurrent batch and no set of shares adds up to 100% of wall time.'
$lines += ''
$lines += '| concurrency | pages | batches | requests | batch total median | batch total p95 | wall median | throughput median (rps) | queue mean/all median | queue mean/waiting median | waiting count model | send per-call median | send concurrent median |'
$lines += '|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|'
foreach ($key in @('2', '4')) {
    if (-not $concurrent.Contains($key)) { continue }
    $c = $concurrent[$key]
    $selected = $c.selected_median_wall_batch
    $lines += "| $key | $($c.renderer_pages) | $($c.batches) | $($c.requests) | $($c.batch_total_ms.median_ms) | $($c.batch_total_ms.p95_ms) | $($c.batch_wall_ms.median_ms) | $($c.throughput_rps.median_ms) | $($c.queue_all_mean_ms.median_ms) | $($c.queue_waiting_mean_ms.median_ms) | $($selected.queue_waiting_source) | $($c.send_probe_per_call_ms.median_ms) | $($c.send_probe_concurrent_ms.median_ms) |"
}
$lines += ''
$lines += '| concurrency | selected median-wall batch | batch total | wall | requests | queue total | queue mean/all | waiting count | queue mean/waiting | exec mean | send per call | send concurrent |'
$lines += '|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|'
foreach ($key in @('2', '4')) {
    if (-not $concurrent.Contains($key)) { continue }
    $b = $concurrent[$key].selected_median_wall_batch
    $lines += "| $key | $($b.batch) | $($b.batch_total_ms) | $($b.wall_ms) | $($b.requests) | $($b.queue_total_ms) | $($b.queue_all_mean_ms) | $($b.queue_waiting_count) | $($b.queue_waiting_mean_ms) | $($b.render_exec_mean_ms) | $($b.send_per_call_median_ms) | $($b.send_concurrent_ms) |"
}
$lines += ''
$lines += 'Source rounds: normal ' + ($NormalFiles -join ', ') + '; fast ' + ($FastFiles -join ', ') + '; concurrency ' + ($ConcurrencyRounds -join ', ') + '.'
$lines | Set-Content -LiteralPath (Join-Path $OutDirectory "$SummaryName.md") -Encoding utf8NoBOM

Write-Output "wrote $summaryPath"
Write-Output "wrote $(Join-Path $OutDirectory "$SummaryName.md")"
