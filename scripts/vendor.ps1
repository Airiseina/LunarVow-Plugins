$ErrorActionPreference = 'Stop'
$pluginsRoot = Split-Path $PSScriptRoot -Parent
$utf8NoBom = [System.Text.UTF8Encoding]::new($false)
foreach ($moduleName in @('daily-briefing','cmd/gen-store-index')) {
    Push-Location (Join-Path $pluginsRoot $moduleName)
    try {
        go mod tidy
        if ($LASTEXITCODE -ne 0) { throw 'go mod tidy failed' }
        go mod vendor
        if ($LASTEXITCODE -ne 0) { throw 'go mod vendor failed' }
        $moduleRoot = (Get-Location).Path
        $files = Get-ChildItem -LiteralPath (Join-Path $moduleRoot 'vendor') -File -Recurse | Sort-Object FullName
        $lines = foreach ($file in $files) {
            $raw = [System.IO.File]::ReadAllBytes($file.FullName)
            if (($raw -contains 13) -and -not ($raw -contains 0)) {
                $text = $utf8NoBom.GetString($raw).Replace("`r`n", "`n")
                [System.IO.File]::WriteAllText($file.FullName, $text, $utf8NoBom)
            }
            $relative = $file.FullName.Substring($moduleRoot.Length + 1).Replace('\','/')
            '{0}  {1}' -f (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant(), $relative
        }
        [System.IO.File]::WriteAllText((Join-Path $moduleRoot 'vendor.sha256'), (($lines -join "`n") + "`n"), $utf8NoBom)
    } finally { Pop-Location }
}
