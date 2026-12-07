# Installs the BrightFlow agent as the Windows service BrightFlowAgent, running
# as NT AUTHORITY\LocalService. Run from an elevated PowerShell:
#   & ([scriptblock]::Create((irm https://master/api/agent/v1/install.ps1))) -Url https://master -Name NAME -Code CODE [-AllowCommands] [-Signer KEY,KEY]
# -Code is the one-time install code from the Agents page. The agent creates
# an Ed25519 key on this host and registers its public key with the code; the
# private key never leaves the host. -Signer pins passkeys that may approve
# remote commands. -Token TOKEN installs with a credential made earlier
# (static registries) instead.
#   & ([scriptblock]::Create((irm https://master/api/agent/v1/install.ps1))) -Uninstall
param(
    [string]$Url,
    [string]$Name,
    [string]$Token,
    [string]$Code,
    [string[]]$Signer,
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
    Remove-Item -Force -ErrorAction SilentlyContinue $binary, $config, (Join-Path $dataDir 'agent.key')
    Write-Host "Removed the BrightFlow agent. $workDir was kept."
    return
}

if ($Url -notmatch '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?$') { Fail '-Url must be an HTTPS origin' }
if ($Name -cnotmatch '^[a-z][a-z0-9-]{0,62}$') { Fail '-Name is not a valid agent name' }
if ([bool]$Code -eq [bool]$Token) { Fail 'pass either -Code or -Token' }
if ($Code -and $Code -cnotmatch '^[0-9a-f]{64}$') { Fail '-Code must be the 64-character code from the install command on the Agents page' }
if ($Token -and $Token -cnotmatch '^[0-9a-f]{64}$') { Fail '-Token must be the 64-character token shown when the agent was registered' }
$secret = if ($Code) { $Code } else { $Token }

$processor = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($processor) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { Fail "unsupported processor $processor" }
}
$file = "brightflow-agent-windows-$arch.exe"

[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$headers = @{ 'Authorization' = "Bearer $secret"; 'X-BrightFlow-Agent' = $Name }
$staging = Join-Path ([IO.Path]::GetTempPath()) ("brightflow-agent-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $staging | Out-Null
try {
    Write-Host "Downloading $file from $Url"
    try {
        Invoke-WebRequest -UseBasicParsing -Headers $headers -Uri "$Url/api/agent/v1/download/$file" -OutFile (Join-Path $staging $file)
        $sums = (Invoke-WebRequest -UseBasicParsing -Headers $headers -Uri "$Url/api/agent/v1/download/SHA256SUMS").Content
    } catch {
        Fail "could not download the agent from $Url; the code is used once and expires after an hour, so create a new install command on the Agents page"
    }
    if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
    $expected = $null
    foreach ($line in ($sums -split "`n")) {
        $parts = $line.Trim() -split '\s+'
        if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $file) { $expected = $parts[0].ToLowerInvariant() }
    }
    $actual = (Get-FileHash -Algorithm SHA256 (Join-Path $staging $file)).Hash.ToLowerInvariant()
    if (-not $expected -or $expected -ne $actual) { Fail 'checksum verification failed' }
    $key = Join-Path $dataDir 'agent.key'
    if ($Code) {
        # The agent makes its key here and registers the public key with the code.
        $codeFile = Join-Path $staging 'code'
        [IO.File]::WriteAllText($codeFile, $Code)
        $enroll = @('enroll', '--url', $Url, '--name', $Name, '--code-file', $codeFile,
            '--config-out', (Join-Path $staging 'agent.json'), '--key-out', (Join-Path $staging 'agent.key'),
            '--key-path', $key, '--work-dir', $workDir)
        if ($AllowCommands) { $enroll += '--allow-commands' }
        foreach ($value in $Signer) {
            if ($value -notmatch '^[A-Za-z0-9+/_=-]{40,2000}$') { Fail 'invalid -Signer' }
            $enroll += @('--signer', $value)
        }
        & (Join-Path $staging $file) @enroll
        if ($LASTEXITCODE -ne 0) { Fail 'enrollment failed' }
        if ($AllowCommands -and -not $Signer) {
            Write-Host 'No command signers were given: the agent will refuse remote commands until reinstalled with a passkey signer.'
        }
    }

    New-Item -ItemType Directory -Force -Path $programDir, $dataDir, $workDir | Out-Null
    Copy-Item -Force (Join-Path $staging $file) $binary

    if ($Code) {
        Copy-Item -Force (Join-Path $staging 'agent.json') $config
        Copy-Item -Force (Join-Path $staging 'agent.key') $key
        # SYSTEM, Administrators and the LocalService account the agent runs as.
        & icacls.exe $key /inheritance:r /grant:r '*S-1-5-18:F' '*S-1-5-32-544:F' '*S-1-5-19:R' | Out-Null
    } else {
        $settings = [ordered]@{
            name = $Name; masterUrl = $Url; token = $Token
            allowCommands = [bool]$AllowCommands; workDir = $workDir
        }
        # Windows PowerShell writes a byte order mark with -Encoding UTF8; the agent expects none.
        [IO.File]::WriteAllText($config, ($settings | ConvertTo-Json), (New-Object Text.UTF8Encoding $false))
    }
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
