terraform {
  required_providers {
    powershell = { source = "markdomansky/powershell" }
  }
}

# Reports the PowerShell and .NET versions the provider's pshost actually embeds,
# for Versions.Tests.ps1 to compare with the versions docs/index.md states.

data "powershell_script" "versions" {
  script = <<-PS
    [PSCustomObject]@{
      powershell = $PSVersionTable.PSVersion.ToString()
      dotnet     = [System.Runtime.InteropServices.RuntimeInformation]::FrameworkDescription
    }
  PS
}

output "versions" { value = jsondecode(data.powershell_script.versions.output_data) }
