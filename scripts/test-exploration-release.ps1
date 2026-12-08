$ErrorActionPreference='Stop'
$compare=Join-Path $PSScriptRoot 'compare-release-exploration.ps1'
$reference=[pscustomobject]@{
    schemaVersion='xtest-release-exploration/v1'
    runId='whitebox-reference'
    deviceBuild='test-system'
    versionCode=1
    package='sample.target'
    configDigest='C'*64
    agentSha256='A'*64
    evidenceSha256='F'*64
    startBasis='semantic'
    startFingerprint='entry'
    stopReason='duration_elapsed'
    completed=$true
    budgetMillis=60000
    durationMillis=60000
    executedActions=60
    semanticStates=20
    transitions=30
    depth=5
    activityCovered=4
    activityTotal=8
    captureAttempts=100
    captureSuccesses=100
    emptyTrees=0
    http503=0
    longestNoActionMillis=3000
    adEncounters=10
    adResumed=10
    adDirect=6
    adKnownSources=9
    adSamePage=5
    observedDangerousActions=0
    unverifiedSafetyActions=0
    crashCount=0
    nativeCrashCount=0
    anrCount=0
}
$baselinePath=[IO.Path]::GetTempFileName()
$candidatePath=[IO.Path]::GetTempFileName()
try{
    $reference | ConvertTo-Json | Set-Content -LiteralPath $baselinePath -Encoding UTF8
    function Test-Change([hashtable]$Change, [string]$ExpectedError, [switch]$ReleaseCandidate){
        $candidate=$reference.PSObject.Copy()
        $candidate.runId='whitebox-candidate'
        $candidate.evidenceSha256='B'*64
        foreach($key in $Change.Keys){$candidate.$key=$Change[$key]}
        $candidate | ConvertTo-Json | Set-Content -LiteralPath $candidatePath -Encoding UTF8
        $message=''
        try{& $compare -BaselinePath $baselinePath -CandidatePath $candidatePath -ExpectedAgentSha256 $reference.agentSha256 -ReleaseCandidate:$ReleaseCandidate}
        catch{$message=$_.Exception.Message}
        if(!$ExpectedError -and $message){throw $message}
        if($ExpectedError -and !$message.Contains($ExpectedError)){throw "Expected '$ExpectedError', got '$message'"}
    }
    Test-Change @{} ''
    Test-Change @{executedActions=54;transitions=27;depth=6} ''
    Test-Change @{adDirect=0;adSamePage=0;adKnownSources=2;adResumed=2;adEncounters=2} ''
    Test-Change @{stopReason='manual'} 'Incomplete full-duration'
    Test-Change @{configDigest='D'*64} 'Incomparable runs'
    Test-Change @{startFingerprint='other'} 'Incomparable runs'
    Test-Change @{agentSha256='E'*64} 'Agent digest'
    Test-Change @{evidenceSha256=$reference.evidenceSha256} 'reuses baseline'
    Test-Change @{semanticStates=$null} 'invalid semanticStates'
    Test-Change @{executedActions=1} 'executedActions'
    Test-Change @{depth=4} 'depth'
    Test-Change @{activityCovered=3} 'activityCovered'
    Test-Change @{transitions=1} 'transitions'
    Test-Change @{http503=10} 'http503'
    Test-Change @{captureSuccesses=1} 'Capture success'
    Test-Change @{longestNoActionMillis=$reference.budgetMillis} 'Longest inactivity'
    Test-Change @{unverifiedSafetyActions=3} ''
    Test-Change @{executedActions=120;unverifiedSafetyActions=6} ''
    Test-Change @{unverifiedSafetyActions=4} 'Unverified safety evidence'
    Test-Change @{unverifiedSafetyActions=60} 'Unverified safety evidence'
    Test-Change @{observedDangerousActions=1} 'dangerous input'
    Test-Change @{adDirect=11} 'Inconsistent advertising'
    Test-Change @{adDirect=0} 'adDirect rate'
    # A v1 baseline can still be used for the measures it recorded.
    $reference | Add-Member -NotePropertyMembers @{
        effectiveActions=42;newFrontierActions=35;terminalNoActionMillis=1000
        frontierWaitMillis=0;paymentProtections=7
    }
    Test-Change @{schemaVersion='xtest-release-exploration/v2'} ''
    $reference.schemaVersion='xtest-release-exploration/v2'
    $reference | ConvertTo-Json | Set-Content -LiteralPath $baselinePath -Encoding UTF8
    Test-Change @{} ''
    Test-Change @{paymentProtections=0} ''
    Test-Change @{crashCount=1;nativeCrashCount=1;anrCount=1} ''
    Test-Change @{paymentProtections=$null} 'invalid paymentProtections'
    Test-Change @{schemaVersion='xtest-release-exploration/v1'} 'missing v2'
    Test-Change @{effectiveActions=37} 'effectiveActions'
    Test-Change @{newFrontierActions=31} 'newFrontierActions'
    Test-Change @{terminalNoActionMillis=5000} 'Inconsistent exploration progress'
    Test-Change @{frontierWaitMillis=30000} ''
    Test-Change @{frontierWaitMillis=30001} 'frontierWaitMillis'
    $reference.longestNoActionMillis=40000
    $reference | ConvertTo-Json | Set-Content -LiteralPath $baselinePath -Encoding UTF8
    Test-Change @{terminalNoActionMillis=30001} 'terminalNoActionMillis'
    $reference | Add-Member -NotePropertyMembers @{
        newFrontierBasis='dispatched_swipe_history/v1'; repeatedSwipeFrontierCorrections=0; unverifiedFrontierHistory=0
    }
    Test-Change @{} 'newFrontierBasis differs'
    $reference | ConvertTo-Json | Set-Content -LiteralPath $baselinePath -Encoding UTF8
    Test-Change @{} ''
    Test-Change @{newFrontierBasis=$null} 'newFrontierBasis differs'
    Test-Change @{newFrontierBasis='unknown'} 'Unsupported newFrontierBasis'
    Test-Change @{unverifiedFrontierHistory=1;newFrontierActions=$null} 'Unverified swipe frontier history'
    $reference.repeatedSwipeFrontierCorrections=11
    $reference | ConvertTo-Json | Set-Content -LiteralPath $baselinePath -Encoding UTF8
    Test-Change @{repeatedSwipeFrontierCorrections=0} '' -ReleaseCandidate
    Test-Change @{repeatedSwipeFrontierCorrections=1} 'Release candidate mislabelled repeated swipes' -ReleaseCandidate
    Test-Change @{repeatedSwipeFrontierCorrections=1} ''
}finally{
    Remove-Item -LiteralPath $baselinePath,$candidatePath -Force
}
$scenarios=Join-Path (Split-Path -Parent $PSScriptRoot) 'tests/scenarios'
$deviceBaseline=Join-Path $scenarios 'baselines/honor-shortmax-2991-1800s-20261205.json'
function Test-ArchivedRegression([string]$negative,[string[]]$requiredFailures){
    $message=''
    try{& $compare -BaselinePath $deviceBaseline -CandidatePath $negative}
    catch{$message=$_.Exception.Message}
    foreach($expected in (@('Exploration regression requires review') + $requiredFailures)){
        if(!$message.Contains($expected)){throw "$negative did not trigger the expected regression for '$expected': $message"}
    }
    Write-Host "Verified archived exploration regression: $(Split-Path -Leaf $negative)"
}
foreach($sample in 'honor-shortmax-20261205_144808.json','honor-shortmax-20261205_152623.json'){
    Test-ArchivedRegression (Join-Path $scenarios "negative-controls/$sample") @('effectiveActions','newFrontierActions','terminalNoActionMillis','frontierWaitMillis')
}
$runScores=Join-Path (Split-Path -Parent $PSScriptRoot) 'docs/validations/runs'
Test-ArchivedRegression (Join-Path $runScores 'honor-shortmax-20261205_192733-scorecard.json') @('Unverified safety evidence per 100 executed actions')
Test-ArchivedRegression (Join-Path $runScores 'honor-shortmax-20261205_212639-scorecard.json') @('depth','terminalNoActionMillis')
Write-Host 'Exploration release comparison positive and negative controls passed'

