param(
    [string]$SdkPath = '',
    [string]$FishChickenSdkPath = '',
    [ValidateSet('daily-briefing','fish-chicken','cmd/gen-store-index')]
    [string[]]$Modules = @('daily-briefing','fish-chicken','cmd/gen-store-index')
)

$ErrorActionPreference = 'Stop'
$pluginsRoot = Split-Path $PSScriptRoot -Parent
$utf8NoBom = [System.Text.UTF8Encoding]::new($false)
$sdkSource = if ($SdkPath) { (Resolve-Path -LiteralPath $SdkPath).Path } else { '' }
$fishSdkSource = if ($FishChickenSdkPath) { (Resolve-Path -LiteralPath $FishChickenSdkPath).Path } else { '' }
foreach ($moduleName in $Modules) {
    Push-Location (Join-Path $pluginsRoot $moduleName)
    $originalGoMod = $null
    $sdkRoot = ''
    try {
        if ($moduleName -in @('daily-briefing','fish-chicken')) {
            $sdkRoot = if ($moduleName -eq 'fish-chicken' -and $fishSdkSource) { $fishSdkSource } elseif ($sdkSource) { $sdkSource } else { [System.IO.Path]::GetFullPath((Join-Path (Get-Location).Path '../../LunarVow/sdk/external')) }
            $manifestPath = Join-Path $sdkRoot 'manifest.go'
            $runnerPath = Join-Path $sdkRoot 'runner_pull.go'
            $httpPath = Join-Path $sdkRoot 'runner_http.go'
            if (-not (Test-Path -LiteralPath $manifestPath) -or
                -not (Test-Path -LiteralPath $runnerPath) -or
                -not (Test-Path -LiteralPath $httpPath) -or
                [System.IO.File]::ReadAllText($manifestPath) -notmatch 'type ChatToolRequest struct' -or
                [System.IO.File]::ReadAllText($runnerPath) -notmatch 'HandleChatTool' -or
                [System.IO.File]::ReadAllText($httpPath) -notmatch '/chat-tools/') {
                throw "$moduleName requires the protocol v2.3+ SDK; pass -SdkPath (or -FishChickenSdkPath for fish-chicken). Existing vendor files were not changed."
            }
            $clientPath = Join-Path $sdkRoot 'client.go'
            if ($moduleName -eq 'daily-briefing' -and
                ([System.IO.File]::ReadAllText($manifestPath) -notmatch 'CapLLMDigest' -or
                 [System.IO.File]::ReadAllText($manifestPath) -notmatch 'type DigestRequest struct' -or
                 -not (Test-Path -LiteralPath $clientPath) -or
                 [System.IO.File]::ReadAllText($clientPath) -notmatch 'func \(c \*Client\) Digest' -or
                 [System.IO.File]::ReadAllText($httpPath) -notmatch '310 \* time.Second')) {
                throw 'daily-briefing requires the protocol v2.4 SDK including Digest and extended action deadlines; pass -SdkPath. Existing vendor files were not changed.'
            }
            $originalGoMod = [System.IO.File]::ReadAllText((Join-Path (Get-Location).Path 'go.mod'))
            $sdkRoot = $sdkRoot.Replace('\','/')
            go mod edit "-replace=github.com/Airiseina/LunarVow/sdk/external=$sdkRoot"
            if ($LASTEXITCODE -ne 0) { throw 'go mod edit failed' }
        }
        go mod tidy
        if ($LASTEXITCODE -ne 0) { throw 'go mod tidy failed' }
        go mod vendor
        if ($LASTEXITCODE -ne 0) { throw 'go mod vendor failed' }
        $moduleRoot = (Get-Location).Path
        if ($null -ne $originalGoMod) {
            [System.IO.File]::WriteAllText((Join-Path $moduleRoot 'go.mod'), $originalGoMod.Replace("`r`n", "`n"), $utf8NoBom)
            $modulesPath = Join-Path $moduleRoot 'vendor/modules.txt'
            $modulesText = [System.IO.File]::ReadAllText($modulesPath).Replace($sdkRoot, '../../LunarVow/sdk/external')
            [System.IO.File]::WriteAllText($modulesPath, $modulesText, $utf8NoBom)
        }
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
    } finally {
        if ($null -ne $originalGoMod) {
            [System.IO.File]::WriteAllText((Join-Path (Get-Location).Path 'go.mod'), $originalGoMod.Replace("`r`n", "`n"), $utf8NoBom)
        }
        Pop-Location
    }
}
