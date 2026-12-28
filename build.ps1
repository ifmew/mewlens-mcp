param([string]$Go="go")
$ErrorActionPreference="Stop"
Set-Location $PSScriptRoot
$tags=(Get-Content -Raw build-tags.txt).Trim()
New-Item -Type Directory -Force dist | Out-Null
$env:CGO_ENABLED="0"
$env:GOOS="windows"
$env:GOARCH="amd64"
& $Go build -mod=readonly -trimpath -buildvcs=false -tags $tags -ldflags "-s -w" -o dist/xiaozhuaji-mcp.exe .
if($LASTEXITCODE){ throw "MCP build failed" }
$hash=(Get-FileHash dist/xiaozhuaji-mcp.exe).Hash.ToLowerInvariant()
"$hash  xiaozhuaji-mcp.exe" | Set-Content -Encoding utf8NoBOM dist/xiaozhuaji-mcp.exe.sha256
Write-Output "MCP x64 $hash"
