# Installs 9FlowGo on Windows:
#
#   irm https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.ps1 | iex
#
# It downloads the program for this computer from the GitHub releases, compares
# its checksum, and puts it in %LOCALAPPDATA%\Programs\9FlowGo, which is added to
# your PATH. Running it again updates it. No administrator rights are needed.
#
# Settings, as environment variables:
#   FLOWGO_VERSION       a version such as 0.2.0 instead of the newest
#   FLOWGO_INSTALL_DIR   another folder
#   FLOWGO_UNINSTALL=1   take the program away again; its data in ~\.9flow-go stays

& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # the progress bar makes downloads very slow
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $releases = if ($env:FLOWGO_RELEASES) { $env:FLOWGO_RELEASES } else { 'https://github.com/keyzerra/9FlowGo/releases' }
    $dir = if ($env:FLOWGO_INSTALL_DIR) { $env:FLOWGO_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\9FlowGo' }
    $exe = Join-Path $dir '9flow-go.exe'

    # The user's PATH as it is stored, with names such as %USERPROFILE% left alone.
    function Update-UserPath([scriptblock]$change) {
        $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
        try {
            $now = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
            $entries = @($now -split ';' | Where-Object { $_ })
            $new = @(& $change $entries) -join ';'
            if ($new -eq ($entries -join ';')) { return $false }
            $key.SetValue('Path', $new, 'ExpandString')
        } finally { $key.Close() }
        # Setting any variable tells running programs that the environment changed.
        [Environment]::SetEnvironmentVariable('FLOWGO_INSTALLER', $null, 'User')
        return $true
    }

    if ($env:FLOWGO_UNINSTALL) {
        if (Test-Path $exe) {
            # It also stops itself and gives the coding tools their settings back.
            & $exe uninstall --yes
            if ($LASTEXITCODE -ne 0) { throw '9FlowGo was not removed.' }
            return
        }
        Write-Host "9FlowGo is not in $dir"
        $null = Update-UserPath { param($entries) $entries | Where-Object { $_.TrimEnd('\') -ne $dir.TrimEnd('\') } }
        Write-Host 'Your accounts and settings are still in ~\.9flow-go. Delete that folder if you do not need them.'
        return
    }

    # A 32-bit PowerShell reports the real processor in the second variable.
    $cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($cpu) { 'AMD64' { 'amd64' } 'ARM64' { 'arm64' } default { throw "There is no build for $cpu processors." } }
    $file = "9flow-go-windows-$arch.exe"
    $from = if ($env:FLOWGO_VERSION) { "$releases/download/v$($env:FLOWGO_VERSION -replace '^v', '')" } else { "$releases/latest/download" }

    $null = New-Item -ItemType Directory -Force $dir
    $part = Join-Path $dir "9flow-go.$PID.part.exe"
    $sums = Join-Path $dir "9flow-go.$PID.sums"
    $gz = Join-Path $dir "9flow-go.$PID.gz"
    try {
        Write-Host "Downloading 9FlowGo for Windows $arch..."
        try { Invoke-WebRequest -UseBasicParsing "$from/SHA256SUMS" -OutFile $sums }
        catch { throw "Cannot get $from/SHA256SUMS. Is there a release yet, and are you online? ($($_.Exception.Message))" }
        $listed = @{}
        Get-Content $sums | ForEach-Object { $sum, $name = $_ -split '\s+'; if ($name) { $listed[$name] = $sum } }
        $want = $listed[$file]
        if (-not $want) { throw "This release has no build for Windows $arch." }
        # The compressed copy is a third of the size. Older releases have none.
        $unpacked = $false
        if ($listed["$file.gz"]) {
            try {
                Invoke-WebRequest -UseBasicParsing "$from/$file.gz" -OutFile $gz
                $full = (Resolve-Path -LiteralPath $dir).ProviderPath # .NET has a current folder of its own
                $in = [IO.File]::OpenRead((Join-Path $full (Split-Path $gz -Leaf)))
                try {
                    $out = [IO.File]::Create((Join-Path $full (Split-Path $part -Leaf)))
                    try {
                        $unzip = New-Object IO.Compression.GZipStream $in, ([IO.Compression.CompressionMode]::Decompress)
                        $unzip.CopyTo($out)
                    } finally { $out.Close() }
                } finally { $in.Close() }
                $unpacked = $true
            } catch { Write-Host "The compressed download did not work ($($_.Exception.Message)). Getting the full one..." }
        }
        if (-not $unpacked) { Invoke-WebRequest -UseBasicParsing "$from/$file" -OutFile $part }
        if ((Get-FileHash $part -Algorithm SHA256).Hash -ne $want) {
            throw 'The download is damaged: its checksum is wrong. Nothing was installed. Please try again.'
        }
        $version = & $part --version
        if ($LASTEXITCODE -ne 0) { throw 'The program does not run on this computer.' }

        # A program that is running can be renamed, but not replaced.
        if (Test-Path $exe) {
            # An older one may still run under that name: then take another.
            $old = "$exe.old"
            Remove-Item "$exe.old*" -Force -ErrorAction SilentlyContinue
            if (Test-Path $old) { $old = "$exe.old-$PID" }
            Move-Item $exe $old -Force
        }
        Move-Item $part $exe -Force
        Remove-Item "$exe.old*" -Force -ErrorAction SilentlyContinue
    } finally { Remove-Item $part, $sums, $gz -Force -ErrorAction SilentlyContinue }
    Write-Host "Installed 9FlowGo $version in $dir"

    $added = Update-UserPath { param($entries) if (@($entries | Where-Object { $_.TrimEnd('\') -eq $dir.TrimEnd('\') }).Count) { $entries } else { $entries + $dir } }
    if ($added) { Write-Host "Added $dir to your PATH" }
    if (@($env:Path -split ';' | Where-Object { $_.TrimEnd('\') -eq $dir.TrimEnd('\') }).Count -eq 0) { $env:Path = "$env:Path;$dir" }
    Write-Host "`nStart it with:`n  9flow-go"
}
