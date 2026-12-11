param(
    [ValidateRange(100,10000000)][int]$Rows = 1000000,
    [ValidateRange(0,2000)][int]$ExtraObjects = 250,
    [ValidateRange(1,16)][int]$Workers = 5,
    [ValidateRange(1,20)][int]$Rounds = 2,
    [switch]$MeasureOnly
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$directory = Join-Path $root ".scale-demo/$Rows-$ExtraObjects"
$manifest = Join-Path $directory 'manifest.json'
$binary = Join-Path $directory 'database-analyzer-scale.exe'
$sqliteFile = Join-Path $directory 'scale_demo.sqlite'
$suffix = if ($Rows -eq 1000000 -and $ExtraObjects -eq 250) { '' } else { "-$Rows-$ExtraObjects" }
$mysql = "gfg-scale-mysql$suffix"
$postgres = "gfg-scale-postgres$suffix"
$mongo = "gfg-scale-mongo$suffix"
New-Item -ItemType Directory -Path $directory -Force | Out-Null

function Assert-Native([string]$operation) {
    if ($LASTEXITCODE -ne 0) { throw "$operation failed with exit code $LASTEXITCODE." }
}

function Start-Fixture([string]$Name, [string]$Image, [string]$Mapping, [string[]]$Environment) {
    $exists = docker ps -aq --filter "name=^/$Name$"
    Assert-Native "Finding $Name"
    if ($exists) {
        $configuration = docker inspect --format '{{.Config.Image}} {{join .Config.Env " "}}' $Name
        Assert-Native "Checking $Name"
        if (-not $configuration.StartsWith("$Image ") -or -not $configuration.Contains('=scale-fixture-admin')) {
            throw "The container name $Name is already used by a different configuration."
        }
        docker start $Name | Out-Null
        Assert-Native "Starting $Name"
        return
    }
    $arguments = @('run','-d','--name',$Name,'-p',"127.0.0.1::$Mapping")
    foreach ($setting in $Environment) { $arguments += @('-e',$setting) }
    docker @arguments $Image | Out-Null
    Assert-Native "Creating $Name"
}

function Wait-Fixture([string]$Name, [string[]]$Command) {
    for ($try = 0; $try -lt 60; $try++) {
        docker exec $Name @Command 2>$null | Out-Null
        if ($LASTEXITCODE -eq 0) { return }
        Start-Sleep -Seconds 1
    }
    throw "Fixture $Name did not become ready."
}

function Get-FixturePort([string]$Name, [string]$Port) {
    $location = docker port $Name $Port
    Assert-Native "Reading $Name port"
    return ($location | Select-Object -First 1).Split(':')[-1]
}

Push-Location $root
try {
    go build -o $binary ./cmd/database-analyzer
    Assert-Native 'Building the scale demo'
    if ($MeasureOnly -and -not (Test-Path -LiteralPath $manifest)) {
        throw 'Prepare this fixture size once before using -MeasureOnly.'
    }
    Start-Fixture $mysql 'mysql:8.4' '3306' @('MYSQL_DATABASE=scale_demo','MYSQL_ROOT_PASSWORD=scale-fixture-admin','MYSQL_USER=scale_reader','MYSQL_PASSWORD=scale-fixture-read')
    Start-Fixture $postgres 'postgres:16' '5432' @('POSTGRES_DB=scale_demo','POSTGRES_PASSWORD=scale-fixture-admin')
    Start-Fixture $mongo 'mongo:7' '27017' @('MONGO_INITDB_ROOT_USERNAME=scale_admin','MONGO_INITDB_ROOT_PASSWORD=scale-fixture-admin')
    Wait-Fixture $mysql @('mysql','-h127.0.0.1','-uroot','-pscale-fixture-admin','-Nse','SELECT 1')
    Wait-Fixture $postgres @('pg_isready','-h127.0.0.1','-U','postgres','-d','scale_demo')
    Wait-Fixture $mongo @('mongosh','--quiet','admin','-u','scale_admin','-p','scale-fixture-admin','--eval','db.runCommand({ping:1})')
    if (-not (Test-Path -LiteralPath $manifest)) {
        Write-Host "Preparing $Rows event rows and $ExtraObjects additional schema objects per engine."
        if (-not (Test-Path -LiteralPath $sqliteFile)) {
            & $binary scale-demo seed-sqlite -file $sqliteFile -rows $Rows -extra-objects $ExtraObjects
            Assert-Native 'Seeding SQLite'
        }
        $wideColumns = 'id INTEGER PRIMARY KEY,region VARCHAR(8),amount INTEGER,category INTEGER,day_number INTEGER,customer_id INTEGER,channel INTEGER,units INTEGER,score INTEGER,segment INTEGER,priority INTEGER,source_id INTEGER'
        $wide = for ($i=1; $i -le $ExtraObjects; $i++) {
            'CREATE TABLE IF NOT EXISTS scale_partition_{0:0000} ({1});' -f $i,$wideColumns
        }
        $digits = ([string]($Rows-1)).Length
        $sequence = $(for ($i=0; $i -lt $digits; $i++) { 'd{0}.n * {1}' -f $i,[int][math]::Pow(10,$i) }) -join ' + '
        $joins = $(for ($i=0; $i -lt $digits; $i++) { "digits d$i" }) -join ' CROSS JOIN '
        @"
CREATE TABLE IF NOT EXISTS scale_customers (region VARCHAR(8) PRIMARY KEY);
INSERT IGNORE INTO scale_customers VALUES ('r0'),('r1'),('r2'),('r3'),('r4'),('r5'),('r6'),('r7');
CREATE TABLE IF NOT EXISTS scale_events (id INTEGER PRIMARY KEY,region VARCHAR(8) NOT NULL,amount INTEGER NOT NULL,category INTEGER NOT NULL,day_number INTEGER NOT NULL,INDEX scale_events_region(region),CONSTRAINT scale_events_customer FOREIGN KEY(region) REFERENCES scale_customers(region));
INSERT IGNORE INTO scale_events (id,region,amount,category,day_number)
WITH digits(n) AS (SELECT 0 UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9)
SELECT i,CONCAT('r',MOD(i,8)),MOD(i,1000),MOD(i,20),MOD(i,365) FROM
(SELECT 1 + $sequence AS i FROM $joins) AS fixture_numbers WHERE i <= $Rows;
$($wide -join "`n")
REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'scale_reader'@'%';
GRANT SELECT, SHOW VIEW ON scale_demo.* TO 'scale_reader'@'%';
"@ | docker exec -i -e MYSQL_PWD=scale-fixture-admin $mysql mysql -uroot scale_demo
        Assert-Native 'Seeding MySQL'
        @"
CREATE TABLE IF NOT EXISTS scale_customers (region VARCHAR(8) PRIMARY KEY);
INSERT INTO scale_customers VALUES ('r0'),('r1'),('r2'),('r3'),('r4'),('r5'),('r6'),('r7') ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS scale_events (id INTEGER PRIMARY KEY,region VARCHAR(8) NOT NULL REFERENCES scale_customers(region),amount INTEGER NOT NULL,category INTEGER NOT NULL,day_number INTEGER NOT NULL);
INSERT INTO scale_events SELECT i,CONCAT('r',i%8),i%1000,i%20,i%365 FROM generate_series(1,$Rows) AS i ON CONFLICT DO NOTHING;
CREATE INDEX IF NOT EXISTS scale_events_region ON scale_events(region);
$($wide -join "`n")
SELECT 'CREATE ROLE scale_reader LOGIN PASSWORD ''scale-fixture-read''' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='scale_reader') \gexec
GRANT USAGE ON SCHEMA public TO scale_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO scale_reader;
ANALYZE;
"@ | docker exec -i $postgres psql -q -U postgres -d scale_demo -v ON_ERROR_STOP=1
        Assert-Native 'Seeding PostgreSQL'
        $mongoSeed = @'
const fixture = db.getSiblingDB("scale_demo");
const rows = ROW_LIMIT;
const objects = OBJECT_LIMIT;
const properties = {};
for (const name of ["id","amount","category","day_number","customer_id","channel","units","score","segment","priority","source_id"]) {
  properties[name] = { bsonType: ["int","long","double","decimal"] };
}
properties.region = { bsonType: "string" };
const validator = { $jsonSchema: { bsonType: "object", properties } };
const existing = new Set(fixture.getCollectionNames());
for (let i = 1; i <= objects; i++) {
  const name = "scale_partition_" + String(i).padStart(4, "0");
  if (!existing.has(name)) fixture.createCollection(name, { validator });
}
if (!existing.has("scale_customers")) {
  fixture.createCollection("scale_customers");
  fixture.scale_customers.insertMany(Array.from({length:8}, (_, i) => ({region:"r"+i})));
}
if (!existing.has("scale_events")) fixture.createCollection("scale_events", { validator });
let last = fixture.scale_events.find().sort({_id:-1}).limit(1).toArray()[0]?._id ?? 0;
while (last < rows) {
  const batch = [];
  for (let n = last + 1; n <= Math.min(rows, last + 5000); n++) {
    batch.push({_id:n,id:n,region:"r"+(n%8),amount:n%1000,category:n%20,day_number:n%365});
  }
  fixture.scale_events.insertMany(batch);
  last += batch.length;
}
fixture.scale_events.createIndex({region:1});
fixture.scale_events.createIndex({id:1});
if (!fixture.getUser("scale_reader")) fixture.createUser({user:"scale_reader",pwd:"scale-fixture-read",roles:[{role:"read",db:"scale_demo"}]});
'@
        $mongoSeed = $mongoSeed.Replace('ROW_LIMIT',[string]$Rows).Replace('OBJECT_LIMIT',[string]$ExtraObjects)
        $mongoSeed | docker exec -i $mongo mongosh --quiet admin -u scale_admin -p scale-fixture-admin --file /dev/stdin | Out-Null
        Assert-Native 'Seeding MongoDB'
    }
    $configuration = @{
        rows = $Rows
        extra_objects = $ExtraObjects
        fixtures = @(
            @{engine = 'sqlite'; path = 'scale_demo.sqlite'}
            @{engine = 'mysql'; port = Get-FixturePort $mysql '3306/tcp'}
            @{engine = 'postgresql'; port = Get-FixturePort $postgres '5432/tcp'}
            @{engine = 'mongodb'; port = Get-FixturePort $mongo '27017/tcp'}
        )
    }
    $configuration | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $manifest -Encoding utf8NoBOM
    & $binary scale-demo measure -manifest $manifest -workers $Workers -rounds $Rounds
    Assert-Native 'Measuring scale fixtures'
    Write-Host "Manifest: $manifest"
} finally {
    Pop-Location
}
