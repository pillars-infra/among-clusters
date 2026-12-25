# Installs, opens, replaces and removes Pillars on a real Windows desktop.
# Use: scripts/test-windows-app.ps1 -Setup Pillars-VERSION-setup.exe -Version VERSION -Pictures FOLDER
param([string]$Setup, [string]$Version, [string]$Pictures)
$ErrorActionPreference = 'Stop'
$program = "$env:LOCALAPPDATA\Programs\Pillars\Pillars.exe"
$shortcut = "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Pillars.lnk"
$uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Pillars'
$work = New-Item -ItemType Directory "$env:TEMP\pillars-test-$PID"
New-Item -ItemType Directory -Force $Pictures | Out-Null
$env:AMONG_NODE_HOME = "$work\home"   # never this user's own identity

function Must($what, $true_) { if (-not $true_) { throw "FAILED: $what" }; Write-Host "ok: $what" }
function Run($file, $arguments) {
  $p = Start-Process $file -ArgumentList $arguments -PassThru
  if (-not $p.WaitForExit(60000)) { $p.Kill(); throw "$file did not finish" }
  $p.ExitCode
}
function Await($what, $probe) {
  foreach ($i in 1..60) { if (& $probe) { Write-Host "ok: $what"; return }; Start-Sleep -Milliseconds 250 }
  Picture 'failure'; throw "FAILED: $what"
}
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
Add-Type @'
using System; using System.Runtime.InteropServices;
public static class Win {
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindow(string name, string title);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr window);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr window, uint message, IntPtr w, IntPtr l);
}
'@
function Picture($name) {
  $area = [System.Windows.Forms.SystemInformation]::VirtualScreen
  $bitmap = New-Object System.Drawing.Bitmap $area.Width, $area.Height
  [System.Drawing.Graphics]::FromImage($bitmap).CopyFromScreen($area.Location, [System.Drawing.Point]::Empty, $area.Size)
  $bitmap.Save("$Pictures\$name.png")
}
function MenuOpen { $m = [Win]::FindWindow('#32768', $null); $m -ne [IntPtr]::Zero -and [Win]::IsWindowVisible($m) }
function Tray { [Win]::FindWindow('PillarsNotificationIcon', $null) }

Must 'installs without questions' ((Run $Setup '/S') -eq 0)
Must 'the program and its shortcut are there' ((Test-Path $program) -and (Test-Path $shortcut))
Must 'the program carries its version' ((Get-Item $program).VersionInfo.FileVersion -eq "$($Version.Split('-')[0]).0")
Must 'Windows lists it' ((Get-ItemProperty $uninstallKey).DisplayVersion -eq $Version)

# The menu, with a program listening that the owner could share.
$node = Start-Process node -ArgumentList '-e', '"require(''http'').createServer((q,s)=>s.end(''hi'')).listen(3456)"' -PassThru -WindowStyle Hidden
Await 'a web page runs on this computer' { try { (Invoke-WebRequest 'http://127.0.0.1:3456/' -TimeoutSec 2).Content -eq 'hi' } catch { $false } }
Copy-Item apps/macos/sample.json $work
foreach ($language in 'zh', 'en') {
  $env:PILLARS_CHECK = "$work"; $env:PILLARS_LANGUAGE = $language
  Must "checks itself in $language" ((Run $program '-') -eq 0)
  $menu = Get-Content "$work\menu.txt" -Encoding utf8 -Raw
  Write-Host $menu
  Must 'finds the running program' ($menu -match 'found: .*node:3456')
  Must 'has its icon' ($menu -match 'icon: true')
  $words = if ($language -eq 'zh') { '用账户登录', '公开给所有人', '集群信任' } else { 'Sign in', 'Open to everyone', 'Cluster trust' }
  foreach ($word in $words) { Must "says $word" ($menu.Contains($word)) }
}
$node.Kill()
Remove-Item Env:PILLARS_CHECK

# As the owner opens it: the menu shows, and opening it again does not start a second one.
$env:PILLARS_LANGUAGE = 'zh'
Start-Process $program
Await 'a new owner sees the menu' { MenuOpen }
Start-Sleep 1; Picture 'menu'
[System.Windows.Forms.SendKeys]::SendWait('{ESC}')
Await 'the menu closes' { -not (MenuOpen) }
Must 'opening it again ends at once' ((Run $program '-') -eq 0)
Await 'and shows the menu of the first' { MenuOpen }
Must 'only one runs' (@(Get-Process Pillars).Count -eq 1)

# The installer replaces a running program, also while its menu is open.
Must 'installs over a running one' ((Run $Setup '/S') -eq 0)
Must 'the old one has ended' (-not (Get-Process Pillars -ErrorAction SilentlyContinue))

Start-Process $program
Await 'starts again' { (Tray) -ne [IntPtr]::Zero }
New-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run' -Name Pillars -Value "`"$program`"" -Force | Out-Null
Run "$env:LOCALAPPDATA\Programs\Pillars\Uninstall.exe" '/S' | Out-Null
Await 'removes everything' { -not (Test-Path $program) -and -not (Test-Path $shortcut) -and -not (Test-Path $uninstallKey) -and -not (Get-Process Pillars -ErrorAction SilentlyContinue) }
Must 'no longer opens at login' (-not (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run').Pillars)
