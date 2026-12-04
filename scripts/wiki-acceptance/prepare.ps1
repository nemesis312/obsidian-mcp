# Prepare a fresh acceptance workspace for ONE client run (Windows).
#
# Usage: pwsh scripts/wiki-acceptance/prepare.ps1 [-WorkDir <dir>]
#
# Same as prepare.sh: copies the fixture to <WorkDir>\vault, records the SHA-256
# of every file under raw\ in raw.sha256 and of every file in baseline.sha256
# (lower-case hash, two spaces, vault-relative path with "/"), and prints the
# server settings to use. A WorkDir that already holds files is refused.
param([string]$WorkDir = "")
$ErrorActionPreference = "Stop"

$repo = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$fixture = Join-Path $repo "testdata\wiki-acceptance\vault"
if (-not (Test-Path $fixture)) { throw "prepare: fixture not found at $fixture" }

if ($WorkDir -eq "") {
  $WorkDir = Join-Path ([IO.Path]::GetTempPath()) ("wiki-acceptance." + [IO.Path]::GetRandomFileName())
}
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
if (Get-ChildItem -Force $WorkDir | Select-Object -First 1) { throw "prepare: $WorkDir is not empty" }
$work = (Resolve-Path $WorkDir).Path
$vault = Join-Path $work "vault"
Copy-Item -Recurse -Path $fixture -Destination $vault

function Write-Hashes([string]$Sub, [string]$Out) {
  $base = (Resolve-Path $vault).Path.TrimEnd('\')
  $start = if ($Sub -eq ".") { $base } else { Join-Path $base $Sub }
  # Same rules as the checker: only regular files are hashed (a symlink or
  # other reparse point is skipped and named), and a file over 64 MiB is refused.
  $all = Get-ChildItem -Recurse -File -Force $start
  foreach ($f in $all) {
    if ($f.Attributes -band [IO.FileAttributes]::ReparsePoint) {
      $r = $f.FullName.Substring($base.Length + 1).Replace('\', '/')
      [Console]::Error.WriteLine(("prepare: skipping {0}: not a regular file" -f ('"' + $r + '"')))
    } elseif ($f.Length -gt 64MB) {
      throw ("prepare: {0} is over 64 MiB" -f $f.Name)
    }
  }
  $items = $all | Where-Object { -not ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } | ForEach-Object {
    $rel = $_.FullName.Substring($base.Length + 1).Replace('\', '/')
    $h = (Get-FileHash -Algorithm SHA256 $_.FullName).Hash.ToLowerInvariant()
    [pscustomobject]@{ Rel = $rel; Line = "$h  $rel" }
  }
  $sorted = $items | Sort-Object -Property Rel -CaseSensitive
  [IO.File]::WriteAllText($Out, ((($sorted | ForEach-Object { $_.Line }) -join "`n") + "`n"))
  return @($sorted).Count
}
$n = Write-Hashes "raw" (Join-Path $work "raw.sha256")
[void](Write-Hashes "." (Join-Path $work "baseline.sha256"))

$vaultSlash = $vault.Replace('\', '/')
Write-Output "workdir:      $work"
Write-Output "vault:        $vault"
Write-Output "raw hashes:   $work\raw.sha256 ($n files)"
Write-Output "baseline:     $work\baseline.sha256"
Write-Output ""
Write-Output "Server settings for the client:"
Write-Output "  --vault $vaultSlash --readonly-folders=raw"
Write-Output ""
Write-Output "Checker, after the three prompts:"
Write-Output "  go run ./scripts/wiki-acceptance/check -vault $vault -raw-hashes $work\raw.sha256 ``"
Write-Output "    -baseline $work\baseline.sha256 -project demo -ingested alpha-notes.md,beta-notes.md ``"
Write-Output "    -answer $work\answer.txt -transcript $work\transcript.txt"
