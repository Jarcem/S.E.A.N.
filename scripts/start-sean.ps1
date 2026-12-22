# Start SEAN detached (hidden) and wait until /ready.
$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $Root "sean.exe"
$data = Join-Path $Root "data"
if (-not (Test-Path $exe)) { Write-Output "sean.exe not found: $exe"; exit 1 }
if (-not (Test-Path $data)) { New-Item -ItemType Directory -Path $data -Force | Out-Null }

# Already running? Do not start a second instance.
try {
  $ready = Invoke-RestMethod -Uri "http://127.0.0.1:8000/ready" -TimeoutSec 2
  if ($ready.status -eq "ready") { Write-Output ("SEAN already running: " + ($ready | ConvertTo-Json -Compress)); exit 0 }
} catch {}

$env:SEAN_ADDR = "0.0.0.0:8000"
$env:SEAN_DATA_DIR = $data
$cache = "D:\SEAN\runtime\cache"
if (-not (Test-Path $cache)) { $cache = Join-Path $data "cache" }
$env:SEAN_CACHE_DIR = $cache
$env:SEAN_PYTHON = Join-Path $Root ".venv\Scripts\python.exe"
$env:SEAN_PYTHONPATH = Join-Path $Root "python"
$env:SEARCH_BACKEND = "lancedb"
$env:SEAN_WORKER_MODE = "embedded"

$stdout = Join-Path $data "sean.stdout.log"
$stderr = Join-Path $data "sean.stderr.log"
$p = Start-Process -FilePath $exe -WorkingDirectory $Root -WindowStyle Hidden -RedirectStandardOutput $stdout -RedirectStandardError $stderr -PassThru
Set-Content -Path (Join-Path $data "sean.pid") -Value $p.Id -Encoding ascii
Write-Output ("started pid=" + $p.Id)

for ($i = 0; $i -lt 90; $i++) {
  Start-Sleep -Milliseconds 500
  try {
    $ready = Invoke-RestMethod -Uri "http://127.0.0.1:8000/ready" -TimeoutSec 2
    if ($ready.status -eq "ready") { Write-Output ("ready=" + ($ready | ConvertTo-Json -Compress)); exit 0 }
  } catch {}
}
Write-Output "SEAN did not become ready. Recent stderr:"
if (Test-Path $stderr) { Get-Content $stderr -Tail 20 }
exit 1
