package installer

import (
    "archive/zip"
    "bytes"
    "errors"
    "fmt"
    "io"
    "math"
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "time"

    "havenamp/internal/core"
)

// PackageKind menandai jenis layanan yang dikenali di dalam arsip ZIP resmi.
type PackageKind string

const (
    KindPHP     PackageKind = "php"
    KindNginx   PackageKind = "nginx"
    KindMySQL   PackageKind = "mysql"
    KindAdminer PackageKind = "adminer"

    swapRetries    = 6
    swapRetryDelay = 250 * time.Millisecond
    bytesPerMB     = 1024.0 * 1024.0
)

var (
    // Batas ukuran ekstraksi aman untuk mencegah serangan zip bomb.
    maxExtractFileBytes  int64 = 256 * 1024 * 1024
    maxExtractTotalBytes int64 = 1024 * 1024 * 1024
    maxAdminerFileBytes  int64 = 32 * 1024 * 1024

    phpVersionPattern     = regexp.MustCompile(`(?i)php[-_]?(\d+\.\d+(?:\.\d+)?)`)
    nginxVersionPattern   = regexp.MustCompile(`(?i)nginx[-_]?(\d+\.\d+(?:\.\d+)?)`)
    mysqlVersionPattern   = regexp.MustCompile(`(?i)mysql[-_]?(\d+\.\d+(?:\.\d+(?:\.\d+)?)?)`)
    adminerVersionPattern = regexp.MustCompile(`(?i)adminer[-_]?(\d+\.\d+(?:\.\d+)?)`)
    safeSlugPattern       = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

    keepMySQLExecutables = map[string]struct{}{
        "mysqld.exe":     {},
        "mysql.exe":      {},
        "mysqladmin.exe": {},
        "mysqldump.exe":  {},
        "mysqlcheck.exe": {},
    }
    keepMySQLShareDirs = map[string]struct{}{
        "charsets": {},
        "english":  {},
    }
    skipPHPFiles = map[string]struct{}{
        "phpdbg.exe":         {},
        "php8phpdbg.dll":     {},
        "deplister.exe":      {},
        "php.ini-production": {},
    }
)

// PackageInfo merangkum hasil inspeksi arsip ZIP sebelum ekstraksi dilakukan.
type PackageInfo struct {
    ZipPath       string      `json:"zipPath"`
    FileName      string      `json:"fileName"`
    Kind          PackageKind `json:"kind"`
    DisplayName   string      `json:"displayName"`
    VersionName   string      `json:"versionName"`
    TotalFiles    int         `json:"totalFiles"`
    KeptFiles     int         `json:"keptFiles"`
    TrimmedFiles  int         `json:"trimmedFiles"`
    RawSizeMB     float64     `json:"rawSizeMb"`
    TrimmedSizeMB float64     `json:"trimmedSizeMb"`
    SavedSizeMB   float64     `json:"savedSizeMb"`
}

// InstallOptions mengatur sumber arsip dan lokasi direktori runtime tujuan.
type InstallOptions struct {
    ZipPath    string
    BinDir     string
    TmpDir     string
    CustomName string
}

// InstallResult mencatat ringkasan hasil pemasangan dan pemangkasan file sampah.
type InstallResult struct {
    Kind            PackageKind `json:"kind"`
    DisplayName     string      `json:"displayName"`
    VersionName     string      `json:"versionName"`
    TargetDir       string      `json:"targetDir"`
    KeptFiles       int         `json:"keptFiles"`
    TrimmedFiles    int         `json:"trimmedFiles"`
    InstalledSizeMB float64     `json:"installedSizeMb"`
    SavedSizeMB     float64     `json:"savedSizeMb"`
    Activated       bool        `json:"activated"`
    Restarted       bool        `json:"restarted"`
    Message         string      `json:"message"`
}

type detectedLayout struct {
    kind       PackageKind
    rootPrefix string // Selalu memakai slash dan diakhiri "/" jika ada folder pembungkus
}

