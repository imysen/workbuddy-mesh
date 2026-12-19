# Local-only development: run after pnpm --dir web install and build.
[CmdletBinding()]
param([string]$Go='go',[switch]$NoBuild,[switch]$BackendOnly)
$ErrorActionPreference='Stop'
$root=Split-Path -Parent $PSScriptRoot
$dev=Join-Path $root 'data/dev'
$exe=Join-Path $dev 'mesh-center.exe'
$env:MESH_PUBLIC_ORIGIN='http://127.0.0.1:5173'
$env:MESH_WEB_LISTEN='127.0.0.1:18780'
$env:MESH_INTERNAL_LISTEN='127.0.0.1:18781'
$env:MESH_INTERNAL_URL='https://10.77.61.1:18781'
$env:MESH_WORKER_CIDRS='10.77.61.0/24'
$env:MESH_DATA_DIR=Join-Path $dev 'center'
$env:MESH_WEB_DIR=Join-Path $root 'web/dist'
$env:MESH_SSH_DIR=Join-Path $dev 'ssh-keys'
$env:MESH_RELEASE_URL=''
$env:MESH_RELEASE_MANIFEST=Join-Path $dev 'release.json'
New-Item -ItemType Directory -Force $dev,$env:MESH_SSH_DIR | Out-Null
if (!$NoBuild) {
 Push-Location $root
 try {
  & $Go build -o $exe ./cmd/center
  if ($LASTEXITCODE) { throw 'Go build failed' }
 } finally { Pop-Location }
}
if (!(Test-Path (Join-Path $env:MESH_DATA_DIR 'mesh.db'))) {
 & $exe admin init
 if ($LASTEXITCODE) { throw 'Administrator initialization failed' }
}
$center=Start-Process -WindowStyle Hidden -FilePath $exe -WorkingDirectory $root -PassThru -RedirectStandardError (Join-Path $dev 'center.log')
Write-Host "Center PID $($center.Id)"
if (!$BackendOnly) {
 $web=Start-Process -WindowStyle Hidden -FilePath (Get-Command pnpm.cmd).Source -ArgumentList 'dev' -WorkingDirectory (Join-Path $root 'web') -PassThru -RedirectStandardOutput (Join-Path $dev 'vite.log') -RedirectStandardError (Join-Path $dev 'vite-error.log')
 Write-Host "Vite PID $($web.Id) http://127.0.0.1:5173/"
}
