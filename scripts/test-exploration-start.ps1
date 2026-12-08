$ErrorActionPreference = 'Stop'
$entry = Join-Path $PSScriptRoot '../tests/e2e/start-aligned-exploration.ps1'
$baselinePath = [IO.Path]::GetTempFileName()
$fixture = @{package='example.target'; execute=$true; requireFullDuration=$true; durationSeconds=1800; versionCode=3}
$reference = @{
    runId='frozen'; package=$fixture.package; configDigest='known'; versionCode=3
    completed=$true; startBasis='semantic'; startFingerprint='entry'; budgetMillis=1800000
}
function Invoke-RestMethod($Uri, $Method='Get', $Body, $Headers, $TimeoutSec, $ContentType) {
    $path = ([Uri]$Uri).AbsolutePath
    switch ("$Method $path") {
        'Get /foregroundPkg' { return @{package=$fixture.package} }
        'Post /v1/exploration/preview' {
            if ($api.current.running) { throw 'Preview attempted a second capture during exploration' }
            $page = $api.previews.Dequeue()
            if ($page -match '^http-(\d+)$') {
                $failure = [Exception]::new("Preview returned $($Matches[1])")
                $failure | Add-Member -NotePropertyName Response -NotePropertyValue @{StatusCode=[int]$Matches[1]}
                throw $failure
            }
            return @{analysis=@{semantic=$page; fingerprint="raw-$page"}}
        }
        'Post /v1/exploration/sessions' {
            $submitted = $Body | ConvertFrom-Json
            if ($submitted.versionCode) { throw 'Client supplied an installed version' }
            $api.starts.Add($submitted)
            $api.current = @{
                running=$true; package=$fixture.package; requestId=$submitted.requestId; config=@{versionCode=3}
                identity=@{sessionId=[Guid]::NewGuid().ToString(); ownerToken='mock-token'}
                configDigest=$api.digest; startedAt='2026-01-01T00:00:00Z'
                currentFingerprint="raw-$($api.source)"
                steps=2; artifactDir="/archive/$($api.starts.Count)"
            }
            return $api.current
        }
        'Get /v1/exploration/sessions/current' { return $api.current }
        'Delete /v1/exploration/sessions/current' {
            if ($Headers['X-XTest-Session-Id'] -cne $api.current.identity.sessionId -or $Headers['X-XTest-Owner-Token'] -cne $api.current.identity.ownerToken) {
                throw 'Attempted to stop a foreign session'
            }
            $api.stops.Add($api.current.requestId)
            $api.current.running = $false
            return $api.current
        }
        'Get /v1/exploration/graph' {
            return @{states=@(@{fingerprint="raw-$($api.source)"; semantic=$api.source})}
        }
        'Get /v1/exploration/steps' {
            return @(
                @{number=5; stepId='first'; from="raw-$($api.source)"; action=@{type='tap'}}
                @{number=6; stepId='next'; from='raw-entry'; action=@{type='tap'}}
            )
        }
        'Get /v1/exploration/receipts' {
            return @{receipts=@(@{stepId='rejected'; status='failed'}, @{stepId='first'; status='executed'}, @{stepId='next'; status='executed'})}
        }
        default { throw "Unexpected mock call $Method $path" }
    }
}
function Test-Start([string[]]$Previews, [string]$Source, [int]$Limit, [string]$Digest='known') {
    $api = @{
        starts=[Collections.Generic.List[object]]::new(); stops=[Collections.Generic.List[string]]::new()
        previews=[Collections.Generic.Queue[string]]::new($Previews); source=$Source; digest=$Digest; current=@{running=$false}
    }
    $reference | ConvertTo-Json | Set-Content -LiteralPath $baselinePath
    $run = & $entry -BaseUrl http://fixture -BaselinePath $baselinePath -Config $fixture -MaxWarmups $Limit -WarmupSeconds 60
    if ($api.previews.Count) { throw 'Missing final preview' }
    return @{run=$run; api=$api}
}
try {
    $check = Test-Start -Previews other,entry -Source entry -Limit 1
    if (!$check.run.qualified -or $check.run.firstStepId -cne 'first' -or $check.run.archive -cne '/archive/2' -or
        $check.run.warmups.Count -ne 1 -or !$check.run.warmups[0].reached -or $check.api.stops.Count -ne 1 -or
        $check.api.stops[0] -cne $check.run.warmups[0].requestId -or $check.api.starts[0].durationSeconds -ne 60 -or
        $check.api.starts[1].durationSeconds -ne 1800 -or !$check.api.current.running) { throw 'Warm-up isolation failed' }

    $check = Test-Start -Previews other,other -Source entry -Limit 1
    if ($check.run.status -cne 'start_not_reached' -or $check.api.starts.Count -ne 1 -or $check.run.requestId) {
        throw 'A drifted warm-up passed its final preview'
    }
    $check = Test-Start -Previews entry -Source other -Limit 0
    if ($check.run.status -cne 'start_mismatch' -or $check.run.firstActionStart -cne 'other' -or
        $check.run.archive -cne '/archive/1' -or $check.api.stops[0] -cne $check.run.requestId -or $check.api.current.running) {
        throw 'First-action mismatch was not retained and stopped'
    }
    $check = Test-Start -Previews entry -Source entry -Limit 0 -Digest wrong
    if ($check.run.status -cne 'configuration_mismatch' -or $check.api.current.running) { throw 'Wrong configuration passed' }
    $check = Test-Start -Previews http-409,entry -Source entry -Limit 0
    if (!$check.run.qualified) { throw 'Unstable idle preview was not retried' }
    foreach ($status in 409,503) {
        $responses = if ($status -eq 409) { 'http-409','http-409','http-409' } else { 'http-503' }
        $check = Test-Start -Previews $responses -Source entry -Limit 1
        if ($check.run.status -cne 'preview_failed' -or $check.run.previewHttpStatus -ne $status -or $check.api.starts.Count) {
            throw 'Preview HTTP failure did not preserve its status or bound retries'
        }
    }

    $reference.startBasis = 'first_action_source'
    $reference.startFingerprint = 'raw-entry'
    $check = Test-Start -Previews entry -Source entry -Limit 0
    if (!$check.run.qualified -or $check.run.firstActionStart -cne 'raw-entry' -or $check.api.stops.Count) { throw 'Exact starting fingerprint failed' }
} finally {
    Remove-Item -LiteralPath $baselinePath
}
Write-Host 'Frozen entry checks passed for exact and semantic starts, warm-up isolation, and first-action drift.'
