param(
    [Parameter(Mandatory)][uri]$BaseUrl,
    [switch]$PublicDemo,
    [switch]$LocalAI
)

$ErrorActionPreference = 'Stop'
$origin = $BaseUrl.GetLeftPart([UriPartial]::Authority)
$headers = @{ Origin = $origin }

function Invoke-App([string]$Path, [hashtable]$Payload) {
    if ($null -eq $Payload) {
        return Invoke-RestMethod "$origin$Path" -TimeoutSec 15
    }
    Invoke-RestMethod "$origin$Path" -Method Post -Headers $headers -ContentType 'application/json' `
        -Body ($Payload | ConvertTo-Json -Depth 12 -Compress) -TimeoutSec 130
}

function Assert-Check([bool]$Condition, [string]$Label) {
    if (!$Condition) { throw "FAIL: $Label" }
    Write-Host "PASS: $Label"
}

$rootPage = Invoke-WebRequest "$origin/" -TimeoutSec 10
Assert-Check ($rootPage.Content.Contains('judge-demo-run')) 'Guided home demo is served'
Assert-Check ((Invoke-WebRequest "$origin/app.webmanifest" -TimeoutSec 10).StatusCode -eq 200) 'PWA manifest is served'
Assert-Check ((Invoke-WebRequest "$origin/service-worker.js" -TimeoutSec 10).StatusCode -eq 200) 'Service worker is served'
$connectors = @(Invoke-App '/connectors')
Assert-Check ($connectors.id -contains 'demo') 'Connector selector includes SQLite demo'
$source = @{ engine = 'demo'; config = @{} }
$catalog = Invoke-App '/inspect' $source
Assert-Check ($catalog.snapshot_id -and $catalog.objects.name -contains 'orders') 'Connection inspection and persisted schema'
$snapshot = $catalog.snapshot_id
$joins = @(Invoke-App "/report-joins?snapshot_id=$snapshot&table=orders")
Assert-Check ($joins.Count -ge 1) 'Declared schema relationships'
$pageArgs = @{ engine = 'demo'; config = @{}; snapshot_id = $snapshot; table = 'orders'; size = 25; offset = 0 }
$first = Invoke-App '/table-page' $pageArgs
$pageArgs.offset = 25
$second = Invoke-App '/table-page' $pageArgs
Assert-Check ($first.rows.Count -eq 25 -and $second.rows.Count -eq 25 -and $first.rows[0][0] -ne $second.rows[0][0]) 'Distinct paginated table rows'
$plan = @{ table = 'orders'; group = 'customer_id'; operation = 'count'; chart = 'bar'; order = 'value' }
$reportArgs = $source + $plan + @{ snapshot_id = $snapshot }
$report = Invoke-App '/report' $reportArgs
Assert-Check ($report.rows.Count -gt 5 -and $report.categories.Count -gt 0) 'Live grouped report and chart categories'
$detail = Invoke-App '/dashboard-drill' ($reportArgs + @{ category = $report.categories[0] })
Assert-Check ($detail.rows.Count -eq [int]$report.rows[0][1]) "Dashboard drill-down matches chart count ($($detail.rows.Count))"
$quality = Invoke-App '/quality-check' ($source + @{ snapshot_id = $snapshot; check = @{ table = 'orders'; rule = 'missing'; fields = @('customer_id') } })
Assert-Check ($quality.failing -eq 0) 'Read-only data quality check'
$health = Invoke-App '/health' $source
Assert-Check ($null -ne $health.status) 'Source health endpoint'
if ($PublicDemo) {
    foreach ($path in @('/workspace','/document-upload','/chat-data','/database-runner','/share-qr')) {
        $response = Invoke-WebRequest "$origin$path" -Method Post -Headers $headers -ContentType 'application/json' -Body '{}' -SkipHttpErrorCheck
        Assert-Check ($response.StatusCode -eq 403) "Public demo blocks $path"
    }
    return
}

$shareToken = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes('{"rows":[[1]],"headers":["id"]}')).TrimEnd('=').Replace('+','-').Replace('/','_')
$qr = Invoke-App '/share-qr' @{ link = "$origin/shared#v1.$shareToken" }
Assert-Check ($qr.png.StartsWith('iVBORw0KGgo')) 'Share link QR encodes a PNG'

# The local checks below create records. Run them against a disposable app state directory.
$item = Invoke-App '/workspace' @{ snapshot_id = $snapshot; item = @{ kind = 'report'; label = 'End-to-end store count'; plan = $plan } }
$dashboard = Invoke-App '/workspace' @{ snapshot_id = $snapshot; item = @{ kind = 'dashboard'; label = 'End-to-end dashboard'; reports = @($item.id) } }
Assert-Check ($item.id -and $dashboard.id) 'Saved report and dashboard'
$run = Invoke-App '/database-runner' @{ action = 'query'; sql = 'SELECT COUNT(*) AS order_count FROM orders'; targets = @($source + @{ label = 'Synthetic store' }) }
Assert-Check ($run.outcomes[0].rows[0][0] -gt 10000) 'Database Runner query on the store'
$export = Invoke-App '/export-jobs' $reportArgs
$job = $null
for ($attempt = 0; $attempt -lt 45; $attempt++) {
    $job = Invoke-App "/jobs/$($export.id)"
    if ($job.status -in @('done','failed','canceled')) { break }
    Start-Sleep -Milliseconds 500
}
Assert-Check ($job.status -eq 'done') 'Background Excel export'
$workbook = Invoke-WebRequest "$origin/jobs/$($export.id)/download" -TimeoutSec 15
Assert-Check ($workbook.Content.Length -gt 1000) 'Excel workbook download'
if ($LocalAI) {
    $answer = Invoke-App '/store-demo-explain' @{ snapshot_id = $snapshot }
    Assert-Check ($answer.answer -and $answer.evidence.rows[0][1] -eq $report.rows[0][1]) 'Live Ollama answer uses the chart results'
}
