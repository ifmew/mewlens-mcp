param([Parameter(Mandatory)][string]$Target,[string]$Go="go")
$ErrorActionPreference="Stop"
$tags=(Get-Content -Raw build-tags.txt).Trim()
$modules=& $Go list -mod=readonly -tags $tags -deps -f '{{with .Module}}{{.Path}}|{{.Dir}}|{{.Version}}{{end}}' . | Sort-Object -Unique
if($LASTEXITCODE){throw "go list failed"}
$notices=[Text.StringBuilder]::new()
function Add-LegalText($name,$file) {
    [void]$notices.AppendLine("===== $name =====")
    [void]$notices.AppendLine([io.file]::ReadAllText($file).TrimEnd())
    [void]$notices.AppendLine()
}
$runtime=& $Go env GOROOT
Add-LegalText 'Go' "$runtime\LICENSE"
foreach($mod in $modules){
    $name,$path,$version=$mod.Split('|')
    if(!$version){continue}
    $files=@(Get-ChildItem -LiteralPath $path -File | Where-Object Name -Match '^(LICENSE|LICENCE|COPYING|NOTICE|PATENTS)([.-].*)?$' | Sort-Object Name)
    if(!$files){throw "Missing license for $name"}
    foreach($file in $files){Add-LegalText "$name $version $($file.Name)" $file.FullName}
}
if(Test-Path 'third_party/jsQR.LICENSE'){Add-LegalText 'jsQR 1.4.0' (Resolve-Path 'third_party/jsQR.LICENSE').Path}
[io.file]::WriteAllText($Target,($notices.ToString().TrimEnd().Replace("`r`n","`n")+"`n"),[text.utf8encoding]::new($false))
