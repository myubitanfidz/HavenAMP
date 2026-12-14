param(
    [switch]$SkipTests,
    [switch]$InitPortableLayout,
    [switch]$PackageRelease,
    [switch]$IncludeBinaries,
    [switch]$BuildInstaller,
    [string]$Version = "1.5.0"
)

$ErrorActionPreference = "Stop"
$cleanVersion = $Version -replace '^[vV]+', ''
$verTag = "v" + $cleanVersion

if (-not (Test-Path "go.mod") -or -not (Test-Path "wails.json")) {
    throw "Jalankan build.ps1 dari folder root proyek HavenAMP (tempat go.mod dan wails.json berada)."
}

foreach ($tool in @("go", "wails", "npm")) {
    if (-not (Get-Command $tool -ErrorAction SilentlyContinue)) {
        throw "Perintah '$tool' tidak ditemukan di PATH. Pastikan Go, Wails CLI, dan Node.js terpasang."
    }
}

$running = Get-Process -Name "HavenAMP" -ErrorAction SilentlyContinue
if ($running) {
    throw "HavenAMP.exe masih aktif di latar belakang. Tutup dulu lewat Keluar Aplikasi atau System Tray agar file executable dapat diperbarui."
}

if (-not $SkipTests) {
    Write-Host "[1/4] Menjalankan seluruh pengujian Go (go test ./...)..." -ForegroundColor Cyan
    go test ./...
    if ($LASTEXITCODE -ne 0) {
        throw "Pengujian go test gagal. Proses build dibatalkan."
    }
} else {
    Write-Host "[1/4] Melewati pengujian (-SkipTests aktif)." -ForegroundColor Yellow
}

Write-Host "[2/4] Membangun aplikasi utama HavenAMP.exe (tanpa menghapus build\bin\runtime)..." -ForegroundColor Cyan
wails build -trimpath -ldflags "-s -w -X havenamp/internal/config.AppVersion=$cleanVersion"
if ($LASTEXITCODE -ne 0) {
    throw "wails build gagal."
}

$outputDir = Join-Path (Get-Location).Path "build\bin"
if (-not (Test-Path $outputDir)) {
    New-Item -ItemType Directory -Path $outputDir -Force | Out-Null
}

Write-Host "[3/4] Membangun helper UAC havenamp-hosts.exe (tanpa jendela konsol)..." -ForegroundColor Cyan
$hostsExe = Join-Path $outputDir "havenamp-hosts.exe"
go build -trimpath -ldflags "-s -w -H=windowsgui" -o $hostsExe ./cmd/havenamp-hosts
if ($LASTEXITCODE -ne 0) {
    throw "Kompilasi cmd/havenamp-hosts gagal."
}

$mainExe = Join-Path $outputDir "HavenAMP.exe"
if (-not (Test-Path $mainExe)) {
    throw "Output utama build\bin\HavenAMP.exe tidak ditemukan setelah wails build."
}

$portableSubDirs = @(
    "runtime\bin\nginx",
    "runtime\bin\php",
    "runtime\bin\mysql",
    "runtime\bin\adminer",
    "runtime\config",
    "runtime\data\mysql",
    "runtime\etc\nginx\sites-enabled",
    "runtime\etc\ssl",
    "runtime\logs",
    "runtime\tmp"
)

if ($InitPortableLayout) {
    Write-Host "[4/4] Menyiapkan kerangka folder portabel build\bin\runtime..." -ForegroundColor Cyan
    foreach ($sub in $portableSubDirs) {
        New-Item -ItemType Directory -Path (Join-Path $outputDir $sub) -Force | Out-Null
    }
} else {
    Write-Host "[4/4] Memverifikasi hasil build..." -ForegroundColor Cyan
}

$mainSizeMB = [Math]::Round((Get-Item $mainExe).Length / 1MB, 2)
$hostsSizeMB = [Math]::Round((Get-Item $hostsExe).Length / 1MB, 2)

Write-Host "`nBuild produksi HavenAMP $verTag selesai (folder build\bin\runtime tetap terjaga):" -ForegroundColor Green
Write-Host ("  - {0} ({1} MB)" -f $mainExe, $mainSizeMB)
Write-Host ("  - {0} ({1} MB)" -f $hostsExe, $hostsSizeMB)

