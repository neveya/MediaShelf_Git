param([string]$Output = "MediaShelf.exe", [string]$Icon = "")
$ErrorActionPreference = "Stop"
go build -trimpath -ldflags '-s -w -H windowsgui' -o $Output .
if ($LASTEXITCODE -ne 0) { throw "Go build failed" }
if ($Icon) { python icon_resource.py $Output $Icon } else { python icon_resource.py $Output }
if ($LASTEXITCODE -ne 0) { throw "Icon resource update failed" }
