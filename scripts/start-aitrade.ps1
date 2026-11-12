# Start aitrade daemon with in-process daily log rotation (data/aitrade-YYYY-MM-DD.log).
# Do NOT shell-redirect to data/aitrade.log — the process tees stdout/stderr into daily files
# and retains only the last 3 calendar days.
# Dual-instance: stop every aitrade first; refuse start if a -config daemon is still alive;
# binary also holds data/aitrade.daemon.lock (pidfile) and refuses a second direct start.
$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
if (-not $Root) { $Root = "E:\myproject\ai-trade" }
Set-Location $Root

function Get-AiTradeDaemons {
  Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
    Where-Object {
      $_.Name -match '^(aitrade|aitrade\.exe)$' -or
      ($_.CommandLine -and $_.CommandLine -match 'cmd\\aitrade|aitrade\.exe')
    }
}

Get-AiTradeDaemons | ForEach-Object {
  Write-Host "Stopping PID $($_.ProcessId): $($_.CommandLine)"
  Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
}
Start-Sleep -Seconds 1

# Wait briefly for death; refuse if a -config daemon is still alive (avoids dual start).
$deadline = (Get-Date).AddSeconds(8)
while ((Get-Date) -lt $deadline) {
  $alive = @(Get-AiTradeDaemons)
  if ($alive.Count -eq 0) { break }
  Start-Sleep -Milliseconds 400
}
$still = @(Get-AiTradeDaemons | Where-Object { $_.CommandLine -and $_.CommandLine -match '-config' })
if ($still.Count -gt 0) {
  $still | ForEach-Object { Write-Host "STILL ALIVE PID $($_.ProcessId): $($_.CommandLine)" }
  throw "refuse start: $($still.Count) aitrade -config daemon(s) still running after stop"
}

# Drop stale pidfile so a crashed prior run cannot block (binary also replaces dead PIDs).
$lockPath = Join-Path $Root "data\aitrade.daemon.lock"
if (Test-Path $lockPath) {
  Remove-Item $lockPath -Force -ErrorAction SilentlyContinue
  Write-Host "Removed stale lock: $lockPath"
}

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
$running = @(Get-AiTradeDaemons)
$running | Select-Object ProcessId, CommandLine | Format-List
$configDaemons = @($running | Where-Object { $_.CommandLine -and $_.CommandLine -match '-config' })
if ($configDaemons.Count -ne 1) {
  throw "expected exactly 1 aitrade -config daemon, found $($configDaemons.Count)"
}
Write-Host "OK: single PID $($configDaemons[0].ProcessId) (-config)"
if (Test-Path (Join-Path $Root "data\aitrade-$day.log")) {
  Write-Host "OK: data\aitrade-$day.log exists"
  Get-Content (Join-Path $Root "data\aitrade-$day.log") -Tail 8
} else {
  Write-Warning "daily log not found yet"
}