// InspectZip memindai struktur arsip ZIP atau file adminer.php tanpa mengekstrak ke disk
// untuk mendeteksi jenis paket (PHP NTS, Nginx, MySQL, atau Adminer) dan menghitung estimasi pemangkasan.
func InspectZip(zipPath string) (PackageInfo, error) {
    cleanedPath, isDirectPHP, err := validatePackageFile(zipPath)
    if err != nil {
        return PackageInfo{}, err
    }

    if isDirectPHP {
        raw, err := readAndValidateAdminerFile(cleanedPath)
        if err != nil {
            return PackageInfo{}, err
        }
        sizeMB := roundMB(uint64(len(raw)))
        return PackageInfo{
            ZipPath:       cleanedPath,
            FileName:      filepath.Base(cleanedPath),
            Kind:          KindAdminer,
            DisplayName:   displayNameForKind(KindAdminer),
            VersionName:   deriveVersionName(KindAdminer, cleanedPath, "", ""),
            TotalFiles:    1,
            KeptFiles:     1,
            TrimmedFiles:  0,
            RawSizeMB:     sizeMB,
            TrimmedSizeMB: sizeMB,
            SavedSizeMB:   0,
        }, nil
    }

    reader, err := zip.OpenReader(cleanedPath)
    if err != nil {
        return PackageInfo{}, fmt.Errorf("gagal membuka arsip ZIP %s: %w", filepath.Base(cleanedPath), err)
    }
    defer func() {
        _ = reader.Close()
    }()

    layout, err := detectZipLayout(reader.File)
    if err != nil {
        return PackageInfo{}, err
    }

    versionName := deriveVersionName(layout.kind, cleanedPath, layout.rootPrefix, "")
    var totalFiles, keptFiles, trimmedFiles int
    var rawBytes, keptBytes uint64

    for _, entry := range reader.File {
        if entry.FileInfo().IsDir() {
            continue
        }

        relPath, insideRoot, err := normalizeEntryRelPath(entry.Name, layout.rootPrefix)
        if err != nil {
            return PackageInfo{}, err
        }
        if !insideRoot || relPath == "" {
            continue
        }

        totalFiles++
        rawBytes += entry.UncompressedSize64

        if shouldSkipFile(layout.kind, relPath) {
            trimmedFiles++
            continue
        }

        if layout.kind == KindAdminer && strings.EqualFold(relPath, "adminer.php") {
            rc, openErr := entry.Open()
            if openErr != nil {
                return PackageInfo{}, fmt.Errorf("gagal membuka %s di ZIP: %w", entry.Name, openErr)
            }
            _, valErr := readAndValidateAdminerReader(rc, entry.Name)
            _ = rc.Close()
            if valErr != nil {
                return PackageInfo{}, valErr
            }
        }

        keptFiles++
        keptBytes += entry.UncompressedSize64
    }

    rawMB := roundMB(rawBytes)
    trimmedMB := roundMB(keptBytes)
    savedMB := math.Max(0, math.Round((rawMB-trimmedMB)*100)/100)

    return PackageInfo{
        ZipPath:       cleanedPath,
        FileName:      filepath.Base(cleanedPath),
        Kind:          layout.kind,
        DisplayName:   displayNameForKind(layout.kind),
        VersionName:   versionName,
        TotalFiles:    totalFiles,
        KeptFiles:     keptFiles,
        TrimmedFiles:  trimmedFiles,
        RawSizeMB:     rawMB,
        TrimmedSizeMB: trimmedMB,
        SavedSizeMB:   savedMB,
    }, nil
}

