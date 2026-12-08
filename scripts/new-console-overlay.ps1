param(
    [Parameter(Mandatory)][string]$CompressedPath,
    [string]$CompressedScriptPath,
    [Parameter(Mandatory)][string]$OverlayPath,
    [string]$CompressedStylePath,
    [string]$CompressedPerformancePath
)
$ErrorActionPreference='Stop'
$web=Join-Path $PSScriptRoot '../agent/internal/httpapi/web'
$assets=@{'index.html'=$CompressedPath}
if($CompressedScriptPath){$assets['assets/js/app.js']=$CompressedScriptPath}
if($CompressedStylePath){$assets['assets/css/components.css']=$CompressedStylePath}
if($CompressedPerformancePath){$assets['assets/js/performance.js']=$CompressedPerformancePath}
$replace=@{}
foreach($entry in $assets.GetEnumerator()){
    $source=[IO.Path]::GetFullPath((Join-Path $web $entry.Key))
    $bytes=[IO.File]::ReadAllBytes($source)
    $output=[IO.File]::Create($entry.Value)
    try {
        $gzip=[IO.Compression.GZipStream]::new($output,[IO.Compression.CompressionLevel]::Optimal)
        try { $gzip.Write($bytes,0,$bytes.Length) } finally { $gzip.Dispose() }
    } finally {
        $output.Dispose()
    }
    $replace[$source]=[IO.Path]::GetFullPath($entry.Value)
}
$json=@{Replace=$replace}|ConvertTo-Json -Compress
[IO.File]::WriteAllText($OverlayPath,$json,[Text.UTF8Encoding]::new($false))
