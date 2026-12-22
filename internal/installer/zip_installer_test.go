package installer

import (
    "archive/zip"
    "errors"
    "os"
    "path/filepath"
    "strings"
    "testing"

    "havenamp/internal/core"
)

func createTestZip(t *testing.T, zipPath string, files map[string]string) {
    t.Helper()

    out, err := os.Create(zipPath)
    if err != nil {
        t.Fatalf("gagal membuat zip uji %s: %v", zipPath, err)
    }
    zw := zip.NewWriter(out)
    for name, body := range files {
        w, err := zw.Create(name)
        if err != nil {
            t.Fatalf("gagal menambah entri %s: %v", name, err)
        }
        if _, err := w.Write([]byte(body)); err != nil {
            t.Fatalf("gagal menulis isi entri %s: %v", name, err)
        }
    }
    if err := zw.Close(); err != nil {
        t.Fatalf("gagal menutup zip writer: %v", err)
    }
    if err := out.Close(); err != nil {
        t.Fatalf("gagal menutup file zip: %v", err)
    }
}

func TestInstallPHPZipTrimsBloatAndPreservesPHPIni(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    tmpDir := filepath.Join(tmp, "tmp")

    // Simulasi php.ini yang sudah ada sebelumnya agar diuji tidak tertimpa saat reinstall.
    existingTarget := filepath.Join(binDir, "php", "php-8.5.13")
    if err := os.MkdirAll(existingTarget, 0o755); err != nil {
        t.Fatalf("gagal menyiapkan target lama: %v", err)
    }
    if err := os.WriteFile(filepath.Join(existingTarget, "php.ini"), []byte("; CUSTOM_HAVENAMP_INI\n"), 0o644); err != nil {
        t.Fatalf("gagal menulis php.ini lama: %v", err)
    }

    zipPath := filepath.Join(tmp, "php-8.5.13-nts-Win32-vs17-x64.zip")
    createTestZip(t, zipPath, map[string]string{
        "php.exe":               "cli",
        "php-cgi.exe":           "cgi",
        "php.ini-development":   "[PHP]\n",
        "php.ini-production":    "skip",
        "phpdbg.exe":            "skip",
        "php8embed.lib":         "skip",
        "dev/php8.lib":          "skip",
        "ext/php_pdo_mysql.dll": "dll",
    })

    info, err := InspectZip(zipPath)
    if err != nil {
        t.Fatalf("InspectZip PHP gagal: %v", err)
    }
    if info.Kind != KindPHP || info.VersionName != "php-8.5.13" || info.KeptFiles != 4 || info.TrimmedFiles != 4 {
        t.Fatalf("hasil InspectZip PHP tidak sesuai: %+v", info)
    }

    res, err := InstallZip(InstallOptions{
        ZipPath: zipPath,
        BinDir:  binDir,
        TmpDir:  tmpDir,
    })
    if err != nil {
        t.Fatalf("InstallZip PHP gagal: %v", err)
    }

    if !core.FileExists(filepath.Join(res.TargetDir, "php-cgi.exe")) {
        t.Fatalf("php-cgi.exe seharusnya terpasang")
    }
    if !core.FileExists(filepath.Join(res.TargetDir, "ext", "php_pdo_mysql.dll")) {
        t.Fatalf("ext/php_pdo_mysql.dll seharusnya terpasang")
    }
    if core.FileExists(filepath.Join(res.TargetDir, "phpdbg.exe")) || core.FileExists(filepath.Join(res.TargetDir, "dev", "php8.lib")) {
        t.Fatalf("file sampah PHP seharusnya dipangkas")
    }

    iniRaw, err := os.ReadFile(filepath.Join(res.TargetDir, "php.ini"))
    if err != nil || string(iniRaw) != "; CUSTOM_HAVENAMP_INI\n" {
        t.Fatalf("php.ini lama seharusnya dipertahankan saat pembaruan versi sama: %q (%v)", string(iniRaw), err)
    }
}

