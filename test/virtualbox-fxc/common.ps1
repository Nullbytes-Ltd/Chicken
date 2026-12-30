# Shared by the Windows PowerShell guest and the PowerShell 7 host.
function Assert-User {
    $user = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
    if ($user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Run Chicken as a standard user'
    }
}

function Assert-LabPins($pins) {
    if ($pins.guestMac -isnot [string] -or $pins.guestMac -notmatch '\A[0-9a-f]{12}\z' -or
        $pins.guestUser -isnot [string] -or [string]::IsNullOrWhiteSpace($pins.guestUser)) {
        throw 'Pin the guest MAC and standard account in the local configuration'
    }
    # Accept only canonical, private IPv4 literals. These also become the
    # two address filters in the narrowly scoped firewall helper.
    foreach ($address in $pins.workerIPv4, $pins.guestIPv4) {
        $ip = $null
        if ($address -isnot [string] -or ![Net.IPAddress]::TryParse($address, [ref]$ip) -or
            $ip.AddressFamily -ne 'InterNetwork' -or $ip.ToString() -cne $address -or
            $address -cnotmatch '\A(10\.|172\.(1[6-9]|2[0-9]|3[01])\.|192\.168\.)') {
            throw 'Expected a private IPv4 address in dotted decimal notation'
        }
    }
    if ($pins.workerIPv4 -eq $pins.guestIPv4) { throw 'Expected two distinct machines' }
}

function Assert-Pin($path, $digest) {
    if ($digest -notmatch '^[0-9a-f]{64}$' -or
        (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $digest) {
        throw "Unexpected SHA256 for $path"
    }
}

function Assert-Policy($p) {
    if ($p.mode -cne 'strict' -or $p.slots -ne 1 -or $p.cpu_millis -ne 500 -or
        $p.memory_mib -ne 768 -or $p.timeout_seconds -ne 45 -or $p.credits -ne 10000 -or
        $p.allow_busy -isnot [bool] -or $p.allow_busy) {
        throw 'Expected the original Strict single-slot policy with busy-host protection'
    }
}

function Assert-Pool($cli, $nul, $pins) {
    Assert-User
    Assert-Pin $cli $pins.cli
    Assert-Policy (Get-Content -LiteralPath "$env:APPDATA\chicken\host.json" -Raw | ConvertFrom-Json)
    $raw = & $cli capabilities
    if ($LASTEXITCODE) { throw 'Capability probe failed' }
    $c = $raw | ConvertFrom-Json
    if ($c.backend -cne 'windows-lpac' -or $c.mode -cne 'strict' -or
        $c.memory -cne 'job-commit' -or $c.windows_nul -cne $nul -or
        $c.image -notmatch '^[0-9a-f]{64}$' -or $c.image -cne $pins.image -or
        $c.operations -cnotcontains 'cmake') { throw 'Unexpected LPAC role or SDK' }
    foreach ($flag in 'offline','filesystem','cpu_cap','process_cap','kill_tree','deadline') {
        if ($c.$flag -isnot [bool] -or !$c.$flag) { throw "Missing $flag" }
    }
}

function Get-Spent {
    $s = (Get-Content -LiteralPath "$env:APPDATA\chicken\spent" -Raw).Trim()
    if ($s -notmatch '^\d{1,5}$' -or [int]$s -gt 10000) { throw 'Invalid credit ledger' }
    [int]$s
}

function Clear-Identity([string]$dir, [string[]]$files) {
    if ((Get-Item -LiteralPath $dir).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Unexpected session directory'
    }
    foreach ($name in $files) {
        $path = Join-Path $dir $name
        if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Force }
    }
    # Never recursively remove an unexpected file or directory.
    [IO.Directory]::Delete($dir, $false)
}

function Read-Evidence([string[]]$lines, [int]$delta, [string]$peer) {
    $pass = @($lines -cmatch '^--- PASS: TestWindowsSignedFXCTwoHosts \([0-9.]+s\)$')
    $filter = @($lines -cmatch ('filter signed-fxc on ' + [regex]::Escape($peer) + ' \| [1-9]\d* credits$'))
    $local = @($lines -cmatch '^\s*local +cmake project +[1-9]\d* credits$')
    if ($pass.Count -ne 1 -or $filter.Count -ne 1 -or $local.Count -ne 1 -or
        $lines -cmatch '^--- (SKIP|FAIL)' -or $lines[-1] -cne 'PASS') {
        throw 'Missing unique two-host PASS and dispatch evidence'
    }
    $remoteCost = [int]($filter[0].Split(' ')[-2])
    if ($delta -ne [int]($local[0].Split(' ')[-2])) { throw 'Initiator charge mismatch' }
    $seconds = [regex]::Match($pass[0],'\(([0-9.]+)s\)').Groups[1].Value
    "$remoteCost $delta $seconds"
}
