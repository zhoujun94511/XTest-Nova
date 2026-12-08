param(
    [Parameter(Mandatory)][string]$RunDir,
    [Parameter(Mandatory)][string]$DeviceBuild,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}$')][string]$AgentSha256
)
$ErrorActionPreference='Stop'
$root=Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$dir=(Resolve-Path -LiteralPath $RunDir).Path
$state=Get-Content -LiteralPath (Join-Path $dir 'state.json') -Raw | ConvertFrom-Json
$index=Get-Content -LiteralPath (Join-Path $dir 'evidence.json') -Raw | ConvertFrom-Json
if(!$state.requestId -or $index.identity.runId -cne $state.requestId -or $state.running -or $state.finalizing){
    throw 'Expected matching terminal state and evidence index'
}
foreach($file in 'state.json','steps.json','graph.json','receipts.json','health-samples.json'){
    $entries=@($index.items | Where-Object { [IO.Path]::GetFileName($_.path) -ceq $file })
    if($entries.Count -ne 1 -or (Get-FileHash -LiteralPath (Join-Path $dir $file)).Hash -ne $entries[0].sha256){
        throw "Archive evidence digest mismatch: $file"
    }
}
Push-Location $root
try{
    $json=go run -mod=vendor ./agent/cmd/exploration-compare -go-run $dir -require-full-duration
    if($LASTEXITCODE){throw 'Unable to import exploration evidence'}
    $report=($json -join [Environment]::NewLine) | ConvertFrom-Json
}finally{Pop-Location}
if($report.outcome.target -ceq 'incident_observed' -and $report.outcome.engine -ceq 'no_error_observed'){
    throw "Target incident requires review before using this run for a performance comparison: Java=$($state.incidents.crashCount), native=$($state.incidents.nativeCrashCount), ANR=$($state.incidents.anrCount), archive=$dir"
}
if($report.verdict.status -ne 'passed' -or !$state.config.requireFullDuration){
    throw "Full-duration checkpoints failed: $($report.verdict.reason)"
}
$quality=$report.goQuality
$steps=@(Get-Content -LiteralPath (Join-Path $dir 'steps.json') -Raw | ConvertFrom-Json)
if (!$steps.Count -or $null -eq $quality.longestNoActionMillis) { throw 'Missing executed action timeline' }
# Use the same step timestamps as GoMetrics.timeRates, including the final action.
$lastAction=($steps | ForEach-Object { [DateTimeOffset]$_.at } | Sort-Object -Descending | Select-Object -First 1)
$tailMillis=[long][math]::Floor((([DateTimeOffset]$state.endedAt)-$lastAction).TotalMilliseconds)
$classified=@($steps | Where-Object { $_.workEvidence })
$schema='xtest-release-exploration/v1'
$frontier=$null
$receipts = Get-Content -LiteralPath (Join-Path $dir 'receipts.json') -Raw | ConvertFrom-Json
if ($classified.Count -and $null -ne $quality.effectiveActions) {
    $schema='xtest-release-exploration/v2'
    $frontier = & "$PSScriptRoot/measure-frontier-actions.ps1" -Steps $steps -Receipts $receipts -ExpectedSteps $state.steps
}
$entryKind='semantic'
$entry=$quality.progress.initialSemantic
if(!$entry){
    $entryKind='first_action_source'
    $entry=$steps[0].from
}
$windows=@($state.adRecoveryWindows | Where-Object { $_ -and $_.workStepId })
$knownSources=@($windows | Where-Object { $_.sourceSemantic })

