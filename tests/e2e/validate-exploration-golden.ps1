param(
    [Parameter(Mandatory=$true)][string]$ScenarioFile,
    [Parameter(Mandatory=$true)][string]$BaselineReport,
    [Parameter(Mandatory=$true)][string]$CandidateReport,
    [string[]]$DeterminismReports=@(),
    [string]$OutputDir=(Join-Path $PSScriptRoot '..\reports\exploration-golden')
)

$ErrorActionPreference='Stop'
$repoRoot=[IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
$command=Join-Path $repoRoot 'agent\cmd\exploration-compare'
New-Item -ItemType Directory -Force $OutputDir | Out-Null

function Invoke-Comparison([string[]]$Arguments) {
    & go run $command @Arguments
    if($LASTEXITCODE -ne 0){throw "exploration comparison failed: $LASTEXITCODE"}
}
function Read-Utf8Json([string]$Path) {
    return [IO.File]::ReadAllText($Path, [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json
}

$scenarioPath = Join-Path $OutputDir 'scenario.json'
$comparisonPath = Join-Path $OutputDir 'comparison.json'
Invoke-Comparison @('-scenario-file',$ScenarioFile,'-out',$scenarioPath)
$scenario = Read-Utf8Json $scenarioPath
$tolerance = ([double]$scenario.coverageTolerancePercent).ToString([Globalization.CultureInfo]::InvariantCulture)
Invoke-Comparison @('-normalize',$BaselineReport,'-out',(Join-Path $OutputDir 'baseline.golden.json'))
Invoke-Comparison @('-normalize',$CandidateReport,'-out',(Join-Path $OutputDir 'candidate.golden.json'))
$comparisonArgs = @('-baseline',$BaselineReport,'-candidate',$CandidateReport,'-audit-scenario',$ScenarioFile,'-coverage-tolerance',$tolerance,'-out',$comparisonPath)
if ($null -ne $scenario.breadthTolerancePercent) {
    $breadthTolerance = ([double]$scenario.breadthTolerancePercent).ToString([Globalization.CultureInfo]::InvariantCulture)
    $comparisonArgs += @('-breadth-tolerance',$breadthTolerance)
}
Invoke-Comparison $comparisonArgs
$comparison = Read-Utf8Json $comparisonPath
$validationErrors = @()
if ($comparison.verdict -cne 'pass') {
    $validationErrors += "Comparison verdict '$($comparison.verdict)': $($comparison.reasons -join ', ')"
}

if($DeterminismReports.Count -gt 0){
    if($DeterminismReports.Count -lt 2){throw 'DeterminismReports requires at least two reports'}
    $determinismPath = Join-Path $OutputDir 'determinism.json'
    Invoke-Comparison @('-determinism',($DeterminismReports -join ','),'-out',$determinismPath)
    $determinism = Read-Utf8Json $determinismPath
    if ($determinism.deterministic -ne $true) {
        $validationErrors += "Determinism check failed: $($determinism.reason)"
    }
}

if ($validationErrors.Count) { throw ($validationErrors -join "`n") }
Write-Host "Exploration golden reports: $OutputDir"
