# Adds this laptop's current public IP to the Azure SQL firewall.
# Run it whenever you see "client IP not allowed".
#
# Usage:
#   .\scripts\allow-my-ip.ps1
#   .\scripts\allow-my-ip.ps1 -ServerName other-server

param(
    [string]$ServerName = "siddy-feature-flag",
    [string]$RuleName   = "my-laptop"
)

# Note: no $ErrorActionPreference = "Stop" here. In Windows PowerShell 5.1 it turns
# any stderr text from native tools like `az` into a crash, so we check
# $LASTEXITCODE after each az call instead.

# 1. Make sure the Azure CLI is installed
if (-not (Get-Command az -ErrorAction SilentlyContinue)) {
    Write-Host "Azure CLI not found. Install it with:  winget install Microsoft.AzureCLI" -ForegroundColor Red
    exit 1
}

# 2. Make sure we're logged in (opens the browser the first time)
az account show --only-show-errors 2>$null | Out-Null
if ($LASTEXITCODE -ne 0) {
    Write-Host "Logging in to Azure..."
    az login --only-show-errors | Out-Null
}

# 3. Find this laptop's current public IP
try {
    $ip = (Invoke-RestMethod -Uri "https://api.ipify.org" -TimeoutSec 10 -ErrorAction Stop).Trim()
} catch {
    Write-Host "Could not find your public IP: $($_.Exception.Message)" -ForegroundColor Red
    exit 1
}
Write-Host "Your current IP: $ip"

# 4. Find which resource group the server is in
$resourceGroup = az sql server list --query "[?name=='$ServerName'].resourceGroup | [0]" -o tsv
if (-not $resourceGroup) {
    Write-Host "SQL server '$ServerName' not found in your subscription." -ForegroundColor Red
    exit 1
}

# 5. Update the "my-laptop" rule if it exists, otherwise create it
#    (one rule that gets replaced, so old IPs don't pile up)
#    (list + filter never errors, unlike `show` on a missing rule)
$existing = az sql server firewall-rule list -g $resourceGroup -s $ServerName `
    --query "[?name=='$RuleName'].name | [0]" -o tsv
if ($existing) {
    az sql server firewall-rule update -g $resourceGroup -s $ServerName -n $RuleName `
        --start-ip-address $ip --end-ip-address $ip --only-show-errors | Out-Null
} else {
    az sql server firewall-rule create -g $resourceGroup -s $ServerName -n $RuleName `
        --start-ip-address $ip --end-ip-address $ip --only-show-errors | Out-Null
}
if ($LASTEXITCODE -ne 0) {
    Write-Host "Failed to update the firewall rule." -ForegroundColor Red
    exit 1
}

Write-Host "Done. '$ServerName' now allows $ip (rule: $RuleName)." -ForegroundColor Green
