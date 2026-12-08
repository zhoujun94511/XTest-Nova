param($Steps, $Receipts, $Graph, $State)

# Older archives have no marker, including when the feature was unavailable.
$marked = @($Steps | Where-Object { $_.deferredBackActionId })
if (!$marked.Count) { return }

$counts = [ordered]@{ marked = $marked.Count; executed = 0; externalHandoffs = 0; directSemanticChanges = 0
    settledSamePage = 0; unsettledExecuted = 0; unverifiedLanding = 0; unverifiedExecution = 0 }
$receiptById = @{}
$inputStarts = [Collections.Generic.List[DateTimeOffset]]::new()
foreach ($receipt in $Receipts) {
    if (!$receipt.stepId) { continue }
    if ($receipt.status -cne 'rejected' -and $receipt.acceptedAt) {
        $inputStarts.Add([DateTimeOffset]$receipt.acceptedAt)
    }
    if ($receiptById.ContainsKey($receipt.stepId)) { $receiptById[$receipt.stepId] = $null }
    else { $receiptById[$receipt.stepId] = $receipt }
}
$breaks = @(foreach ($r in @($State.recoveryActions) + @($State.relaunches)) {
    if ($r.requestedAt -and $r.status -cne 'skipped_budget') { [DateTimeOffset]$r.requestedAt }
}) + $inputStarts.ToArray()
$edgeById = @{}
foreach ($edge in $Graph.edges) {
    if (!$edge.stepId) { continue }
    if ($edgeById.ContainsKey($edge.stepId)) { $edgeById[$edge.stepId] = $null }
    else { $edgeById[$edge.stepId] = $edge }
}
$pages = @{}
foreach ($page in $Graph.states) {
    if ($page.fingerprint -and $page.semantic -and $page.activity -and $State.package -and
        $page.activity.StartsWith($State.package + '/', [StringComparison]::Ordinal)) {
        $pages[$page.fingerprint] = $page.semantic
    }
}
foreach ($step in $marked) {
    $r = if ($step.stepId) { $receiptById[$step.stepId] }
    if (!$r -or $r.status -cne 'executed' -or !$step.from -or !$step.observationId -or !$step.action.id -or
        $step.action.id -ceq $step.deferredBackActionId -or $r.sourceFingerprint -cne $step.from -or
        $r.observationId -cne $step.observationId -or !$r.acceptedAt -or !$r.finishedAt -or
        [DateTimeOffset]$r.finishedAt -lt [DateTimeOffset]$r.acceptedAt) {
        $counts.unverifiedExecution++
        continue
    }
    $counts.executed++
    if (!$step.destination -and !$r.settledFingerprint -and !$r.settledObservationId) {
        $counts.unsettledExecuted++
        continue
    }
    if (!$step.destination -or !$r.settledObservationId -or $r.settledFingerprint -cne $step.destination -or
        $r.interruptedBy -or !$pages.ContainsKey($step.from)) { continue }
    $start = [DateTimeOffset]$r.acceptedAt
    $end = [DateTimeOffset]$r.finishedAt
    if ($breaks | Where-Object { $_ -gt $start -and $_ -le $end } | Select-Object -First 1) { continue }
    $external = $step.interruption.package
    if ($external -and $external -cne $State.package -and $step.destination -ceq ('external:' + $external)) {
        $counts.externalHandoffs++
    } else {
        $edge = $edgeById[$step.stepId]
        if ($step.interruption -or !$edge -or $edge.from -cne $step.from -or $edge.to -cne $step.destination -or
            $edge.actionId -cne $step.action.id -or !$pages.ContainsKey($step.destination)) { continue }
        if ($pages[$step.from] -ceq $pages[$step.destination]) { $counts.settledSamePage++ }
        elseif ($edge.directNavigation -eq $true) { $counts.directSemanticChanges++ }
    }
}
$counts.unverifiedLanding = $counts.executed - $counts.externalHandoffs - $counts.directSemanticChanges - $counts.settledSamePage - $counts.unsettledExecuted
$counts