// InstallZip mengekstrak arsip ZIP (atau memasang adminer.php langsung) ke direktori
// staging sementara, memangkas file sampah, memverifikasi binary inti, lalu menukar target secara aman.
func InstallZip(opts InstallOptions) (InstallResult, error) {
    if strings.TrimSpace(opts.BinDir) == "" || strings.TrimSpace(opts.TmpDir) == "" {
        return InstallResult{}, errors.New("BinDir dan TmpDir wajib diisi")
    }

    cleanedZip, isDirectPHP, err := validatePackageFile(opts.ZipPath)
    if err != nil {
        return InstallResult{}, err
    }

    if isDirectPHP {
        raw, err := readAndValidateAdminerFile(cleanedZip)
        if err != nil {
            return InstallResult{}, err
        }
        versionName := deriveVersionName(KindAdminer, cleanedZip, "", opts.CustomName)
        targetDir, err := resolveTargetDir(opts.BinDir, KindAdminer, versionName)
        if err != nil {
            return InstallResult{}, err
        }
        return installAdminerBytes(raw, versionName, targetDir, opts.TmpDir)
    }

    reader, err := zip.OpenReader(cleanedZip)
    if err != nil {
        return InstallResult{}, fmt.Errorf("gagal membuka arsip ZIP %s: %w", filepath.Base(cleanedZip), err)
    }
    defer func() {
        _ = reader.Close()
    }()

    layout, err := detectZipLayout(reader.File)
    if err != nil {
        return InstallResult{}, err
    }

    versionName := deriveVersionName(layout.kind, cleanedZip, layout.rootPrefix, opts.CustomName)
    targetDir, err := resolveTargetDir(opts.BinDir, layout.kind, versionName)
    if err != nil {
        return InstallResult{}, err
    }

    if err := os.MkdirAll(opts.TmpDir, 0o755); err != nil {
        return InstallResult{}, fmt.Errorf("gagal membuat direktori staging: %w", err)
    }
    stagePrefix := "havenamp-zip-stage-*"
    if layout.kind == KindAdminer {
        stagePrefix = "havenamp-adminer-stage-*"
    }
    stagingDir, err := os.MkdirTemp(opts.TmpDir, stagePrefix)
    if err != nil {
        return InstallResult{}, fmt.Errorf("gagal membuat folder staging sementara: %w", err)
    }
    defer func() {
        _ = os.RemoveAll(stagingDir)
    }()

    var keptFiles, trimmedFiles int
    var rawBytes, keptBytes uint64
    var extractedBytes int64

    for _, entry := range reader.File {
        relPath, insideRoot, err := normalizeEntryRelPath(entry.Name, layout.rootPrefix)
        if err != nil {
            return InstallResult{}, err
        }
        if !insideRoot || relPath == "" {
            continue
        }

        if entry.FileInfo().IsDir() {
            if shouldSkipDir(layout.kind, relPath) {
                continue
            }
            destDir, err := safeJoin(stagingDir, relPath)
            if err != nil {
                return InstallResult{}, err
            }
            if err := os.MkdirAll(destDir, 0o755); err != nil {
                return InstallResult{}, fmt.Errorf("gagal membuat folder %s: %w", relPath, err)
            }
            continue
        }

        rawBytes += entry.UncompressedSize64
        if shouldSkipFile(layout.kind, relPath) {
            trimmedFiles++
            continue
        }

        destPath, err := safeJoin(stagingDir, relPath)
        if err != nil {
            return InstallResult{}, err
        }
        remainingTotal := maxExtractTotalBytes - extractedBytes
        if remainingTotal <= 0 {
            return InstallResult{}, fmt.Errorf("total ekstraksi arsip melebihi batas aman (%d byte)", maxExtractTotalBytes)
        }
        written, err := extractSingleFile(entry, destPath, maxExtractFileBytes, remainingTotal)
        if err != nil {
            return InstallResult{}, err
        }
        extractedBytes += written
        keptFiles++
        keptBytes += uint64(written)
    }

    if err := verifyCoreBinary(layout.kind, stagingDir); err != nil {
        return InstallResult{}, err
    }

    if layout.kind == KindAdminer {
        stagedAdminer := filepath.Join(stagingDir, "adminer.php")
        if _, err := readAndValidateAdminerFile(stagedAdminer); err != nil {
            return InstallResult{}, err
        }
        if err := swapFileSafely(stagedAdminer, filepath.Join(targetDir, "adminer.php"), renameWithRetry); err != nil {
            return InstallResult{}, err
        }
    } else {
        // Pertahankan php.ini yang sudah disesuaikan pengguna saat memperbarui versi PHP yang sama.
        if layout.kind == KindPHP {
            existingIni := filepath.Join(targetDir, "php.ini")
            stagedIni := filepath.Join(stagingDir, "php.ini")
            if core.FileExists(existingIni) && !core.FileExists(stagedIni) {
                if rawIni, readErr := os.ReadFile(existingIni); readErr == nil {
                    _ = os.WriteFile(stagedIni, rawIni, 0o644)
                }
            }
        }

        if err := swapDirectorySafely(stagingDir, targetDir); err != nil {
            return InstallResult{}, err
        }
    }

    installedMB := roundMB(keptBytes)
    savedMB := math.Max(0, math.Round((roundMB(rawBytes)-installedMB)*100)/100)

    return InstallResult{
        Kind:            layout.kind,
        DisplayName:     displayNameForKind(layout.kind),
        VersionName:     versionName,
        TargetDir:       targetDir,
        KeptFiles:       keptFiles,
        TrimmedFiles:    trimmedFiles,
        InstalledSizeMB: installedMB,
        SavedSizeMB:     savedMB,
        Message:         fmt.Sprintf("%s (%s) berhasil dipasang (%.1f MB, hemat %.1f MB)", displayNameForKind(layout.kind), versionName, installedMB, savedMB),
    }, nil
}

