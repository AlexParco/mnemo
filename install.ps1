# Install mnemo on Windows.
#
#   irm https://raw.githubusercontent.com/AlexParco/mnemo/main/install.ps1 | iex
#
# It downloads one release archive, verifies it against the checksums published
# beside it, and puts the binary in a directory this user owns. It asks for no
# elevation and it touches nothing else.
#
# Environment:
#   MNEMO_VERSION       the version to install, with or without its v; default
#                       is the latest release
#   MNEMO_INSTALL_DIR   where to put mnemo.exe; default %USERPROFILE%\.local\bin
#   MNEMO_BASE_URL      where the release archives hang, for trying the script
#                       against a release served locally (install.sh has a test
#                       that does this; this script has none yet)
#   MNEMO_LATEST_URL    what answers with the latest release
#
# Everything runs inside one script block: `irm | iex` runs a script in the
# user's own session, and the preferences below would otherwise stay set there
# after the install.
& {
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$repo = 'AlexParco/mnemo'
$baseUrl = if ($env:MNEMO_BASE_URL) { $env:MNEMO_BASE_URL } else { "https://github.com/$repo/releases/download" }
$latestUrl = if ($env:MNEMO_LATEST_URL) { $env:MNEMO_LATEST_URL } else { "https://api.github.com/repos/$repo/releases/latest" }
$installDir = if ($env:MNEMO_INSTALL_DIR) { $env:MNEMO_INSTALL_DIR } else { Join-Path $env:USERPROFILE '.local\bin' }

function Stop-Install($message) {
	Write-Error "install: $message"
	exit 1
}

# --- what this machine is ---------------------------------------------------
# The names are Go's, because the archives are named after Go's.
$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
	'AMD64' { 'amd64' }
	'ARM64' { 'arm64' }
	default { Stop-Install "mnemo has no build for $env:PROCESSOR_ARCHITECTURE. The releases are at https://github.com/$repo/releases" }
}

# --- which version ----------------------------------------------------------
$version = $env:MNEMO_VERSION
if (-not $version) {
	try {
		$latest = Invoke-RestMethod -Uri $latestUrl -Headers @{ 'User-Agent' = 'mnemo-install' }
	} catch {
		Stop-Install "asking $latestUrl which version is the newest failed. Name one with MNEMO_VERSION."
	}
	$version = $latest.tag_name
	if (-not $version) {
		Stop-Install "$latestUrl did not answer with a release, so mnemo cannot tell which version is the newest. Name one with MNEMO_VERSION."
	}
}
# The tag carries its v and the file names do not, so both are kept.
$tag = 'v' + $version.TrimStart('v')
$version = $version.TrimStart('v')

# --- download and verify ----------------------------------------------------
$archive = "mnemo_${version}_windows_${arch}.zip"
$work = Join-Path ([System.IO.Path]::GetTempPath()) ("mnemo-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $work | Out-Null
try {
	Write-Host "Downloading mnemo $version for windows/$arch"
	try {
		Invoke-WebRequest -Uri "$baseUrl/$tag/$archive" -OutFile (Join-Path $work $archive) -UseBasicParsing
	} catch {
		Stop-Install "downloading $archive failed. Check that $tag is a release that has a build for windows/$arch."
	}
	try {
		Invoke-WebRequest -Uri "$baseUrl/$tag/checksums.txt" -OutFile (Join-Path $work 'checksums.txt') -UseBasicParsing
	} catch {
		Stop-Install "downloading the checksums for $tag failed, so the download cannot be verified and nothing was installed."
	}

	$want = $null
	foreach ($line in Get-Content (Join-Path $work 'checksums.txt')) {
		$fields = $line -split '\s+' | Where-Object { $_ -ne '' }
		if ($fields.Count -ge 2 -and $fields[-1].TrimStart('*') -eq $archive) {
			$want = $fields[0]
			break
		}
	}
	if (-not $want) {
		Stop-Install "checksums.txt for $tag does not list $archive, so the download cannot be verified and nothing was installed."
	}
	$got = (Get-FileHash -Algorithm SHA256 -Path (Join-Path $work $archive)).Hash
	if ($got -ne $want.ToUpperInvariant()) {
		Stop-Install @"
$archive does not match its published checksum, so nothing was installed.
  published $want
  this file $got
Either the download is damaged or it is not the file that was published. Try again, and if it keeps
failing, say so at https://github.com/$repo/issues rather than installing it.
"@
	}

	# --- install ------------------------------------------------------------
	Expand-Archive -Path (Join-Path $work $archive) -DestinationPath (Join-Path $work 'out') -Force
	$binary = Join-Path $work 'out\mnemo.exe'
	if (-not (Test-Path $binary)) {
		Stop-Install "$archive holds no mnemo.exe, so it is not a mnemo release archive and nothing was installed."
	}
	if (-not (Test-Path $installDir)) {
		New-Item -ItemType Directory -Path $installDir | Out-Null
	}
	$installPath = Join-Path $installDir 'mnemo.exe'
	# A running mnemo.exe cannot be overwritten, so the old one is moved aside
	# first - which is what `mnemo update` does on Windows too.
	if (Test-Path $installPath) {
		Move-Item -Path $installPath -Destination "$installPath.old" -Force
	}
	Move-Item -Path $binary -Destination $installPath -Force
	Remove-Item -Path "$installPath.old" -Force -ErrorAction SilentlyContinue

	Write-Host "Installed mnemo $version to $installPath"
} finally {
	Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}

# --- is it reachable --------------------------------------------------------
$onPath = @($env:PATH -split ';' | Where-Object { $_.TrimEnd('\') -eq $installDir.TrimEnd('\') }).Count -gt 0
if (-not $onPath) {
	# Only the user's own Path, read back and written whole. Not setx: it cuts
	# the value at 1024 characters, and $env:PATH is the system's and the user's
	# joined, so writing that back as the user's would mangle both.
	$quoted = $installDir.Replace("'", "''")
	Write-Host ""
	Write-Host "$installDir is not on your PATH. Run this once, then open a new terminal:"
	Write-Host ""
	Write-Host "  [Environment]::SetEnvironmentVariable('Path', '$quoted;' + [Environment]::GetEnvironmentVariable('Path', 'User'), 'User')"
} else {
	$found = Get-Command mnemo -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
	if ($found -and $found.Path -ne $installPath) {
		Write-Host ""
		Write-Host "Another mnemo comes first on your PATH, so typing mnemo runs $($found.Path), not this one."
		Write-Host "Remove it, or move $installDir ahead of it."
	}
}

Write-Host ""
Write-Host "Next: mnemo mcp add"
}