func TestInstallNginxAndMySQLNestedZipsTrimCorrectly(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    tmpDir := filepath.Join(tmp, "tmp")

    nginxZip := filepath.Join(tmp, "nginx-1.30.8.zip")
    createTestZip(t, nginxZip, map[string]string{
        "nginx-1.30.8/nginx.exe":       "bin",
        "nginx-1.30.8/conf/mime.types": "types {}",
        "nginx-1.30.8/docs/README":     "skip",
        "nginx-1.30.8/contrib/vim":     "skip",
    })

    nginxRes, err := InstallZip(InstallOptions{ZipPath: nginxZip, BinDir: binDir, TmpDir: tmpDir})
    if err != nil {
        t.Fatalf("InstallZip Nginx gagal: %v", err)
    }
    if nginxRes.Kind != KindNginx || !core.FileExists(filepath.Join(binDir, "nginx", "nginx.exe")) {
        t.Fatalf("Nginx tidak terpasang di lokasi rata: %+v", nginxRes)
    }
    if core.FileExists(filepath.Join(binDir, "nginx", "docs", "README")) {
        t.Fatalf("folder docs Nginx seharusnya dipangkas")
    }

    mysqlZip := filepath.Join(tmp, "mysql-8.4.13.1-winx64.zip")
    createTestZip(t, mysqlZip, map[string]string{
        "mysql-8.4.13.1-winx64/bin/mysqld.exe":             "daemon",
        "mysql-8.4.13.1-winx64/bin/mysql.exe":              "cli",
        "mysql-8.4.13.1-winx64/bin/libcrypto-3-x64.dll":    "dll",
        "mysql-8.4.13.1-winx64/bin/mysqltest_embedded.exe": "skip",
        "mysql-8.4.13.1-winx64/bin/mysqld.pdb":             "skip",
        "mysql-8.4.13.1-winx64/lib/mysqlclient.lib":        "skip",
        "mysql-8.4.13.1-winx64/include/mysql.h":            "skip",
        "mysql-8.4.13.1-winx64/share/english/errmsg.sys":   "msg",
        "mysql-8.4.13.1-winx64/share/charsets/Index.xml":   "xml",
        "mysql-8.4.13.1-winx64/share/french/errmsg.sys":    "skip",
    })

    mysqlRes, err := InstallZip(InstallOptions{ZipPath: mysqlZip, BinDir: binDir, TmpDir: tmpDir})
    if err != nil {
        t.Fatalf("InstallZip MySQL gagal: %v", err)
    }
    if mysqlRes.Kind != KindMySQL || mysqlRes.KeptFiles != 5 || mysqlRes.TrimmedFiles != 5 {
        t.Fatalf("hasil pemangkasan MySQL tidak sesuai: %+v", mysqlRes)
    }
    if !core.FileExists(filepath.Join(binDir, "mysql", "bin", "mysqld.exe")) ||
        !core.FileExists(filepath.Join(binDir, "mysql", "bin", "libcrypto-3-x64.dll")) ||
        !core.FileExists(filepath.Join(binDir, "mysql", "share", "english", "errmsg.sys")) {
        t.Fatalf("file inti MySQL seharusnya tersimpan")
    }
    if core.FileExists(filepath.Join(binDir, "mysql", "bin", "mysqltest_embedded.exe")) ||
        core.FileExists(filepath.Join(binDir, "mysql", "share", "french", "errmsg.sys")) {
        t.Fatalf("file sampah MySQL seharusnya terbuang")
    }
}

func TestInspectZipRejectsZipSlipAndSourceArchives(t *testing.T) {
    tmp := t.TempDir()

    evilZip := filepath.Join(tmp, "evil-nginx.zip")
    createTestZip(t, evilZip, map[string]string{
        "nginx.exe":        "bin",
        "../../escape.txt": "bad",
    })
    if _, err := InspectZip(evilZip); err == nil {
        t.Fatalf("InspectZip seharusnya menolak arsip dengan path traversal (zip-slip)")
    }

    srcZip := filepath.Join(tmp, "php-src-php-8.5.13.zip")
    createTestZip(t, srcZip, map[string]string{
        "php-src-php-8.5.13/configure.ac":       "src",
        "php-src-php-8.5.13/main/php_version.h": "src",
    })
    if _, err := InspectZip(srcZip); err == nil {
        t.Fatalf("InspectZip seharusnya menolak arsip kode sumber php-src")
    }
}

