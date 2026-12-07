$ErrorActionPreference = 'Stop'
$pluginsRoot = Split-Path $PSScriptRoot -Parent
foreach ($moduleName in @('briefing','hot-briefing','cloud-briefing','cmd/gen-store-index')) {
    Push-Location (Join-Path $pluginsRoot $moduleName)
    try {
        go mod tidy
        if ($LASTEXITCODE -ne 0) { throw 'go mod tidy failed' }
        go mod vendor
        if ($LASTEXITCODE -ne 0) { throw 'go mod vendor failed' }
        $moduleRoot = (Get-Location).Path
        Get-ChildItem -LiteralPath (Join-Path $moduleRoot 'vendor') -File -Recurse |
            Sort-Object FullName | ForEach-Object {
                $relative = $_.FullName.Substring($moduleRoot.Length + 1).Replace('\','/')
                '{0}  {1}' -f (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant(), $relative
            } | Set-Content -LiteralPath 'vendor.sha256' -Encoding utf8NoBOM
    } finally { Pop-Location }
}