function New-PosixZipFromDirectory {
    param(
        [Parameter(Mandatory = $true)]
        [string]$SourceDir,
        [Parameter(Mandatory = $true)]
        [string]$DestinationZip
    )

    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem

    $resolvedRoot = (Resolve-Path -Path $SourceDir).Path.TrimEnd('\', '/') + [System.IO.Path]::DirectorySeparatorChar
    if (Test-Path -Path $DestinationZip) {
        Remove-Item -Path $DestinationZip -Force
    }

    $archive = [System.IO.Compression.ZipFile]::Open($DestinationZip, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        $emptyDirs = Get-ChildItem -Path $resolvedRoot -Recurse -Directory |
            Where-Object { (Get-ChildItem -Path $_.FullName -Force | Measure-Object).Count -eq 0 } |
            Sort-Object FullName
        foreach ($dir in $emptyDirs) {
            $relDir = $dir.FullName.Substring($resolvedRoot.Length).Replace('\', '/').TrimEnd('/') + '/'
            [void]$archive.CreateEntry($relDir)
        }

        $files = Get-ChildItem -Path $resolvedRoot -Recurse -File | Sort-Object FullName
        foreach ($file in $files) {
            $relFile = $file.FullName.Substring($resolvedRoot.Length).Replace('\', '/')
            [void][System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                $archive,
                $file.FullName,
                $relFile,
                [System.IO.Compression.CompressionLevel]::Optimal
            )
        }
    } finally {
        $archive.Dispose()
    }
}

if ($PackageRelease) {
    $variant = if ($IncludeBinaries) { "full" } else { "core" }
    $distDir = Join-Path (Get-Location).Path "dist"
    $stageDir = Join-Path (Get-Location).Path ("runtime\tmp\release-stage-" + [Guid]::NewGuid().ToString("N"))
    $zipPath = Join-Path $distDir ("HavenAMP-{0}-{1}-windows-amd64.zip" -f $verTag, $variant)

    New-Item -ItemType Directory -Path $distDir, $stageDir -Force | Out-Null

    try {
        Write-Host "`nMengemas rilis HavenAMP $verTag ($variant) ke $zipPath..." -ForegroundColor Cyan
        Copy-Item -Path $mainExe, $hostsExe -Destination $stageDir -Force

        foreach ($sub in $portableSubDirs) {
            New-Item -ItemType Directory -Path (Join-Path $stageDir $sub) -Force | Out-Null
        }

        if ($IncludeBinaries) {
            $srcRuntimeBin = Join-Path $outputDir "runtime\bin"
            if (-not (Test-Path $srcRuntimeBin)) {
                throw "Flag -IncludeBinaries membutuhkan folder $srcRuntimeBin yang sudah terisi."
            }
            # Salin binary server tanpa junction php\current agar tidak menggandakan isi ZIP.
            & robocopy $srcRuntimeBin (Join-Path $stageDir "runtime\bin") /E /R:1 /W:1 /XD "current" /NFL /NDL /NJH /NJS /NC /NS /NP | Out-Null
            if ($LASTEXITCODE -ge 8) {
                throw "robocopy gagal menyalin runtime\bin untuk paket rilis (kode $LASTEXITCODE)."
            }
        }

        $adminerCandidates = @(
            (Join-Path $outputDir "runtime\bin\adminer\adminer.php"),
            (Join-Path (Get-Location).Path "runtime\bin\adminer\adminer.php")
        )
        $adminerSource = $adminerCandidates | Where-Object { Test-Path $_ -PathType Leaf } | Select-Object -First 1
        $adminerStageTarget = Join-Path $stageDir "runtime\bin\adminer\adminer.php"
        if ($adminerSource) {
            if (-not (Test-Path $adminerStageTarget -PathType Leaf)) {
                Copy-Item -Path $adminerSource -Destination $adminerStageTarget -Force
            }
            Write-Host ("  + adminer.php disertakan dari {0}" -f $adminerSource) -ForegroundColor DarkCyan
        } else {
            Write-Warning "adminer.php tidak ditemukan (dicek di build\bin\runtime\bin\adminer\adminer.php dan runtime\bin\adminer\adminer.php). Paket rilis tetap dibuat tanpa adminer.php."
        }

        $readmeContent = @"
HavenAMP $verTag - Portable Local Web Server (Windows x64)
============================================================

Cara Menjalankan:
1. Ekstrak seluruh isi arsip ini ke folder bebas (contoh: C:\HavenAMP).
2. Klik ganda HavenAMP.exe.
3. Jika menggunakan paket core, tarik arsip ZIP resmi PHP NTS, Nginx, dan MySQL
   ke tab Modul & Versi (atau salin ke runtime\bin\).
4. Buka tab Beranda, klik "Jalankan Setup Awal Otomatis", lalu klik "Start All".
5. Buka tab Proyek, tarik folder Laravel/PHP dari drive mana saja untuk auto-vhost .test.
"@
        $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
        [System.IO.File]::WriteAllText((Join-Path $stageDir "README-PORTABLE.txt"), $readmeContent, $utf8NoBom)

        New-PosixZipFromDirectory -SourceDir $stageDir -DestinationZip $zipPath

        $checksumPath = Join-Path $distDir "checksums.sha256"
        $releaseZips = Get-ChildItem -Path $distDir -Filter ("HavenAMP-{0}-*.zip" -f $verTag) -File | Sort-Object Name
        $checksumLines = foreach ($zipFile in $releaseZips) {
            $hash = (Get-FileHash -Path $zipFile.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
            "{0}  {1}" -f $hash, $zipFile.Name
        }
        $checksumContent = ($checksumLines -join "`n") + "`n"
        [System.IO.File]::WriteAllText($checksumPath, $checksumContent, $utf8NoBom)

        $zipSizeMB = [Math]::Round((Get-Item $zipPath).Length / 1MB, 2)
        Write-Host ("Paket rilis HavenAMP $verTag berhasil dibuat: {0} ({1} MB)" -f $zipPath, $zipSizeMB) -ForegroundColor Green
        Write-Host ("Manifest SHA256 diperbarui: {0} ({1} arsip)" -f $checksumPath, $releaseZips.Count) -ForegroundColor Green
        Write-Host "Aset siap unggah ke GitHub Releases:" -ForegroundColor Cyan
        foreach ($zipFile in $releaseZips) {
            Write-Host ("  - {0}" -f $zipFile.FullName)
        }
        Write-Host ("  - {0}" -f $checksumPath)
    } finally {
        if (Test-Path $stageDir) {
            Remove-Item -Path $stageDir -Recurse -Force
        }
    }
}

if ($BuildInstaller) {
    $issFile = Join-Path (Get-Location).Path "installer\havenamp.iss"
    if (-not (Test-Path $issFile -PathType Leaf)) {
        throw "Skrip Inno Setup tidak ditemukan: $issFile"
    }

    $isccCmd = Get-Command "ISCC.exe" -ErrorAction SilentlyContinue
    $iscc = if ($isccCmd) {
        $isccCmd.Source
    } else {
        @(
            "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe",
            "${env:ProgramFiles}\Inno Setup 6\ISCC.exe",
            "${env:LOCALAPPDATA}\Programs\Inno Setup 6\ISCC.exe",
            "${env:LOCALAPPDATA}\Inno Setup 6\ISCC.exe"
        ) | Where-Object { $_ -and (Test-Path $_ -PathType Leaf) } | Select-Object -First 1
    }
    if (-not $iscc) {
        throw "ISCC.exe (Inno Setup 6) tidak ditemukan di PATH maupun direktori standar Inno Setup 6."
    }

    $distDir = Join-Path (Get-Location).Path "dist"
    New-Item -ItemType Directory -Path $distDir -Force | Out-Null

    Write-Host "`nMengompilasi installer Inno Setup Core ($verTag)..." -ForegroundColor Cyan
    & $iscc "/DAppVersion=$cleanVersion" $issFile
    if ($LASTEXITCODE -ne 0) {
        throw "Kompilasi installer Core gagal (ISCC exit code $LASTEXITCODE)."
    }

    Write-Host "`nMengompilasi installer Inno Setup Full ($verTag)..." -ForegroundColor Cyan
    & $iscc "/DAppVersion=$cleanVersion" '/DFullBuild' $issFile
    if ($LASTEXITCODE -ne 0) {
        throw "Kompilasi installer Full gagal (ISCC exit code $LASTEXITCODE)."
    }

    $checksumPath = Join-Path $distDir "checksums.sha256"
    $releaseAssets = Get-ChildItem -Path $distDir -File |
        Where-Object { $_.Name -like ("HavenAMP-{0}-*.zip" -f $verTag) -or $_.Name -like ("HavenAMP-{0}-*.exe" -f $verTag) } |
        Sort-Object Name
    if (-not $releaseAssets) {
        throw "Tidak ada aset rilis HavenAMP-$verTag-*.zip atau .exe di $distDir untuk checksums.sha256."
    }

    $checksumLines = foreach ($asset in $releaseAssets) {
        $hash = (Get-FileHash -Path $asset.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        "{0}  {1}" -f $hash, $asset.Name
    }
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    $checksumContent = ($checksumLines -join "`n") + "`n"
    [System.IO.File]::WriteAllText($checksumPath, $checksumContent, $utf8NoBom)

    Write-Host ("`nInstaller HavenAMP $verTag selesai dibuat & manifest SHA256 diperbarui: {0} ({1} aset)" -f $checksumPath, $releaseAssets.Count) -ForegroundColor Green
    foreach ($asset in $releaseAssets) {
        $sizeMB = [Math]::Round($asset.Length / 1MB, 2)
        Write-Host ("  - {0} ({1} MB)" -f $asset.FullName, $sizeMB)
    }
    Write-Host ("  - {0}" -f $checksumPath)
}
