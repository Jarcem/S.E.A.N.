# SEAN PostgreSQL (D-drive) lifecycle helpers.
# Usage: .\scripts\postgres-d.ps1 start|stop|status|init
param([Parameter(Position=0)][ValidateSet('start','stop','status','init')]$Action='status')
$ErrorActionPreference = 'Stop'
$bin = "D:\SEAN\runtime\postgres\pgsql\bin"
$data = "D:\SEAN\runtime\postgres\data"
$log = "D:\SEAN\runtime\postgres\log\postgres.log"
New-Item -ItemType Directory -Force -Path (Split-Path $log) | Out-Null

switch ($Action) {
  'init' {
    & "$bin\initdb.exe" -D $data -U postgres -E UTF8 --locale=C
  }
  'start' {
    & "$bin\pg_ctl.exe" -D $data -l $log -o '-p 5432' start
  }
  'stop' {
    & "$bin\pg_ctl.exe" -D $data stop
  }
  'status' {
    & "$bin\pg_ctl.exe" -D $data status
  }
}
