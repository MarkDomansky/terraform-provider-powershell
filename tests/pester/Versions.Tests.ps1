# Keeps the documented PowerShell/.NET versions honest. docs/index.md states the
# exact versions a release embeds; this asks the built provider (in the release
# workflow: the release zip itself) what it really embeds and compares.
#
# It fails when a Dependabot bump of Microsoft.PowerShell.SDK (PSHost.csproj) or
# of the .NET SDK (global.json) lands without the matching docs edit - or when a
# build machine rolled forward to a newer .NET SDK patch than global.json names.

BeforeAll {
    Import-Module (Join-Path $PSScriptRoot 'PSTerraformProvider.psm1') -Force
    Write-TFLog 'Versions suite: building provider + staging sidecar'
    Initialize-ProviderBin | Out-Null

    $script:TfDir = Join-Path $PSScriptRoot 'tf'
    $script:DocPath = Join-Path $PSScriptRoot '../../docs/index.md'
}

Describe 'Embedded PowerShell/.NET versions match docs/index.md' {

    It 'reports the versions the Requirements section states' {
        $doc = Get-Content -Raw $script:DocPath
        $pattern = '\*\*PowerShell (?<ps>[^*]+)\*\* on \*\*\.NET (?<net>[^*]+)\*\*'
        $doc | Should -Match $pattern -Because 'docs/index.md must state "**PowerShell X.Y.Z** on **.NET X.Y.Z**"'
        $documented = [regex]::Match($doc, $pattern)

        Write-TFLog 'querying embedded versions' 'STEP'
        $ws = New-TFWorkspace -ConfigPath (Join-Path $script:TfDir 'versions')
        try {
            Invoke-TF -Workspace $ws -Arguments @('apply', '-auto-approve', '-no-color') | Out-Null
            $actual = (Get-TFOutput -Workspace $ws).versions.value
        } finally {
            Remove-TFWorkspace -Workspace $ws
        }

        $fix = 'update the versions in the Requirements section of docs/index.md'
        $actual.powershell | Should -Be $documented.Groups['ps'].Value -Because $fix
        $actual.dotnet | Should -Be ".NET $($documented.Groups['net'].Value)" -Because $fix
    }
}
