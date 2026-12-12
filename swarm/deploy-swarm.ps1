$ErrorActionPreference = 'Stop'
$projectRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
Set-Location $projectRoot

$envFile = Join-Path $projectRoot '.env'
if (-not (Test-Path -LiteralPath $envFile)) {
    throw 'Missing .env. Copy .env.example to .env and configure the Swarm image and TLS objects.'
}

foreach ($line in Get-Content -LiteralPath $envFile) {
    if ($line -match '^\s*#' -or $line -notmatch '^\s*([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
        continue
    }
    $name = $Matches[1]
    $value = $Matches[2].Trim()
    if ($value.Length -ge 2 -and
        (($value.StartsWith('"') -and $value.EndsWith('"')) -or
         ($value.StartsWith("'") -and $value.EndsWith("'")))) {
        $value = $value.Substring(1, $value.Length - 2)
    }
    if (-not (Test-Path -LiteralPath "Env:$name")) {
        Set-Item -Path "Env:$name" -Value $value
    }
}

if ([string]::IsNullOrWhiteSpace($env:ACB_PATHS_IMAGE)) {
    throw 'Set ACB_PATHS_IMAGE to an image published in a registry reachable by every Swarm node.'
}
if ($env:ACB_PATHS_IMAGE -match 'registry\.example\.org') {
    throw 'Replace the registry.example.org placeholder in ACB_PATHS_IMAGE with a real published image.'
}

$swarmState = & docker info --format '{{.Swarm.LocalNodeState}}'
if ($LASTEXITCODE -ne 0 -or $swarmState.Trim() -ne 'active') {
    throw 'Run this script on an active Docker Swarm manager.'
}
$controlAvailable = & docker info --format '{{.Swarm.ControlAvailable}}'
if ($LASTEXITCODE -ne 0 -or $controlAvailable.Trim() -ne 'true') {
    throw 'Run this script on an active Docker Swarm manager.'
}

$nodeIds = @(& docker node ls --filter 'status=ready' --filter 'availability=active' --quiet)
if ($LASTEXITCODE -ne 0) {
    throw 'Could not list Swarm nodes; manager access is required.'
}
$members = @{}
foreach ($nodeId in $nodeIds) {
    $nodeJson = & docker node inspect $nodeId --format '{{json .}}'
    if ($LASTEXITCODE -ne 0) {
        throw "Could not inspect Swarm node $nodeId."
    }
    $node = $nodeJson | ConvertFrom-Json
    if ($node.Description.Platform.OS -ne 'linux') {
        continue
    }
    $labelProperty = $node.Spec.Labels.PSObject.Properties['acb.mongo.member']
    if ($null -eq $labelProperty) {
        continue
    }
    $memberId = [string]$labelProperty.Value
    if ($memberId -notin @('0', '1', '2')) {
        throw "Node $($node.Description.Hostname) has unsupported acb.mongo.member=$memberId."
    }
    if ($members.ContainsKey($memberId)) {
        throw "More than one active Linux node has acb.mongo.member=$memberId."
    }
    $members[$memberId] = $node.Description.Hostname
}
foreach ($memberId in @('0', '1', '2')) {
    if (-not $members.ContainsKey($memberId)) {
        throw "No ready active Linux Swarm node is labeled acb.mongo.member=$memberId. Label three distinct nodes before deploying."
    }
}

$overlayDriver = & docker network inspect acb-net --format '{{.Driver}}'
if ($LASTEXITCODE -ne 0 -or $overlayDriver.Trim() -ne 'overlay') {
    throw 'The shared acb-net network must already exist as a Swarm overlay shared with the Gateway.'
}

foreach ($secret in @('acb-mongo-pem', 'acb-paths-key')) {
    & docker secret inspect $secret *> $null
    if ($LASTEXITCODE -ne 0) {
        throw "Missing Swarm secret $secret. Create it from the TLS directory before deployment."
    }
}
foreach ($config in @('acb-ca-crt', 'acb-paths-crt')) {
    & docker config inspect $config *> $null
    if ($LASTEXITCODE -ne 0) {
        throw "Missing Swarm config $config. Create it from the TLS directory before deployment."
    }
}

& docker compose --env-file $envFile -f docker-compose.swarm.yml config --quiet
if ($LASTEXITCODE -ne 0) {
    throw 'The Swarm Compose configuration is invalid.'
}
& docker stack deploy --compose-file docker-compose.swarm.yml geolocaacb
if ($LASTEXITCODE -ne 0) {
    throw 'Swarm stack deployment failed.'
}