$measureBack = Join-Path (Split-Path -Parent $PSScriptRoot) 'tests/e2e/measure-visible-back-deferrals.ps1'
$pages = @(
    @{ fingerprint = 'root'; semantic = 'list'; activity = 'example/.Main' },
    @{ fingerprint = 'variant'; semantic = 'list'; activity = 'example/.Main' },
    @{ fingerprint = 'detail'; semantic = 'details'; activity = 'example/.Detail' }
)
$edges = @()
$receipts = @()
$steps = foreach ($i in 1..9) {
    $id = "run:$i"
    $at = [DateTimeOffset]::Parse('2026-01-01T00:00Z').AddSeconds(10 * $i)
    $destination = 'detail'
    if ($i -eq 1) { $destination = 'external:browser' }
    if ($i -eq 3) { $destination = 'variant' }
    if ($i -eq 4) { $destination = '' }
    $step = @{ stepId = $id; observationId = "obs$i"; from = 'root'; destination = $destination
        action = @{ id = 'open' }; deferredBackActionId = 'back' }
    $receipt = @{ stepId = $id; observationId = "obs$i"; sourceFingerprint = 'root'; status = 'executed'
        settledFingerprint = $destination; acceptedAt = $at; finishedAt = $at.AddSeconds(3) }
    if ($destination) { $receipt.settledObservationId = "settled$i" }
    if ($i -eq 1) { $step.interruption = @{ package = 'browser'; recoveredDestination = 'detail' } }
    if ($i -eq 5) { $receipt.observationId = 'other' }
    if ($i -eq 6) { $receipt.status = 'rejected' }
    if ($i -eq 9) { $receipt.sourceFingerprint = 'different' }
    $edges += @{ stepId = $id; from = 'root'; to = $destination; actionId = 'open'; directNavigation = $i -in 2,8 }
    $receipts += $receipt
    $step
}
$state = @{ package = 'example'; recoveryActions = @(@{ requestedAt = $receipts[7].acceptedAt.AddSeconds(1) }) }
$sample = & $measureBack -Steps $steps -Receipts $receipts -Graph @{ states = $pages; edges = $edges } -State $state
if ($sample.marked -ne 9 -or $sample.executed -ne 6 -or $sample.externalHandoffs -ne 1 -or
    $sample.directSemanticChanges -ne 1 -or $sample.settledSamePage -ne 1 -or $sample.unsettledExecuted -ne 1 -or
    $sample.unverifiedExecution -ne 3 -or $sample.unverifiedLanding -ne 2) {
    throw "Visible Back deferral attribution disagrees with receipts and graph: $($sample | ConvertTo-Json -Compress)"
}
if ($null -ne (& $measureBack -Steps @(@{ from = 'root' }) -Receipts @() -Graph @{} -State $state)) {
    throw 'An archive without deferral markers acquired attribution'
}
Write-Host 'Visible Back deferral attribution checks passed'

