param([switch]$LocalAI, [switch]$PublicDemo)

$ErrorActionPreference = 'Stop'

function Get-AvailablePort {
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    $listener.Start()
    try { return $listener.LocalEndpoint.Port } finally { $listener.Stop() }
}

function Start-TestService($Executable, $Arguments, $Name, $Port) {
    $options = @{
        FilePath = $Executable; PassThru = $true; WindowStyle = 'Hidden'
        RedirectStandardOutput = Join-Path $runDir "$Name.log"
        RedirectStandardError = Join-Path $runDir "$Name-errors.log"
    }
    if ($Arguments) { $options.ArgumentList = $Arguments }
    $process = Start-Process @options
    $services.Add($process)
    $url = "http://127.0.0.1:$Port"
    for ($attempt = 0; $attempt -lt 40; $attempt++) {
        if ($process.HasExited) { break }
        try {
            $null = Invoke-WebRequest "$url/connectors" -TimeoutSec 3
            return $url
        } catch { Start-Sleep -Milliseconds 350 }
    }
    throw "$Name did not become ready. See logs in $runDir."
}

$runDir = Join-Path ([IO.Path]::GetTempPath()) ("dbanalyzer-e2e-" + [guid]::NewGuid())
$null = New-Item -ItemType Directory $runDir
$services = [Collections.Generic.List[Diagnostics.Process]]::new()
$isolatedSettings = @('ANALYZER_PUBLIC_ORIGIN', 'ANALYZER_ACCOUNTS_FILE', 'ANALYZER_RENDER_DEMO', 'ANALYZER_SCALE_MANIFEST',
    'ANALYZER_AUTH_SMTP_HOST', 'ANALYZER_OIDC_ISSUER', 'ANALYZER_OIDC_CLIENT_ID', 'ANALYZER_OIDC_CLIENT_SECRET',
    'ANALYZER_CORPORATE_OIDC_ISSUER', 'ANALYZER_CORPORATE_OIDC_CLIENT_ID', 'ANALYZER_CORPORATE_OIDC_CLIENT_SECRET',
    'ANALYZER_DATA_POLICIES', 'ANALYZER_LOCAL_ONLY', 'ANALYZER_LOCAL_GOOGLE_OAUTH', 'RENDER', 'RENDER_EXTERNAL_URL')
$variables = $isolatedSettings + @('PORT', 'ANALYZER_STATE_DIR', 'ANALYZER_LOCAL_AI')
$previous = @{}
foreach ($key in $variables) { $previous[$key] = [Environment]::GetEnvironmentVariable($key) }
Push-Location (Join-Path $PSScriptRoot '..')
try {
    foreach ($key in $isolatedSettings) { [Environment]::SetEnvironmentVariable($key, $null) }
    $binary = Join-Path $runDir 'test-app.exe'
    go build -o $binary ./cmd/database-analyzer
    if ($LASTEXITCODE) { throw 'Go build failed.' }
    $backend = Get-AvailablePort
    $env:PORT = "$backend"
    $env:ANALYZER_STATE_DIR = $runDir
    if ($LocalAI) { $env:ANALYZER_LOCAL_AI = '1' }
    if ($PublicDemo) {
        $env:ANALYZER_RENDER_DEMO = '1'
        $env:RENDER_EXTERNAL_URL = "https://127.0.0.1:$backend"
    }
    $url = Start-TestService $binary @() 'go' $backend
    & "$PSScriptRoot/Test-EndToEnd.ps1" -BaseUrl $url -LocalAI:$LocalAI -PublicDemo:$PublicDemo
} finally {
    for ($i = $services.Count - 1; $i -ge 0; $i--) {
        $service = $services[$i]
        if (!$service.HasExited) { $service.Kill($true); $service.WaitForExit() }
        $service.Dispose()
    }
    foreach ($key in $variables) { [Environment]::SetEnvironmentVariable($key, $previous[$key]) }
    Pop-Location
    Write-Host "Test logs and disposable state: $runDir"
}
