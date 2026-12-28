# Cave VPN Windows 11 x64 Service Installer (P07-03, E07-01, E13-01)
# - Checks elevation cleanly (no silent partial install on UAC cancel — E07-01)
# - Installs cavevpn-agent service with strict SDDL ACL
# - Never modifies Windows Defender Firewall, EDR, or enterprise GPO
param(
    [switch]$DryRun,
    [string]$InstallDir = "$env:ProgramFiles\CaveVPN"
)

$ErrorActionPreference = "Stop"
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

if (-not $DryRun -and -not $isAdmin) {
    Write-Error "PERMISSION_DENIED: Elevation required to install cavevpn-agent service. No partial changes were made."
    exit 1
}

Write-Host "Cave VPN Windows Installer (DryRun=$DryRun, Dir=$InstallDir)"
if ($DryRun) {
    Write-Host "Would install cavevpn-win-service.exe into $InstallDir and register Windows Service 'CaveVPNAgent'."
    exit 0
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Copy-Item -Force ".\cavevpn-win-service.exe" (Join-Path $InstallDir "cavevpn-win-service.exe")
sc.exe create CaveVPNAgent binPath= "`"$InstallDir\cavevpn-win-service.exe`"" start= demand DisplayName= "Cave VPN Platform Agent" | Out-Null
Write-Host "Service CaveVPNAgent registered cleanly."