$measureFrontier = Join-Path (Split-Path -Parent $PSScriptRoot) 'tests/e2e/measure-frontier-actions.ps1'
$steps = @(foreach ($i in 1..11) {
    @{ stepId = "step$i"; observationId = "obs$i"; from = 'layout'; workEvidence = 'new_frontier'
        action = @{ type = 'swipe'; id = 'forward' } }
})
$receipts = @(foreach ($s in $steps) {
    @{ stepId = $s.stepId; observationId = $s.observationId; sourceFingerprint = $s.from
        actionFingerprint = 'a'*64; status = 'executed'; acceptedAt = $at; finishedAt = $at }
})
$receipts[0].status = 'rejected'
$receipts[1].status = 'failed'
$steps[2].action.specialKind = 'onboarding'
$steps[2].workEvidence = 'other'
$steps[3].action.recovery = $true
$steps[3].workEvidence = 'other'
$steps[4].action.backtrack = $true
$steps[4].workEvidence = 'other'
# First ordinary dispatch then a duplicate, an independent page and another direction.
$steps[7].from = $receipts[7].sourceFingerprint = 'Layout'
$steps[8].action.id = 'reverse'
$steps[9].action.type = 'tap'
$steps[10].action.id = 'reverse'
$steps[10].workEvidence = 'repeated'
$sample = & $measureFrontier -Steps $steps -Receipts $receipts
if ($sample.actions -ne 4 -or $sample.repeatedSwipeCorrections -ne 1 -or $sample.unverified) {
    throw 'Legacy frontier score did not distinguish repeat dispatches, source layouts and action IDs'
}
$steps[6].workEvidence = 'repeated'
$sample = & $measureFrontier -Steps $steps -Receipts $receipts
if ($sample.actions -ne 4 -or $sample.repeatedSwipeCorrections -ne 0) { throw 'Corrected labels must rescore idempotently' }
$steps[5].knownPathReplay = $true
$steps[5].workEvidence = 'other'
$steps[6].workEvidence = 'new_frontier'
$sample = & $measureFrontier -Steps $steps -Receipts $receipts
if ($sample.actions -ne 3 -or $sample.repeatedSwipeCorrections -ne 1) { throw 'An executed replay must spend the first dispatch' }
$sample = & $measureFrontier -Steps $steps -Receipts $receipts -ExpectedSteps ($steps.Count + 1)
if ($null -ne $sample.actions -or $sample.unverified -ne 1) { throw 'A partial archive cannot establish the first dispatch' }
$receipts[6].sourceFingerprint = 'unrelated'
$receipts[8].status = 'accepted'
$sample = & $measureFrontier -Steps $steps -Receipts (@($receipts[1..10]) + $receipts[7])
if ($null -ne $sample.actions -or $sample.unverified -ne 4) { throw 'Missing, mismatched, pending and duplicate receipts must remain unverified' }
Write-Host 'Swipe frontier history attribution checks passed'
