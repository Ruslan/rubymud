# Smoke-test a built RubyMUD.exe on Windows (used by the release workflow on
# windows-latest; safe to run by hand when RubyMUD is not running):
#   1. launch it; the in-process server must answer on its loopback port, the
#      WebView2 window must load the UI and open its WebSocket, and WebView2
#      must keep its data in %LocalAppData%\RubyMUD\WebView2;
#   2. a second launch must hand over to the first and exit;
#   3. closing the main window (WM_CLOSE) must shut the server down cleanly.
# %AppData% and %LocalAppData% point at temporary folders for the app
# (os.UserConfigDir and os.UserCacheDir read them), so it never opens or
# changes your own RubyMUD data or WebView2 folder.
#
# Usage: pwsh scripts/smoke_desktop_windows.ps1 [-Exe path\to\RubyMUD.exe]
param(
	[string]$Exe = (Join-Path $PSScriptRoot '..\dist\RubyMUD.exe')
)
$ErrorActionPreference = 'Stop'
$Exe = (Resolve-Path $Exe).Path

$scratch = Join-Path ([IO.Path]::GetTempPath()) ("rubymud-smoke-" + [guid]::NewGuid().ToString('N'))
$appData = Join-Path $scratch 'AppData'
$localAppData = Join-Path $scratch 'LocalAppData'
New-Item -ItemType Directory -Force -Path $appData, $localAppData | Out-Null
# Inherited by the processes started below.
$env:APPDATA = $appData
$env:LOCALAPPDATA = $localAppData
# The new-version check (15s after start) goes to a closed loopback port
# instead of api.github.com: the smoke test never leaves the runner.
$env:MUDHOST_TEST_UPDATE_CHECK_URL = 'http://127.0.0.1:9'
$data = Join-Path $appData 'RubyMUD'
$log = Join-Path $data 'rubymud.log'
$app = $null

function Read-Log {
	if (-not (Test-Path $log)) { return '' }
	# The app holds the log open for writing; share it back.
	$stream = [IO.File]::Open($log, 'Open', 'Read', 'ReadWrite, Delete')
	try { return (New-Object IO.StreamReader($stream)).ReadToEnd() } finally { $stream.Dispose() }
}

function Fail([string]$message) {
	Write-Host "smoke_desktop_windows: FAIL: $message"
	Write-Host "--- $log"
	Write-Host (Read-Log)
	if ($app -and -not $app.HasExited) { Stop-Process -Id $app.Id -Force -ErrorAction SilentlyContinue }
	exit 1
}

# Wait-For SECONDS { condition }: poll until the condition is true.
function Wait-For([int]$seconds, [scriptblock]$condition) {
	$deadline = (Get-Date).AddSeconds($seconds)
	while ((Get-Date) -lt $deadline) {
		if (& $condition) { return $true }
		Start-Sleep -Milliseconds 500
	}
	return $false
}

function Log-Has([string]$text) { (Read-Log).Contains($text) }

if (Get-Process -Name RubyMUD -ErrorAction SilentlyContinue) { Fail 'RubyMUD is already running' }

Write-Host '==> launch'
$app = Start-Process -FilePath $Exe -PassThru
if (-not (Wait-For 60 { Log-Has 'RubyMUD desktop serving' })) { Fail 'server did not start' }
$match = [regex]::Match((Read-Log), 'RubyMUD desktop serving http://127\.0\.0\.1:(\d+)/')
if (-not $match.Success) { Fail 'no serving port in the log' }
$port = $match.Groups[1].Value
try {
	$index = Invoke-WebRequest -UseBasicParsing -TimeoutSec 10 "http://127.0.0.1:$port/"
} catch { Fail "index on 127.0.0.1:${port} did not answer: $_" }
if (-not $index.Content.Contains('API_TOKEN')) { Fail "index on 127.0.0.1:${port} is not the RubyMUD page" }
if ((Get-Content (Join-Path $data 'desktop-port') -Raw).Trim() -ne $port) { Fail 'desktop-port does not name the serving port' }
if (-not (Wait-For 60 { Log-Has 'websocket upgraded' })) { Fail 'the window did not load the UI (no WebSocket from WebView2)' }
if (-not (Test-Path (Join-Path $localAppData 'RubyMUD\WebView2'))) { Fail 'WebView2 user data is not in %LocalAppData%\RubyMUD\WebView2' }
if (Test-Path (Join-Path $data 'WebView2')) { Fail 'WebView2 user data went to the roaming data folder' }
if (Test-Path (Join-Path $appData 'RubyMUD.exe')) { Fail 'WebView2 user data went to the Wails default folder' }
if (-not (Wait-For 20 { $app.Refresh(); $app.MainWindowHandle -ne [IntPtr]::Zero })) { Fail 'no main window' }
Write-Host "server on 127.0.0.1:$port, window connected"

Write-Host '==> second launch'
$second = Start-Process -FilePath $Exe -PassThru
if (-not $second.WaitForExit(20000)) {
	Stop-Process -Id $second.Id -Force -ErrorAction SilentlyContinue
	Fail 'second launch did not exit by itself'
}
if (-not (Wait-For 20 { Log-Has 'launched again' })) { Fail 'second launch did not reach the first instance' }
if ($app.HasExited) { Fail 'the first instance exited on the second launch' }
Write-Host 'second launch handed over and exited'

Write-Host '==> quit (close the main window)'
$app.Refresh()
if (-not $app.CloseMainWindow()) { Fail 'could not send WM_CLOSE to the main window' }
if (-not $app.WaitForExit(20000)) { Fail 'app did not exit after its window was closed' }
if (-not (Log-Has 'RubyMUD stopped')) { Fail 'no clean shutdown in the log' }
if (Test-Path (Join-Path $data 'mudhost.db-wal')) { Fail 'database was not closed (WAL left behind)' }
$stillServing = $true
try { Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$port/" | Out-Null } catch { $stillServing = $false }
if ($stillServing) { Fail 'server still answering after quit' }

Write-Host "--- $log"
Write-Host (Read-Log)
Remove-Item -Recurse -Force $scratch -ErrorAction SilentlyContinue
Write-Host 'smoke_desktop_windows: OK'
