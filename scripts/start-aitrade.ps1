# Start aitrade daemon with in-process daily log rotation (data/aitrade-YYYY-MM-DD.log).
# Do NOT shell-redirect to data/aitrade.log — the process tees stdout/stderr into daily files
# and retains only the last 3 calendar days.
$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
if (-not $Root) { $Root = "E:\myproject\ai-trade" }
Set-Location $Root

Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
  Where-Object { $_.Name -match '^(aitrade|aitrade\.exe)$' -or ($_.CommandLine -and $_.CommandLine -match 'cmd\\aitrade|aitrade\.exe') } |
  ForEach-Object {
    Write-Host "Stopping PID $($_.ProcessId): $($_.CommandLine)"
    Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
  }
Start-Sleep -Seconds 1

& go build -o aitrade.exe ./cmd/aitrade
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

# Pull User-scope secrets into this process so Start-Process children inherit them
# (Hidden launches often miss User env that interactive shells already loaded).
foreach ($name in @(
    "AITRADE_TELEGRAM_BOT_TOKEN", "AITRADE_TELEGRAM_CHAT_ID",
    "AITRADE_TELEGRAM_DM_CHAT_ID", "AITRADE_TELEGRAM_USER_ID",
    "BINANCE_API_KEY", "BINANCE_API_SECRET",
    "GATE_API_KEY", "GATE_API_SECRET"
  )) {
  $v = [Environment]::GetEnvironmentVariable($name, "User")
  if ($v) { Set-Item -Path "Env:$name" -Value $v }
}

$day = Get-Date -Format "yyyy-MM-dd"
Write-Host "Starting aitrade (daily log: data\aitrade-$day.log)..."
Start-Process -FilePath (Join-Path $Root "aitrade.exe") `
  -ArgumentList @("-config", "configs\default.yaml") `
  -WorkingDirectory $Root `
  -WindowStyle Hidden

Start-Sleep -Seconds 2
Get-CimInstance Win32_Process |
  Where-Object { $_.Name -match 'aitrade' } |
  Select-Object ProcessId, CommandLine |
  Format-List
if (Test-Path (Join-Path $Root "data\aitrade-$day.log")) {
  Write-Host "OK: data\aitrade-$day.log exists"
  Get-Content (Join-Path $Root "data\aitrade-$day.log") -Tail 5
} else {
  Write-Warning "daily log not found yet"
}
