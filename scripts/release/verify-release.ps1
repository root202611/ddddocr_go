param([switch]$Quiet)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2
# A caller may inherit PowerShell 7's PSModulePath; resolve Windows 5.1's
# built-in script functions explicitly, never workstation module search paths.
Import-Module (Join-Path $PSHOME 'Modules\Microsoft.PowerShell.Utility\Microsoft.PowerShell.Utility.psd1') -ErrorAction Stop

try {
    $root = [IO.Path]::GetFullPath($PSScriptRoot).TrimEnd('\')
    $rootItem = Get-Item -LiteralPath $root -Force
    if ($rootItem.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Package root cannot be a link.' }
    $manifestPath = Join-Path $root 'manifest.json'
    $manifestItem = Get-Item -LiteralPath $manifestPath -Force
    if (($manifestItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $manifestItem.Length -gt 8388608) { throw 'Invalid manifest file.' }
    $manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($manifest.schema_version -ne 1 -or $manifest.platform -ne 'windows/amd64' -or @($manifest.files).Count -lt 1 -or @($manifest.files).Count -gt 10000) { throw 'Unsupported release manifest.' }
    $names = @{}
    foreach ($file in $manifest.files) {
        $name = [string]$file.path
        $invalidChars = [char[]]((0..31) + @(34,42,58,60,62,63,92,124))
        if (-not $name -or $name.StartsWith('/' ) -or $name.IndexOfAny($invalidChars) -ge 0) { throw "Unsafe manifest path: $name" }
        foreach ($part in $name.Split('/')) {
            if (-not $part -or $part -eq '.' -or $part -eq '..' -or $part.TrimEnd(' ','.') -ne $part -or $part -match '^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[0-9]|LPT[0-9])(\.|$)') { throw "Unsafe manifest component: $name" }
        }
        if ($names.ContainsKey($name) -or $name -eq 'manifest.json' -or [string]$file.sha256 -notmatch '^[a-fA-F0-9]{64}$' -or [string]$file.bytes -notmatch '^(0|[1-9][0-9]*)$') { throw "Duplicate/invalid manifest entry: $name" }
        $names[$name] = $file
        $current = $root
        $parts = $name.Split('/')
        for ($i = 0; $i -lt $parts.Length; $i++) {
            $current = Join-Path $current $parts[$i]
            $item = Get-Item -LiteralPath $current -Force
            if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Package entry is a link: $name" }
            if (($i -lt ($parts.Length - 1) -and -not $item.PSIsContainer) -or ($i -eq ($parts.Length - 1) -and $item.PSIsContainer)) { throw "Not a regular package file: $name" }
        }
        if ($item.Length -ne [Int64]$file.bytes -or (Get-FileHash -LiteralPath $current -Algorithm SHA256).Hash -ne $file.sha256) { throw "Checksum/size mismatch: $name" }
    }
    foreach ($name in $names.Keys) {
        $parts = $name.Split('/')
        for ($i = 1; $i -lt $parts.Length; $i++) {
            if ($names.ContainsKey(($parts[0..($i-1)] -join '/'))) { throw "Manifest path conflict: $name" }
        }
    }
    $required = @('ocr_api.exe','onnxruntime.dll','common_old.onnx','common_old.charset.json',
        'msvcp140.dll','msvcp140_1.dll','vcruntime140.dll','vcruntime140_1.dll',
        'models/document/ch_PP-OCRv5_mobile_det.onnx','models/document/ch_PP-OCRv5_rec_mobile_infer.onnx',
        'models/document/ppocrv5_dict.txt','tools/poppler/Library/bin/pdfinfo.exe',
        'tools/poppler/Library/bin/pdftotext.exe','tools/poppler/Library/bin/pdftoppm.exe',
        'tools/poppler/Library/bin/pdfimages.exe','tools/poppler/release-distribution.json',
        'tools/poppler/wrapper-LICENSE','tools/poppler/conda-notices.json',
        'licenses/onnxruntime-1.25.0/LICENSE','licenses/onnxruntime-1.25.0/ThirdPartyNotices.txt',
        'licenses/go-1.25.0/LICENSE','licenses/go-1.25.0/PATENTS','licenses/SOURCES.json',
        'licenses/ddddocr-cc3351e0/LICENSE','licenses/rapidocr-3.4.2/LICENSE','licenses/paddleocr-3.0.0/LICENSE',
        'licenses/rapidocr-modelscope-v3.4.0/MODEL_CARD.md','start.ps1','verify-release.ps1',
        'start-document.bat','start-legacy.bat','ocr.config.example.psd1','PROVENANCE.md','OPERATIONS.md')
    foreach ($name in $required) { if (-not $names.ContainsKey($name)) { throw "Required component absent from manifest: $name" } }
    $inventory = Get-Content -LiteralPath (Join-Path $root 'tools\poppler\release-distribution.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    if (@($inventory).Count -lt 1) { throw 'Empty PDF distribution inventory.' }
    foreach ($entry in $inventory) {
        $name = 'tools/poppler/' + [string]$entry.path
        if (-not $names.ContainsKey($name)) { throw "PDF dependency omitted from manifest: $name" }
        $actual = $names[$name]
        if ($actual.bytes -ne $entry.bytes -or $actual.sha256 -ne $entry.sha256) { throw "PDF dependency does not match inventory: $name" }
    }
    if (-not $Quiet) { Write-Output "VERIFY_OK files=$($names.Count) platform=windows/amd64" }
    exit 0
} catch {
    [Console]::Error.WriteLine('[ERROR] release verification: ' + $_.Exception.Message)
    exit 1
}
