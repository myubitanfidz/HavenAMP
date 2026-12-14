param(
    [string]$SourceDir = ([IO.Path]::Combine((Get-Location).Path, "build", "bin", "runtime", "bin")),
    [string]$OutputDir = ([IO.Path]::Combine((Get-Location).Path, "dist", "runtime-bundle")),
    [string]$Repo = "myubitanfidz/HavenAMP",
    [string]$Tag = "runtime-bundle",
    [switch]$Upload
)

$ErrorActionPreference = "Stop"

if ($Repo -notmatch '^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$') {
    throw "Format parameter -Repo tidak valid (harus owner/repo): $Repo"
}
if ([string]::IsNullOrWhiteSpace($Tag) -or $Tag -match '\s') {
    throw "Parameter -Tag tidak valid: $Tag"
}
if (-not (Test-Path -LiteralPath $SourceDir -PathType Container)) {
    throw "Direktori sumber runtime-bundle tidak ditemukan: $SourceDir"
}

$resolvedSource = (Resolve-Path -LiteralPath $SourceDir).Path

$requiredDirs = @("nginx", "php", "mysql", "adminer")
foreach ($dir in $requiredDirs) {
    $dirPath = [IO.Path]::Combine($resolvedSource, $dir)
    if (-not (Test-Path -LiteralPath $dirPath -PathType Container)) {
        throw "Direktori wajib '$dir' tidak ditemukan di $resolvedSource"
    }
}

$requiredFiles = @(
    [IO.Path]::Combine($resolvedSource, "nginx", "nginx.exe"),
    [IO.Path]::Combine($resolvedSource, "mysql", "bin", "mysqld.exe"),
    [IO.Path]::Combine($resolvedSource, "adminer", "adminer.php")
)
foreach ($reqFile in $requiredFiles) {
    if (-not (Test-Path -LiteralPath $reqFile -PathType Leaf)) {
        throw "Berkas biner/aset wajib tidak ditemukan: $reqFile"
    }
}

$phpRoot = [IO.Path]::Combine($resolvedSource, "php")
$phpBin = Get-ChildItem -LiteralPath $phpRoot -Recurse -File -ErrorAction SilentlyContinue |
    Where-Object {
        ($_.Name -ieq "php.exe" -or $_.Name -ieq "php-cgi.exe") -and
        ($_.FullName -notmatch '[\\/]current([\\/]|$)')
    } |
    Select-Object -First 1
if (-not $phpBin) {
    throw "Tidak ditemukan php.exe atau php-cgi.exe di dalam $phpRoot"
}

New-Item -ItemType Directory -Path $OutputDir -Force | Out-Null
$resolvedOutput = (Resolve-Path -LiteralPath $OutputDir).Path

$zipName = "havenamp-runtime-bin.zip"
$shaName = "havenamp-runtime-bin.zip.sha256"
$zipPath = [IO.Path]::Combine($resolvedOutput, $zipName)
$shaPath = [IO.Path]::Combine($resolvedOutput, $shaName)
$stageDir = [IO.Path]::Combine([IO.Path]::GetTempPath(), "havenamp-runtime-stage-" + [Guid]::NewGuid().ToString("N"))

try {
    New-Item -ItemType Directory -Path $stageDir -Force | Out-Null

    foreach ($dir in $requiredDirs) {
        $srcSub = [IO.Path]::Combine($resolvedSource, $dir)
        $dstSub = [IO.Path]::Combine($stageDir, $dir)
        # Hindari menyalin junction php\current agar ukuran arsip tidak ganda.
        & robocopy $srcSub $dstSub /E /R:1 /W:1 /XD "current" /NFL /NDL /NJH /NJS /NC /NS /NP | Out-Null
        if ($LASTEXITCODE -ge 8) {
            throw "robocopy gagal menyalin '$dir' ke staging (exit code $LASTEXITCODE)."
        }
        $global:LASTEXITCODE = 0
    }

    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem

    if (Test-Path -LiteralPath $zipPath) {
        Remove-Item -LiteralPath $zipPath -Force
    }

    $stageRoot = $stageDir.TrimEnd('\', '/') + [IO.Path]::DirectorySeparatorChar
    $archive = [System.IO.Compression.ZipFile]::Open($zipPath, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        $files = Get-ChildItem -LiteralPath $stageRoot -Recurse -File | Sort-Object FullName
        foreach ($file in $files) {
            $relPath = $file.FullName.Substring($stageRoot.Length).Replace('\', '/')
            [void][System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                $archive,
                $file.FullName,
                $relPath,
                [System.IO.Compression.CompressionLevel]::Optimal
            )
        }
    } finally {
        $archive.Dispose()
    }

    $sha256 = (Get-FileHash -LiteralPath $zipPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($shaPath, ("{0}  {1}`n" -f $sha256, $zipName), $utf8NoBom)

    $zipSizeMB = [Math]::Round((Get-Item -LiteralPath $zipPath).Length / 1MB, 2)
    Write-Host ("Runtime bundle dikemas: {0} ({1} MB)" -f $zipPath, $zipSizeMB) -ForegroundColor Green
    Write-Host ("Checksum ditulis:       {0}" -f $shaPath) -ForegroundColor Green
    Write-Host ("SHA-256 (pin release):  {0}" -f $sha256) -ForegroundColor Cyan

    if ($Upload) {
        if (-not (Get-Command "gh" -ErrorAction SilentlyContinue)) {
            throw "GitHub CLI (gh) tidak ditemukan di PATH."
        }
        $prevPref = $ErrorActionPreference
        $ErrorActionPreference = "Continue"
        try {
            & gh release view $Tag --repo $Repo | Out-Null
            $viewExit = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $prevPref
        }
        if ($viewExit -ne 0) {
            throw "Release tag '$Tag' tidak ditemukan di $Repo. Buat release '$Tag' terlebih dahulu sebelum mengunggah."
        }
        & gh release upload $Tag $zipPath $shaPath --repo $Repo --clobber
        if ($LASTEXITCODE -ne 0) {
            throw "gh release upload gagal untuk tag '$Tag' di $Repo (exit code $LASTEXITCODE)."
        }
        Write-Host ("Aset runtime-bundle berhasil diunggah ke {0} tag '{1}'." -f $Repo, $Tag) -ForegroundColor Green
    } else {
        Write-Host ("[DRY-RUN] Unggah dilewati (gunakan -Upload untuk eksekusi): gh release upload {0} `"{1}`" `"{2}`" --repo {3} --clobber" -f $Tag, $zipPath, $shaPath, $Repo) -ForegroundColor Yellow
    }
} finally {
    if (Test-Path -LiteralPath $stageDir) {
        Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
