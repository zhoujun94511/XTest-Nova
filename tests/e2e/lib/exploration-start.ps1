function Assert-XTestExplorationIdentity {
    param($State, [string]$RequestId, [string]$Package, [string]$SessionId)
    if (-not $SessionId -or $State.identity.sessionId -cne $SessionId -or
        $State.requestId -cne $RequestId -or $State.package -cne $Package -or -not $State.startedAt) {
        throw "Expected exploration $RequestId on $Package, received '$($State.requestId)' on '$($State.package)'"
    }
}

function Wait-XTestExplorationStart {
    param(
        [Parameter(Mandatory)][string]$BaseUrl,
        [Parameter(Mandatory)]$Created,
        [Parameter(Mandatory)][string]$RequestId,
        [Parameter(Mandatory)][string]$Package,
        [ValidateRange(1,600)][int]$TimeoutSeconds = 95
    )
    $sessionId = [string]$Created.identity.sessionId
    Assert-XTestExplorationIdentity $Created $RequestId $Package $sessionId
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $currentUrl = "$BaseUrl/v1/exploration/sessions/current"
    $firstPoll = $true
    do {
        $state = Invoke-RestMethod $currentUrl -TimeoutSec 10
        Assert-XTestExplorationIdentity $state $RequestId $Package $sessionId
        $foreground = (Invoke-RestMethod "$BaseUrl/foregroundPkg" -TimeoutSec 10).package
        if ($state.steps -gt 0) {
            $steps = Invoke-RestMethod "$BaseUrl/v1/exploration/steps" -TimeoutSec 10
            # Go appends dispatched actions in execution order. Rejected dispatches
            # may leave gaps in their numbers, including before the first entry.
            $first = $steps | Select-Object -First 1
            $receipts = (Invoke-RestMethod "$BaseUrl/v1/exploration/receipts" -TimeoutSec 10).receipts
            $receipt = $receipts | Where-Object { $_.stepId -ceq $first.stepId -and $_.status -ceq 'executed' } | Select-Object -First 1
            if ($first.stepId -and $receipt -and $foreground) {
                # The three current-session endpoints can change between reads.
                $latest = Invoke-RestMethod $currentUrl -TimeoutSec 10
                Assert-XTestExplorationIdentity $latest $RequestId $Package $sessionId
                return [pscustomobject]@{
                    requestId = $RequestId
                    sessionId = $sessionId
                    startedAt = $latest.startedAt
                    firstStepId = $first.stepId
                    action = $first.action.type
                    sourceFingerprint = $first.from
                    firstAcceptedAt = $receipt.acceptedAt
                    settledFingerprint = $receipt.settledFingerprint
                    foregroundAtCheck = $foreground
                    checkedAt = [DateTimeOffset]::UtcNow.ToString('o')
                }
            }
        }
        if (-not $state.running) { throw "Exploration $RequestId ended before first-action verification: $($state.stopReason), steps=$($state.steps), foreground=$foreground" }
        if ($firstPoll) {
            Write-Host "Awaiting first executed action for $RequestId, steps=$($state.steps), foreground=$foreground"
            $firstPoll = $false
        }
        Start-Sleep -Milliseconds 500
    } while ($timer.Elapsed.TotalSeconds -lt $TimeoutSeconds)
    throw "First action unverified after $TimeoutSeconds seconds for $RequestId, steps=$($state.steps), foreground=$foreground"
}
