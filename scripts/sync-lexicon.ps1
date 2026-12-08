param(
    [string]$Source = "$PSScriptRoot\..\configs\lexicon\exploration-lexicon.json",
    [switch]$CheckOnly
)
$ErrorActionPreference = 'Stop'

if (-not (Test-Path -LiteralPath $Source)) {
    throw "Lexicon source not found: $Source"
}

$raw = Get-Content -LiteralPath $Source -Raw -Encoding UTF8
$parsed = $raw | ConvertFrom-Json
if ($parsed.schemaVersion -ne 'xtest-nova-lexicon/v1') {
    throw "Unsupported lexicon schemaVersion: $($parsed.schemaVersion)"
}

$root = Resolve-Path "$PSScriptRoot\.."
$targets = @(
    (Join-Path $root 'agent\internal\exploration\lexicon_default.json'),
    (Join-Path $root 'runner\src\main\resources\lexicon\exploration-lexicon.json'),
    (Join-Path $root 'uiautomator\test\src\main\assets\exploration-lexicon.json')
)

$sourceHash = (Get-FileHash -LiteralPath $Source -Algorithm SHA256).Hash
foreach ($target in $targets) {
    if ($CheckOnly) {
        if (-not (Test-Path -LiteralPath $target)) {
            throw "Missing synced lexicon target: $target (run scripts/sync-lexicon.ps1)"
        }
        $targetHash = (Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash
        if ($targetHash -ne $sourceHash) {
            throw "Lexicon target out of sync: $target (run scripts/sync-lexicon.ps1)"
        }
        continue
    }
    $dir = Split-Path -Parent $target
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    Copy-Item -LiteralPath $Source -Destination $target -Force
    Write-Host "Synced lexicon -> $target"
}
