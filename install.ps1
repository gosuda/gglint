function Install-Gglint {
    $ErrorActionPreference = 'Stop'
    Set-StrictMode -Version Latest
    $ProgressPreference = 'SilentlyContinue'
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    function Resolve-Tag([string]$Base) {
        if ($env:GGLINT_VERSION) {
            $tag = 'v' + $env:GGLINT_VERSION.TrimStart('v')
        } else {
            $request = [Net.HttpWebRequest]::Create("$Base/releases/latest")
            $request.AllowAutoRedirect = $false
            $response = $request.GetResponse()
            try {
                $tag = ([string]$response.Headers['Location']).Split('/')[-1]
            } finally {
                $response.Close()
            }
        }
        if ($tag -notmatch '^v\d+\.\d+\.\d+$') {
            throw "cannot resolve a release version from '$tag'"
        }
        $tag
    }

    function Get-Release([string]$Url, [string]$Path) {
        try {
            Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $Path
        } catch {
            throw "download failed: $Url ($($_.Exception.Message))"
        }
    }

    function Assert-SecureBase([string]$Base) {
        $uri = $null
        if (-not [Uri]::TryCreate($Base, [UriKind]::Absolute, [ref]$uri) -or -not $uri.Host) { throw 'GGLINT_BASE_URL must be an absolute URL with a host' }
        if ($uri.UserInfo) { throw 'GGLINT_BASE_URL must not contain credentials' }
        if ($uri.Scheme -ne 'https' -and -not ($uri.Scheme -eq 'http' -and $uri.IsLoopback)) { throw 'GGLINT_BASE_URL must use https unless the host is loopback' }
    }

    function Publish-EnvironmentChange {
        [Environment]::SetEnvironmentVariable('GGLINT_PATH_BROADCAST', '1', 'User')
        [Environment]::SetEnvironmentVariable('GGLINT_PATH_BROADCAST', $null, 'User')
    }

    if ([Environment]::OSVersion.Platform -ne 'Win32NT') {
        throw 'install.ps1 supports Windows only; use install.sh on Linux and macOS'
    }

    $base = if ($env:GGLINT_BASE_URL) { $env:GGLINT_BASE_URL } else { 'https://github.com/gosuda/gglint' }
    Assert-SecureBase $base
    $installDir = if ($env:GGLINT_INSTALL_DIR) { $env:GGLINT_INSTALL_DIR } else { Join-Path $HOME '.local\bin' }
    $installDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($installDir)
    $machine = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    $platform = switch ($machine) {
        'AMD64' { 'windows-amd64' }
        'ARM64' { 'windows-arm64' }
        default { throw "unsupported architecture $machine" }
    }

    $tag = Resolve-Tag $base
    $name = "gglint-$tag-$platform"
    $archive = "$name.zip"
    $work = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
    New-Item -ItemType Directory -Path $work | Out-Null

    $binary = Join-Path $installDir 'gglint.exe'
    $staged = Join-Path $installDir ('.gglint-' + [Guid]::NewGuid().ToString('N') + '.exe')
    try {
        Write-Host "Downloading gglint $tag for $platform"
        Get-Release "$base/releases/download/$tag/$archive" (Join-Path $work $archive)
        Get-Release "$base/releases/download/$tag/$archive.sha256" (Join-Path $work "$archive.sha256")

        $expected = ((Get-Content -Raw (Join-Path $work "$archive.sha256")).Trim() -split '\s+')[0]
        $actual = (Get-FileHash -Algorithm SHA256 -Path (Join-Path $work $archive)).Hash
        if ($actual -ne $expected) {
            throw "checksum mismatch for ${archive}: expected '$expected', got '$actual'"
        }

        Expand-Archive -Path (Join-Path $work $archive) -DestinationPath $work
        New-Item -ItemType Directory -Force -Path $installDir | Out-Null
        if ([IO.Directory]::Exists($binary)) { throw "$binary is a directory" }
        [IO.File]::Copy((Join-Path $work "$name\gglint.exe"), $staged)
        $reported = & $staged version
        if ($LASTEXITCODE -ne 0) {
            throw 'the downloaded binary does not run on this system'
        }
        if ($reported -isnot [string] -or $reported -cnotlike "gglint $tag ?*") {
            throw "binary reports '$reported', want gglint $tag"
        }
        Write-Host $reported
        if ([IO.File]::Exists($binary)) {
            [IO.File]::Replace($staged, $binary, [NullString]::Value)
        } else {
            [IO.File]::Move($staged, $binary)
        }
        if (-not [IO.File]::Exists($binary)) { throw "no executable at $binary" }
    } finally {
        Remove-Item -Recurse -Force -Path $work -ErrorAction SilentlyContinue
        [IO.File]::Delete($staged)
    }

    Write-Host "Installed gglint to $binary"

    if (-not $env:GGLINT_NO_MODIFY_PATH) {
        $environmentKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
        try {
            $hasPath = $environmentKey.GetValueNames() -contains 'Path'
            $userPath = [string]$environmentKey.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            if (($userPath -split ';') -notcontains $installDir) {
                $kind = if ($hasPath) { $environmentKey.GetValueKind('Path') } else { [Microsoft.Win32.RegistryValueKind]::ExpandString }
                $updated = (@($installDir, $userPath) | Where-Object { $_ }) -join ';'
                $environmentKey.SetValue('Path', $updated, $kind)
                Publish-EnvironmentChange
                Write-Host "Added $installDir to your user PATH. Open a new terminal to use gglint."
            }
        } finally {
            $environmentKey.Close()
        }
        if (($env:Path -split ';') -notcontains $installDir) {
            $env:Path = "$installDir;$env:Path"
        }
    }
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        Write-Host 'gglint loads packages through the go tool: install Go and put it on your PATH.'
    }
}

Install-Gglint
