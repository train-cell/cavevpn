# Reads the window of Cave VPN the way a screen reader does, and presses its buttons.
#   window.ps1 look            every word in it, and what stands in the places for the state, as JSON
#   window.ps1 press NAME      the first button whose name begins with these words
#   window.ps1 close           what the cross in the corner does
#   window.ps1 picture FILE    the screen, as a PNG
param([Parameter(Mandatory)][string]$What, [string]$Name)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$every = [System.Windows.Automation.Condition]::TrueCondition

# A window without a name is a helper of the system. Nobody sees it, and it stays.
function Windows-OfTheApp {
  $ours = @(Get-Process -Name cave-vpn -ErrorAction SilentlyContinue | ForEach-Object { $_.Id })
  @([System.Windows.Automation.AutomationElement]::RootElement.FindAll('Children', $every) | Where-Object { $_.Current.ProcessId -in $ours -and -not $_.Current.IsOffscreen -and $_.Current.Name })
}

# A part of the page can go away while it is read.
function Name-Of($node) { try { $node.Current.Name } catch { '' } }

function Words-Below($node) { @($node.FindAll('Descendants', $every) | ForEach-Object { Name-Of $_ } | Where-Object { $_ }) }

switch ($What) {
  'look' {
    $seen = [ordered]@{ titles = @(); words = @(); state = @(); panel = @() }
    foreach ($w in Windows-OfTheApp) {
      $seen.titles += Name-Of $w
      foreach ($node in $w.FindAll('Descendants', $every)) {
        $name = Name-Of $node
        if (-not $name) { continue }
        $seen.words += $name
        # A question of the app belongs to its window, so it is not beside it.
        if ($node.Current.ControlType -eq [System.Windows.Automation.ControlType]::Window) { $seen.titles += $name }
        if ($name -eq 'Protection state') { $seen.state += Words-Below $node }
        if ($name -eq 'Connection') { $seen.panel += Words-Below $node }
      }
    }
    $seen | ConvertTo-Json -Compress
  }
  'press' {
    foreach ($w in Windows-OfTheApp) {
      foreach ($node in $w.FindAll('Descendants', $every)) {
        if (-not "$(Name-Of $node) ".StartsWith("$Name ")) { continue }
        $way = $null
        if ($node.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$way)) { $way.Invoke(); exit 0 }
        if ($node.TryGetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern, [ref]$way)) { $way.Select(); exit 0 }
        if ($node.TryGetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern, [ref]$way)) { $way.Toggle(); exit 0 }
      }
    }
    exit 1
  }
  'close' {
    foreach ($w in Windows-OfTheApp) { $w.GetCurrentPattern([System.Windows.Automation.WindowPattern]::Pattern).Close(); exit 0 }
    exit 1
  }
  'picture' {
    Add-Type -AssemblyName System.Windows.Forms, System.Drawing
    $area = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
    $picture = New-Object System.Drawing.Bitmap $area.Width, $area.Height
    [System.Drawing.Graphics]::FromImage($picture).CopyFromScreen($area.Location, [System.Drawing.Point]::Empty, $area.Size)
    $picture.Save($Name, [System.Drawing.Imaging.ImageFormat]::Png)
  }
  default { throw "unknown order: $What" }
}
