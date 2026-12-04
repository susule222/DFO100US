[CmdletBinding()]
param(
    [ValidateSet('Verify','Apply','Rollback')] [string] $Mode = 'Verify',
    [string] $JournalDirectory
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$batch = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../runtime/legacy-events-batch-20261130'))
$client = 'D:\DNF\client\100US\DFO'
$backupRoot = Join-Path $batch 'r76-client-cover'
$targets = @('Script.pvf','ImagePacks2/sprite_interface2_event_210722_summer.NPK')
$files = $targets + @('dstr.dat','ImagePacks2/sprite_interface2_ui_aradpass_us100_legacy516_mission_row.NPK')

function Get-Plain([string] $p) {
    $x = Get-Item -LiteralPath $p -Force
    if ($x.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Redirected path: $p" }
    $x
}
function Assert-Parents([string] $p) {
    while ($p) { $null = Get-Plain $p; $p = [IO.Path]::GetDirectoryName($p) }
}
function Hash([string] $p) {
    if ((Get-Plain $p).PSIsContainer) { throw "Not a file: $p" }
    (Get-FileHash -LiteralPath $p -Algorithm SHA256).Hash.ToLowerInvariant()
}
function Assert-Closed {
    $busy = @(Get-Process | Where-Object { $_.ProcessName -match '^(?i:dfo|dnf|neople|wireprobe)' })
    if ($busy.Count) { throw "Client, launcher or preview still running: $($busy.ProcessName -join ', ')" }
}
function Snapshot {
    $v = [ordered]@{}
    foreach ($rel in $files) {
        $p = Join-Path $client $rel
        $f = Get-Plain $p
        $v[$rel] = [ordered]@{ path = $p; sha256 = Hash $p; length = $f.Length; write_utc = $f.LastWriteTimeUtc.ToString('o'); attributes = $f.Attributes.ToString() }
    }
    $v
}
function Copy-Checked($from,$to,$sha) {
    [IO.File]::Copy($from,$to,$false)
    if ((Hash $to) -ne $sha) { throw "Bad backup or stage: $to" }
}
function Restore-Time($path,$value) {
    if ($value -is [DateTime]) { $t = $value.ToUniversalTime() } else {
        $t = [DateTime]::Parse($value,$null,[Globalization.DateTimeStyles]::RoundtripKind).ToUniversalTime()
    }
    [IO.File]::SetLastWriteTimeUtc($path,$t)
}

Assert-Parents (Join-Path $client 'ImagePacks2')
Assert-Parents $batch
$rec = Join-Path $batch 'batch-candidate-r76-receipt.json'
if ((Hash $rec) -ne '124bcb63b19c22e0908310fed8aff44311e1b865fd2803512e461e2da834c711') {
    throw 'Unexpected r76 release receipt'
}
$candidate = Get-Content -LiteralPath $rec -Raw | ConvertFrom-Json -AsHashtable
if ((Hash $candidate.verification.offline_matrix.path) -ne $candidate.verification.offline_matrix.sha256) {
    throw 'Baseline matrix changed'
}
$matrix = Get-Content -LiteralPath $candidate.verification.offline_matrix.path -Raw | ConvertFrom-Json -AsHashtable
$pins = $matrix.client_coverage.files
$exe = $matrix.client_coverage.expected_stock_executable_sha256
if ((Hash (Join-Path $client 'DFO.exe')) -ne $exe) { throw 'Unexpected stock EXE' }
$before = Snapshot
if ($Mode -eq 'Verify') {
    [ordered]@{ mode = 'verify'; client = $client; stock_exe_sha256 = $exe; files = $before;
        all_four_match = @($files | Where-Object { $before[$_].sha256 -ne $pins[$_].expected_sha256 }).Count -eq 0
    } | ConvertTo-Json -Depth 8
    return
}

Assert-Closed
if (-not $JournalDirectory -or -not [IO.Path]::IsPathFullyQualified($JournalDirectory)) { throw 'Use an explicit journal directory' }
$dir = [IO.Path]::GetFullPath($JournalDirectory).TrimEnd('\')
if ([IO.Path]::GetDirectoryName($dir) -ne $backupRoot -or [IO.Path]::GetPathRoot($dir) -ne [IO.Path]::GetPathRoot($client)) {
    throw 'Journal must be a direct child of the workspace backup root on the client volume'
}
if (Test-Path -LiteralPath $backupRoot) { $null = Get-Plain $backupRoot }
$plan = [ordered]@{}
$undo = $Mode -eq 'Rollback'
if ($undo) {
    Assert-Parents $dir
    $oldFile = Join-Path $dir 'receipt.json'
    $null = Get-Plain $oldFile
    $old = Get-Content -LiteralPath $oldFile -Raw | ConvertFrom-Json -AsHashtable
    if ($old.status -ne 'applied' -or $old.client -ne $client -or $old.stock_exe_sha256 -ne $exe -or
        @($old.replaced).Count -lt 1 -or @($old.replaced).Count -gt $targets.Count) { throw 'Not an applied r76 journal' }
    $out = Join-Path $dir ('rollback-' + (Get-Date -Format 'yyyyMMdd-HHmmss-fff'))
    foreach ($rel in $old.replaced) {
        if ($rel -notin $targets -or $plan.Contains($rel)) { throw "Invalid rollback target: $rel" }
        $f = [IO.Path]::GetFullPath([string]$old.entries[$rel].backup)
        if ([IO.Path]::GetDirectoryName($f) -ne $dir -or (Hash $f) -ne $pins[$rel].installed_sha256) { throw "Original backup mismatch: $rel" }
        $plan[$rel] = @{ source = $f; new_sha = $pins[$rel].installed_sha256 }
    }
} else {
    $out = $dir
    $kit = Join-Path $batch 'combined-client-zh-cn-r68'
    Assert-Parents (Join-Path $kit 'ImagePacks2')
    foreach ($rel in $files) {
        $staged = Join-Path $kit $rel
        $goal = $pins[$rel].expected_sha256
        if ((Hash $staged) -ne $goal -or $candidate.combined_client_files[$rel].sha256 -ne $goal) { throw "Staged kit mismatch: $rel" }
        if ($before[$rel].sha256 -ne $goal) {
            if ($rel -notin $targets -or $before[$rel].sha256 -ne $pins[$rel].installed_sha256) {
                throw "Unverified installed revision: $rel"
            }
            $plan[$rel] = @{ source = $staged; new_sha = $goal }
        }
    }
}
foreach ($rel in $files) {
    if (($undo -or -not $plan.Contains($rel)) -and $before[$rel].sha256 -ne $pins[$rel].expected_sha256) {
        throw "Unexpected state of a protected or rollback input file: $rel"
    }
}
if (-not $plan.Count) { '{"status":"already_matches","all_four_match":true,"replaced":[]}'; return }
if (Test-Path -LiteralPath $out) { throw 'Journal already exists' }
$null = [IO.Directory]::CreateDirectory($out)
$tx = [ordered]@{ kind = 'r76-client-cover-v1'; status = 'pending'; mode = $Mode; client = $client; stock_exe_sha256 = $exe;
    prior = $before; entries = [ordered]@{}; replaced = @($plan.Keys) }
foreach ($rel in $plan.Keys) {
    $leaf = [IO.Path]::GetFileName($rel)
    $e = [ordered]@{ path = $before[$rel].path; backup = (Join-Path $out ($leaf + '.before')); stage = (Join-Path $out ($leaf + '.swap-in'));
        swapout = (Join-Path $out ($leaf + '.swap-out')); old_sha = $before[$rel].sha256; new_sha = $plan[$rel].new_sha }
    Copy-Checked $e.path $e.backup $e.old_sha
    Copy-Checked $plan[$rel].source $e.stage $e.new_sha
    $tx.entries[$rel] = $e
}
$pending = Join-Path $out 'transaction.pending.json'
$tx | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath $pending -Encoding utf8NoBOM
try {
    foreach ($rel in $plan.Keys) {
        $e = $tx.entries[$rel]
        Assert-Closed
        if ((Hash $e.path) -ne $e.old_sha -or (Hash $e.backup) -ne $e.old_sha) { throw "Pre-swap drift: $rel" }
        [IO.File]::Replace($e.stage,$e.path,$e.swapout,$false)
        if ((Hash $e.swapout) -ne $e.old_sha -or (Hash $e.path) -ne $e.new_sha) { throw "Swap did not verify: $rel" }
        if ($undo) { Restore-Time $e.path $old.prior[$rel].write_utc }
    }
    Assert-Closed
    $after = Snapshot
    foreach ($rel in $files) {
        if ($plan.Contains($rel)) {
            if ($after[$rel].sha256 -ne $plan[$rel].new_sha) { throw "Post-swap mismatch: $rel" }
        } elseif (($after[$rel] | ConvertTo-Json -Compress) -ne ($before[$rel] | ConvertTo-Json -Compress)) {
            throw "Protected file changed: $rel"
        }
    }
    if ((Hash (Join-Path $client 'DFO.exe')) -ne $exe) { throw 'EXE changed during swap' }
    $tx['after'] = $after
    $tx['completed_utc'] = [DateTime]::UtcNow.ToString('o')
    $tx.status = if ($undo) { 'rolled_back' } else { 'applied' }
    $saved = Join-Path $out 'receipt.json'
    $tx | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath $saved -Encoding utf8NoBOM
    Remove-Item -LiteralPath $pending
    [ordered]@{status = $tx.status; receipt = $saved; replaced = @($plan.Keys); all_four_match = -not $undo;
        protected_not_written = @($files | Where-Object { -not $plan.Contains($_) }) } | ConvertTo-Json -Depth 8
} catch {
    $failure = $_.Exception.Message
    $errors = [Collections.Generic.List[string]]::new()
    foreach ($rel in $plan.Keys) {
        $e = $tx.entries[$rel]
        try {
            $actual = Hash $e.path
            if ($actual -eq $e.old_sha) { continue }
            if ($actual -ne $e.new_sha) { throw 'External change; left untouched' }
            Assert-Closed
            $stage = $e.backup + '.undo-stage'
            Copy-Checked $e.backup $stage $e.old_sha
            [IO.File]::Replace($stage,$e.path,($e.backup + '.undo-replaced'),$false)
            Restore-Time $e.path $before[$rel].write_utc
            if ((Hash $e.path) -ne $e.old_sha) { throw 'Undo did not verify' }
        } catch {
            $errors.Add(('{0}: {1}' -f $rel,$_.Exception.Message))
        }
    }
    $tx.status = if ($errors.Count) { 'requires_recovery' } else { 'automatically_restored' }
    $tx['error'] = $failure
    $tx['rollback_errors'] = @($errors)
    $tx | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath $pending -Encoding utf8NoBOM
    throw "Cover failed: $failure; $($tx.status); journal: $pending"
}
