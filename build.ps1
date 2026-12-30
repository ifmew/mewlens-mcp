param([string]$Go="go",[switch]$Versioned)
$ErrorActionPreference="Stop"
Set-Location $PSScriptRoot
$tags=(Get-Content -Raw build-tags.txt).Trim()
New-Item -Type Directory -Force dist | Out-Null
$env:CGO_ENABLED="0"
$env:GOOS="windows"
$env:GOARCH="amd64"
$leaf='xiaozhuaji-mcp.exe'
if ($Versioned) {
    $version=[regex]::Match((Get-Content -Raw main.go),'const version = "([0-9.]+)"').Groups[1].Value
    if (!$version) {throw 'Missing connector version'}
    $leaf="xiaozhuaji-mcp-$version.exe"
}
& $Go build -mod=readonly -trimpath -buildvcs=false -tags $tags -ldflags "-s -w" -o "dist/$leaf" .
if($LASTEXITCODE){ throw "MCP build failed" }
$hash=(Get-FileHash "dist/$leaf").Hash.ToLowerInvariant()
"$hash  $leaf" | Set-Content -Encoding utf8NoBOM "dist/$leaf.sha256"
Write-Output "MCP x64 $hash"
