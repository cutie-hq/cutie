# Installs qt, cutie's command, on Windows from a GitHub release (T-256):
#
#   irm https://cutie.sh/install.ps1 | iex
#
# It picks the zip for this CPU (amd64 or arm64), checks it against the
# release's checksums.txt, puts qt.exe in %LOCALAPPDATA%\Programs\cutie\bin
# and adds that folder to your user PATH. Settings, all optional, are
# environment variables:
#   CUTIE_VERSION       a release such as 0.10.0 (default: the latest)
#   CUTIE_BIN_DIR       where to put qt.exe
#   CUTIE_DOWNLOAD_URL  a mirror of the release's files, used as is (or a
#                       local folder that holds them)
#
# It runs in Windows PowerShell 5.1 and PowerShell 7. Keep it ASCII: 5.1
# reads a script without a BOM in the ANSI code page. It throws rather than
# exits, so a failure under `iex` doesn't close the window.

& {
	$ErrorActionPreference = 'Stop'
	# Windows PowerShell 5.1's progress bar slows downloads to a crawl.
	$ProgressPreference = 'SilentlyContinue'
	$repo = 'cutie-hq/cutie'

	if ([Environment]::OSVersion.Platform -ne 'Win32NT') {
		throw 'install.ps1 is for Windows: on Linux and macOS, use https://cutie.sh/install.sh'
	}
	# AF_UNIX sockets, which local boards use, arrived in Windows 10 1803.
	if ([Environment]::OSVersion.Version.Build -lt 17134) {
		throw 'install.ps1: qt needs Windows 10 version 1803 or newer'
	}
	# A 32-bit PowerShell on 64-bit Windows reports x86 here, and the real
	# CPU in PROCESSOR_ARCHITEW6432.
	$cpu = $env:PROCESSOR_ARCHITEW6432
	if (-not $cpu) { $cpu = $env:PROCESSOR_ARCHITECTURE }
	switch ($cpu) {
		'AMD64' { $arch = 'amd64' }
		'ARM64' { $arch = 'arm64' }
		default { throw "install.ps1: qt is built for amd64 and arm64, not $cpu" }
	}

	if ($env:CUTIE_DOWNLOAD_URL) {
		$base = $env:CUTIE_DOWNLOAD_URL.TrimEnd('/', '\')
	} elseif ($env:CUTIE_VERSION) {
		$base = "https://github.com/$repo/releases/download/v$($env:CUTIE_VERSION -replace '^v', '')"
	} else {
		$base = "https://github.com/$repo/releases/latest/download"
	}
	$bin = $env:CUTIE_BIN_DIR
	if (-not $bin) { $bin = Join-Path $env:LOCALAPPDATA 'Programs\cutie\bin' }
	$bin = $bin.TrimEnd('\')

	# GitHub needs TLS 1.2, which Windows PowerShell 5.1 may not offer by
	# default.
	try {
		[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
	} catch {}

	# PowerShell 7's web cmdlets refuse file:// URLs, so anything that isn't
	# http(s) is read as a folder (a file:// URL or a path).
	function Get-ReleaseFile($name, $dest) {
		$src = "$base/$name"
		try {
			if ($base -match '^https?://') {
				Invoke-WebRequest -UseBasicParsing -Uri $src -OutFile $dest
			} else {
				$dir = $base
				if ($base -match '^file:') { $dir = ([Uri]$base).LocalPath }
				Copy-Item -LiteralPath (Join-Path $dir $name) -Destination $dest
			}
		} catch {
			throw "install.ps1: could not download ${src}: $($_.Exception.Message)"
		}
	}

	$tmp = Join-Path ([IO.Path]::GetTempPath()) ('cutie-install-' + [Guid]::NewGuid().ToString('N'))
	New-Item -ItemType Directory -Path $tmp | Out-Null
	try {
		$zip = "cutie_windows_$arch.zip"
		Write-Host "Downloading $base/$zip"
		Get-ReleaseFile $zip (Join-Path $tmp $zip)
		Get-ReleaseFile 'checksums.txt' (Join-Path $tmp 'checksums.txt')

		$want = $null
		foreach ($line in Get-Content -LiteralPath (Join-Path $tmp 'checksums.txt')) {
			$f = -split $line
			if ($f.Count -ge 2 -and $f[1] -eq $zip) { $want = $f[0] }
		}
		if (-not $want) { throw "install.ps1: checksums.txt does not list $zip" }
		$got = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $zip)).Hash
		if ($got -ne $want) {
			throw "install.ps1: checksum mismatch for ${zip}: the download is corrupt or was tampered with"
		}

		Expand-Archive -LiteralPath (Join-Path $tmp $zip) -DestinationPath (Join-Path $tmp 'x')
		$new = Join-Path $tmp 'x\qt.exe'
		# Run it before it replaces anything.
		$version = $null
		try { $version = & $new --version } catch {}
		if ($LASTEXITCODE -ne 0 -or -not $version) {
			throw 'install.ps1: this qt.exe cannot run here: it needs Windows 10 version 1803 or newer'
		}

		try {
			New-Item -ItemType Directory -Force -Path $bin | Out-Null
		} catch {
			throw "install.ps1: cannot create ${bin}: set CUTIE_BIN_DIR to a folder you can write"
		}
		$target = Join-Path $bin 'qt.exe'
		$stage = Join-Path $bin ".qt.new.$PID.exe"
		Copy-Item -LiteralPath $new -Destination $stage
		# A running qt.exe (a board's background process, say) can't be
		# overwritten or deleted, but it can be renamed: move it aside, then
		# put the new one in its place.
		if (Test-Path -LiteralPath $target) {
			$old = Join-Path $bin ".qt.old.$PID.exe"
			Move-Item -LiteralPath $target -Destination $old
			try {
				Move-Item -LiteralPath $stage -Destination $target
			} catch {
				Move-Item -LiteralPath $old -Destination $target
				Remove-Item -LiteralPath $stage -Force -ErrorAction SilentlyContinue
				throw
			}
		} else {
			Move-Item -LiteralPath $stage -Destination $target
		}
		# The old copies, unless they are still running (then next time).
		Get-ChildItem -LiteralPath $bin -Filter '.qt.old.*.exe' -Force |
			Remove-Item -Force -ErrorAction SilentlyContinue
	} finally {
		Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
	}
	Write-Host "Installed $version to $target"

	# The user PATH, read and written as stored, so %VAR% entries stay
	# unexpanded (REG_EXPAND_SZ); [Environment]::SetEnvironmentVariable
	# would expand them.
	$key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
	$added = $false
	try {
		$path = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
		$parts = @($path -split ';' | Where-Object { $_ })
		$has = $false
		foreach ($p in $parts) {
			if ([Environment]::ExpandEnvironmentVariables($p).TrimEnd('\') -eq $bin) { $has = $true }
		}
		if (-not $has) {
			$key.SetValue('Path', (($parts + $bin) -join ';'), [Microsoft.Win32.RegistryValueKind]::ExpandString)
			$added = $true
		}
	} finally {
		$key.Close()
	}
	if ($added) {
		# Setting any user variable this way tells open programs that the
		# environment changed, so new terminals see the new PATH.
		[Environment]::SetEnvironmentVariable('CUTIE_INSTALL_PATH_CHANGED', '1', 'User')
		[Environment]::SetEnvironmentVariable('CUTIE_INSTALL_PATH_CHANGED', $null, 'User')
		Write-Host "Added $bin to your user PATH: terminals opened from now on find qt."
	}
	# This session too, last, where a new terminal puts it (after the system
	# PATH), so the check below sees what a new terminal will.
	if (-not (@($env:Path -split ';') | Where-Object { $_.TrimEnd('\') -eq $bin })) {
		$env:Path = "$env:Path;$bin"
	}
	$found = Get-Command qt.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
	if ($found -and $found.Source -ne $target) {
		Write-Host "Note: $($found.Source) comes before it on your PATH."
	}
	Write-Host 'Next: qt init in a repo makes a board, then qt mcp setup connects your agents.'
}
