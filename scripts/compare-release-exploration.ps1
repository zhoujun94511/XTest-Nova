param(
    [Parameter(Mandatory)][string]$BaselinePath,
    [Parameter(Mandatory)][string]$CandidatePath,
    [ValidatePattern('^[a-fA-F0-9]{64}$')][string]$ExpectedAgentSha256,
    [switch]$ReleaseCandidate
)
$ErrorActionPreference='Stop'
$baseline=Get-Content -LiteralPath $BaselinePath -Raw | ConvertFrom-Json
$candidate=Get-Content -LiteralPath $CandidatePath -Raw | ConvertFrom-Json
$v1='xtest-release-exploration/v1'
$v2='xtest-release-exploration/v2'
foreach($run in $baseline,$candidate){
    if($run.schemaVersion -cnotin @($v1,$v2)){throw 'Unsupported exploration scorecard'}
    foreach($key in 'configDigest','evidenceSha256','agentSha256'){
        if($run.$key -notmatch '^[0-9a-fA-F]{64}$'){throw "Missing or invalid $key"}
    }
    foreach($key in 'runId','deviceBuild','package','startBasis','startFingerprint'){
        if([string]::IsNullOrWhiteSpace($run.$key)){throw "Missing $key"}
    }
    $measures=@('versionCode','budgetMillis','durationMillis','activityTotal','activityCovered','executedActions','semanticStates','transitions','depth','captureAttempts','captureSuccesses','http503','emptyTrees','longestNoActionMillis','adEncounters','adResumed','adDirect','adKnownSources','adSamePage','observedDangerousActions','unverifiedSafetyActions')
    if($run.schemaVersion -ceq $v2){
        $measures+=@('effectiveActions','newFrontierActions','terminalNoActionMillis','frontierWaitMillis','paymentProtections')
        if ($null -ne $run.newFrontierBasis) {
            if ($run.newFrontierBasis -cne 'dispatched_swipe_history/v1') { throw 'Unsupported newFrontierBasis' }
            $measures+=@('repeatedSwipeFrontierCorrections','unverifiedFrontierHistory')
            if ($run.unverifiedFrontierHistory -gt 0) { throw 'Unverified swipe frontier history' }
        }
    }
    foreach($key in $measures){
        $value=$run.$key
        if($null -eq $value -or $value -is [string] -or $value -is [bool] -or [string]$value -notmatch '^\d+$'){throw "Missing or invalid $key"}
    }
    if($run.schemaVersion -ceq $v2 -and ($run.effectiveActions -gt $run.executedActions -or $run.newFrontierActions -gt $run.executedActions -or $run.terminalNoActionMillis -gt $run.longestNoActionMillis+1 -or $run.frontierWaitMillis -gt $run.durationMillis)){throw 'Inconsistent exploration progress measures'}
    if($run.budgetMillis -le 0 -or $run.completed -isnot [bool] -or !$run.completed -or $run.stopReason -cne 'duration_elapsed' -or $run.durationMillis -lt $run.budgetMillis){throw 'Incomplete full-duration run'}
    if($run.adSamePage -gt $run.adKnownSources -or $run.adKnownSources -gt $run.adResumed -or
        $run.adDirect -gt $run.adResumed -or $run.adResumed -gt $run.adEncounters){
        throw 'Inconsistent advertising observations'
    }
    if($run.executedActions -le 0 -or $run.captureAttempts -le 0 -or $run.captureSuccesses -le 0 -or $run.captureSuccesses -gt $run.captureAttempts -or $run.activityTotal -le 0 -or $run.activityCovered -gt $run.activityTotal){throw 'Invalid activity or acquisition evidence'}
}
if($baseline.schemaVersion -ceq $v2 -and $candidate.schemaVersion -cne $v2){throw 'Candidate is missing v2 progress measures'}
if($baseline.schemaVersion -ceq $v2 -and $baseline.newFrontierBasis -cne $candidate.newFrontierBasis){
    throw 'Incomparable runs: newFrontierBasis differs. Re-measure the baseline and candidate from their original archives.'
}
if($ExpectedAgentSha256 -and $candidate.agentSha256 -ne $ExpectedAgentSha256){throw 'Candidate Agent digest differs from the release binary'}
if ($ReleaseCandidate -and $candidate.schemaVersion -ceq $v2 -and $candidate.newFrontierBasis -and $candidate.repeatedSwipeFrontierCorrections -gt 0) {
    throw "Release candidate mislabelled repeated swipes as new frontier: $($candidate.repeatedSwipeFrontierCorrections)"
}
if($baseline.runId -ceq $candidate.runId -or $baseline.evidenceSha256 -eq $candidate.evidenceSha256){throw 'Candidate reuses baseline evidence'}
foreach($key in 'deviceBuild','package','versionCode','configDigest','budgetMillis','activityTotal','startBasis','startFingerprint'){
    if($baseline.$key -cne $candidate.$key){throw "Incomparable runs: $key differs"}
}
$regressions=@()
$work=@('executedActions','semanticStates','transitions')
if($baseline.schemaVersion -ceq $v2){$work+=@('effectiveActions','newFrontierActions')}
foreach($key in $work){
    if($candidate.$key -lt 0.9*$baseline.$key){$regressions+="$key $($baseline.$key) -> $($candidate.$key)"}
}
foreach($key in 'activityCovered','depth'){
    if($candidate.$key -lt $baseline.$key){$regressions+="$key $($baseline.$key) -> $($candidate.$key)"}
}
foreach($key in 'http503','emptyTrees'){
    if($candidate.$key -gt $baseline.$key){$regressions+="$key $($baseline.$key) -> $($candidate.$key)"}
}
if($candidate.captureSuccesses/$candidate.captureAttempts -lt $baseline.captureSuccesses/$baseline.captureAttempts-0.01){
    $regressions+='Capture success rate dropped by over one percentage point'
}
if($candidate.longestNoActionMillis -gt 1.1*$baseline.longestNoActionMillis+5000){
    $regressions+="Longest inactivity $($baseline.longestNoActionMillis) -> $($candidate.longestNoActionMillis) ms"
}
if($baseline.schemaVersion -ceq $v2){
    # Permit one recovery observation window when the baseline has a near-zero tail or wait.
    foreach($key in 'terminalNoActionMillis','frontierWaitMillis'){
        if($candidate.$key -gt [math]::Max(30000,1.1*$baseline.$key+5000)){
            $regressions+="$key $($baseline.$key) -> $($candidate.$key) ms"
        }
    }
}
# An audit issue can come from a receipt or its step association. This is a
# density per 100 executed actions and can exceed 100 for malformed archives.
$baselineAuditDensity=100 * [decimal]$baseline.unverifiedSafetyActions / $baseline.executedActions
$candidateAuditDensity=100 * [decimal]$candidate.unverifiedSafetyActions / $candidate.executedActions
if($candidateAuditDensity -gt $baselineAuditDensity + 5){
    $regressions+="Unverified safety evidence per 100 executed actions: $([math]::Round($baselineAuditDensity,2)) -> $([math]::Round($candidateAuditDensity,2))"
}
if($candidate.observedDangerousActions -gt 0){$regressions+='Observed dangerous input'}
foreach($pair in @(@('adResumed','adEncounters'),@('adDirect','adResumed'),@('adSamePage','adKnownSources'))){
    $count,$total=$pair
    if($baseline.$total -ge 5 -and $candidate.$total -ge 5 -and
        $candidate.$count/$candidate.$total -lt $baseline.$count/$baseline.$total-0.20){
        $regressions+="$count rate dropped by over 20 percentage points"
    }
}
if($regressions.Count){throw ("Exploration regression requires review: "+($regressions -join ', '))}
Write-Host "Comparable exploration sample passed: $($candidate.runId)"
