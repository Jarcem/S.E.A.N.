# Stop SEAN and its embedded Python worker.
$Root = Split-Path -Parent $PSScriptRoot
$data = Join-Path $Root "data"
$pidFile = Join-Path $data "sean.pid"
$stopped = @()
if (Test-Path $pidFile) {
  $text = (Get-Content $pidFile -Raw).Trim()
  if ($text -match "^\d+$") {
    $proc = Get-Process -Id ([int]$text) -ErrorAction SilentlyContinue
    if ($proc -and $proc.ProcessName -eq "sean") { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue; $stopped += $proc.Id }
  }
  Remove-Item $pidFile -Force -ErrorAction SilentlyContinue
}
Get-CimInstance Win32_Process -Filter "Name='sean.exe'" | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue; $stopped += $_.ProcessId }
Get-CimInstance Win32_Process -Filter "Name='python.exe'" | Where-Object { $_.CommandLine -like "*sean_worker*" } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
Write-Output ("SEAN stopped: " + (($stopped | Select-Object -Unique) -join ","))