func validatePackageFile(pkgPath string) (string, bool, error) {
    cleaned := filepath.Clean(strings.TrimSpace(pkgPath))
    if cleaned == "" || cleaned == "." {
        return "", false, errors.New("path file paket tidak boleh kosong")
    }
    info, err := os.Stat(cleaned)
    if err != nil {
        return "", false, fmt.Errorf("file paket %q tidak ditemukan: %w", pkgPath, err)
    }
    if info.IsDir() {
        return "", false, fmt.Errorf("path %q adalah folder, bukan file .zip atau .php", pkgPath)
    }
    ext := strings.ToLower(filepath.Ext(cleaned))
    switch ext {
    case ".zip":
        return cleaned, false, nil
    case ".php":
        return cleaned, true, nil
    default:
        return "", false, fmt.Errorf("file %q harus berformat .zip atau .php", filepath.Base(cleaned))
    }
}

func readAndValidateAdminerFile(filePath string) ([]byte, error) {
    f, err := os.Open(filePath)
    if err != nil {
        return nil, fmt.Errorf("gagal membuka file %s: %w", filepath.Base(filePath), err)
    }
    defer func() {
        _ = f.Close()
    }()
    return readAndValidateAdminerReader(f, filepath.Base(filePath))
}

func readAndValidateAdminerReader(r io.Reader, name string) ([]byte, error) {
    raw, err := io.ReadAll(io.LimitReader(r, maxAdminerFileBytes+1))
    if err != nil {
        return nil, fmt.Errorf("gagal membaca %s: %w", name, err)
    }
    if int64(len(raw)) > maxAdminerFileBytes {
        return nil, fmt.Errorf("ukuran %s melebihi batas aman (%d byte)", name, maxAdminerFileBytes)
    }
    if err := validateAdminerPHPContent(raw); err != nil {
        return nil, err
    }
    return raw, nil
}