$adRecoveryDetails = [ordered]@{
    warmAttemptWindows = 0
    warmAttemptWindowsByBranch = [ordered]@{ ad_warm_launcher = 0; ad_resume_task = 0 }
    warmResumedWithoutCold = 0
    warmSamePageWithoutCold = 0
    coldWindows = 0
    totalMillisToWork = 0L
    longestMillisToWork = 0L
}
$warmEvents = @($state.recoveryActions | Where-Object { $_.branch -cin 'ad_warm_launcher','ad_resume_task' })
$workStepIds = @{}
foreach ($step in $steps) {
    if ($step.stepId -and !$step.action.recovery -and !$step.action.backtrack -and !$step.action.specialKind -and $step.action.type -cne 'back') {
        $workStepIds[$step.stepId] = $true
    }
}
$totalTicks = 0L
$longestTicks = 0L
$timedWindows = 0
foreach ($window in $state.adRecoveryWindows) {
    if ($window.relaunchAt) { $adRecoveryDetails.coldWindows++ }
    if (!$window.startedAt) {
        if ($window.warmLauncherStatus) { $adRecoveryDetails.warmAttemptWindows++ }
        continue
    }
    $start = [DateTimeOffset]$window.startedAt
    $end = if ($window.workAt) { [DateTimeOffset]$window.workAt } else { [DateTimeOffset]$state.endedAt }
    $events = @($warmEvents | Where-Object { [DateTimeOffset]$_.requestedAt -ge $start -and [DateTimeOffset]$_.requestedAt -lt $end })
    foreach ($branch in ($events.branch | Sort-Object -Unique)) {
        $adRecoveryDetails.warmAttemptWindowsByBranch[$branch]++
    }
    if ($window.warmLauncherStatus -or $events.Count) { $adRecoveryDetails.warmAttemptWindows++ }
    if (!$window.workStepId -or !$window.workAt -or !$workStepIds.ContainsKey($window.workStepId)) { continue }
    $ticks = ($end - $start).Ticks
    $totalTicks += $ticks
    $longestTicks = [Math]::Max($longestTicks, $ticks)
    $timedWindows++
    $executed = @($events | Where-Object { $_.status -ceq 'executed' -and $_.finishedAt -and [DateTimeOffset]$_.finishedAt -le $end })
    if (!$window.relaunchAt -and ($window.warmLauncherStatus -ceq 'executed' -or $executed.Count)) {
        $adRecoveryDetails.warmResumedWithoutCold++
        if ($window.sourceSemantic -and $window.outcome -ceq 'source_page') { $adRecoveryDetails.warmSamePageWithoutCold++ }
    }
}
if ($timedWindows -eq $windows.Count) {
    $adRecoveryDetails.totalMillisToWork = [long][Math]::Floor($totalTicks / [TimeSpan]::TicksPerMillisecond)
    $adRecoveryDetails.longestMillisToWork = [long][Math]::Floor($longestTicks / [TimeSpan]::TicksPerMillisecond)
} else {
    $adRecoveryDetails.totalMillisToWork = $adRecoveryDetails.longestMillisToWork = $null
}
if ($state.adEncounters -gt 0 -and !$state.adRecoveryWindows) { $adRecoveryDetails = $null }

$scorecard = [ordered]@{
    schemaVersion=$schema
    runId=$state.requestId
    archive=$state.artifactDir
    evidenceSha256=(Get-FileHash -LiteralPath (Join-Path $dir 'evidence.json')).Hash
    agentSha256=$AgentSha256.ToUpperInvariant()
    deviceBuild=$DeviceBuild
    package=$state.package
    versionCode=$state.config.versionCode
    configDigest=$state.configDigest
    startBasis=$entryKind
    startFingerprint=$entry
    startedAt=$state.startedAt
    endedAt=$state.endedAt
    budgetMillis=$report.budgetMillis
    durationMillis=$report.durationMillis
    stopReason=$state.stopReason
    completed=$report.completed
    steps=$report.metrics.steps
    executedActions=$quality.executedActions
    effectiveActions=$quality.effectiveActions
    newFrontierActions=$frontier.actions
    states=$report.metrics.statesDiscovered
    semanticStates=$quality.semanticStates
    transitions=$quality.uniqueSemanticTransitions
    depth=$quality.maxShortestPathDepth
    activityCovered=$state.activityCovered
    activityTotal=$state.activityTotal
    longestNoActionMillis=$quality.longestNoActionMillis
    terminalNoActionMillis=$tailMillis
    adEncounters=[int]$state.adEncounters
    adResumed=$windows.Count
    adDirect=[int]$state.adDirectRecoveries
    adKnownSources=$knownSources.Count
    adSamePage=@($knownSources | Where-Object { $_.outcome -ceq 'source_page' }).Count
    adRecoveryDetails=$adRecoveryDetails
    frontierWaitMillis=[long]$state.frontierWaitMillis
    captureAttempts=$report.health.totals.attempts
    captureSuccesses=$report.health.totals.successes
    observedDangerousActions=$report.metrics.observedDangerousActions
    paymentProtections=$report.metrics.paymentProtections
    unverifiedSafetyActions=$report.metrics.unverifiedSafetyActions
    http503=$report.health.totals.http503
    emptyTrees=$report.health.totals.emptyTrees
    crashCount=$state.incidents.crashCount
    nativeCrashCount=$state.incidents.nativeCrashCount
    anrCount=$state.incidents.anrCount
    incidentLogTruncated=$state.incidents.truncated
}
if ($schema -ceq 'xtest-release-exploration/v2') {
    $scorecard.newFrontierBasis = 'dispatched_swipe_history/v1'
    $scorecard.repeatedSwipeFrontierCorrections = $frontier.repeatedSwipeCorrections
    $scorecard.unverifiedFrontierHistory = $frontier.unverified
}
if ($steps | Where-Object { $_.deferredBackActionId } | Select-Object -First 1) {
    $graph = Get-Content -LiteralPath (Join-Path $dir 'graph.json') -Raw | ConvertFrom-Json
    $scorecard.visibleBackDeferrals = & "$PSScriptRoot/measure-visible-back-deferrals.ps1" -Steps $steps -Receipts $receipts -Graph $graph -State $state
}
$scorecard | ConvertTo-Json -Depth 3
