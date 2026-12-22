# Builds dist\PC-Power-Switch-Setup.exe. Needs Go and Inno Setup 6.
$ErrorActionPreference = 'Stop'
$go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $go) { $go = "$env:ProgramFiles\Go\bin\go.exe" }
$iscc = "$env:LOCALAPPDATA\Programs\Inno Setup 6", "${env:ProgramFiles(x86)}\Inno Setup 6", "$env:ProgramFiles\Inno Setup 6" |
    ForEach-Object { "$_\ISCC.exe" } | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $iscc) { throw 'Inno Setup 6 not found. Install it with: winget install JRSoftware.InnoSetup' }

Push-Location "$PSScriptRoot\agent"
try { & $go build -trimpath -ldflags "-s -w -H=windowsgui" -o pc-power-switch.exe . } finally { Pop-Location }
if ($LASTEXITCODE -ne 0) { throw 'go build failed' }

$version = [regex]::Match((Get-Content "$PSScriptRoot\agent\main.go" -Raw), 'version\s*=\s*"([^"]+)"').Groups[1].Value
& $iscc /Qp "/DAppVersion=$version" "$PSScriptRoot\installer\setup.iss"
exit $LASTEXITCODE