func validateAdminerPHPContent(raw []byte) error {
    trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
    trimmed = bytes.TrimLeft(trimmed, " \t\r\n")
    if len(trimmed) == 0 {
        return errors.New("file adminer.php kosong")
    }
    if len(trimmed) >= 5 && bytes.EqualFold(trimmed[:5], []byte("<?xml")) {
        return errors.New("konten file bukan skrip PHP yang valid")
    }
    isLongTag := len(trimmed) >= 5 && bytes.EqualFold(trimmed[:5], []byte("<?php")) &&
        (len(trimmed) == 5 || isSpaceByte(trimmed[5]))
    isShortTag := bytes.HasPrefix(trimmed, []byte("<?")) &&
        (len(trimmed) == 2 || trimmed[2] == '=' || isSpaceByte(trimmed[2]))
    if !isLongTag && !isShortTag {
        return errors.New("konten file adminer.php tidak valid: harus diawali tag PHP (<?php atau <?)")
    }
    return nil
}

func isSpaceByte(b byte) bool {
    return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func installAdminerBytes(raw []byte, versionName string, targetDir string, tmpDir string) (InstallResult, error) {
    if err := os.MkdirAll(tmpDir, 0o755); err != nil {
        return InstallResult{}, fmt.Errorf("gagal membuat direktori staging: %w", err)
    }
    stagingDir, err := os.MkdirTemp(tmpDir, "havenamp-adminer-stage-*")
    if err != nil {
        return InstallResult{}, fmt.Errorf("gagal membuat folder staging sementara: %w", err)
    }
    defer func() {
        _ = os.RemoveAll(stagingDir)
    }()

    stagedFile := filepath.Join(stagingDir, "adminer.php")
    if err := os.WriteFile(stagedFile, raw, 0o644); err != nil {
        return InstallResult{}, fmt.Errorf("gagal menulis staging adminer.php: %w", err)
    }
    if err := swapFileSafely(stagedFile, filepath.Join(targetDir, "adminer.php"), renameWithRetry); err != nil {
        return InstallResult{}, err
    }

    installedMB := roundMB(uint64(len(raw)))
    return InstallResult{
        Kind:            KindAdminer,
        DisplayName:     displayNameForKind(KindAdminer),
        VersionName:     versionName,
        TargetDir:       targetDir,
        KeptFiles:       1,
        TrimmedFiles:    0,
        InstalledSizeMB: installedMB,
        SavedSizeMB:     0,
        Message:         fmt.Sprintf("%s (%s) berhasil dipasang (%.2f MB)", displayNameForKind(KindAdminer), versionName, installedMB),
    }, nil
}

func detectZipLayout(files []*zip.File) (detectedLayout, error) {
    var hasPHPCLIWithoutCGI bool
    var hasSourceCodeHint bool
    var hasAdminer bool
    var adminerPrefix string

    for _, f := range files {
        if f.FileInfo().IsDir() {
            continue
        }
        norm := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
        lower := strings.ToLower(norm)

        if strings.HasSuffix(lower, "/configure.ac") || strings.HasSuffix(lower, "/main/php_version.h") {
            hasSourceCodeHint = true
        }

        // 1. Deteksi PHP NTS (wajib memiliki php-cgi.exe)
        if lower == "php-cgi.exe" || strings.HasSuffix(lower, "/php-cgi.exe") {
            prefix := strings.TrimSuffix(norm, norm[len(norm)-len("php-cgi.exe"):])
            return detectedLayout{kind: KindPHP, rootPrefix: prefix}, nil
        }
        if lower == "php.exe" || strings.HasSuffix(lower, "/php.exe") {
            hasPHPCLIWithoutCGI = true
        }

        // 2. Deteksi Nginx Windows
        if lower == "nginx.exe" || strings.HasSuffix(lower, "/nginx.exe") {
            prefix := strings.TrimSuffix(norm, norm[len(norm)-len("nginx.exe"):])
            return detectedLayout{kind: KindNginx, rootPrefix: prefix}, nil
        }

        // 3. Deteksi MySQL Community Server Windows (bin/mysqld.exe)
        if lower == "bin/mysqld.exe" || strings.HasSuffix(lower, "/bin/mysqld.exe") {
            prefix := strings.TrimSuffix(norm, norm[len(norm)-len("bin/mysqld.exe"):])
            return detectedLayout{kind: KindMySQL, rootPrefix: prefix}, nil
        }

        // 4. Deteksi Adminer (adminer.php)
        if !hasAdminer && (lower == "adminer.php" || strings.HasSuffix(lower, "/adminer.php")) {
            hasAdminer = true
            adminerPrefix = strings.TrimSuffix(norm, norm[len(norm)-len("adminer.php"):])
        }
    }

    if hasAdminer {
        return detectedLayout{kind: KindAdminer, rootPrefix: adminerPrefix}, nil
    }
    if hasSourceCodeHint {
        return detectedLayout{}, errors.New("arsip ini adalah kode sumber (php-src), bukan binary Windows; unduh ZIP x64 Non Thread Safe dari windows.php.net")
    }
    if hasPHPCLIWithoutCGI {
        return detectedLayout{}, errors.New("php-cgi.exe tidak ditemukan di dalam arsip PHP; pastikan memilih varian Non Thread Safe (NTS)")
    }
    return detectedLayout{}, errors.New("isi file ZIP tidak dikenali sebagai paket resmi PHP NTS, Nginx, MySQL Windows, atau Adminer")
}

func deriveVersionName(kind PackageKind, zipPath string, rootPrefix string, customName string) string {
    if cleaned := sanitizeFolderName(customName); cleaned != "" {
        return cleaned
    }

    sources := []string{
        strings.Trim(rootPrefix, "/"),
        strings.TrimSuffix(filepath.Base(zipPath), filepath.Ext(zipPath)),
    }

    switch kind {
    case KindPHP:
        for _, src := range sources {
            if match := phpVersionPattern.FindStringSubmatch(src); len(match) == 2 {
                return "php-" + match[1]
            }
        }
        return "php-custom"

    case KindNginx:
        for _, src := range sources {
            if match := nginxVersionPattern.FindStringSubmatch(src); len(match) == 2 {
                return "nginx-" + match[1]
            }
        }
        return "nginx"

    case KindMySQL:
        for _, src := range sources {
            if match := mysqlVersionPattern.FindStringSubmatch(src); len(match) == 2 {
                return "mysql-" + match[1]
            }
        }
        return "mysql"

    case KindAdminer:
        for _, src := range sources {
            if match := adminerVersionPattern.FindStringSubmatch(src); len(match) == 2 {
                return "adminer-" + match[1]
            }
        }
        return "adminer"
    }

    return "package"
}

func resolveTargetDir(binDir string, kind PackageKind, versionName string) (string, error) {
    absBin, err := filepath.Abs(binDir)
    if err != nil {
        return "", err
    }

    switch kind {
    case KindPHP:
        safeVer := sanitizeFolderName(versionName)
        if safeVer == "" || strings.EqualFold(safeVer, "current") {
            return "", fmt.Errorf("nama folder versi PHP %q tidak valid", versionName)
        }
        return filepath.Join(absBin, "php", safeVer), nil
    case KindNginx:
        return filepath.Join(absBin, "nginx"), nil
    case KindMySQL:
        return filepath.Join(absBin, "mysql"), nil
    case KindAdminer:
        return filepath.Join(absBin, "adminer"), nil
    default:
        return "", fmt.Errorf("jenis paket %q tidak didukung", kind)
    }
}

func normalizeEntryRelPath(entryName string, rootPrefix string) (string, bool, error) {
    norm := strings.ReplaceAll(entryName, `\`, "/")
    if strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
        return "", false, fmt.Errorf("path ilegal di dalam arsip ZIP: %q", entryName)
    }

    // Tolak path traversal (zip-slip) bahkan sebelum pemotongan rootPrefix.
    for _, seg := range strings.Split(norm, "/") {
        if seg == ".." {
            return "", false, fmt.Errorf("terdeteksi path traversal berbahaya di dalam arsip ZIP: %q", entryName)
        }
    }

    if rootPrefix != "" {
        if !strings.HasPrefix(norm, rootPrefix) {
            return "", false, nil
        }
        norm = strings.TrimPrefix(norm, rootPrefix)
    }

    norm = strings.Trim(norm, "/")
    return norm, true, nil
}

func shouldSkipDir(kind PackageKind, relSlashPath string) bool {
    parts := strings.Split(strings.ToLower(relSlashPath), "/")
    if len(parts) == 0 {
        return false
    }
    top := parts[0]

    switch kind {
    case KindPHP:
        return top == "dev"
    case KindNginx:
        return top == "docs" || top == "contrib"
    case KindMySQL:
        if top == "docs" || top == "include" || top == "mysql-test" {
            return true
        }
        if top == "share" && len(parts) >= 2 {
            _, keep := keepMySQLShareDirs[parts[1]]
            return !keep
        }
    case KindAdminer:
        return true
    }
    return false
}

func shouldSkipFile(kind PackageKind, relSlashPath string) bool {
    lower := strings.ToLower(relSlashPath)
    parts := strings.Split(lower, "/")
    top := parts[0]
    base := parts[len(parts)-1]

    switch kind {
    case KindPHP:
        if top == "dev" || strings.HasSuffix(base, ".lib") || strings.HasSuffix(base, ".pdb") {
            return true
        }
        _, skip := skipPHPFiles[base]
        return skip

    case KindNginx:
        return top == "docs" || top == "contrib"

    case KindMySQL:
        if top == "docs" || top == "include" || top == "mysql-test" {
            return true
        }
        if strings.HasSuffix(base, ".lib") || strings.HasSuffix(base, ".pdb") {
            return true
        }
        if top == "bin" && len(parts) == 2 && strings.HasSuffix(base, ".exe") {
            _, keep := keepMySQLExecutables[base]
            return !keep
        }
        if top == "share" && len(parts) >= 3 {
            _, keep := keepMySQLShareDirs[parts[1]]
            return !keep
        }

    case KindAdminer:
        return !strings.EqualFold(relSlashPath, "adminer.php")
    }

    return false
}

func safeJoin(baseDir string, relSlashPath string) (string, error) {
    target := filepath.Join(baseDir, filepath.FromSlash(relSlashPath))
    rel, err := filepath.Rel(baseDir, target)
    if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
        return "", fmt.Errorf("path ekstraksi %q keluar dari direktori staging", relSlashPath)
    }
    return target, nil
}

func extractSingleFile(entry *zip.File, destPath string, maxFileBytes, remainingTotalBytes int64) (int64, error) {
    limit := maxFileBytes
    if remainingTotalBytes < limit {
        limit = remainingTotalBytes
    }
    if limit <= 0 {
        return 0, fmt.Errorf("ekstraksi %s melebihi batas ukuran aman", entry.Name)
    }

    if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
        return 0, fmt.Errorf("gagal membuat folder untuk %s: %w", entry.Name, err)
    }

    src, err := entry.Open()
    if err != nil {
        return 0, fmt.Errorf("gagal membuka entri ZIP %s: %w", entry.Name, err)
    }
    defer func() {
        _ = src.Close()
    }()

    dst, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
    if err != nil {
        return 0, fmt.Errorf("gagal menulis file %s: %w", destPath, err)
    }

    written, copyErr := io.Copy(dst, io.LimitReader(src, limit+1))
    closeErr := dst.Close()
    if copyErr != nil {
        _ = os.Remove(destPath)
        return 0, fmt.Errorf("gagal mengekstrak %s: %w", entry.Name, copyErr)
    }
    if closeErr != nil {
        _ = os.Remove(destPath)
        return 0, fmt.Errorf("gagal menutup file hasil ekstrak %s: %w", destPath, closeErr)
    }
    if written > limit {
        _ = os.Remove(destPath)
        return 0, fmt.Errorf("ekstraksi %s melebihi batas ukuran aman (%d byte)", entry.Name, limit)
    }
    return written, nil
}

func verifyCoreBinary(kind PackageKind, stagingDir string) error {
    var required string
    switch kind {
    case KindPHP:
        required = filepath.Join(stagingDir, "php-cgi.exe")
    case KindNginx:
        required = filepath.Join(stagingDir, "nginx.exe")
    case KindMySQL:
        required = filepath.Join(stagingDir, "bin", "mysqld.exe")
    case KindAdminer:
        required = filepath.Join(stagingDir, "adminer.php")
    }
    if !core.FileExists(required) {
        return fmt.Errorf("verifikasi pasca-ekstrak gagal: %s tidak ditemukan", filepath.Base(required))
    }
    return nil
}

func swapDirectorySafely(stagingDir string, targetDir string) error {
    if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
        return fmt.Errorf("gagal membuat direktori induk %s: %w", filepath.Dir(targetDir), err)
    }

    backupDir := ""
    if _, err := os.Stat(targetDir); err == nil {
        backupDir = fmt.Sprintf("%s.bak-%d", targetDir, time.Now().UnixNano())
        if err := renameWithRetry(targetDir, backupDir); err != nil {
            return fmt.Errorf("gagal mengamankan folder lama %s (pastikan layanan terkait sudah berhenti): %w", targetDir, err)
        }
    }

    if err := renameWithRetry(stagingDir, targetDir); err != nil {
        if backupDir != "" {
            _ = renameWithRetry(backupDir, targetDir)
        }
        return fmt.Errorf("gagal memindahkan hasil ekstraksi ke %s: %w", targetDir, err)
    }

    if backupDir != "" {
        _ = os.RemoveAll(backupDir)
    }
    return nil
}

func swapFileSafely(stagedFile string, targetFile string, renameFn func(string, string) error) error {
    if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
        return fmt.Errorf("gagal membuat direktori target %s: %w", filepath.Dir(targetFile), err)
    }

    backupFile := ""
    if _, err := os.Stat(targetFile); err == nil {
        backupFile = fmt.Sprintf("%s.bak-%d", targetFile, time.Now().UnixNano())
        if err := renameFn(targetFile, backupFile); err != nil {
            return fmt.Errorf("gagal mengamankan file lama %s: %w", targetFile, err)
        }
    }

    if err := renameFn(stagedFile, targetFile); err != nil {
        if backupFile != "" {
            _ = renameFn(backupFile, targetFile)
        }
        return fmt.Errorf("gagal memindahkan file ke %s: %w", targetFile, err)
    }

    if backupFile != "" {
        _ = os.Remove(backupFile)
    }
    return nil
}

func renameWithRetry(src, dst string) error {
    var lastErr error
    for attempt := 0; attempt < swapRetries; attempt++ {
        lastErr = os.Rename(src, dst)
        if lastErr == nil {
            return nil
        }
        time.Sleep(swapRetryDelay)
    }
    return lastErr
}

func sanitizeFolderName(raw string) string {
    cleaned := strings.TrimSpace(raw)
    if cleaned == "" {
        return ""
    }
    cleaned = safeSlugPattern.ReplaceAllString(cleaned, "-")
    cleaned = strings.Trim(cleaned, ".-")
    return cleaned
}

func displayNameForKind(kind PackageKind) string {
    switch kind {
    case KindPHP:
        return "PHP FastCGI (NTS)"
    case KindNginx:
        return "Nginx"
    case KindMySQL:
        return "MySQL Server"
    case KindAdminer:
        return "Adminer"
    default:
        return string(kind)
    }
}

func roundMB(bytes uint64) float64 {
    return math.Round((float64(bytes)/bytesPerMB)*100) / 100
}