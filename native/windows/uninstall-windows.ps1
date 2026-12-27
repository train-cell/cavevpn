# Cave VPN Windows 11 x64 Clean Uninstaller (P07-03, E13-03, E13-04)
# Idempotent: removes ONLY Cave VPN WFP provider/sublayer and CaveVPNAgent service.
# Leaves unrelated VPNs, Defender Firewall, and DNS settings completely untouched.
param(
    [switch]$ConfirmActiveLockdown,
    [string]$InstallDir = "$env:ProgramFiles\CaveVPN"
)

$ErrorActionPreference = "Stop"
$svcBin = Join-Path $InstallDir "cavevpn-win-service.exe"

if (Test-Path $svcBin) {
    & $svcBin wfp-remove | Out-Null
}
sc.exe stop CaveVPNAgent 2>$null | Out-Null
sc.exe delete CaveVPNAgent 2>$null | Out-Null
if (Test-Path $InstallDir) {
    Remove-Item -Recurse -Force $InstallDir
}
Write-Host "Cave VPN Windows uninstall complete (idempotent, project-owned resources only)."
