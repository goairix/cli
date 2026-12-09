param([Parameter(Mandatory)][string]$Project)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
function Git-Ok {
    & git @args
    if ($LASTEXITCODE -ne 0) { throw "git $args failed ($LASTEXITCODE)" }
}

$work = Join-Path ([IO.Path]::GetTempPath()) ("hook checks " + [guid]::NewGuid())
$seed = Join-Path $work 'source'
$repo = Join-Path $work 'checkout with spaces'
try {
    Git-Ok init --quiet $seed
    Copy-Item -Recurse "$Project/scripts" $seed
    Copy-Item "$Project/.gitattributes", "$Project/.golangci.yml" $seed
    Set-Content "$seed/go.mod" "module example.com/hooks`n`ngo 1.26.11" -Encoding ascii
    Git-Ok -C $seed add .
    Git-Ok -C $seed -c user.name=CI -c user.email=ci@example.org commit -qm 'test: prepare hook fixture'
    Git-Ok -c core.autocrlf=true clone --quiet $seed $repo
    Git-Ok -C $repo config user.name CI
    Git-Ok -C $repo config user.email ci@example.org

    # Install from outside the checkout, as from a PowerShell or CMD prompt.
    & "$repo/scripts/install-hooks.cmd"
    if ($LASTEXITCODE -ne 0) { throw 'Hook installation failed' }
    if ((Git-Ok -C $repo config --local core.hooksPath) -ne 'scripts/hooks') { throw 'Wrong hooks path' }

    & git -C $repo commit --allow-empty -qm 'invalid'
    if ($LASTEXITCODE -eq 0) { throw 'Invalid commit message was accepted' }

    $name = 'hello world.go'
    $path = Join-Path $repo $name
    [IO.File]::WriteAllText($path, "package hooks`nconst Answer=42`n")
    Git-Ok -C $repo add -- $name
    $working = "package hooks`n`nconst Answer = 43`n"
    [IO.File]::WriteAllText($path, $working)
    Git-Ok -C $repo commit -qm 'test: verify staged formatting'
    if ((Git-Ok -C $repo show "HEAD:$name") -notcontains 'const Answer = 42') { throw 'Staged file was not formatted' }
    if ([IO.File]::ReadAllText($path) -cne $working) { throw 'Unstaged edit was overwritten' }

    [IO.File]::WriteAllText($path, "package hooks`nconst Answer = undefinedName`n")
    Git-Ok -C $repo add -- $name
    & git -C $repo commit -qm 'test: reject invalid Go source'
    if ($LASTEXITCODE -eq 0) { throw 'Go check failure did not block the commit' }
    Write-Output "Windows Git hooks passed for $Project"
} finally {
    if (Test-Path -LiteralPath $work) { Remove-Item -LiteralPath $work -Recurse -Force }
}
exit 0
