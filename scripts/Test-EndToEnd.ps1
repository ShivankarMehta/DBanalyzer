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
        $response = Invoke-WebRequest "$origin$Path" -TimeoutSec 15
    } else {
        $response = Invoke-WebRequest "$origin$Path" -Method Post -Headers $headers -ContentType 'application/json' `
            -Body ($Payload | ConvertTo-Json -Depth 12 -Compress) -TimeoutSec 130
    }
    $response.Content | ConvertFrom-Json
}

function Assert-Check([bool]$Condition, [string]$Label) {
    if (!$Condition) { throw "FAIL: $Label" }
    Write-Host "PASS: $Label"
}

$rootPage = Invoke-WebRequest "$origin/app" -TimeoutSec 10
Assert-Check ($rootPage.Content.Contains('judge-demo-report') -and $rootPage.Content.Contains('judge-demo-quality')) 'Guided report and quality demos are served'
$assets = [regex]::Matches($rootPage.Content, '<script src="(/[^"?]+)"')
Assert-Check ($assets.Count -gt 0) 'App declares its client scripts'
foreach ($asset in $assets) {
    $path = $asset.Groups[1].Value
    $script = Invoke-WebRequest "$origin$path" -TimeoutSec 10
    Assert-Check ($script.StatusCode -eq 200 -and $script.Headers['Content-Type'] -match 'javascript' -and $script.Content.Length -gt 0) "Client script $path"
}
Assert-Check ((Invoke-WebRequest "$origin/app.webmanifest" -TimeoutSec 10).StatusCode -eq 200) 'PWA manifest is served'
Assert-Check ((Invoke-WebRequest "$origin/service-worker.js" -TimeoutSec 10).StatusCode -eq 200) 'Service worker is served'
$connectors = @(Invoke-App '/connectors')
Assert-Check ($connectors.id -contains 'demo') 'Connector selector includes SQLite demo'
$source = @{ engine = 'demo'; config = @{} }
$readiness = Invoke-App '/connection-readiness' $source
Assert-Check ($readiness.ready -and $readiness.steps[0].status -eq 'passed') 'Store demo readiness check'
$catalog = Invoke-App '/inspect' $source
Assert-Check ($catalog.snapshot_id -and $catalog.objects.name -contains 'orders') 'Connection inspection and persisted schema'
$snapshot = $catalog.snapshot_id
$sample = Invoke-App '/bounded-read' ($source + @{ snapshot_id = $snapshot; object = 'orders'; limit = 5 })
Assert-Check ($sample.status -eq 'read' -and $sample.executed -and $sample.rows.Count -ge 1 -and $sample.rows.Count -le 5 -and $sample.command -match 'LIMIT') 'Capped read keeps at most five order rows'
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
$categoryTotal = [int]$report.rows[0][1]
$customerColumn = [array]::IndexOf($detail.headers, 'customer_id')
Assert-Check ($customerColumn -ge 0 -and $detail.rows.Count -gt 0) 'Dashboard drill-down includes the selected category field'
$wrongCategory = @($detail.rows | Where-Object { $_[$customerColumn] -ne $report.rows[0][0] })
$expectedRows = [Math]::Min($categoryTotal, 500)
Assert-Check ($wrongCategory.Count -eq 0 -and $detail.rows.Count -eq $expectedRows -and
    [bool]$detail.limited -eq ($categoryTotal -gt $expectedRows)) "Dashboard drill-down shows $expectedRows of $categoryTotal matching records with the correct preview status"
$quality = Invoke-App '/quality-check' ($source + @{ snapshot_id = $snapshot; check = @{ table = 'orders'; rule = 'missing'; fields = @('customer_id') } })
Assert-Check ($quality.failing -eq 0) 'Read-only data quality check'
$duplicates = Invoke-App '/quality-check' ($source + @{ snapshot_id = $snapshot; check = @{ table = 'customer_contacts'; rule = 'duplicate'; fields = @('email') } })
Assert-Check ($duplicates.failing -gt 0) 'Read-only duplicate email check finds planted violations'
$missing = Invoke-App '/quality-check' ($source + @{ snapshot_id = $snapshot; check = @{ table = 'customer_contacts'; rule = 'missing'; fields = @('email') } })
Assert-Check ($missing.failing -gt 0) 'Read-only missing email check finds planted violations'
$health = Invoke-App '/health' $source
Assert-Check ($null -ne $health.status) 'Source health endpoint'
$testPanel = [regex]::Match($rootPage.Content, '(?s)<section id="panel-scale".*?</main>').Value
Assert-Check ($testPanel.Contains('demo-lab-dashboard') -and $testPanel.Contains('demo-lab-source') -and !$rootPage.Content.Contains('id="tab-demo"')) 'Live demo dashboard and dataset picker belong to Test runs'
Assert-Check ($rootPage.Content.Contains('home-advanced-ai-title') -and $rootPage.Content.Contains('native-query-panel')) 'Home links the advanced AI and native query tools'
$verification = Invoke-App '/sql-fixtures'
Assert-Check ($verification.cases.Count -eq 5 -and @($verification.cases | Where-Object { $_.reference.status -ne 'passed' -or $_.counterexample.status -ne 'failed' }).Count -eq 0) 'All five SQL fixtures distinguish correct and incorrect queries'
foreach ($suite in @('conversations', 'enterprise', 'native')) {
    Assert-Check ($verification.$suite.Count -gt 0 -and @($verification.$suite | Where-Object { !$_.passed }).Count -eq 0) "All $($verification.$suite.Count) $suite checks pass"
}
$analytics = $source + @{ snapshot_id = $snapshot; question = 'How much revenue did we make in March 2026?' }
$clarified = Invoke-App '/nl-analytics' ($analytics + @{ action = 'plan' })
Assert-Check ($clarified.conversation.status -eq 'clarify' -and $clarified.conversation.choices.Count -eq 2 -and !$clarified.sql) 'Revenue ambiguity stops before SQL is drafted'
foreach ($choice in @('gross', 'settled')) {
    $revenue = Invoke-App '/nl-analytics' ($analytics + @{ action = 'ask'; conversation_choice = $choice })
    $dateField = if ($choice -eq 'gross') { 'placed_at' } else { 'paid_at' }
    Assert-Check ($revenue.plan.group -eq $dateField -and $revenue.plan.filters.value -contains '2026-04-01' -and $revenue.evidence.rows.Count -gt 0) "Revenue choice $choice executes with its own date field and original timeframe"
}
$path = Invoke-App '/nl-analytics' ($source + @{ snapshot_id = $snapshot; action = 'ask'; question = 'Show join path from customers to products via orders' })
Assert-Check ($path.enterprise.status -eq 'passed' -and $path.enterprise.path.Count -eq 3 -and $path.enterprise.steps[0].rows.Count -gt 0) 'Three-hop join discovers bridge tables and returns linked keys'
$reconcile = Invoke-App '/nl-analytics' ($source + @{ snapshot_id = $snapshot; action = 'ask'; question = 'Reconcile settled payments and refunded merchandise in March 2026' })
$steps = $reconcile.enterprise.steps
Assert-Check ($reconcile.enterprise.status -eq 'passed' -and $steps.Count -eq 3 -and
    [decimal]$steps[2].rows[0][0] -eq ([decimal]$steps[0].rows[0][0] - [decimal]$steps[1].rows[0][0])) 'Reconciliation verifies both inputs and the final arithmetic'
$demoQuality = @{
    demo = @{ table = 'customer_contacts'; fields = @('email'); rule = 'duplicate' }
    'demo-mysql' = @{ table = 'bin_stock'; fields = @('last_counted_on'); rule = 'missing' }
    'demo-postgresql' = @{ table = 'invoice_payments'; fields = @('paid_on'); rule = 'missing' }
    'demo-mongodb' = @{ table = 'events'; fields = @('duration_ms'); rule = 'missing' }
}
foreach ($demoEngine in $demoQuality.Keys) {
    $demoSource = @{ engine = $demoEngine; config = @{} }
    $demoCatalog = if ($demoEngine -eq 'demo') { $catalog } else { Invoke-App '/inspect' $demoSource }
    $demoInput = $demoSource + @{ snapshot_id = $demoCatalog.snapshot_id }
    $demoReports = @($demoCatalog.demo.reports)
    Assert-Check ($demoReports.Count -ge 3) "$demoEngine supplies multiple demo reports"
    foreach ($example in $demoReports) {
        $request = $demoInput + ($example.plan | ConvertTo-Json -Depth 12 | ConvertFrom-Json -AsHashtable)
        $result = Invoke-App '/report' $request
        Assert-Check ($result.rows.Count -gt 0 -and ($result.sql -or $result.mongosh)) "$demoEngine generates $($example.label) and its command"
        if ($example.plan.operation -eq 'detail') {
            $records = Invoke-App '/table-page' ($demoInput + @{ table = $example.plan.table; offset = 0; size = 25 })
            Assert-Check ($records.rows.Count -eq 25 -and $records.more) "$demoEngine paginates $($example.plan.table)"
        }
    }
    $demoCheck = Invoke-App '/quality-check' ($demoInput + @{ check = $demoQuality[$demoEngine] })
    Assert-Check ($null -ne $demoCheck.failing) "$demoEngine runs its sample quality check"
}
$saved = @(Invoke-App '/workspace-databases')
Assert-Check (($saved.engine -contains 'demo') -and ($saved.engine -contains 'demo-mysql') -and ($saved.engine -contains 'demo-postgresql') -and ($saved.engine -contains 'demo-mongodb')) 'Workspace keeps every inspected demo'
$storeDatabase = $saved | Where-Object engine -eq 'demo' | Select-Object -First 1
$opened = Invoke-App '/workspace-databases/open' @{ source = $storeDatabase.source }
Assert-Check ($opened.snapshot_id -eq $snapshot -and $opened.engine -eq 'demo' -and [string]$opened.config.password -eq '') 'Opening the saved store demo restores its snapshot without a password'
$unknown = Invoke-WebRequest "$origin/workspace-databases/open" -Method Post -Headers $headers -ContentType 'application/json' -Body '{"source":"not-in-this-workspace"}' -SkipHttpErrorCheck
Assert-Check ($unknown.StatusCode -eq 400) 'Opening an unknown database is rejected'
if ($PublicDemo) {
    $outsideDemo = Invoke-WebRequest "$origin/nl-analytics" -Method Post -Headers $headers -ContentType 'application/json' -Body (
        ($source + @{ snapshot_id = $snapshot; action = 'ask'; question = 'Show all orders' }) | ConvertTo-Json -Depth 6) -SkipHttpErrorCheck
    Assert-Check ($outsideDemo.StatusCode -eq 400) 'Public analytics accepts only the fixed synthetic examples'
    $restricted = Invoke-WebRequest "$origin/connection-readiness" -Method Post -Headers $headers -ContentType 'application/json' -Body '{"engine":"mysql"}' -SkipHttpErrorCheck
    Assert-Check ($restricted.StatusCode -eq 400) 'Public demo rejects custom readiness targets'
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
$financialPlan = @{ table = 'order_payments'; group = 'status'; measure = 'amount_cents'; operation = 'sum'; order = 'category'; unit = 'cents' }
$financialWidgets = @()
foreach ($chart in @('dot', 'step', 'lollipop')) {
    $chartPlan = $financialPlan + @{ chart = $chart }
    $chartInput = $source + $chartPlan + @{ snapshot_id = $snapshot }
    $chartResult = Invoke-App '/report' $chartInput
    Assert-Check ($chartResult.chart -eq $chart -and $chartResult.chart_rows -eq 3 -and $chartResult.categories.Count -eq 3) "$chart preserves all three payment categories"
    $chartExport = Invoke-WebRequest "$origin/report-xlsx" -Method Post -Headers $headers -ContentType 'application/json' -Body ($chartResult | ConvertTo-Json -Depth 12 -Compress)
    Assert-Check ($chartExport.StatusCode -eq 200 -and $chartExport.Content.Length -gt 1000) "$chart exports with its Excel chart equivalent"
    $financialWidgets += @{ label = "Payment totals ($chart)"; plan = $chartPlan }
}
$finance = Invoke-App '/financial-dashboard-save' @{ snapshot_id = $snapshot; draft = @{ title = 'E2E payment overview'; widgets = $financialWidgets } }
Assert-Check ($finance.id -and $finance.reports.Count -eq 3) 'Financial components save as a reusable dashboard'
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

$semantic = Invoke-App '/semantic-map' @{ snapshot_id = $snapshot; table = 'orders' }
Assert-Check ($semantic.table.name -eq 'orders' -and $semantic.columns.name -contains 'customer_id') 'Semantic map includes real inspected columns'
$cached = Invoke-App '/report' $reportArgs
Assert-Check ($cached.cache_hit -and $cached.rows.Count -eq $report.rows.Count) 'Demo result cache preserves row count'
$faq = Invoke-App '/product-help' @{ question = 'How do I connect to a database?' }
Assert-Check ($faq.cache_match -eq 'exact' -and $faq.answer -match 'Connections') 'Verified product FAQ'

$memory = @(Invoke-App '/agent-memory' @{ action = 'save'; kind = 'short'; title = 'E2E terminology'; text = 'Synthetic workspace note' })
$note = $memory | Where-Object title -eq 'E2E terminology' | Select-Object -First 1
Assert-Check ($note.id -and $note.expires -gt [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()) 'Private memory note receives a TTL'
$checkpoint = Invoke-App '/agent-checkpoints' @{ action = 'start'; title = 'E2E checkpoint' }
$null = Invoke-App '/agent-checkpoints' @{ action = 'checkpoint'; run_id = $checkpoint.run_id; step = 1; checkpoint = @{ summary = 'Verified demo first page'; next = 'Review counts' } }
$continued = Invoke-App '/agent-checkpoints' @{ action = 'resume'; run_id = $checkpoint.run_id }
$handoff = Invoke-App '/agent-checkpoints' @{ action = 'submit'; run_id = $checkpoint.run_id; step = 1 }
$verified = Invoke-App '/agent-checkpoints' @{ action = 'verify'; id = $handoff.id }
Assert-Check ($continued.step -eq 1 -and $verified.status -eq 'verified') 'Checkpoint resume and human-verified handoff'

$draft = Invoke-App '/developer-workflows' @{ action = 'draft'; prompt = 'Support tickets'; spec = @{ seed = 42; rows = 6 } }
$dev = Invoke-App '/developer-workflows' @{ action = 'create'; confirm = 'CREATE'; spec = @{ kind = $draft.spec.kind; seed = 42; rows = 6 } }
$null = Invoke-App '/developer-workflows' @{ action = 'insert'; confirm = 'CHANGE'; id = $dev.id; task = @{ id = 7; project = 1; title = 'Synthetic ticket'; status = 'open' } }
for ($try = 0; $try -lt 15; $try++) {
    $mirror = Invoke-App '/developer-workflows' @{ action = 'status'; id = $dev.id }
    if ($mirror.checkpoint -gt 0 -and $mirror.pending -eq 0) { break }
    Start-Sleep -Milliseconds 350
}
Assert-Check ($mirror.checkpoint -gt 0 -and $mirror.mismatched_records -eq 0 -and $mirror.tasks.Count -eq 7) 'Background replication drains the durable change log'
$backup = Invoke-App '/developer-workflows' @{ action = 'backup'; id = $dev.id }
$restored = Invoke-App '/developer-workflows' @{ action = 'restore'; confirm = 'RESTORE'; id = $backup.backup_id }
$restoredRows = Invoke-App '/developer-workflows' @{ action = 'status'; id = $restored.id }
Assert-Check ($restored.id -ne $dev.id -and $restoredRows.tasks.Count -eq 7) 'Backup restores data into a separate environment'
$lineage = Invoke-App '/developer-workflows' @{ action = 'lineage'; snapshot_id = $snapshot; table = 'orders'; column = 'customer_id' }
Assert-Check ($lineage.dependencies.name -contains 'End-to-end dashboard') 'Column lineage reaches the dependent dashboard'

$review = Invoke-App '/operations-center' @{ action = 'review'; environment = $dev.id; commit = 'abcdef0'; migration = 'CREATE INDEX idx_tasks_status ON tasks (status);' }
Assert-Check ($review.review.validated -and $review.review.workload.Count -eq 2 -and $review.review.after_schema.Count -gt $review.review.before_schema.Count) 'Migration rehearsal compares plans and schema'
$credential = Invoke-App '/operations-center' @{ action = 'issue'; confirm = 'ISSUE'; environment = $dev.id; name = 'E2E reader'; dependent_app = 'E2E runner' }
$read = Invoke-RestMethod "$origin/developer-service/rows" -Headers @{ Authorization = "Bearer $($credential.token)" } -TimeoutSec 10
$null = Invoke-App '/operations-center' @{ action = 'revoke'; confirm = 'REVOKE'; id = $credential.id }
$revoked = Invoke-WebRequest "$origin/developer-service/rows" -Headers @{ Authorization = "Bearer $($credential.token)" } -SkipHttpErrorCheck
Assert-Check ($read.rows.Count -eq 7 -and $revoked.StatusCode -eq 401) 'Service token reads one environment and stops working after revoke'
$audit = @(Invoke-App '/ai-audit' @{})
Assert-Check ($audit.event -contains 'migration.review' -and $audit.event -contains 'credential.revoke') 'Audit trail captures migration and credential events'

$invalidAsk = Invoke-WebRequest "$origin/ask" -Method Post -Headers $headers -ContentType 'application/json' -Body '{"mode":"invalid"}' -SkipHttpErrorCheck
$unauthorizedAgent = Invoke-WebRequest "$origin/agent-tools" -Method Post -Headers $headers -ContentType 'application/json' -Body '{"tool":"list_sources"}' -SkipHttpErrorCheck
Assert-Check ($invalidAsk.StatusCode -eq 400 -and $unauthorizedAgent.StatusCode -eq 403) 'Unified API and MCP authorization boundaries'
if ($LocalAI) {
    $answer = Invoke-App '/store-demo-explain' @{ snapshot_id = $snapshot }
    Assert-Check ($answer.answer -and $answer.evidence.rows[0][1] -eq $report.rows[0][1]) 'Live Ollama answer uses the chart results'
}
