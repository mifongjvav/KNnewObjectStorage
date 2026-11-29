param(
    [switch]$Console
)

$ErrorActionPreference = "Stop"

$ldflags = "-s -w"
if (-not $Console) {
    $ldflags += " -H=windowsgui"
}

Write-Host "Building KNObjectStorage.exe ..."
go build -trimpath -ldflags $ldflags -o KNObjectStorage.exe .
if ($LASTEXITCODE -ne 0) {
    throw "go build failed"
}
Write-Host "Done: $PWD\KNObjectStorage.exe"
