# SEAN D-drive environment loader (session scope). Dot-source in PowerShell:
#   . .\scripts\env-d.ps1
$rt = "D:\SEAN\runtime"
$cache = "$rt\cache"
$go = "$rt\go\go"
$pg = "$rt\postgres\pgsql"
$py = "$rt\python\cpython-3.11.13-windows-x86_64-none"

$env:GOROOT = $go
$env:GOPATH = "$rt\go\gopath"
$env:GOCACHE = "$cache\go-build"
$env:GOMODCACHE = "$cache\gomod"
$env:PGDATA = "$rt\postgres\data"
$env:PGPORT = "5432"
$env:SEAN_CACHE_DIR = "$cache"
$env:HF_HOME = "$cache\huggingface"
$env:HF_HUB_CACHE = "$cache\huggingface\hub"
$env:TRANSFORMERS_CACHE = "$cache\huggingface\transformers"
$env:TORCH_HOME = "$cache\torch"
$env:PIP_CACHE_DIR = "$cache\pip"
$env:UV_CACHE_DIR = "$cache\uv"
$env:UV_PYTHON_INSTALL_DIR = "$rt\python"

$add = @("$go\bin", "$pg\bin", $py, "$py\Scripts")
foreach ($p in $add) { if ($env:PATH -notlike "*$p*") { $env:PATH = "$p;$env:PATH" } }

Write-Output "SEAN D-drive environment loaded (Go, PostgreSQL, Python, caches under $rt)"
