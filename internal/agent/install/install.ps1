# Installs the BrightFlow agent as the Windows service BrightFlowAgent, running
# as NT AUTHORITY\LocalService. Run from an elevated PowerShell:
#   & ([scriptblock]::Create((irm https://master/api/agent/v1/install.ps1))) -Url https://master -Name NAME -Token TOKEN [-AllowCommands]
#   & ([scriptblock]::Create((irm https://master/api/agent/v1/install.ps1))) -Uninstall
param(
    [string]$Url,
    [string]$Name,
    [string]$Token,
    [switch]$AllowCommands,
    [switch]$Uninstall
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

function Fail([string]$message) { throw "BrightFlow agent: $message" }

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Fail 'run PowerShell as Administrator'
}

$service = 'BrightFlowAgent'
$programDir = Join-Path $env:ProgramFiles 'BrightFlow Agent'
$dataDir = Join-Path $env:ProgramData 'BrightFlow Agent'
$workDir = Join-Path $dataDir 'work'
$binary = Join-Path $programDir 'brightflow-agent.exe'
$config = Join-Path $dataDir 'agent.json'
$existing = Get-Service -Name $service -ErrorAction SilentlyContinue

if ($existing -and $existing.Status -ne 'Stopped') {
    Stop-Service -Name $service -Force
    $existing.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
}

if ($Uninstall) {
    if ($existing) { & sc.exe delete $service | Out-Null }
    Remove-Item -Force -ErrorAction SilentlyContinue $binary, $config
    Write-Host "Removed the BrightFlow agent. $workDir was kept."
    return
}

if ($Url -notmatch '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?$') { Fail '-Url must be an HTTPS origin' }
if ($Name -cnotmatch '^[a-z][a-z0-9-]{0,62}$') { Fail '-Name is not a valid agent name' }
if ($Token -cnotmatch '^[0-9a-f]{64}$') { Fail '-Token must be the 64-character token shown when the agent was registered' }

$processor = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($processor) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { Fail "unsupported processor $processor" }
}
$file = "brightflow-agent-windows-$arch.exe"

[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$headers = @{ 'Authorization' = "Bearer $Token"; 'X-BrightFlow-Agent' = $Name }
$staging = Join-Path ([IO.Path]::GetTempPath()) ("brightflow-agent-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $staging | Out-Null
try {
    Write-Host "Downloading $file from $Url"
    try {
        Invoke-WebRequest -UseBasicParsing -Headers $headers -Uri "$Url/api/agent/v1/download/$file" -OutFile (Join-Path $staging $file)
        $sums = (Invoke-WebRequest -UseBasicParsing -Headers $headers -Uri "$Url/api/agent/v1/download/SHA256SUMS").Content
    } catch {
        Fail "could not download the agent from $Url; check the token and that the agent is still registered"
    }
    if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
    $expected = $null
    foreach ($line in ($sums -split "`n")) {
        $parts = $line.Trim() -split '\s+'
        if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $file) { $expected = $parts[0].ToLowerInvariant() }
    }
    $actual = (Get-FileHash -Algorithm SHA256 (Join-Path $staging $file)).Hash.ToLowerInvariant()
    if (-not $expected -or $expected -ne $actual) { Fail 'checksum verification failed' }

    New-Item -ItemType Directory -Force -Path $programDir, $dataDir, $workDir | Out-Null
    Copy-Item -Force (Join-Path $staging $file) $binary

    $settings = [ordered]@{
        name = $Name; masterUrl = $Url; token = $Token
        allowCommands = [bool]$AllowCommands; workDir = $workDir
    }
    # Windows PowerShell writes a byte order mark with -Encoding UTF8; the agent expects none.
    [IO.File]::WriteAllText($config, ($settings | ConvertTo-Json), (New-Object Text.UTF8Encoding $false))
    # SYSTEM, Administrators and the LocalService account the agent runs as.
    & icacls.exe $config /inheritance:r /grant:r '*S-1-5-18:F' '*S-1-5-32-544:F' '*S-1-5-19:R' | Out-Null
    & icacls.exe $workDir /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-19:(OI)(CI)M' | Out-Null

    $command = "`"$binary`" `"$config`""
    if (-not $existing) {
        New-Service -Name $service -BinaryPathName $command -DisplayName 'BrightFlow Agent' -StartupType Automatic | Out-Null
    }
    # Set the path through CIM: Windows PowerShell does not pass embedded quotes to sc.exe intact.
    $change = Get-CimInstance Win32_Service -Filter "Name='$service'" |
        Invoke-CimMethod -MethodName Change -Arguments @{ PathName = $command; StartName = 'NT AUTHORITY\LocalService'; StartPassword = '' }
    if ($change.ReturnValue -ne 0) { Fail "could not configure the service ($($change.ReturnValue))" }
    & sc.exe config $service start= delayed-auto | Out-Null
    & sc.exe failure $service reset= 86400 actions= restart/10000/restart/10000/restart/60000 | Out-Null
    & sc.exe failureflag $service 1 | Out-Null
    Start-Service -Name $service
} finally {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $staging
}

Write-Host "Installed the BrightFlow agent `"$Name`" as the Windows service $service."
if ($AllowCommands) {
    Write-Host 'Remote commands are allowed: workspace administrators can run PowerShell commands on this host.'
} else {
    Write-Host 'Remote commands are not allowed. Reinstall with -AllowCommands to permit them.'
}