func TestInstallZipEnforcesExtractionSizeLimits(t *testing.T) {
    origFileMax, origTotalMax := maxExtractFileBytes, maxExtractTotalBytes
    t.Cleanup(func() {
        maxExtractFileBytes = origFileMax
        maxExtractTotalBytes = origTotalMax
    })

    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    stageTmp := filepath.Join(tmp, "tmp")

    // Uji batas per-file.
    maxExtractFileBytes = 64
    maxExtractTotalBytes = 1024
    bigFileZip := filepath.Join(tmp, "nginx-1.26.0.zip")
    createTestZip(t, bigFileZip, map[string]string{
        "nginx-1.26.0/nginx.exe": strings.Repeat("A", 128),
    })
    if _, err := InstallZip(InstallOptions{
        ZipPath: bigFileZip,
        BinDir:  binDir,
        TmpDir:  stageTmp,
    }); err == nil {
        t.Fatalf("InstallZip seharusnya menolak file yang melebihi batas per-file")
    }

    // Uji batas total arsip.
    maxExtractFileBytes = 128
    maxExtractTotalBytes = 150
    bigTotalZip := filepath.Join(tmp, "nginx-1.26.1.zip")
    createTestZip(t, bigTotalZip, map[string]string{
        "nginx-1.26.1/nginx.exe":       strings.Repeat("A", 100),
        "nginx-1.26.1/conf/nginx.conf": strings.Repeat("B", 100),
    })
    if _, err := InstallZip(InstallOptions{
        ZipPath: bigTotalZip,
        BinDir:  binDir,
        TmpDir:  stageTmp,
    }); err == nil {
        t.Fatalf("InstallZip seharusnya menolak arsip yang melebihi batas total ekstraksi")
    }
}

func TestInstallAdminerDirectAndZipPreservesExistingAssets(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    stageTmp := filepath.Join(tmp, "tmp")

    adminerDir := filepath.Join(binDir, "adminer")
    if err := os.MkdirAll(adminerDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder adminer: %v", err)
    }
    if err := os.WriteFile(filepath.Join(adminerDir, "index.php"), []byte("<?php // CUSTOM_INDEX\n"), 0o644); err != nil {
        t.Fatalf("gagal menulis index.php lama: %v", err)
    }
    if err := os.WriteFile(filepath.Join(adminerDir, "adminer.css"), []byte("body{}"), 0o644); err != nil {
        t.Fatalf("gagal menulis adminer.css lama: %v", err)
    }

    // 1. Pasang langsung file .php
    srcPHP := filepath.Join(tmp, "adminer-5.2.1.php")
    if err := os.WriteFile(srcPHP, []byte("<?php\n// Adminer 5.2.1\necho 'ok';\n"), 0o644); err != nil {
        t.Fatalf("gagal menulis adminer.php uji: %v", err)
    }

    info, err := InspectZip(srcPHP)
    if err != nil {
        t.Fatalf("InspectZip adminer.php gagal: %v", err)
    }
    if info.Kind != KindAdminer || info.VersionName != "adminer-5.2.1" || info.KeptFiles != 1 {
        t.Fatalf("hasil InspectZip adminer.php tidak sesuai: %+v", info)
    }

    res, err := InstallZip(InstallOptions{
        ZipPath: srcPHP,
        BinDir:  binDir,
        TmpDir:  stageTmp,
    })
    if err != nil {
        t.Fatalf("InstallZip adminer.php gagal: %v", err)
    }
    if res.Kind != KindAdminer || res.TargetDir != adminerDir {
        t.Fatalf("hasil InstallZip adminer.php tidak sesuai: %+v", res)
    }

    installed, err := os.ReadFile(filepath.Join(adminerDir, "adminer.php"))
    if err != nil || !strings.Contains(string(installed), "Adminer 5.2.1") {
        t.Fatalf("adminer.php tidak terpasang dengan benar: %q (%v)", string(installed), err)
    }
    if idxRaw, err := os.ReadFile(filepath.Join(adminerDir, "index.php")); err != nil || string(idxRaw) != "<?php // CUSTOM_INDEX\n" {
        t.Fatalf("index.php pengguna seharusnya tetap terjaga: %q (%v)", string(idxRaw), err)
    }
    if !core.FileExists(filepath.Join(adminerDir, "adminer.css")) {
        t.Fatalf("adminer.css seharusnya tetap terjaga")
    }

    // 2. Pasang dari arsip .zip yang berisi adminer.php
    adminerZip := filepath.Join(tmp, "adminer-4.8.1.zip")
    createTestZip(t, adminerZip, map[string]string{
        "adminer-4.8.1/adminer.php": "<?\n// Short tag Adminer 4.8.1\n",
        "adminer-4.8.1/README.txt":  "skip",
    })
    zipRes, err := InstallZip(InstallOptions{
        ZipPath: adminerZip,
        BinDir:  binDir,
        TmpDir:  stageTmp,
    })
    if err != nil {
        t.Fatalf("InstallZip adminer.zip gagal: %v", err)
    }
    if zipRes.Kind != KindAdminer || zipRes.KeptFiles != 1 {
        t.Fatalf("hasil InstallZip adminer.zip tidak sesuai: %+v", zipRes)
    }
    installedZip, err := os.ReadFile(filepath.Join(adminerDir, "adminer.php"))
    if err != nil || !strings.Contains(string(installedZip), "Short tag Adminer 4.8.1") {
        t.Fatalf("adminer.php dari ZIP tidak terpasang: %q (%v)", string(installedZip), err)
    }
}

