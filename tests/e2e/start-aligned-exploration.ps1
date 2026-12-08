# Start one measured run from the frozen scorecard's entry page. Each warm-up
# uses a separate, time-limited ordinary exploration session and archive.
param(
    [Parameter(Mandatory)][string]$BaseUrl,
    [Parameter(Mandatory)][string]$BaselinePath,
    [Parameter(Mandatory)]$Config,
    [ValidateRange(0,5)][int]$MaxWarmups = 2,
    [ValidateRange(60,300)][int]$WarmupSeconds = 90
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/lib/exploration-start.ps1"
. "$PSScriptRoot/lib/device-validation-safety.ps1"

$baseline = Get-Content -Raw -LiteralPath $BaselinePath | ConvertFrom-Json
if ($Config -is [string]) { $Config = Get-Content -Raw -LiteralPath $Config | ConvertFrom-Json }
$savedConfig = $Config | ConvertTo-Json -Depth 64 | ConvertFrom-Json
$base = $BaseUrl.TrimEnd('/')
$sessionUrl = "$base/v1/exploration/sessions"
$package = [string]$Config.package
if ($baseline.startBasis -cnotin 'semantic','first_action_source' -or !$baseline.startFingerprint -or
    !$baseline.completed -or !$baseline.configDigest -or !$baseline.versionCode -or !$package -or
    $package -cne $baseline.package -or ($Config.versionCode -and $Config.versionCode -ne $baseline.versionCode) -or
    !$Config.execute -or !$Config.requireFullDuration -or $Config.durationSeconds * 1000L -ne $baseline.budgetMillis) {
    throw 'Expected a completed frozen baseline and a matching full-duration exploration configuration'
}
$previewBody = @{package=$package}
if ($Config.rules) { $previewBody.rules = $Config.rules }
$previewJson = $previewBody | ConvertTo-Json -Depth 64
$warmups = [Collections.Generic.List[object]]::new()
$result = [ordered]@{
    status='start_not_reached'; qualified=$false; baselineRunId=$baseline.runId
    startBasis=$baseline.startBasis; expectedStart=$baseline.startFingerprint
    maxWarmups=$MaxWarmups; warmupSeconds=$WarmupSeconds; warmups=$warmups
    previewStart=$null; firstActionStart=$null; firstStepId=$null
    requestId=$null; sessionId=$null; archive=$null
}

function Read-PreviewStart {
    for ($attempt = 1; $attempt -le 3; $attempt++) {
        if ((Invoke-RestMethod "$base/foregroundPkg" -TimeoutSec 10).package -cne $package) { return '' }
        try {
            $analysis = (Invoke-RestMethod "$base/v1/exploration/preview" -Method Post -ContentType 'application/json' -Body $previewJson -TimeoutSec 15).analysis
            break
        } catch {
            $code = [int]$_.Exception.Response.StatusCode
            if ($code -ne 409 -or $attempt -eq 3) {
                $result.status = 'preview_failed'
                $result.previewHttpStatus = $code
                $result.error = $_.Exception.Message
                return ''
            }
            Start-Sleep -Milliseconds 400
        }
    }
    $key = if ($baseline.startBasis -ceq 'semantic') { $analysis.semantic } else { $analysis.fingerprint }
    if (!$key) { throw "Agent preview omitted the required $($baseline.startBasis) starting fingerprint" }
    return $key
}

function Read-GraphSemantic([string]$Fingerprint) {
    $graph = Invoke-RestMethod "$base/v1/exploration/graph" -TimeoutSec 10
    $node = $graph.states | Where-Object fingerprint -CEQ $Fingerprint | Select-Object -First 1
    return $node.semantic
}

function Start-Session([string]$Role) {
    $body = @{}
    foreach ($property in $savedConfig.PSObject.Properties) { $body[$property.Name] = $property.Value }
    $body.requestId = "qa-$Role-$([Guid]::NewGuid().ToString('N'))"
    # Let the agent query the installed package, including when the saved
    # configuration came from an archive with a previously resolved version.
    $body.Remove('versionCode')
    if ($Role -ceq 'warmup') {
        $body.durationSeconds = $WarmupSeconds
        $body.requireFullDuration = $false
        $body.intervalMillis = [Math]::Max(1500, [int]$body.intervalMillis)
    }
    try {
        $created = Invoke-RestMethod $sessionUrl -Method Post -ContentType 'application/json' -Body ($body | ConvertTo-Json -Depth 64) -TimeoutSec 20
    } catch {
        # A lost POST response can still leave an accepted session running.
        $created = Invoke-RestMethod "$sessionUrl/current" -TimeoutSec 10
        if ($created.requestId -cne $body.requestId -or $created.package -cne $package) { throw }
    }
    Assert-XTestExplorationIdentity $created $body.requestId $package $created.identity.sessionId
    return $created
}

function Read-Session($Owned) {
    $current = Invoke-RestMethod "$sessionUrl/current" -TimeoutSec 10
    Assert-XTestExplorationIdentity $current $Owned.requestId $package $Owned.identity.sessionId
    return $current
}

function Close-Session($Owned, $Record) {
    try {
        $current = Read-Session $Owned
        if ($current.running -or $current.stopping -or $current.finalizing) {
            $current = Invoke-RestMethod "$sessionUrl/current" -Method Delete -Headers (Get-XTestOwnedHeaders $Owned) -TimeoutSec 125
            Assert-XTestExplorationIdentity $current $Owned.requestId $package $Owned.identity.sessionId
        }
        if ($current.artifactDir) { $Record.archive = $current.artifactDir }
    } catch {
        $Record.closeError = $_.Exception.Message
        $result.status = 'stop_unverified'
    }
}

$current = Invoke-RestMethod "$sessionUrl/current" -TimeoutSec 10
if ($current.running -or $current.stopping -or $current.finalizing) { throw 'Another exploration is active' }
$result.previewStart = Read-PreviewStart
while ($result.status -ceq 'start_not_reached' -and $result.previewStart -cne $result.expectedStart -and $warmups.Count -lt $MaxWarmups) {
    $owned = Start-Session 'warmup'
    $record = [ordered]@{requestId=$owned.requestId; sessionId=$owned.identity.sessionId; archive=$owned.artifactDir; reached=$false}
    $warmups.Add($record)
    try {
        if ($owned.config.versionCode -ne $baseline.versionCode) { throw 'Installed target version differs from the frozen baseline' }
        $timer = [Diagnostics.Stopwatch]::StartNew()
        do {
            $current = Read-Session $owned
            if ($current.artifactDir) { $record.archive = $current.artifactDir }
            if (!$current.running) { break }
            $fingerprint = $current.currentFingerprint
            if ($fingerprint) {
                $key = $fingerprint
                if ($baseline.startBasis -ceq 'semantic') {
                    $key = Read-GraphSemantic $fingerprint
                }
                if ($key -ceq $result.expectedStart) {
                    $record.reached = $true
                    break
                }
            }
            Start-Sleep -Milliseconds 400
        } while ($timer.Elapsed.TotalSeconds -lt $WarmupSeconds)
    } catch {
        $result.status = 'warmup_failed'
        $record.error = $_.Exception.Message
    } finally {
        Close-Session $owned $record
    }
    if ($result.status -cne 'start_not_reached') { return [pscustomobject]$result }
    # Stopping can race with an action already in flight. Only a fresh preview
    # after finalization can qualify the next session for a measured attempt.
    $result.previewStart = Read-PreviewStart
}
if ($result.previewStart -cne $result.expectedStart) { return [pscustomobject]$result }

$owned = Start-Session 'candidate'
$result.requestId = $owned.requestId
$result.sessionId = $owned.identity.sessionId
$result.archive = $owned.artifactDir
try {
    if ($owned.configDigest -cne $baseline.configDigest -or $owned.config.versionCode -ne $baseline.versionCode) {
        $result.status = 'configuration_mismatch'
    } else {
        $proof = Wait-XTestExplorationStart -BaseUrl $base -Created $owned -RequestId $owned.requestId -Package $package
        $result.firstStepId = $proof.firstStepId
        $result.firstActionStart = $proof.sourceFingerprint
        if ($baseline.startBasis -ceq 'semantic') {
            $result.firstActionStart = Read-GraphSemantic $proof.sourceFingerprint
        }
        $current = Read-Session $owned
        $result.archive = $current.artifactDir
        $result.status = if ($result.firstActionStart -cne $result.expectedStart) { 'start_mismatch' }
            elseif (!$result.archive -or !$current.running) { 'verification_failed' }
            else { 'aligned' }
        $result.qualified = $result.status -ceq 'aligned'
    }
} catch {
    $result.status = 'verification_failed'
    $result.error = $_.Exception.Message
} finally {
    if (!$result.qualified) { Close-Session $owned $result }
}
[pscustomobject]$result
