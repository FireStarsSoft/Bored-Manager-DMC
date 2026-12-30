# Puts dmc of the newest release on this computer, for Windows (x64). In PowerShell:
#
#   irm https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.ps1 | iex
#
# A word needs another form: agent for dmc-agent, whose own installer takes over, v0.3.0 for that release and not the newest one, or both:
#
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.ps1))) agent
#
# The same line again updates. It writes to %USERPROFILE%\.local\bin, and after a yes to the PATH of this account. It ends no program.
#
# DMC_RELEASES is for a mirror and for the tests: the address that stands in the place of https://github.com/.../releases.

# All of it stands in one block: a part of this file has no end, and PowerShell does nothing with it. That is also why the words are not
# given to the block behind its end, where they could be cut off.
& {
    $ErrorActionPreference = 'Stop'
    # With a limited language nothing below works, and an error is the only end that others can see.
    if ("$($ExecutionContext.SessionState.LanguageMode)" -ne 'FullLanguage') {
        $global:LASTEXITCODE = 2
        throw 'install.ps1: PowerShell runs here with a limited language, which is a rule of this computer, and this script needs all of it. README.md says how to install dmc without a script. Nothing was changed.'
    }
    Set-StrictMode -Off
    $ProgressPreference = 'SilentlyContinue' # Windows PowerShell loads a file many times slower while it draws a bar
    $PSNativeCommandUseErrorActionPreference = $false
    $words = (Get-Variable args -Scope 1).Value
    $file = $MyInvocation.MyCommand.ScriptBlock.File # empty when it came through iex or [scriptblock]
    $project = 'https://github.com/FireStarsSoft/Bored-Manager-DMC'
    $releases = if ($env:DMC_RELEASES) { $env:DMC_RELEASES } else { "$project/releases" }
    $again = 'type the same line again'

    function Say($text) { Write-Host $text }

    # Stop-Here ends with an exit code and one sentence.
    function Stop-Here($code, $text) {
        $e = New-Object Exception $text
        $e.Data['code'] = $code
        throw $e
    }

    # Get-Release loads a file of the release: into a file, or it returns the text.
    function Get-Release($name, $none, $to) {
        try {
            if ($to) {
                Invoke-WebRequest "$from/$name" -UseBasicParsing -TimeoutSec 60 -OutFile $to
                return
            }
            $answer = Invoke-WebRequest "$from/$name" -UseBasicParsing -TimeoutSec 60
        } catch {
            if ($_.Exception.HResult -in -2147024784, -2147024857) { Stop-Here 1 "the file cannot be written to $folder. Is the disk full? Nothing was installed." }
            $said = [int]$_.Exception.Response.StatusCode
            if ($said -eq 404) { Stop-Here 1 "$none Nothing was installed." }
            if ($said -eq 403 -or $said -eq 429) { Stop-Here 1 "the server refuses the download, or limits how often this network may ask (it says $said). Wait some minutes, then $again. Nothing was installed." }
            if ($said -ge 400) { Stop-Here 1 "the server has a problem of its own (it says $said). Try it later. Nothing was installed." }
            Stop-Here 1 "the download did not work ($($_.Exception.Message.TrimEnd('.'))). Check the network of this computer, then $again. Nothing was installed."
        }
        # Windows PowerShell also goes from https to http when it is sent there, and then anybody on the way could change the hashes.
        # This sees where it ended, not every step: a mirror has to go there by https all the way.
        $at = if ($answer.BaseResponse.ResponseUri) { $answer.BaseResponse.ResponseUri } else { $answer.BaseResponse.RequestMessage.RequestUri }
        if ($releases -like 'https://*' -and $at.Scheme -ne 'https') { Stop-Here 1 "the server leads to an address without https, $at. Nothing was installed." }
        $text = $answer.Content
        if ($text -is [byte[]]) { $text = [Text.Encoding]::ASCII.GetString($text) }
        return $text
    }

    function Test-Administrator {
        $me = New-Object Security.Principal.WindowsPrincipal ([Security.Principal.WindowsIdentity]::GetCurrent())
        $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    }

    function Test-Terminal { -not ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) }

    # Read-Yes asks a question to which Enter and every other word than yes is a no.
    function Read-Yes($question) {
        if (-not (Test-Terminal)) { return $false }
        try { $answer = Read-Host "$question [y/N]" } catch { return $false } # powershell -NonInteractive
        return $answer -in 'y', 'yes'
    }

    function Get-Sum($path) {
        $sha = [Security.Cryptography.SHA256]::Create()
        $in = [IO.File]::OpenRead($path)
        try { return [BitConverter]::ToString($sha.ComputeHash($in)).Replace('-', '').ToLower() } finally { $in.Dispose(); $sha.Dispose() }
    }

    # Get-Called is a program with its version, such as dmc 0.3.0, or nothing when it does not start.
    function Get-Called($path) {
        try { $text = "$(& $path version)" } catch { return }
        if ($LASTEXITCODE -eq 0 -and $text.StartsWith("$program ")) { return $text.Split(',')[0] }
    }

    # Start-Installer gives this terminal to the installer of dmc-agent, which looks at this computer and asks its own questions. PowerShell
    # would put a pipe in the place of the terminal if the program was called by its name.
    function Start-Installer($path) {
        # Start-Process loses the exit code in Windows PowerShell when the program has ended before anybody asks for its handle.
        $how = New-Object Diagnostics.ProcessStartInfo $path, 'install'
        $how.UseShellExecute = $false
        try { $p = [Diagnostics.Process]::Start($how) } catch { Stop-Here 1 "$path does not start ($($_.Exception.GetBaseException().Message.TrimEnd('.'))). Nothing was installed." }
        $p.WaitForExit()
        return $p.ExitCode
    }

    # Send-PathChange tells the programs at work that the PATH is another one: this call does so, also when there is nothing to remove.
    function Send-PathChange { [Environment]::SetEnvironmentVariable('dmc-no-such-name', $null, 'User') }

    function Test-InPath($list, $folder) {
        foreach ($one in $list.Split(';')) {
            if ([Environment]::ExpandEnvironmentVariables($one).TrimEnd('\') -eq $folder) { return $true }
        }
        return $false
    }

    # Get-UserPath is the PATH of the account in the registry, with the type that it has there. %names% in it stay names.
    function Get-UserPath {
        $key = Get-Item 'HKCU:\Environment'
        $text = $key.GetValue('Path', $null, 'DoNotExpandEnvironmentNames')
        if ($null -eq $text) { return @{ Text = ''; Type = 'ExpandString' } }
        return @{ Text = $text; Type = "$($key.GetValueKind('Path'))" }
    }

    # Add-ToPath sees to it that the word dmc finds the program.
    function Add-ToPath {
        if (-not (Test-InPath $env:Path $bin)) {
            foreach ($agreed in $false, $true) { # twice, because another program can change it while the question stands there
                $was = Get-UserPath
                if ($was.Type -notin 'String', 'ExpandString') {
                    Say "$bin is not in your PATH, so type $target. The PATH of this account has another form in the registry than usual, so it is not changed."
                    return
                }
                if (Test-InPath $was.Text $bin) { break }
                if ($agreed) {
                    $null = New-ItemProperty 'HKCU:\Environment' -Name Path -PropertyType $was.Type -Force -Value ("$($was.Text.TrimEnd(';'));$bin".TrimStart(';'))
                    Send-PathChange
                } elseif (-not (Read-Yes "$bin is not in your PATH. Add it for this account?")) {
                    Say "$bin is not in your PATH, so type $target. To add it, type the same line again in a terminal and answer with y."
                    return
                }
            }
            if ($agreed) { Say 'Added. The word dmc finds it here and in new windows.' }
            $env:Path = "$($env:Path.TrimEnd(';'));$bin"
        }
        $first = Get-Command dmc -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($first -and $first.Source -ne $target) { Say "But the word dmc starts another program, $($first.Source), which comes first in your PATH." }
    }

    # Install does it, and returns the exit code.
    function Install {
        $program = 'dmc'
        $version = ''
        foreach ($word in $words) {
            if ($word -ceq 'agent') { $program = 'dmc-agent' }
            elseif ($word -cmatch '^v?([0-9][0-9A-Za-z.-]*)$') { $version = 'v' + $Matches[1] }
            else { Stop-Here 2 'only two words can stand here: agent, and a version such as v0.3.0. Nothing was changed.' }
        }
        if ($env:OS -ne 'Windows_NT') { Stop-Here 2 "this is for Windows. For Linux and WSL, $project has a line for sh. Nothing was changed." }
        $kind = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
        if ($kind -ne 'AMD64') { Stop-Here 2 "for Windows there are files for x64 only, and this computer is $kind. Nothing was changed." }
        if (Test-Administrator) { Stop-Here 2 'type this in an ordinary window, not as administrator. Nothing was changed.' }
        if ($releases -notmatch '^(https://|http://127\.0\.0\.1[:/])') { Stop-Here 2 'DMC_RELEASES has to begin with https://. Nothing was changed.' }

        $bin = Join-Path $env:USERPROFILE '.local\bin'
        $target = if ($program -eq 'dmc') { Join-Path $bin 'dmc.exe' } else { Join-Path $env:LOCALAPPDATA 'dmc-agent\dmc-agent.exe' }
        if (Test-Path -LiteralPath $target -PathType Container) { Stop-Here 1 "$target is a folder, and the program needs that name. Nothing was changed." }

        if ($version) {
            $from = "$releases/download/$version"
            $none = "there is no release $version. $releases lists them."
        } else {
            $from = "$releases/latest/download"
            $none = "there is no release at $releases. README.md there says how to build dmc from its source."
        }
        $asset = "$program-windows-amd64.exe"
        $sums = Get-Release 'SHA256SUMS' $none
        if ($sums -cnotmatch "(?m)^([0-9a-f]{64})  $([regex]::Escape($asset))\r?$") { Stop-Here 1 "this release has no file $asset. $releases lists others. Nothing was installed." }
        $want = $Matches[1]

        $old = ''
        if (Test-Path -LiteralPath $target) {
            $starts = Get-Called $target # one that does not start is loaded again, also when it is the right file
            $old = if ($starts) { $starts } else { "a $program that does not start" }
            if ($starts -and (Get-Sum $target) -eq $want) {
                Say "$old is up to date: $target"
                if ($program -eq 'dmc-agent') { return Start-Installer $target }
                Add-ToPath
                return 0
            }
            if ($program -eq 'dmc-agent') {
                if (-not (Test-Terminal)) {
                    Say "$old is installed here. An update restarts the agent, and nobody can be asked here, so nothing was changed. Type the same line in a terminal of this computer."
                    return 10 # as dmc-agent install does then
                }
                if (-not (Read-Yes "$old is installed here. An update restarts the agent. Update it?")) {
                    Say 'Left as it was.'
                    return 1
                }
            }
        }

        # That of dmc is beside its target, so that the last step is only a new name. dmc-agent copies itself to its place.
        $folder = if ($program -eq 'dmc') { $bin } else { [IO.Path]::GetTempPath() }
        $folder = Join-Path $folder ('.dmc-install-' + [Guid]::NewGuid().ToString('N'))
        try {
            $null = New-Item $folder -ItemType Directory -Force -ErrorAction SilentlyContinue
            if (-not (Test-Path -LiteralPath $folder -PathType Container)) { # New-Item does not always tell
                Stop-Here 1 "$(Split-Path $folder) cannot be written. Nothing was installed."
            }
            $new = Join-Path $folder "$program.exe"
            Say "Loading $asset from $from"
            Get-Release $asset "this release lists $asset and does not have it." $new
            if ((Get-Sum $new) -ne $want) {
                Stop-Here 1 "the file that came is not the one in SHA256SUMS of the release, or not all of it. Perhaps a new release has just come: $again. When it stays so, do not use that file, and tell the project. Nothing was installed."
            }
            $now = Get-Called $new
            if (-not $now) { Stop-Here 1 'the new program does not start on this computer. A virus scanner may hold it back, because it is not signed. Nothing was replaced.' }
            if ($program -eq 'dmc-agent') { return Start-Installer $new }

            # Windows does not write over a program at work, and lets it have another name.
            $aside = Join-Path $bin ('dmc.before-' + [Guid]::NewGuid().ToString('N') + '.exe')
            try {
                if ($old) { Move-Item -LiteralPath $target $aside }
                Move-Item -LiteralPath $new $target
            } catch {
                $why = $_.Exception.Message.TrimEnd('.')
                if ($old -and -not (Test-Path -LiteralPath $target)) { Move-Item -LiteralPath $aside $target }
                Stop-Here 1 "$target cannot be replaced ($why). Nothing was installed."
            }
        } finally {
            if ($aside -and (Test-Path -LiteralPath $aside) -and -not (Test-Path -LiteralPath $target)) { # Ctrl-C between the two names
                Move-Item -LiteralPath $aside $target
            }
            Remove-Item -LiteralPath $folder -Recurse -Force -ErrorAction SilentlyContinue
        }
        if ($old) {
            Say "Updated: $target was $old and is $now now."
            Get-ChildItem -LiteralPath $bin -Filter 'dmc.before-*.exe' | Remove-Item -Force -ErrorAction SilentlyContinue
            if (Get-ChildItem -LiteralPath $bin -Filter 'dmc.before-*.exe') { # Windows keeps those at work
                Say 'An old one is at work, and goes on until you restart what runs with it: dmc screen, dmc run or dmc agent.'
            }
        } else {
            Say "Installed: $target ($now)."
        }
        Add-ToPath
        return 0
    }

    try { $code = Install } catch {
        $code = $_.Exception.Data['code']
        $text = $_.Exception.Message
        if (-not $code) { $code = 1 } # an error of Windows, such as a folder that cannot be written
        Write-Host "install.ps1: $text" -ForegroundColor Red
    }
    if ($file) { exit $code }
    $global:LASTEXITCODE = $code
    # The line can stand in a script of somebody. That one has to end with an error too, or to catch it.
    if ($code -and (Get-PSCallStack | Where-Object ScriptName)) { throw "install.ps1 has ended with $code" }
    # In iex this is the session of a person: an exit would close the window. This error is shown nowhere, and powershell -Command ends
    # with 1 because of it.
    if ($code) { throw (New-Object Management.Automation.PipelineStoppedException) }
}