func TestInstallAdminerRejectsInvalidContentEmptyAndOversized(t *testing.T) {
    origMax := maxAdminerFileBytes
    t.Cleanup(func() {
        maxAdminerFileBytes = origMax
    })

    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    stageTmp := filepath.Join(tmp, "tmp")

    emptyPHP := filepath.Join(tmp, "adminer-empty.php")
    if err := os.WriteFile(emptyPHP, []byte("   \n\t "), 0o644); err != nil {
        t.Fatalf("gagal menulis file kosong: %v", err)
    }
    if _, err := InspectZip(emptyPHP); err == nil {
        t.Fatalf("InspectZip seharusnya menolak file adminer.php kosong")
    }

    htmlPHP := filepath.Join(tmp, "adminer-html.php")
    if err := os.WriteFile(htmlPHP, []byte("<!DOCTYPE html><html></html>"), 0o644); err != nil {
        t.Fatalf("gagal menulis file HTML: %v", err)
    }
    if _, err := InstallZip(InstallOptions{ZipPath: htmlPHP, BinDir: binDir, TmpDir: stageTmp}); err == nil {
        t.Fatalf("InstallZip seharusnya menolak file bukan PHP")
    }

    xmlPHP := filepath.Join(tmp, "adminer-xml.php")
    if err := os.WriteFile(xmlPHP, []byte("<?xml version=\"1.0\"?><root/>"), 0o644); err != nil {
        t.Fatalf("gagal menulis file XML: %v", err)
    }
    if _, err := InspectZip(xmlPHP); err == nil {
        t.Fatalf("InspectZip seharusnya menolak file XML yang diawali <?xml")
    }

    maxAdminerFileBytes = 32
    bigPHP := filepath.Join(tmp, "adminer-big.php")
    if err := os.WriteFile(bigPHP, []byte("<?php\n"+strings.Repeat("a", 64)), 0o644); err != nil {
        t.Fatalf("gagal menulis file besar: %v", err)
    }
    if _, err := InstallZip(InstallOptions{ZipPath: bigPHP, BinDir: binDir, TmpDir: stageTmp}); err == nil {
        t.Fatalf("InstallZip seharusnya menolak adminer.php yang melebihi batas ukuran")
    }
}

func TestSwapFileSafelyRollsBackOnFailure(t *testing.T) {
    tmp := t.TempDir()
    target := filepath.Join(tmp, "adminer", "adminer.php")
    staged := filepath.Join(tmp, "stage", "adminer.php")
    if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
        t.Fatalf("gagal membuat folder target: %v", err)
    }
    if err := os.MkdirAll(filepath.Dir(staged), 0o755); err != nil {
        t.Fatalf("gagal membuat folder stage: %v", err)
    }
    if err := os.WriteFile(target, []byte("<?php // OLD_ADMINER"), 0o644); err != nil {
        t.Fatalf("gagal menulis target lama: %v", err)
    }
    if err := os.WriteFile(staged, []byte("<?php // NEW_ADMINER"), 0o644); err != nil {
        t.Fatalf("gagal menulis staged: %v", err)
    }

    failSecondRename := func(src, dst string) error {
        if src == staged && dst == target {
            return errors.New("simulated swap failure")
        }
        return os.Rename(src, dst)
    }

    if err := swapFileSafely(staged, target, failSecondRename); err == nil {
        t.Fatalf("swapFileSafely seharusnya mengembalikan error saat rename staged gagal")
    }

    got, err := os.ReadFile(target)
    if err != nil || string(got) != "<?php // OLD_ADMINER" {
        t.Fatalf("rollback gagal memulihkan adminer.php lama: %q (%v)", string(got), err)
    }
}