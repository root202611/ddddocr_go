param(
    [ValidateSet('Document','Legacy')][string]$Mode = 'Document',
    [switch]$CheckOnly
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2
Import-Module (Join-Path $PSHOME 'Modules\Microsoft.PowerShell.Utility\Microsoft.PowerShell.Utility.psd1') -ErrorAction Stop

try {
    $root = [IO.Path]::GetFullPath($PSScriptRoot)
    & (Join-Path $root 'verify-release.ps1') -Quiet
    if ($LASTEXITCODE -ne 0) { throw 'Release preflight failed; server was not started.' }
    if (-not [Environment]::Is64BitOperatingSystem) { throw 'Windows x64 is required.' }
    if ($Mode -eq 'Document' -and $root -match '[^\x20-\x7e]') {
        # This fixed Poppler build uses an ANSI module path for its data lookup.
        # Launch its tools through an existing ASCII 8.3 alias, never patch DLLs
        # or suppress their I/O errors. Volumes without such aliases fail early.
        $fso = $null
        $folder = $null
        try {
            $fso = New-Object -ComObject Scripting.FileSystemObject
            $folder = $fso.GetFolder($root)
            $alias = [string]$folder.ShortPath
        } finally {
            if ($null -ne $folder) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($folder) }
            if ($null -ne $fso) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($fso) }
        }
        if (-not $alias -or $alias -match '[^\x20-\x7e]') { throw 'Poppler requires ASCII resource paths. No usable 8.3 alias; install the whole package in an ASCII directory such as D:\OCR.' }
        if ((Get-FileHash -LiteralPath (Join-Path $root 'manifest.json')).Hash -ne (Get-FileHash -LiteralPath (Join-Path $alias 'manifest.json')).Hash) { throw 'ASCII alias does not identify the verified package.' }
        $root = $alias
    }
    $values = @{
        OCR_ADDR = '127.0.0.1:8000'
        OCR_MAX_FILE_BYTES = 33554432
        OCR_MAX_REQUEST_BYTES = 50331648
        OCR_MAX_IMAGE_PIXELS = 25000000
        OCR_MAX_PAGES = 20
        OCR_DOCUMENT_CONCURRENCY = 1
        OCR_DOCUMENT_TIMEOUT_SECONDS = 240
        OCR_PDF_DPI = 200
        OCR_PDF_MODE = 'auto'
        OCR_MAX_TEMP_BYTES = 268435456
    }
    $limits = @{
        OCR_MAX_FILE_BYTES = @(1,33554432)
        OCR_MAX_REQUEST_BYTES = @(1,50331648)
        OCR_MAX_IMAGE_PIXELS = @(1,25000000)
        OCR_MAX_PAGES = @(1,20)
        OCR_DOCUMENT_CONCURRENCY = @(1,4)
        OCR_DOCUMENT_TIMEOUT_SECONDS = @(1,240)
        OCR_PDF_DPI = @(100,300)
        OCR_MAX_TEMP_BYTES = @(1,268435456)
    }
    $config = Join-Path $root 'ocr.config.psd1'
    if (Test-Path -LiteralPath $config) {
        $item = Get-Item -LiteralPath $config -Force
        if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $item.Length -gt 65536) { throw 'Invalid local configuration file.' }
        $overrides = Import-PowerShellDataFile -LiteralPath $config
        foreach ($key in $overrides.Keys) {
            if (-not $values.ContainsKey($key)) { throw "Unsupported configuration key: $key" }
            $values[$key] = $overrides[$key]
        }
    }
    foreach ($key in $limits.Keys) {
        $value = [string]$values[$key]
        if ($value -notmatch '^[0-9]+$' -or [decimal]$value -lt $limits[$key][0] -or [decimal]$value -gt $limits[$key][1]) { throw "Invalid setting: $key" }
    }
    if ([Int64]$values.OCR_MAX_FILE_BYTES -gt [Int64]$values.OCR_MAX_REQUEST_BYTES) { throw 'Request limit must cover file limit.' }
    if ($values.OCR_PDF_MODE -cne 'auto' -and $values.OCR_PDF_MODE -cne 'force') { throw 'Invalid OCR_PDF_MODE.' }
    if ([string]$values.OCR_ADDR -notmatch '^(\[[a-fA-F0-9:]+\]|[a-zA-Z0-9_.-]*):([0-9]{1,5})$' -or [int]$Matches[2] -lt 1 -or [int]$Matches[2] -gt 65535) { throw 'Invalid OCR_ADDR.' }
    # Launchers intentionally ignore workstation model/env overrides. Only the
    # whitelisted literal configuration above may alter service limits/address.
    Get-ChildItem Env: | Where-Object { $_.Name -like 'OCR_*' -or $_.Name -eq 'ORT_LIB_PATH' -or $_.Name -eq 'ONNXRUNTIME_SHARED_LIBRARY_PATH' } | ForEach-Object { Remove-Item -LiteralPath ('Env:' + $_.Name) }
    foreach ($key in $values.Keys) { Set-Item -LiteralPath ('Env:' + $key) -Value ([string]$values[$key]) }
    $env:OCR_MODEL_PATH = Join-Path $root 'common_old.onnx'
    $env:OCR_CHARSET_PATH = Join-Path $root 'common_old.charset.json'
    $env:ORT_LIB_PATH = Join-Path $root 'onnxruntime.dll'
    $env:OCR_DET_MODEL_PATH = Join-Path $root 'models\document\ch_PP-OCRv5_mobile_det.onnx'
    $env:OCR_REC_MODEL_PATH = Join-Path $root 'models\document\ch_PP-OCRv5_rec_mobile_infer.onnx'
    $env:OCR_KEYS_PATH = Join-Path $root 'models\document\ppocrv5_dict.txt'
    $env:OCR_PDF_BACKEND_PATH = Join-Path $root 'tools\poppler'
    $env:OCR_DOCUMENT_ENABLED = if ($Mode -eq 'Document') { 'true' } else { 'false' }
    $env:GIN_MODE = 'release'
    $env:PATH = (Join-Path $root 'tools\poppler\Library\bin') + ';' + (Join-Path $env:SystemRoot 'System32') + ';' + $env:SystemRoot
    # Keep private PDF input/output paths ASCII even for a non-ASCII user profile.
    $runtime = Join-Path $root 'runtime'
    $scratch = Join-Path $runtime 'tmp'
    foreach ($directory in @($runtime,$scratch)) {
        if (Test-Path -LiteralPath $directory) {
            $item = Get-Item -LiteralPath $directory -Force
            if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Runtime directory must be a normal writable directory, not a link.' }
        } elseif (-not $CheckOnly) { [void][IO.Directory]::CreateDirectory($directory) }
    }
    $env:TMP = $scratch
    $env:TEMP = $scratch
    $resourceASCII = $root -notmatch '[^\x20-\x7e]'
    if ($CheckOnly) {
        Write-Output "PREFLIGHT_OK mode=$Mode address=$($values.OCR_ADDR) resource_paths_ascii=$resourceASCII (checksums/config only; runtime not loaded)"
        exit 0
    }
    Set-Location -LiteralPath $root
    Write-Output "Starting mode=$Mode address=$($values.OCR_ADDR); Ctrl+C stops the foreground server."
    # Go's ordinary log output uses stderr; it is not a PowerShell terminating error.
    $ErrorActionPreference = 'Continue'
    & (Join-Path $root 'ocr_api.exe')
    $code = $LASTEXITCODE
    if ($code -ne 0) { [Console]::Error.WriteLine('[ERROR] Server exited. Inspect the preceding DLL/model/port diagnostic.') }
    exit $code
} catch {
    [Console]::Error.WriteLine('[ERROR] startup: ' + $_.Exception.Message)
    exit 1
}
