# PowerShell tab completion for goairix.
# Load in the current session or add to $PROFILE:
#   goairix completion powershell | Out-String | Invoke-Expression
Register-ArgumentCompleter -Native -CommandName 'goairix' -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)

    $tokens = @()
    foreach ($element in $commandAst.CommandElements | Select-Object -Skip 1) {
        if ($element.Extent.EndOffset -le $cursorPosition) {
            if ($element.Extent.EndOffset -eq $cursorPosition -and $wordToComplete -ne '') {
                continue
            }
            $tokens += $element.ToString()
        }
    }

    $args = @('__complete') + $tokens + @($wordToComplete)
    $reply = & goairix @args 2>$null
    if (-not $reply) {
        return
    }

    $lines = @($reply | Where-Object { $_ -ne '' })
    if ($lines.Count -eq 1 -and ($lines[0] -eq ':directories' -or $lines[0] -eq ':files')) {
        $prefix = ''
        $target = $wordToComplete
        if ($wordToComplete -match '^(-[^=]+=)(.*)$') {
            $prefix = $Matches[1]
            $target = $Matches[2]
        }
        $items = if ($lines[0] -eq ':directories') {
            Get-ChildItem -Path "$target*" -Directory -ErrorAction SilentlyContinue
        } else {
            Get-ChildItem -Path "$target*" -ErrorAction SilentlyContinue
        }
        foreach ($item in $items) {
            $rel = Resolve-Path -Relative -LiteralPath $item.FullName 2>$null
            if (-not $rel) { $rel = $item.Name }
            $val = "$prefix$rel"
            [System.Management.Automation.CompletionResult]::new($val, $item.Name, 'ParameterValue', $item.FullName)
        }
        return
    }

    foreach ($candidate in $lines) {
        [System.Management.Automation.CompletionResult]::new($candidate, $candidate, 'ParameterValue', $candidate)
    }
}
