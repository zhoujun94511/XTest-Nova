param($Steps, $Receipts, [Nullable[int]]$ExpectedSteps)

# steps.json is in dispatch order. Even an unlabelled or replayed successful
# swipe spends the first dispatch for its exact source layout and action ID.
$result = [ordered]@{ actions = 0; repeatedSwipeCorrections = 0; unverified = 0 }
if ($null -ne $ExpectedSteps -and $Steps.Count -ne $ExpectedSteps) { $result.unverified++ }
$byStep = [Collections.Generic.Dictionary[string,object]]::new([StringComparer]::Ordinal)
foreach ($r in $Receipts) {
    if (!$r.stepId) {
        if ($r.status -cnotin 'failed','rejected') { $result.unverified++ }
        continue
    }
    if ($byStep.ContainsKey($r.stepId)) { $byStep[$r.stepId] = $null }
    else { $byStep[$r.stepId] = $r }
}
$history = [Collections.Generic.Dictionary[string,object]]::new([StringComparer]::Ordinal)
foreach ($step in $Steps) {
    $a = $step.action
    $labelledNew = $step.workEvidence -ceq 'new_frontier'
    $r = if ($step.stepId) { $byStep[$step.stepId] }
    if ($step.stepId) { [void]$byStep.Remove($step.stepId) }
    if ($a.type -cne 'swipe' -or $a.recovery -or $a.backtrack -or $a.specialKind) {
        if ($labelledNew) { $result.actions++ }
        continue
    }
    if (!$r -or !$a.id -or !$step.from -or !$step.observationId -or
        $r.sourceFingerprint -cne $step.from -or $r.observationId -cne $step.observationId) {
        $result.unverified++
        continue
    }
    if ($r.status -cin 'failed','rejected') { continue }
    if ($r.status -cne 'executed' -or $r.actionFingerprint -notmatch '^[a-fA-F0-9]{64}$' -or !$r.acceptedAt -or !$r.finishedAt -or
        [DateTimeOffset]$r.finishedAt -lt [DateTimeOffset]$r.acceptedAt) {
        $result.unverified++
        continue
    }
    if (!$history.ContainsKey($step.from)) {
        $history[$step.from] = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    }
    $first = $history[$step.from].Add($a.id)
    if ($labelledNew) {
        if ($first) { $result.actions++ }
        else { $result.repeatedSwipeCorrections++ }
    }
}
# An unmatched successful or unfinished input has no action identity in the
# step stream, so a later swipe cannot be proved to be the first.
foreach ($r in $byStep.Values) {
    if (!$r -or $r.status -cnotin 'failed','rejected') { $result.unverified++ }
}
if ($result.unverified) { $result.actions = $null }
$result
