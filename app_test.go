//go:build windows

package main

import (
    "archive/zip"
    "bytes"
    "context"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "errors"
    "net"
    "net/http"
    "net/http/httptest"
    "net/url"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "havenamp/internal/config"
    "havenamp/internal/core"
    "havenamp/internal/drivers"
    "havenamp/internal/installer"
    "havenamp/internal/project"
    "havenamp/internal/runtimecontrol"
    "havenamp/internal/sys"
    "havenamp/internal/updater"
    "havenamp/internal/vhost"
)

func TestAppDashboardProjectsAndLogsIntegration(t *testing.T) {
    baseDir := t.TempDir()
    runtimeRoot := filepath.Join(baseDir, "runtime")

    adminerDir := filepath.Join(runtimeRoot, "bin", "adminer")
    if err := os.MkdirAll(adminerDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder adminer uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php // stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub adminer.php: %v", err)
    }

    app := newAppWithRuntimeRoot(runtimeRoot)
    app.runHostsHelper = func(context.Context, string, string, []string) error {
        return vhost.ErrUACCancelled
    }

    dash, err := app.GetDashboardState()
    if err != nil {
        t.Fatalf("GetDashboardState gagal: %v", err)
    }
    if len(dash.Services) != 3 {
        t.Fatalf("seharusnya ada 3 layanan inti (nginx, php, mysql), dapat %d", len(dash.Services))
    }
    if dash.Ready {
        t.Fatalf("dashboard seharusnya belum Ready saat binary runtime kosong")
    }

    dbInfo, err := app.GetDatabaseInfo()
    if err != nil || !dbInfo.AdminerAvailable || dbInfo.AdminerDomain != "db.test" {
        t.Fatalf("GetDatabaseInfo Adminer tidak sesuai: %+v (%v)", dbInfo, err)
    }

    projectDir := filepath.Join(baseDir, "projects", "portal-uks")
    if err := os.MkdirAll(filepath.Join(projectDir, "public"), 0o755); err != nil {
        t.Fatalf("gagal membuat folder proyek uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(projectDir, "artisan"), []byte("#!/usr/bin/env php\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat artisan uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(projectDir, "public", "index.php"), []byte("<?php echo 'hi';"), 0o644); err != nil {
        t.Fatalf("gagal membuat public/index.php uji: %v", err)
    }

    addRes, err := app.AddProject(projectDir, "")
    if err != nil {
        t.Fatalf("AddProject gagal: %v", err)
    }
    if addRes.Project == nil || addRes.Project.Domain != "portal-uks.test" || addRes.Project.Framework != "laravel" {
        t.Fatalf("hasil AddProject tidak sesuai: %+v", addRes.Project)
    }

    if _, err := app.StartProjectShare(addRes.Project.ID); err == nil {
        t.Fatalf("StartProjectShare seharusnya gagal saat Nginx belum berjalan")
    }
    if shareSt, err := app.GetShareStatus(); err != nil || shareSt.ActiveCount != 0 {
        t.Fatalf("GetShareStatus tidak sesuai: %+v (%v)", shareSt, err)
    }

    vhostFile := filepath.Join(runtimeRoot, "etc", "nginx", "sites-enabled", "auto.portal-uks.test.conf")
    if _, err := os.Stat(vhostFile); err != nil {
        t.Fatalf("file vhost %s seharusnya terbentuk: %v", vhostFile, err)
    }

    adminerVHost := filepath.Join(runtimeRoot, "etc", "nginx", "sites-enabled", "auto.db.test.conf")
    if _, err := os.Stat(adminerVHost); err != nil {
        t.Fatalf("vhost Adminer %s seharusnya otomatis terbentuk: %v", adminerVHost, err)
    }
    if _, err := os.Stat(filepath.Join(adminerDir, "index.php")); err != nil {
        t.Fatalf("peluncur index.php Adminer seharusnya otomatis terbentuk: %v", err)
    }

    sslRes, err := app.ToggleProjectSSL(addRes.Project.ID, true)
    if err != nil {
        t.Fatalf("ToggleProjectSSL(true) gagal: %v", err)
    }
    if sslRes.Project == nil || !sslRes.Project.SSLEnabled {
        t.Fatalf("proyek seharusnya berstatus SSLEnabled=true")
    }

    certFile := filepath.Join(runtimeRoot, "etc", "ssl", "portal-uks.test.crt")
    if _, err := os.Stat(certFile); err != nil {
        t.Fatalf("sertifikat domain %s seharusnya terbentuk: %v", certFile, err)
    }
    vhostRaw, err := os.ReadFile(vhostFile)
    if err != nil || !strings.Contains(string(vhostRaw), "listen 127.0.0.1:443 ssl;") {
        t.Fatalf("vhost HTTPS belum memuat listen SSL:\n%s", string(vhostRaw))
    }

    movedDir := filepath.Join(baseDir, "moved", "portal-uks-v2")
    if err := os.MkdirAll(movedDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder relokasi: %v", err)
    }
    relocRes, err := app.RelocateProject(addRes.Project.ID, movedDir)
    if err != nil {
        t.Fatalf("RelocateProject gagal: %v", err)
    }
    if relocRes.Project.RootPath != movedDir {
        t.Fatalf("RootPath setelah relokasi tidak cocok: %s", relocRes.Project.RootPath)
    }

    logFile := filepath.Join(runtimeRoot, "logs", "nginx-error.log")
    if err := os.MkdirAll(filepath.Dir(logFile), 0o755); err != nil {
        t.Fatalf("gagal membuat folder logs: %v", err)
    }
    if err := os.WriteFile(logFile, []byte("err-1\nerr-2\n"), 0o644); err != nil {
        t.Fatalf("gagal menulis log uji: %v", err)
    }

    logContent, err := app.ReadLog("nginx-error", 10)
    if err != nil || len(logContent.Lines) != 2 {
        t.Fatalf("ReadLog tidak sesuai: %+v (%v)", logContent, err)
    }
    if err := app.ClearLog("nginx-error"); err != nil {
        t.Fatalf("ClearLog gagal: %v", err)
    }

    if _, err := app.RemoveProject(addRes.Project.ID); err != nil {
        t.Fatalf("RemoveProject gagal: %v", err)
    }
    if _, err := os.Stat(vhostFile); !os.IsNotExist(err) {
        t.Fatalf("file vhost seharusnya terhapus setelah RemoveProject")
    }
}

func TestAppUpdateSettingsRewritesConfigsAndValidatesPorts(t *testing.T) {
    baseDir := t.TempDir()
    runtimeRoot := filepath.Join(baseDir, "runtime")

    // Siapkan stub binary Nginx, MySQL, dan Adminer agar WriteConfig ikut teruji.
    for _, dir := range []string{
        filepath.Join(runtimeRoot, "bin", "nginx"),
        filepath.Join(runtimeRoot, "bin", "mysql", "bin"),
        filepath.Join(runtimeRoot, "bin", "adminer"),
    } {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder stub: %v", err)
        }
    }
    _ = os.WriteFile(filepath.Join(runtimeRoot, "bin", "nginx", "nginx.exe"), []byte("stub"), 0o644)
    _ = os.WriteFile(filepath.Join(runtimeRoot, "bin", "mysql", "bin", "mysqld.exe"), []byte("stub"), 0o644)
    _ = os.WriteFile(filepath.Join(runtimeRoot, "bin", "adminer", "adminer.php"), []byte("<?php"), 0o644)

    app := newAppWithRuntimeRoot(runtimeRoot)

    // Port bentrok harus ditolak sebelum mengubah file konfigurasi apa pun.
    if _, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:       80,
        HTTPSPort:      80,
        MySQLPort:      3306,
        PHPCGIBasePort: 9001,
        PHPPoolWorkers: 4,
        SyncUserPath:   true,
        MinimizeToTray: true,
    }); err == nil {
        t.Fatalf("UpdateSettings dengan bentrok HTTP/HTTPS seharusnya mengembalikan error")
    }

    res, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:       8081,
        HTTPSPort:      8443,
        MySQLPort:      3307,
        PHPCGIBasePort: 9101,
        PHPPoolWorkers: 2,
        SyncUserPath:   true,
        MinimizeToTray: false,
    })
    if err != nil {
        t.Fatalf("UpdateSettings valid gagal: %v", err)
    }
    if res.Config.Ports.HTTP != 8081 || res.Config.Ports.MySQL != 3307 || res.Config.PHPPoolWorkers != 2 {
        t.Fatalf("konfigurasi hasil UpdateSettings tidak cocok: %+v", res.Config)
    }

    nginxConf, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "nginx", "nginx.conf"))
    if err != nil || !strings.Contains(string(nginxConf), "listen       127.0.0.1:8081 default_server;") ||
        !strings.Contains(string(nginxConf), "server 127.0.0.1:9102") {
        t.Fatalf("nginx.conf belum diperbarui dengan port baru:\n%s", string(nginxConf))
    }

    myIni, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "mysql", "my.ini"))
    if err != nil || !strings.Contains(string(myIni), "port=3307") {
        t.Fatalf("my.ini belum diperbarui dengan port=3307:\n%s", string(myIni))
    }

    adminerVHost, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "nginx", "sites-enabled", "auto.db.test.conf"))
    if err != nil || !strings.Contains(string(adminerVHost), "listen 127.0.0.1:8081;") {
        t.Fatalf("vhost Adminer belum diperbarui ke port 8081:\n%s", string(adminerVHost))
    }

    // Pastikan RunHealthCheck mengembalikan laporan lengkap tanpa panic.
    health, err := app.RunHealthCheck()
    if err != nil || len(health.Items) < 8 {
        t.Fatalf("RunHealthCheck gagal atau tidak lengkap: %+v (%v)", health, err)
    }
}

func TestAppUpdateSettingsMemoryProfileRewritesConfigsAndPreservesWorkers(t *testing.T) {
    baseDir := t.TempDir()
    runtimeRoot := filepath.Join(baseDir, "runtime")

    for _, dir := range []string{
        filepath.Join(runtimeRoot, "bin", "nginx"),
        filepath.Join(runtimeRoot, "bin", "mysql", "bin"),
        filepath.Join(runtimeRoot, "bin", "adminer"),
    } {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder stub: %v", err)
        }
    }
    _ = os.WriteFile(filepath.Join(runtimeRoot, "bin", "nginx", "nginx.exe"), []byte("stub"), 0o644)
    _ = os.WriteFile(filepath.Join(runtimeRoot, "bin", "mysql", "bin", "mysqld.exe"), []byte("stub"), 0o644)
    _ = os.WriteFile(filepath.Join(runtimeRoot, "bin", "adminer", "adminer.php"), []byte("<?php"), 0o644)

    app := newAppWithRuntimeRoot(runtimeRoot)

    res, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:       80,
        HTTPSPort:      443,
        MySQLPort:      3306,
        PHPCGIBasePort: 9001,
        PHPPoolWorkers: 4,
        MemoryProfile:  config.MemoryProfileLow,
        SyncUserPath:   true,
        MinimizeToTray: true,
    })
    if err != nil {
        t.Fatalf("UpdateSettings ke low gagal: %v", err)
    }
    if res.Config.MemoryProfile != config.MemoryProfileLow {
        t.Fatalf("MemoryProfile hasil UpdateSettings = %q, harap %q", res.Config.MemoryProfile, config.MemoryProfileLow)
    }
    if res.Config.PHPPoolWorkers != 4 {
        t.Fatalf("PHPPoolWorkers tersimpan tidak boleh tertimpa, dapat %d harap 4", res.Config.PHPPoolWorkers)
    }

    myIniRaw, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "mysql", "my.ini"))
    if err != nil {
        t.Fatalf("gagal membaca my.ini: %v", err)
    }
    myIni := string(myIniRaw)
    for _, expected := range []string{
        "innodb_buffer_pool_size=48M",
        "max_connections=32",
        "table_open_cache=128",
        "table_definition_cache=256",
        "tmp_table_size=32M",
        "max_heap_table_size=32M",
        "loose-temptable_max_ram=32M",
    } {
        if !strings.Contains(myIni, expected) {
            t.Fatalf("my.ini mode low tidak memuat %q:\n%s", expected, myIni)
        }
    }

    nginxConfRaw, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "nginx", "nginx.conf"))
    if err != nil {
        t.Fatalf("gagal membaca nginx.conf: %v", err)
    }
    nginxConf := string(nginxConfRaw)
    for _, expected := range []string{"server 127.0.0.1:9001", "server 127.0.0.1:9002"} {
        if !strings.Contains(nginxConf, expected) {
            t.Fatalf("nginx.conf mode low tidak memuat %q:\n%s", expected, nginxConf)
        }
    }
    for _, forbidden := range []string{"server 127.0.0.1:9003", "server 127.0.0.1:9004"} {
        if strings.Contains(nginxConf, forbidden) {
            t.Fatalf("nginx.conf mode low tidak boleh memuat %q:\n%s", forbidden, nginxConf)
        }
    }

    // Pemanggil lama tanpa memoryProfile tidak boleh mereset profil aktif.
    legacyRes, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:       80,
        HTTPSPort:      443,
        MySQLPort:      3306,
        PHPCGIBasePort: 9001,
        PHPPoolWorkers: 4,
        SyncUserPath:   true,
        MinimizeToTray: true,
    })
    if err != nil {
        t.Fatalf("UpdateSettings tanpa memoryProfile gagal: %v", err)
    }
    if legacyRes.Config.MemoryProfile != config.MemoryProfileLow {
        t.Fatalf("pemanggil tanpa memoryProfile mereset profil menjadi %q", legacyRes.Config.MemoryProfile)
    }

    // ResetDefaultSettings mengembalikan profil ke balanced dan membuka 4 worker kembali.
    resetRes, err := app.ResetDefaultSettings()
    if err != nil {
        t.Fatalf("ResetDefaultSettings gagal: %v", err)
    }
    if resetRes.Config.MemoryProfile != config.MemoryProfileBalanced || resetRes.Config.PHPPoolWorkers != 4 {
        t.Fatalf("ResetDefaultSettings tidak mengembalikan default: %+v", resetRes.Config)
    }
    myIniResetRaw, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "mysql", "my.ini"))
    if err != nil {
        t.Fatalf("gagal membaca my.ini setelah reset: %v", err)
    }
    if !strings.Contains(string(myIniResetRaw), "innodb_buffer_pool_size=128M") ||
        strings.Contains(string(myIniResetRaw), "loose-temptable_max_ram=32M") {
        t.Fatalf("my.ini setelah reset belum kembali ke balanced:\n%s", string(myIniResetRaw))
    }
    nginxResetRaw, err := os.ReadFile(filepath.Join(runtimeRoot, "etc", "nginx", "nginx.conf"))
    if err != nil {
        t.Fatalf("gagal membaca nginx.conf setelah reset: %v", err)
    }
    if !strings.Contains(string(nginxResetRaw), "server 127.0.0.1:9004") {
        t.Fatalf("nginx.conf setelah reset belum memulihkan 4 worker:\n%s", string(nginxResetRaw))
    }
}

func TestAppInstallBinaryZipActivatesPHPVersion(t *testing.T) {
    baseDir := t.TempDir()
    runtimeRoot := filepath.Join(baseDir, "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    zipPath := filepath.Join(baseDir, "php-8.4.7-nts-Win32-vs17-x64.zip")
    out, err := os.Create(zipPath)
    if err != nil {
        t.Fatalf("gagal membuat zip PHP uji: %v", err)
    }
    zw := zip.NewWriter(out)
    for name, body := range map[string]string{
        "php.exe":               "cli",
        "php-cgi.exe":           "cgi",
        "php.ini-development":   "[PHP]\r\n;extension_dir = \"ext\"\r\n;extension=pdo_mysql\r\n",
        "ext/php_pdo_mysql.dll": "dll",
        "dev/php8.lib":          "skip",
    } {
        w, err := zw.Create(name)
        if err != nil {
            t.Fatalf("gagal menambah %s ke zip: %v", name, err)
        }
        _, _ = w.Write([]byte(body))
    }
    _ = zw.Close()
    _ = out.Close()

    res, err := app.InstallBinaryZip(zipPath, true)
    if err != nil {
        t.Fatalf("InstallBinaryZip gagal: %v", err)
    }
    if !res.Activated || res.VersionName != "php-8.4.7" {
        t.Fatalf("hasil InstallBinaryZip tidak sesuai: %+v", res)
    }

    modState, err := app.GetModulesState()
    if err != nil {
        t.Fatalf("GetModulesState gagal: %v", err)
    }
    if modState.ActivePHPVersion != "php-8.4.7" {
        t.Fatalf("ActivePHPVersion seharusnya php-8.4.7, dapat %q", modState.ActivePHPVersion)
    }

    // Jika ActivePHPVersion masih kosong, activateAfterInstall=false tetap mengaktifkan otomatis,
    // dan syncUpdatedPHP pada paket Full menyelaraskan junction + php.ini.
    runtimeRoot2 := filepath.Join(baseDir, "runtime-auto")
    app2 := newAppWithRuntimeRoot(runtimeRoot2)
    res2, err := app2.InstallBinaryZip(zipPath, false)
    if err != nil || !res2.Activated {
        t.Fatalf("InstallBinaryZip(false) saat ActivePHPVersion kosong seharusnya otomatis aktif: %+v (%v)", res2, err)
    }

    runtimeRoot3 := filepath.Join(baseDir, "runtime-full")
    app3 := newAppWithRuntimeRoot(runtimeRoot3)
    phpFullDir := filepath.Join(runtimeRoot3, "bin", "php", "php-8.4.8")
    if err := os.MkdirAll(phpFullDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder PHP full uji: %v", err)
    }
    _ = os.WriteFile(filepath.Join(phpFullDir, "php-cgi.exe"), []byte("cgi"), 0o644)
    _ = os.WriteFile(filepath.Join(phpFullDir, "php.ini-development"), []byte("[PHP]\r\nupload_max_filesize = 2M\r\n"), 0o644)

    snap, err := app3.snapshot()
    if err != nil {
        t.Fatalf("snapshot app3 gagal: %v", err)
    }
    cfgCopy := snap.cfg
    stagedFull := &updater.StagedPackage{
        Kind:       updater.PackageKindFull,
        HasCoreExe: true,
        Components: []updater.ComponentKind{updater.ComponentPHP},
        PHPVersion: "php-8.4.8",
    }
    if err := app3.syncUpdatedPHP(stagedFull, snap.paths, &cfgCopy, snap.php); err != nil {
        t.Fatalf("syncUpdatedPHP pada paket Full gagal: %v", err)
    }
    if _, err := os.Stat(filepath.Join(snap.paths.PHPCurrentDir(), "php.ini")); err != nil {
        t.Fatalf("syncUpdatedPHP seharusnya membuat junction current dan php.ini: %v", err)
    }
    if cfgCopy.ActivePHPVersion != "php-8.4.8" {
        t.Fatalf("ActivePHPVersion setelah syncUpdatedPHP seharusnya php-8.4.8, dapat %q", cfgCopy.ActivePHPVersion)
    }
}

func TestAppMinimizeToTrayPreferencePersistence(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    if err := app.SetMinimizeToTray(false); err != nil {
        t.Fatalf("SetMinimizeToTray(false) gagal: %v", err)
    }

    reloaded := newAppWithRuntimeRoot(runtimeRoot)
    dash, err := reloaded.GetDashboardState()
    if err != nil {
        t.Fatalf("GetDashboardState gagal: %v", err)
    }
    if dash.Config.MinimizeToTray {
        t.Fatalf("MinimizeToTray seharusnya tersimpan sebagai false")
    }

    if err := reloaded.SetMinimizeToTray(true); err != nil {
        t.Fatalf("SetMinimizeToTray(true) gagal: %v", err)
    }
}

func TestAppUIReadsNonBlockingWhileOpMuHeld(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    locked := make(chan struct{})
    done := make(chan struct{})
    go func() {
        app.opMu.Lock()
        close(locked)
        time.Sleep(350 * time.Millisecond)
        app.opMu.Unlock()
        close(done)
    }()

    <-locked

    start := time.Now()
    dash, err := app.GetDashboardState()
    elapsed := time.Since(start)
    if err != nil {
        t.Fatalf("GetDashboardState gagal saat opMu ditahan: %v", err)
    }
    if len(dash.Services) != 3 {
        t.Fatalf("jumlah layanan tidak sesuai: %d", len(dash.Services))
    }
    if elapsed >= 15*time.Millisecond {
        t.Fatalf("GetDashboardState terblokir oleh opMu terlalu lama: %v (batas < 15ms)", elapsed)
    }

    if _, err := app.GetSettings(); err != nil {
        t.Fatalf("GetSettings gagal: %v", err)
    }
    if _, err := app.ListProjects(); err != nil {
        t.Fatalf("ListProjects gagal: %v", err)
    }
    if _, err := app.GetDatabaseInfo(); err != nil {
        t.Fatalf("GetDatabaseInfo gagal: %v", err)
    }
    if sources := app.GetLogSources(); len(sources) == 0 {
        t.Fatalf("GetLogSources kosong")
    }
    if _, err := app.GetShareStatus(); err != nil {
        t.Fatalf("GetShareStatus gagal: %v", err)
    }
    if quick, err := app.GetPHPQuickConfig(); err != nil || quick.UploadMaxFilesize != "64M" {
        t.Fatalf("GetPHPQuickConfig gagal atau terblokir saat opMu ditahan: %+v (%v)", quick, err)
    }
    if _, statErr := os.Stat(filepath.Join(runtimeRoot, "bin", "php", "current", "php.ini")); !os.IsNotExist(statErr) {
        t.Fatalf("GetPHPQuickConfig adalah operasi baca dan tidak boleh menulis php.ini ke disk")
    }
    app.ShowWindow()
    if app.beforeClose(context.Background()) {
        t.Fatalf("beforeClose tanpa tray seharusnya mengembalikan false")
    }

    <-done
}

func TestSecurityValidateExternalURLAndOpenFolderInExplorer(t *testing.T) {
    app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))

    for _, valid := range []string{"http://example.com", "https://example.com/path?x=1", "HTTPS://localhost:8080"} {
        if _, err := validateExternalURL(valid); err != nil {
            t.Fatalf("URL valid %q ditolak: %v", valid, err)
        }
    }
    for _, invalid := range []string{"", "javascript:alert(1)", "file:///C:/Windows/calc.exe", "https:///nohost", "http://:8080", "ftp://example.com"} {
        if err := app.OpenExternalURL(invalid); err == nil {
            t.Fatalf("OpenExternalURL seharusnya menolak %q", invalid)
        }
    }

    filePath := filepath.Join(t.TempDir(), "not-a-dir.exe")
    if err := os.WriteFile(filePath, []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat file uji: %v", err)
    }
    if err := app.OpenFolderInExplorer(filePath); err == nil {
        t.Fatalf("OpenFolderInExplorer seharusnya menolak path file biasa")
    }
    if err := app.OpenFolderInExplorer(filepath.Join(t.TempDir(), "missing")); err == nil {
        t.Fatalf("OpenFolderInExplorer seharusnya menolak path yang tidak ada")
    }
    for _, unc := range []string{`\\127.0.0.1\c$`, `//127.0.0.1/c$`, `\\?\UNC\server\share`} {
        if err := app.OpenFolderInExplorer(unc); err == nil {
            t.Fatalf("OpenFolderInExplorer seharusnya menolak path UNC %q", unc)
        }
    }

    ln, err := net.Listen("tcp", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal membuka listener uji: %v", err)
    }
    defer func() { _ = ln.Close() }()
    if err := app.FreeConflictingPort(ln.Addr().(*net.TCPAddr).Port); err == nil {
        t.Fatalf("FreeConflictingPort seharusnya menolak mematikan PID milik HavenAMP sendiri")
    }

    // Pastikan entri projects.json lawas/manipulasi dengan domain db.test ditolak saat share publik.
    tamperedProjects := filepath.Join(app.paths.Root, "config", "projects.json")
    _ = os.MkdirAll(filepath.Dir(tamperedProjects), 0o755)
    _ = os.WriteFile(tamperedProjects, []byte(`{"projects":[{"id":"legacy-db","name":"db","domain":"db.test","rootPath":"C:\\tmp","documentRoot":"C:\\tmp","framework":"php"}]}`), 0o644)
    reloadedApp := newAppWithRuntimeRoot(app.paths.Root)
    if _, err := reloadedApp.StartProjectShareWithProvider("legacy-db", "cloudflare"); err == nil || !strings.Contains(err.Error(), "dicadangkan") {
        t.Fatalf("StartProjectShareWithProvider seharusnya menolak domain db.test, dapat: %v", err)
    }
}

func TestAppV130ProjectDevToolsPHPQuickAndSafeCreate(t *testing.T) {
    baseDir := t.TempDir()
    runtimeRoot := filepath.Join(baseDir, "runtime")

    // Siapkan PHP stub agar php.ini bisa diinisialisasi dan diuji.
    phpVerDir := filepath.Join(runtimeRoot, "bin", "php", "php-8.4.7")
    if err := os.MkdirAll(phpVerDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder PHP stub: %v", err)
    }
    _ = os.WriteFile(filepath.Join(phpVerDir, "php.exe"), []byte("cli"), 0o644)
    _ = os.WriteFile(filepath.Join(phpVerDir, "php-cgi.exe"), []byte("cgi"), 0o644)
    _ = os.WriteFile(filepath.Join(phpVerDir, "php.ini-development"), []byte("[PHP]\r\n; penting\r\nupload_max_filesize = 2M\r\npost_max_size = 8M\r\nmemory_limit = 128M\r\ndisplay_errors = Off\r\n"), 0o644)

    app := newAppWithRuntimeRoot(runtimeRoot)
    app.runHostsHelper = func(context.Context, string, string, []string) error {
        return vhost.ErrUACCancelled
    }

    if _, err := sys.SwitchPHPVersion(filepath.Join(runtimeRoot, "bin", "php"), "php-8.4.7"); err != nil {
        t.Fatalf("SwitchPHPVersion gagal: %v", err)
    }

    // 1. GetPHPQuickConfig & UpdatePHPQuickConfig
    quickCfg, err := app.GetPHPQuickConfig()
    if err != nil {
        t.Fatalf("GetPHPQuickConfig gagal: %v", err)
    }
    if quickCfg.UploadMaxFilesize != "64M" || quickCfg.PostMaxSize != "64M" {
        t.Fatalf("default PHPQuickConfig tidak sesuai dev defaults: %+v", quickCfg)
    }

    updatedQuick, err := app.UpdatePHPQuickConfig(sys.PHPQuickConfig{
        UploadMaxFilesize: "256M",
        MemoryLimit:       "512M",
        DisplayErrors:     true,
    })
    if err != nil {
        t.Fatalf("UpdatePHPQuickConfig gagal: %v", err)
    }
    if updatedQuick.PostMaxSize != "256M" || !updatedQuick.DisplayErrors {
        t.Fatalf("UpdatePHPQuickConfig hasil tidak sinkron: %+v", updatedQuick)
    }
    if _, err := app.UpdatePHPQuickConfig(sys.PHPQuickConfig{
        UploadMaxFilesize: "256M\nevil=1",
        MemoryLimit:       "512M",
    }); err == nil {
        t.Fatalf("UpdatePHPQuickConfig seharusnya menolak nilai injeksi newline")
    }

    // 2. Security boundary: OpenProjectTerminal & OpenProjectInVSCode menolak input tidak terdaftar
    unregisteredDir := filepath.Join(baseDir, "outside-project")
    if err := os.MkdirAll(unregisteredDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder luar: %v", err)
    }
    if res := app.OpenProjectTerminal(unregisteredDir); res.Success {
        t.Fatalf("OpenProjectTerminal seharusnya menolak folder/ID yang belum terdaftar di registry")
    }
    if err := app.OpenProjectInVSCode(unregisteredDir); err == nil {
        t.Fatalf("OpenProjectInVSCode seharusnya menolak folder yang belum terdaftar di registry")
    }

    // 3. CreateProject starter + auto-DB saat MySQL belum terpasang -> warning jujur tanpa merusak proyek
    projectsParent := filepath.Join(baseDir, "www")
    res, err := app.CreateProject(project.CreateRequest{
        Name:      "toko-baru",
        Template:  "starter",
        ParentDir: projectsParent,
        CreateDB:  true,
        DBName:    "toko_baru",
    })
    if err != nil {
        t.Fatalf("CreateProject starter gagal: %v", err)
    }
    if res.Project.Domain != "toko-baru.test" || res.DBCreated {
        t.Fatalf("hasil CreateProject starter tidak sesuai: %+v", res)
    }
    if len(res.Warnings) == 0 {
        t.Fatalf("seharusnya ada warning jujur ketika auto-DB gagal saat MySQL belum terpasang")
    }
    if _, err := os.Stat(filepath.Join(projectsParent, "toko-baru", "index.php")); err != nil {
        t.Fatalf("index.php starter tidak terbentuk: %v", err)
    }

    // Path traversal / nama tidak valid ditolak
    if _, err := app.CreateProject(project.CreateRequest{
        Name:      "../evil",
        Template:  "empty",
        ParentDir: projectsParent,
    }); err == nil {
        t.Fatalf("CreateProject seharusnya menolak nama proyek dengan path traversal")
    }

    // 4. IsRootCATrusted() tidak panic dan mengembalikan bool deterministik
    if app.IsRootCATrusted() {
        t.Fatalf("IsRootCATrusted seharusnya false untuk CA yang belum terpasang")
    }

    // Pastikan app.json tetap valid setelah seluruh operasi parsial
    if _, err := app.GetSettings(); err != nil {
        t.Fatalf("GetSettings gagal setelah rangkaian CreateProject: %v", err)
    }
}

func TestApplyUpdateAssetLockSplitCanonicalURLAndCachedHelper(t *testing.T) {
    baseDir := t.TempDir()
    runtimeRoot := filepath.Join(baseDir, "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    // Siapkan paket ZIP komponen Adminer valid untuk diunduh dan di-stage.
    var zipBuf bytes.Buffer
    zw := zip.NewWriter(&zipBuf)
    w, err := zw.Create("runtime/bin/adminer/adminer.php")
    if err != nil {
        t.Fatalf("zw.Create: %v", err)
    }
    if _, err := w.Write([]byte("<?php // updated adminer")); err != nil {
        t.Fatalf("zw.Write: %v", err)
    }
    if err := zw.Close(); err != nil {
        t.Fatalf("zw.Close: %v", err)
    }
    zipPayload := zipBuf.Bytes()
    sum := sha256.Sum256(zipPayload)
    zipHash := hex.EncodeToString(sum[:])
    const assetName = "HavenAMP-adminer-5.2.0.zip"
    manifestBody := zipHash + "  " + assetName + "\n"

    inDownload := make(chan struct{})
    releaseDownload := make(chan struct{})

    var srv *httptest.Server
    srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
        switch r.URL.Path {
        case "/latest":
            rw.Header().Set("Content-Type", "application/json")
            _ = json.NewEncoder(rw).Encode(map[string]any{
                "tag_name": "v1.4.2",
                "assets": []map[string]any{
                    {
                        "name":                 assetName,
                        "browser_download_url": srv.URL + "/canonical/" + assetName,
                        "size":                 len(zipPayload),
                    },
                    {
                        "name":                 "checksums.sha256",
                        "browser_download_url": srv.URL + "/checksums.sha256",
                        "size":                 len(manifestBody),
                    },
                },
            })
        case "/checksums.sha256":
            _, _ = rw.Write([]byte(manifestBody))
        case "/canonical/" + assetName:
            select {
            case <-inDownload:
            default:
                close(inDownload)
            }
            <-releaseDownload
            _, _ = rw.Write(zipPayload)
        default:
            http.NotFound(rw, r)
        }
    }))
    defer srv.Close()

    app.updateClientFn = func() *updater.Client {
        c := updater.NewClient("1.4.1")
        c.ReleaseAPIURL = srv.URL + "/latest"
        c.AllowHTTP = true
        c.AllowedHosts = []string{"127.0.0.1"}
        return c
    }

    // 1. URL non-kanonis (meski host 127.0.0.1 diizinkan) wajib ditolak sebelum mengunduh.
    if _, err := app.ApplyUpdateAsset(assetName, srv.URL+"/spoofed/"+assetName); err == nil || !strings.Contains(err.Error(), "URL unduhan tidak cocok") {
        t.Fatalf("ApplyUpdateAsset seharusnya menolak URL non-kanonis, dapat: %v", err)
    }

    // 2. Selama fase jaringan/unduhan berlangsung, a.opMu TIDAK ditahan namun updateMu menolak unduhan ganda.
    resCh := make(chan error, 1)
    go func() {
        _, applyErr := app.ApplyUpdateAsset(assetName, srv.URL+"/canonical/"+assetName)
        resCh <- applyErr
    }()

    select {
    case <-inDownload:
    case <-time.After(5 * time.Second):
        t.Fatal("unduhan kanonis tidak dimulai dalam batas waktu")
    }

    if !app.opMu.TryLock() {
        close(releaseDownload)
        t.Fatal("a.opMu seharusnya TIDAK ditahan selama fase unduhan jaringan ApplyUpdateAsset")
    }
    app.opMu.Unlock()

    if _, dupErr := app.ApplyUpdateAsset(assetName, srv.URL+"/canonical/"+assetName); dupErr == nil {
        close(releaseDownload)
        t.Fatal("panggilan ApplyUpdateAsset paralel seharusnya langsung ditolak oleh updateMu.TryLock")
    }

    close(releaseDownload)
    if applyErr := <-resCh; applyErr != nil {
        t.Fatalf("ApplyUpdateAsset kanonis gagal: %v", applyErr)
    }

    // 3. Pastikan syncVHostsAndHosts menggunakan a.cachedHostsHelperPath secara konsisten.
    const cachedFakeHelper = `C:\cached\havenamp-hosts.exe`
    app.hostsHelperPath = cachedFakeHelper
    var gotHelperPath string
    app.runHostsHelper = func(_ context.Context, helperExePath string, _ string, _ []string) error {
        gotHelperPath = helperExePath
        return nil
    }
    syncRes, err := app.SyncAllVHostsAndHosts()
    if err != nil {
        t.Fatalf("SyncAllVHostsAndHosts gagal: %v", err)
    }
    if !syncRes.HostsSynced || gotHelperPath != cachedFakeHelper {
        t.Fatalf("syncVHostsAndHosts tidak memakai cachedHostsHelperPath: got=%q synced=%v", gotHelperPath, syncRes.HostsSynced)
    }
}

func TestAppWindowVisibilityAndSessionLockMatrix(t *testing.T) {
    type visEvent struct {
        name    string
        visible bool
    }

    var mu sync.Mutex
    var emitted []visEvent

    app := &App{
        ctx: context.Background(),
        emitEventFn: func(_ context.Context, eventName string, data ...any) {
            mu.Lock()
            defer mu.Unlock()
            var vis bool
            if len(data) > 0 {
                if payload, ok := data[0].(map[string]bool); ok {
                    vis = payload["visible"]
                }
            }
            emitted = append(emitted, visEvent{name: eventName, visible: vis})
        },
    }

    takeEvents := func() []visEvent {
        mu.Lock()
        defer mu.Unlock()
        out := make([]visEvent, len(emitted))
        copy(out, emitted)
        emitted = nil
        return out
    }

    assertEvents := func(step string, want ...bool) {
        t.Helper()
        got := takeEvents()
        if len(got) != len(want) {
            t.Fatalf("%s: jumlah event=%d (%+v), harap %d (%v)", step, len(got), got, len(want), want)
        }
        for i, ev := range got {
            if ev.name != "havenamp:window-visibility" || ev.visible != want[i] {
                t.Fatalf("%s: event[%d]=%+v, harap visible=%v", step, i, ev, want[i])
            }
        }
    }

    // 1. Visible -> lock -> duplicate lock -> unlock -> duplicate unlock
    app.setSessionLocked(true)
    assertEvents("lock", false)
    app.setSessionLocked(true)
    assertEvents("duplicate lock")
    app.setSessionLocked(false)
    assertEvents("unlock", true)
    app.setSessionLocked(false)
    assertEvents("duplicate unlock")

    // 2. Visible -> hide to tray -> lock -> unlock while hidden (must stay visible=false) -> show
    app.stateMu.Lock()
    app.windowHidden = true
    app.stateMu.Unlock()
    app.syncWindowVisibility()
    assertEvents("hide to tray", false)

    app.setSessionLocked(true)
    assertEvents("lock while hidden")
    app.setSessionLocked(false)
    assertEvents("unlock while hidden must not emit")

    app.stateMu.Lock()
    app.windowHidden = false
    app.stateMu.Unlock()
    app.syncWindowVisibility()
    assertEvents("show after unlock", true)

    // 3. Visible -> lock -> hide to tray -> unlock while hidden -> show
    app.setSessionLocked(true)
    assertEvents("lock before hide", false)
    app.stateMu.Lock()
    app.windowHidden = true
    app.stateMu.Unlock()
    app.syncWindowVisibility()
    assertEvents("hide while locked")
    app.setSessionLocked(false)
    assertEvents("unlock while hidden after lock-then-hide")
    app.stateMu.Lock()
    app.windowHidden = false
    app.stateMu.Unlock()
    app.syncWindowVisibility()
    assertEvents("show after unlock-while-hidden", true)

    // 4. Hidden & locked -> show while still locked -> unlock
    app.setSessionLocked(true)
    assertEvents("lock for show-while-locked", false)
    app.stateMu.Lock()
    app.windowHidden = true
    app.stateMu.Unlock()
    app.syncWindowVisibility()
    assertEvents("hide while locked 2")
    app.stateMu.Lock()
    app.windowHidden = false
    app.stateMu.Unlock()
    app.syncWindowVisibility()
    assertEvents("show while still locked must not emit")
    app.setSessionLocked(false)
    assertEvents("unlock after show-while-locked", true)

    // 5. Nil ctx does not emit or panic; emits once ctx is set while hidden/locked
    nilCtxApp := &App{
        emitEventFn: func(_ context.Context, eventName string, data ...any) {
            mu.Lock()
            defer mu.Unlock()
            var vis bool
            if len(data) > 0 {
                if payload, ok := data[0].(map[string]bool); ok {
                    vis = payload["visible"]
                }
            }
            emitted = append(emitted, visEvent{name: eventName, visible: vis})
        },
    }
    nilCtxApp.setSessionLocked(true)
    nilCtxApp.stateMu.Lock()
    nilCtxApp.windowHidden = true
    nilCtxApp.stateMu.Unlock()
    nilCtxApp.syncWindowVisibility()
    assertEvents("nil ctx emits nothing")

    nilCtxApp.stateMu.Lock()
    nilCtxApp.ctx = context.Background()
    nilCtxApp.stateMu.Unlock()
    nilCtxApp.syncWindowVisibility()
    assertEvents("after ctx set while hidden+locked", false)

    // 6. Concurrent access check (-race)
    var wg sync.WaitGroup
    for g := 0; g < 6; g++ {
        wg.Add(1)
        go func(id int) {
            defer wg.Done()
            for i := 0; i < 40; i++ {
                app.setSessionLocked((i+id)%2 == 0)
                app.stateMu.Lock()
                app.windowHidden = (i % 3) == 0
                app.stateMu.Unlock()
                app.syncWindowVisibility()
            }
        }(g)
    }
    wg.Wait()
    _ = takeEvents()
}

func TestAppBeforeCloseTrimsUIWorkingSetWithCooldown(t *testing.T) {
    var hideCalls atomic.Int32
    var trimCalls atomic.Int32
    trimmedPIDs := make(chan int, 8)

    app := &App{
        ctx:          context.Background(),
        cfg:          config.AppConfig{MinimizeToTray: true},
        tray:         &sys.Tray{},
        emitEventFn:  func(context.Context, string, ...any) {},
        windowHideFn: func(context.Context) { hideCalls.Add(1) },
        trimUIWorkingSetFn: func(rootPID int) int {
            trimCalls.Add(1)
            trimmedPIDs <- rootPID
            return 1
        },
    }

    if !app.beforeClose(context.Background()) {
        t.Fatalf("beforeClose dengan MinimizeToTray=true seharusnya mengembalikan true")
    }
    if hideCalls.Load() != 1 {
        t.Fatalf("windowHideFn seharusnya dipanggil 1 kali, dapat %d", hideCalls.Load())
    }

    select {
    case pid := <-trimmedPIDs:
        if pid != os.Getpid() {
            t.Fatalf("trimUIWorkingSetFn menerima PID %d, harap %d", pid, os.Getpid())
        }
    case <-time.After(2 * time.Second):
        t.Fatal("trimUIWorkingSetAsync tidak terpanggil dalam 2 detik")
    }
    if trimCalls.Load() != 1 {
        t.Fatalf("trimCalls = %d, harap 1", trimCalls.Load())
    }

    // Panggilan ulang < 30s harus tetap menyembunyikan jendela tapi menahan trim (debounce).
    if !app.beforeClose(context.Background()) {
        t.Fatalf("beforeClose kedua seharusnya tetap mengembalikan true")
    }
    if hideCalls.Load() != 2 {
        t.Fatalf("windowHideFn seharusnya dipanggil 2 kali, dapat %d", hideCalls.Load())
    }
    time.Sleep(50 * time.Millisecond)
    if trimCalls.Load() != 1 {
        t.Fatalf("debounce cooldown gagal: trimCalls = %d, harap tetap 1", trimCalls.Load())
    }

    // Simulasikan cooldown > 30s telah lewat dan uji balapan konkuren (-race).
    app.stateMu.Lock()
    app.lastUITrimAt = time.Now().Add(-(uiTrimCooldown + time.Second))
    app.stateMu.Unlock()

    const callers = 8
    var scheduled atomic.Int32
    var wg sync.WaitGroup
    gate := make(chan struct{})
    wg.Add(callers)
    for i := 0; i < callers; i++ {
        go func() {
            defer wg.Done()
            <-gate
            if app.trimUIWorkingSetAsync() {
                scheduled.Add(1)
            }
        }()
    }
    close(gate)
    wg.Wait()

    if scheduled.Load() != 1 {
        t.Fatalf("hanya 1 goroutine boleh melewati cooldown secara konkuren, dapat %d", scheduled.Load())
    }
    select {
    case <-trimmedPIDs:
    case <-time.After(2 * time.Second):
        t.Fatal("trimUIWorkingSetAsync konkuren tidak menjalankan trim")
    }
    if trimCalls.Load() != 2 {
        t.Fatalf("total trimCalls = %d, harap 2", trimCalls.Load())
    }

    app.quitting.Store(true)
    app.stateMu.Lock()
    app.lastUITrimAt = time.Time{}
    app.stateMu.Unlock()
    if app.trimUIWorkingSetAsync() {
        t.Fatal("trimUIWorkingSetAsync seharusnya tidak berjalan saat aplikasi sedang quitting")
    }
}

func TestConfigureWebView2LaunchArgs(t *testing.T) {
    t.Run("balanced profile sets safe default flags when env empty", func(t *testing.T) {
        var gotKey, gotVal string
        cfg := config.DefaultAppConfig()
        cfg.MemoryProfile = config.MemoryProfileBalanced

        applied := configureWebView2LaunchArgs(
            cfg,
            func(string) string { return "" },
            func(k, v string) error {
                gotKey, gotVal = k, v
                return nil
            },
        )
        if !applied {
            t.Fatal("mode balanced dengan env kosong seharusnya mengatur flag Chromium aman")
        }
        if gotKey != webView2AdditionalBrowserArgsEnv || gotVal != defaultWebView2Args {
            t.Fatalf("env mode balanced tidak sesuai: %s=%q", gotKey, gotVal)
        }
        if strings.Contains(gotVal, "--renderer-process-limit=1") {
            t.Fatalf("mode balanced tidak boleh memaksa --renderer-process-limit=1: %q", gotVal)
        }
    })

    t.Run("low profile sets low-memory flags when env empty", func(t *testing.T) {
        var gotKey, gotVal string
        cfg := config.DefaultAppConfig()
        cfg.MemoryProfile = config.MemoryProfileLow

        applied := configureWebView2LaunchArgs(
            cfg,
            func(string) string { return "   " },
            func(k, v string) error {
                gotKey, gotVal = k, v
                return nil
            },
        )
        if !applied {
            t.Fatal("mode low dengan env kosong seharusnya mengatur WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
        }
        if gotKey != webView2AdditionalBrowserArgsEnv || gotVal != lowMemWebView2Args {
            t.Fatalf("env yang diatur tidak sesuai: %s=%q", gotKey, gotVal)
        }
    })

    t.Run("preserves existing user env on all profiles", func(t *testing.T) {
        for _, profile := range []string{config.MemoryProfileBalanced, config.MemoryProfileLow} {
            setenvCalled := false
            cfg := config.DefaultAppConfig()
            cfg.MemoryProfile = profile

            applied := configureWebView2LaunchArgs(
                cfg,
                func(string) string { return "--renderer-process-limit=2" },
                func(string, string) error {
                    setenvCalled = true
                    return nil
                },
            )
            if applied || setenvCalled {
                t.Fatalf("mode %s tidak boleh menimpa env kustom pengguna: applied=%v called=%v", profile, applied, setenvCalled)
            }
        }
    })
}

func TestAppUpdateSettingsLightweightFlagsNoRestartAndReset(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    cur, err := app.GetSettings()
    if err != nil {
        t.Fatalf("GetSettings gagal: %v", err)
    }
    res, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:            cur.Ports.HTTP,
        HTTPSPort:           cur.Ports.HTTPS,
        MySQLPort:           cur.Ports.MySQL,
        PHPCGIBasePort:      cur.Ports.PHPCGIBase,
        PHPPoolWorkers:      cur.PHPPoolWorkers,
        MemoryProfile:       cur.MemoryProfile,
        SyncUserPath:        cur.SyncUserPath,
        MinimizeToTray:      cur.MinimizeToTray,
        StartMinimized:      true,
        AutoStartServices:   true,
        SkipMySQLOnStartAll: true,
    })
    if err != nil {
        t.Fatalf("UpdateSettings gagal: %v", err)
    }
    if len(res.Restarted) != 0 {
        t.Fatalf("perubahan flag perilaku tidak boleh merestart layanan: %+v", res.Restarted)
    }
    if !res.Config.StartMinimized || !res.Config.AutoStartServices || !res.Config.SkipMySQLOnStartAll {
        t.Fatalf("flag perilaku tidak tersimpan pada UpdateSettings: %+v", res.Config)
    }

    reloaded := newAppWithRuntimeRoot(runtimeRoot)
    got, err := reloaded.GetSettings()
    if err != nil {
        t.Fatalf("GetSettings setelah reload gagal: %v", err)
    }
    if !got.StartMinimized || !got.AutoStartServices || !got.SkipMySQLOnStartAll {
        t.Fatalf("flag perilaku tidak bertahan setelah reload app.json: %+v", got)
    }

    resetRes, err := reloaded.ResetDefaultSettings()
    if err != nil {
        t.Fatalf("ResetDefaultSettings gagal: %v", err)
    }
    if resetRes.Config.StartMinimized || resetRes.Config.AutoStartServices || resetRes.Config.SkipMySQLOnStartAll {
        t.Fatalf("ResetDefaultSettings harus mengembalikan seluruh flag Mode Ringan ke false: %+v", resetRes.Config)
    }
}

func TestAppStartHiddenOnDomReadyAndTrayFallback(t *testing.T) {
    type visEvent struct {
        name    string
        visible bool
    }
    var mu sync.Mutex
    var emitted []visEvent
    var showCalls atomic.Int32
    trimmed := make(chan int, 2)

    app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
    app.stateMu.Lock()
    app.cfg.StartMinimized = true
    app.emitEventFn = func(_ context.Context, eventName string, data ...any) {
        mu.Lock()
        defer mu.Unlock()
        vis := false
        if len(data) > 0 {
            if payload, ok := data[0].(map[string]bool); ok {
                vis = payload["visible"]
            }
        }
        emitted = append(emitted, visEvent{name: eventName, visible: vis})
    }
    app.windowShowFn = func(context.Context) {
        showCalls.Add(1)
    }
    app.trimUIWorkingSetFn = func(rootPID int) int {
        trimmed <- rootPID
        return 1
    }
    app.stateMu.Unlock()

    if !app.initialStartHidden() {
        t.Fatal("initialStartHidden harus true saat StartMinimized=true")
    }
    app.stateMu.RLock()
    hiddenBeforeDom := app.windowHidden && app.lastVisibilityHidden
    app.stateMu.RUnlock()
    if !hiddenBeforeDom {
        t.Fatal("initialStartHidden harus menyetel windowHidden dan lastVisibilityHidden ke true")
    }

    app.onDomReady(context.Background())
    mu.Lock()
    gotDom := append([]visEvent(nil), emitted...)
    emitted = nil
    mu.Unlock()
    if len(gotDom) != 1 || gotDom[0].name != "havenamp:window-visibility" || gotDom[0].visible {
        t.Fatalf("onDomReady harus memancarkan havenamp:window-visibility visible=false, dapat: %+v", gotDom)
    }
    select {
    case <-trimmed:
    case <-time.After(2 * time.Second):
        t.Fatal("onDomReady saat windowHidden=true harus memanggil trimUIWorkingSetAsync")
    }

    // Jika tray tersedia, window tetap tersembunyi.
    app.stateMu.Lock()
    app.tray = &sys.Tray{}
    app.stateMu.Unlock()
    if app.ensureVisibleIfTrayUnavailable() || showCalls.Load() != 0 {
        t.Fatal("ensureVisibleIfTrayUnavailable tidak boleh memunculkan jendela saat tray tersedia")
    }

    // Jika tray gagal (nil), fallback harus memanggil ShowWindow secara otomatis.
    app.stateMu.Lock()
    app.tray = nil
    app.stateMu.Unlock()
    if !app.ensureVisibleIfTrayUnavailable() || showCalls.Load() != 1 {
        t.Fatalf("ensureVisibleIfTrayUnavailable harus memanggil ShowWindow saat tray nil (showCalls=%d)", showCalls.Load())
    }
    mu.Lock()
    gotFallback := append([]visEvent(nil), emitted...)
    mu.Unlock()
    if len(gotFallback) != 1 || !gotFallback[0].visible {
        t.Fatalf("fallback ShowWindow harus memancarkan visible=true, dapat: %+v", gotFallback)
    }
}

func TestAppRunPostStartupTasksAutoStartNoDeadlock(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)
    app.stateMu.Lock()
    app.cfg.AutoStartServices = true
    app.stateMu.Unlock()

    done := make(chan struct{})
    go func() {
        app.runPostStartupTasks(context.Background(), app.pm, app.paths)
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(3 * time.Second):
        t.Fatal("runPostStartupTasks dengan AutoStartServices=true mengalami deadlock opMu")
    }
}

func TestAppSkipMySQLOnStartAllAndOnDemandAdminer(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    resAll, err := app.StartAllServices()
    if err != nil {
        t.Fatalf("StartAllServices default gagal: %v", err)
    }
    if len(resAll.Warnings) != 3 {
        t.Fatalf("default StartAllServices tanpa binary harus punya 3 warning, dapat %d: %+v", len(resAll.Warnings), resAll.Warnings)
    }

    app.stateMu.Lock()
    app.cfg.SkipMySQLOnStartAll = true
    app.stateMu.Unlock()

    resSkipped, err := app.StartAllServices()
    if err != nil {
        t.Fatalf("StartAllServices dengan SkipMySQLOnStartAll=true gagal: %v", err)
    }
    if len(resSkipped.Warnings) != 2 {
        t.Fatalf("StartAllServices skip MySQL harus punya 2 warning (PHP & Nginx), dapat %d: %+v", len(resSkipped.Warnings), resSkipped.Warnings)
    }
    for _, w := range resSkipped.Warnings {
        if strings.Contains(w, "MySQL") {
            t.Fatalf("slotWarnings tidak boleh berisi MySQL saat SkipMySQLOnStartAll aktif: %+v", resSkipped.Warnings)
        }
    }

    okSkip := formatStartAllResult(2, nil, true)
    if !okSkip.Success || !strings.Contains(okSkip.Message, "on-demand") {
        t.Fatalf("formatStartAllResult skip MySQL harus Success=true & menyebut on-demand: %+v", okSkip)
    }

    if err := app.StartService("mysql"); err == nil {
        t.Fatal("StartService(\"mysql\") tetap harus mencoba menyalakan MySQL secara individual meski SkipMySQLOnStartAll aktif")
    }

    // Uji OpenAdminer dengan adminer.php stub dan MySQL belum terpasang -> warning jelas & tetap buka db.test tanpa deadlock.
    adminerDir := filepath.Join(app.paths.BinDir, "adminer")
    if err := os.MkdirAll(adminerDir, 0o755); err != nil {
        t.Fatalf("gagal membuat direktori adminer uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php echo 'ok';"), 0o644); err != nil {
        t.Fatalf("gagal menulis adminer.php uji: %v", err)
    }

    var openedURL string
    app.stateMu.Lock()
    app.hostsHelperPath = filepath.Join(app.paths.BinDir, "havenamp-hosts.exe")
    app.runHostsHelper = func(context.Context, string, string, []string) error {
        return vhost.ErrUACCancelled
    }
    app.openURLFn = func(_ context.Context, url string) error {
        openedURL = url
        return nil
    }
    app.stateMu.Unlock()

    adminerRes, err := app.OpenAdminer()
    if err != nil {
        t.Fatalf("OpenAdminer gagal: %v", err)
    }
    if openedURL != "http://db.test" {
        t.Fatalf("OpenAdminer URL = %q, harap http://db.test", openedURL)
    }
    hasMySQLWarn := false
    for _, w := range adminerRes.Warnings {
        if strings.Contains(w, "MySQL") {
            hasMySQLWarn = true
            break
        }
    }
    if !hasMySQLWarn {
        t.Fatalf("OpenAdminer harus memberi warning MySQL bila binary MySQL belum terpasang: %+v", adminerRes.Warnings)
    }
}

type fakeMailpitService struct {
    installed  bool
    running    bool
    port       int
    pid        int
    startCalls int
    stopCalls  int
}

func (f *fakeMailpitService) ID() string          { return "mailpit" }
func (f *fakeMailpitService) DisplayName() string { return "Mailpit" }
func (f *fakeMailpitService) IsInstalled() bool   { return f.installed }
func (f *fakeMailpitService) ValidateBinary() error {
    return nil
}
func (f *fakeMailpitService) InitIfNeeded() error { return nil }
func (f *fakeMailpitService) Start() error {
    f.startCalls++
    f.running = true
    return nil
}
func (f *fakeMailpitService) Stop() error {
    f.stopCalls++
    f.running = false
    return nil
}
func (f *fakeMailpitService) Reload() error { return f.Stop() }
func (f *fakeMailpitService) Status() drivers.ServiceStatus {
    var pids []int
    if f.running && f.pid > 0 {
        pids = []int{f.pid}
    }
    return drivers.ServiceStatus{
        ID:        "mailpit",
        Name:      "Mailpit",
        Installed: f.installed,
        Running:   f.running,
        Port:      f.port,
        PIDs:      pids,
    }
}
func (f *fakeMailpitService) LogFiles() []string { return nil }

func TestAppMailpitOnDemandLifecycleAndSettings(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    // 1. StartAllServices dan GetDashboardState tetap melewati Mailpit (on-demand).
    dash, err := app.GetDashboardState()
    if err != nil {
        t.Fatalf("GetDashboardState gagal: %v", err)
    }
    if len(dash.Services) != 3 {
        t.Fatalf("GetDashboardState.Services harus tetap 3 layanan inti, dapat %d", len(dash.Services))
    }
    for _, id := range dash.MissingBinaries {
        if id == "mailpit" {
            t.Fatalf("MissingBinaries tidak boleh berisi mailpit: %+v", dash.MissingBinaries)
        }
    }

    startAllRes, err := app.StartAllServices()
    if err != nil {
        t.Fatalf("StartAllServices gagal: %v", err)
    }
    if len(startAllRes.Warnings) != 3 {
        t.Fatalf("StartAllServices tanpa binary harus tetap 3 warning (PHP, Nginx, MySQL), dapat %d: %+v", len(startAllRes.Warnings), startAllRes.Warnings)
    }
    for _, w := range startAllRes.Warnings {
        if strings.Contains(strings.ToLower(w), "mailpit") {
            t.Fatalf("StartAllServices tidak boleh menyentuh Mailpit: %+v", startAllRes.Warnings)
        }
    }

    // StartService("mailpit") diarahkan ke MailpitDriver (bukan layanan tak dikenal).
    if err := app.StartService("mailpit"); err == nil || strings.Contains(err.Error(), "tidak dikenali") {
        t.Fatalf("StartService(\"mailpit\") tanpa binary harus gagal karena belum terpasang, dapat: %v", err)
    }

    // 2. Uji StartService("mailpit"), ownServicePIDs(), StopAllServices(), dan restart saat UpdateSettings.
    fake := &fakeMailpitService{installed: true, port: 8025, pid: 42424}
    app.stateMu.Lock()
    app.mailpit = fake
    app.stateMu.Unlock()

    if err := app.StartService("mailpit"); err != nil {
        t.Fatalf("StartService(\"mailpit\") gagal: %v", err)
    }
    if !fake.running || fake.startCalls != 1 {
        t.Fatalf("StartService(\"mailpit\") tidak menyalakan driver: %+v", fake)
    }

    snap, err := app.snapshot()
    if err != nil {
        t.Fatalf("snapshot gagal: %v", err)
    }
    if owned := app.ownServicePIDs(snap.nginx, snap.php, snap.mysql); !owned[42424] {
        t.Fatalf("ownServicePIDs harus menyertakan PID Mailpit aktif (42424): %+v", owned)
    }

    stopRes, err := app.StopAllServices()
    if err != nil || !stopRes.Success {
        t.Fatalf("StopAllServices gagal: %+v (%v)", stopRes, err)
    }
    if fake.running || fake.stopCalls != 1 {
        t.Fatalf("StopAllServices harus menghentikan Mailpit aktif: %+v", fake)
    }

    // Nyalakan kembali Mailpit sebelum mengubah pengaturan agar dihentikan & dibangun ulang.
    if err := app.StartService("mailpit"); err != nil {
        t.Fatalf("StartService(\"mailpit\") ulang gagal: %v", err)
    }
    cur, err := app.GetSettings()
    if err != nil {
        t.Fatalf("GetSettings gagal: %v", err)
    }

    updRes, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:            cur.Ports.HTTP,
        HTTPSPort:           cur.Ports.HTTPS,
        MySQLPort:           cur.Ports.MySQL,
        PHPCGIBasePort:      cur.Ports.PHPCGIBase,
        PHPPoolWorkers:      cur.PHPPoolWorkers,
        MemoryProfile:       cur.MemoryProfile,
        SyncUserPath:        cur.SyncUserPath,
        MinimizeToTray:      cur.MinimizeToTray,
        MailpitSMTPPort:     1026,
        MailpitHTTPPort:     8026,
        MailpitStorageMode:  config.MailpitStorageEphemeral,
        MailpitMaxMessages:  1200,
    })
    if err != nil {
        t.Fatalf("UpdateSettings Mailpit gagal: %v", err)
    }
    if fake.stopCalls != 2 || fake.running {
        t.Fatalf("UpdateSettings saat Mailpit berjalan harus menghentikan driver lama dulu: stopCalls=%d running=%v", fake.stopCalls, fake.running)
    }
    if updRes.Config.MailpitSMTPPort != 1026 ||
        updRes.Config.MailpitHTTPPort != 8026 ||
        updRes.Config.MailpitStorageMode != config.MailpitStorageEphemeral ||
        updRes.Config.MailpitMaxMessages != 1200 {
        t.Fatalf("konfigurasi Mailpit hasil UpdateSettings tidak cocok: %+v", updRes.Config)
    }

    app.stateMu.RLock()
    rebuiltDrv, ok := app.mailpit.(*drivers.MailpitDriver)
    app.stateMu.RUnlock()
    if !ok || rebuiltDrv == nil {
        t.Fatalf("a.mailpit seharusnya dibangun ulang sebagai *drivers.MailpitDriver")
    }
    if ports := rebuiltDrv.Ports(); len(ports) != 2 || ports[0] != 1026 || ports[1] != 8026 {
        t.Fatalf("port driver Mailpit hasil rebuild = %v, harap [1026 8026]", ports)
    }

    // Pemanggil lama yang mengirim field Mailpit nol/kosong tidak boleh mereset konfigurasi Mailpit.
    legacyRes, err := app.UpdateSettings(SettingsPayload{
        HTTPPort:       cur.Ports.HTTP,
        HTTPSPort:      cur.Ports.HTTPS,
        MySQLPort:      cur.Ports.MySQL,
        PHPCGIBasePort: cur.Ports.PHPCGIBase,
        PHPPoolWorkers: cur.PHPPoolWorkers,
        SyncUserPath:   cur.SyncUserPath,
        MinimizeToTray: cur.MinimizeToTray,
    })
    if err != nil {
        t.Fatalf("UpdateSettings tanpa field Mailpit gagal: %v", err)
    }
    if legacyRes.Config.MailpitSMTPPort != 1026 ||
        legacyRes.Config.MailpitHTTPPort != 8026 ||
        legacyRes.Config.MailpitStorageMode != config.MailpitStorageEphemeral ||
        legacyRes.Config.MailpitMaxMessages != 1200 {
        t.Fatalf("UpdateSettings lama mereset konfigurasi Mailpit: %+v", legacyRes.Config)
    }

    // ResetDefaultSettings mengembalikan keempat pengaturan Mailpit ke default.
    resetRes, err := app.ResetDefaultSettings()
    if err != nil {
        t.Fatalf("ResetDefaultSettings gagal: %v", err)
    }
    if resetRes.Config.MailpitSMTPPort != config.DefaultMailpitSMTPPort ||
        resetRes.Config.MailpitHTTPPort != config.DefaultMailpitHTTPPort ||
        resetRes.Config.MailpitStorageMode != config.MailpitStoragePersistent ||
        resetRes.Config.MailpitMaxMessages != config.DefaultMailpitMaxMessages {
        t.Fatalf("ResetDefaultSettings tidak mengembalikan default Mailpit: %+v", resetRes.Config)
    }
}

func TestAppMailpitInstallAndReleaseURL(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    app := newAppWithRuntimeRoot(runtimeRoot)

    if got := app.GetMailpitReleaseURL(); got != installer.MailpitReleasesPageURL {
        t.Fatalf("GetMailpitReleaseURL() = %q, want %q", got, installer.MailpitReleasesPageURL)
    }

    fake := &fakeMailpitService{installed: false, port: 8025, pid: 51515}
    app.stateMu.Lock()
    app.mailpit = fake
    expectedDest := app.paths.MailpitBinary()
    app.installMailpitFn = func(_ context.Context, destBinaryPath string, _ installer.MailpitInstallOptions) (installer.MailpitInstallResult, error) {
        if destBinaryPath != expectedDest {
            t.Fatalf("destBinaryPath = %q, want %q", destBinaryPath, expectedDest)
        }
        return installer.MailpitInstallResult{
            Version:    "v1.24.0",
            BinaryPath: destBinaryPath,
            ReleaseURL: installer.MailpitReleasesPageURL,
        }, nil
    }
    app.stateMu.Unlock()

    // 1. Instalasi baru saat Mailpit belum berjalan tidak memicu stop/start.
    res, err := app.InstallMailpit()
    if err != nil {
        t.Fatalf("InstallMailpit fresh gagal: %v", err)
    }
    if !res.Success || !strings.Contains(res.Message, "v1.24.0") {
        t.Fatalf("hasil InstallMailpit fresh tidak sesuai: %+v", res)
    }
    if fake.stopCalls != 0 || fake.startCalls != 0 {
        t.Fatalf("instalasi fresh tidak boleh memanggil stop/start: stop=%d start=%d", fake.stopCalls, fake.startCalls)
    }

    // 2. Pembaruan saat Mailpit aktif wajib stop dulu sebelum instalasi lalu start ulang.
    fake.installed = true
    fake.running = true
    app.stateMu.Lock()
    app.installMailpitFn = func(_ context.Context, destBinaryPath string, _ installer.MailpitInstallOptions) (installer.MailpitInstallResult, error) {
        if fake.running || fake.stopCalls != 1 {
            t.Fatalf("Mailpit harus dihentikan sebelum swap biner: running=%v stopCalls=%d", fake.running, fake.stopCalls)
        }
        return installer.MailpitInstallResult{
            Version:    "v1.24.1",
            BinaryPath: destBinaryPath,
        }, nil
    }
    app.stateMu.Unlock()

    res2, err := app.InstallMailpit()
    if err != nil {
        t.Fatalf("InstallMailpit saat aktif gagal: %v", err)
    }
    if !res2.Success || !strings.Contains(res2.Message, "v1.24.1") {
        t.Fatalf("hasil InstallMailpit upgrade tidak sesuai: %+v", res2)
    }
    if !fake.running || fake.stopCalls != 1 || fake.startCalls != 1 {
        t.Fatalf("Mailpit seharusnya dihentikan lalu dinyalakan ulang: running=%v stop=%d start=%d", fake.running, fake.stopCalls, fake.startCalls)
    }

    // 3. Propagasi error saat Mailpit mati dan restart otomatis saat error terjadi dalam kondisi aktif.
    wantErr := errors.New("network failure")
    fake.running = false
    app.stateMu.Lock()
    app.installMailpitFn = func(context.Context, string, installer.MailpitInstallOptions) (installer.MailpitInstallResult, error) {
        return installer.MailpitInstallResult{}, wantErr
    }
    app.stateMu.Unlock()

    if _, err := app.InstallMailpit(); !errors.Is(err, wantErr) {
        t.Fatalf("InstallMailpit gagal saat mati harus mengembalikan %v, dapat %v", wantErr, err)
    }
    if fake.running || fake.startCalls != 1 {
        t.Fatalf("Mailpit tidak boleh menyala setelah error jika awalnya mati: running=%v start=%d", fake.running, fake.startCalls)
    }

    fake.running = true
    if _, err := app.InstallMailpit(); !errors.Is(err, wantErr) {
        t.Fatalf("InstallMailpit gagal saat aktif harus mengembalikan %v, dapat %v", wantErr, err)
    }
    if !fake.running || fake.stopCalls != 2 || fake.startCalls != 2 {
        t.Fatalf("Mailpit harus dinyalakan kembali bila instalasi gagal saat awalnya aktif: running=%v stop=%d start=%d", fake.running, fake.stopCalls, fake.startCalls)
    }
}

func serverPortFromURL(t *testing.T, rawURL string) int {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port <= 0 {
		t.Fatalf("invalid server port in %q: %v", rawURL, err)
	}
	return port
}

func TestAppMailpitStatusMultiInboxAndNoBodyLeak(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	var apiCalls atomic.Int32
	var apiFail atomic.Bool
	bigBody := strings.Repeat("<p>Huge HTML body chunk</p>", 512)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.URL.Path != "/api/v1/messages" || r.URL.Query().Get("limit") != "50" {
			t.Fatalf("unexpected Mailpit API request: %s", r.URL.String())
		}
		if apiFail.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total":  3,
			"unread": 2,
			"messages": []map[string]any{
				{
					"ID":          "m1",
					"Read":        false,
					"HTML":        bigBody,
					"Text":        bigBody,
					"Attachments": []string{"a.pdf", "b.zip"},
					"To": []map[string]string{
						{"Address": "Bob@example.test", "Name": "Bob"},
					},
					"Cc": []map[string]string{
						{"Address": "bob@example.test", "Name": "Bob Dup"},
						{"Address": "carol@example.test", "Name": ""},
					},
				},
				{
					"ID":   "m2",
					"Read": false,
					"To": []map[string]string{
						{"Address": "alice@example.test", "Name": "Alice"},
						{"Address": "bob@example.test", "Name": ""},
					},
				},
				{
					"ID":   "m3",
					"Read": true,
					"Bcc": []map[string]string{
						{"Address": "ALICE@example.test", "Name": "Alice Alt"},
						{"Address": "zoe@example.test", "Name": "Zoe"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	port := serverPortFromURL(t, srv.URL)
	fake := &fakeMailpitService{installed: true, running: false, port: port}
	app.stateMu.Lock()
	app.mailpit = fake
	app.mailpitHTTPClient = srv.Client()
	app.stateMu.Unlock()

	// Saat Mailpit berhenti, GetMailpitStatus tidak boleh memanggil API lokal.
	stoppedSt := app.GetMailpitStatus()
	if !stoppedSt.Installed || stoppedSt.Running || apiCalls.Load() != 0 {
		t.Fatalf("status saat berhenti tidak sesuai: %+v calls=%d", stoppedSt, apiCalls.Load())
	}
	if stoppedSt.WebmailURL != "http://mail.test" || stoppedSt.DirectWebURL != srv.URL {
		t.Fatalf("URL status berhenti tidak sesuai: webmail=%q direct=%q", stoppedSt.WebmailURL, stoppedSt.DirectWebURL)
	}
	if stoppedSt.Recipients == nil || len(stoppedSt.Recipients) != 0 {
		t.Fatalf("Recipients saat berhenti harus slice kosong non-nil: %#v", stoppedSt.Recipients)
	}

	// Saat Mailpit berjalan, agregasi penerima harus case-insensitive dan terurut deterministik.
	fake.running = true
	st := app.GetMailpitStatus()
	if !st.Running || st.StatusError != "" || st.TotalMessages != 3 || st.UnreadMessages != 2 {
		t.Fatalf("status running tidak sesuai: %+v", st)
	}
	if len(st.Recipients) != 4 {
		t.Fatalf("expected 4 unique recipients, got %d: %+v", len(st.Recipients), st.Recipients)
	}
	// bob: unread 2, total 2 -> #1
	// alice: unread 1, total 2 -> #2 (tie unread=1 dengan carol, menang total=2)
	// carol: unread 1, total 1 -> #3
	// zoe: unread 0, total 1 -> #4
	wantOrder := []MailpitRecipientSummary{
		{Address: "Bob@example.test", Name: "Bob", Total: 2, Unread: 2},
		{Address: "alice@example.test", Name: "Alice", Total: 2, Unread: 1},
		{Address: "carol@example.test", Name: "", Total: 1, Unread: 1},
		{Address: "zoe@example.test", Name: "Zoe", Total: 1, Unread: 0},
	}
	for i, want := range wantOrder {
		got := st.Recipients[i]
		if got != want {
			t.Fatalf("recipient[%d] = %+v, want %+v", i, got, want)
		}
	}

	// Ketika sertifikat SSL mail.test ada, WebmailURL otomatis memakai https://mail.test.
	if _, err := app.sslMgr.EnsureDomainCert(vhost.DefaultMailpitDomain); err != nil {
		t.Fatalf("EnsureDomainCert(mail.test): %v", err)
	}
	sslSt := app.GetMailpitStatus()
	if sslSt.WebmailURL != "https://mail.test" {
		t.Fatalf("WebmailURL dengan SSL aktif = %q, harap https://mail.test", sslSt.WebmailURL)
	}

	// Saat API gagal sementara, StatusError terisi tanpa panic.
	apiFail.Store(true)
	errSt := app.GetMailpitStatus()
	if errSt.StatusError == "" || !errSt.Running {
		t.Fatalf("StatusError harus terisi saat API error: %+v", errSt)
	}
}

func TestExtractLatestOTP(t *testing.T) {
	cases := []struct {
		name    string
		subject string
		snippet string
		want    string
	}{
		{
			name:    "indonesian keyword before 6 digit",
			subject: "Masuk Akun",
			snippet: "Kode verifikasi Anda adalah 482910. Jangan bagikan.",
			want:    "482910",
		},
		{
			name:    "indonesian keyword after 6 digit",
			subject: "918273 adalah kode OTP login Anda",
			snippet: "",
			want:    "918273",
		},
		{
			name:    "indonesian pin 4 digit",
			subject: "PIN masuk: 4829",
			snippet: "",
			want:    "4829",
		},
		{
			name:    "english verification code 6 digit",
			subject: "Login",
			snippet: "Your verification code is 839201",
			want:    "839201",
		},
		{
			name:    "english passcode 8 digit after",
			subject: "",
			snippet: "12345678 is your passcode",
			want:    "12345678",
		},
		{
			name:    "auth token hash prefix",
			subject: "Auth token #556677",
			snippet: "",
			want:    "556677",
		},
		{
			name:    "snippet keyword beats subject standalone",
			subject: "Order 9911",
			snippet: "Verification code: 482910",
			want:    "482910",
		},
		{
			name:    "ignore calendar year 2026 without context",
			subject: "Laporan tahun 2026",
			snippet: "Ringkasan 2020 sampai 2035",
			want:    "",
		},
		{
			name:    "allow 2026 when explicit otp context present",
			subject: "Kode OTP: 2026",
			snippet: "",
			want:    "2026",
		},
		{
			name:    "ignore date formats",
			subject: "Invoice 2026-04-12",
			snippet: "Tagihan 12/04/2026 Batch 20260412",
			want:    "",
		},
		{
			name:    "skip date before keyword match",
			subject: "",
			snippet: "Verification on 2026-04-12: code 839201",
			want:    "839201",
		},
		{
			name:    "ignore common ports",
			subject: "SMTP 1025 HTTP 8025",
			snippet: "MySQL 3306 Alt 8080",
			want:    "",
		},
		{
			name:    "standalone fallback without keyword",
			subject: "",
			snippet: "Gunakan 738291 untuk lanjut",
			want:    "738291",
		},
		{
			name:    "reject 3 digit and 9 digit",
			subject: "Code: 123",
			snippet: "Code: 123456789",
			want:    "",
		},
		{
			name:    "empty subject and snippet",
			subject: "   ",
			snippet: "",
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractLatestOTP(tc.subject, tc.snippet); got != tc.want {
				t.Fatalf("extractLatestOTP(%q, %q) = %q, want %q", tc.subject, tc.snippet, got, tc.want)
			}
		})
	}
}

func TestAppMailpitStatusExtractsLatestOTPPerRecipient(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	var apiCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total":  5,
			"unread": 3,
			"messages": []map[string]any{
				{
					"ID":      "m1",
					"Read":    false,
					"Subject": "Kode OTP Login",
					"Snippet": "Kode verifikasi Anda adalah 654321",
					"To": []map[string]string{
						{"Address": "bob@example.test", "Name": "Bob"},
					},
				},
				{
					"ID":      "m2",
					"Read":    false,
					"Subject": "Old OTP",
					"Snippet": "Your verification code is 111111",
					"To": []map[string]string{
						{"Address": "bob@example.test", "Name": "Bob"},
					},
				},
				{
					"ID":      "m3",
					"Read":    false,
					"Subject": "Welcome 2026",
					"Snippet": "Connected on port 8025",
					"To": []map[string]string{
						{"Address": "alice@example.test", "Name": "Alice"},
					},
				},
				{
					"ID":      "m4",
					"Read":    true,
					"Subject": "PIN Akses",
					"Snippet": "Gunakan PIN 4829 untuk masuk",
					"To": []map[string]string{
						{"Address": "alice@example.test", "Name": "Alice"},
					},
				},
				{
					"ID":      "m5",
					"Read":    true,
					"Subject": "Newsletter 2026",
					"Snippet": "Edisi 2026-04-12 port 3306",
					"To": []map[string]string{
						{"Address": "carol@example.test", "Name": "Carol"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	port := serverPortFromURL(t, srv.URL)
	app.stateMu.Lock()
	app.mailpit = &fakeMailpitService{installed: true, running: true, port: port}
	app.mailpitHTTPClient = srv.Client()
	app.stateMu.Unlock()

	st := app.GetMailpitStatus()
	if st.StatusError != "" {
		t.Fatalf("unexpected StatusError: %s", st.StatusError)
	}
	if apiCalls.Load() != 1 {
		t.Fatalf("expected 1 Mailpit API call, got %d", apiCalls.Load())
	}

	gotOTP := make(map[string]string, len(st.Recipients))
	for _, rec := range st.Recipients {
		gotOTP[rec.Address] = rec.LatestOTP
	}
	if gotOTP["bob@example.test"] != "654321" {
		t.Fatalf("bob LatestOTP = %q, want 654321", gotOTP["bob@example.test"])
	}
	if gotOTP["alice@example.test"] != "4829" {
		t.Fatalf("alice LatestOTP = %q, want 4829", gotOTP["alice@example.test"])
	}
	if gotOTP["carol@example.test"] != "" {
		t.Fatalf("carol LatestOTP = %q, want empty", gotOTP["carol@example.test"])
	}
}

func TestAppOpenMailpitOnDemandAndFilterURL(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	// 1. Belum terpasang -> ditolak tanpa membuka browser.
	if res := app.OpenMailpit(""); res.Success {
		t.Fatalf("OpenMailpit saat belum terpasang seharusnya gagal: %+v", res)
	}

	// 2. Tolak karakter kontrol/newline pada filter penerima.
	if res := app.OpenMailpit("alice@example.test\nBcc:evil"); res.Success {
		t.Fatalf("OpenMailpit harus menolak newline pada recipientFilter")
	}

	// 3. Siapkan stub mailpit.exe + fakeMailpitService mati -> menyala on-demand, render vhost, buka URL ter-escape.
	mailpitBin := app.paths.MailpitBinary()
	if err := os.MkdirAll(filepath.Dir(mailpitBin), 0o755); err != nil {
		t.Fatalf("mkdir mailpit bin: %v", err)
	}
	if err := os.WriteFile(mailpitBin, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write stub mailpit.exe: %v", err)
	}

	fake := &fakeMailpitService{installed: true, running: false, port: 8025}
	var openedURLs []string
	var syncedDomains []string
	app.stateMu.Lock()
	app.mailpit = fake
	app.hostsHelperPath = filepath.Join(app.paths.BinDir, "havenamp-hosts.exe")
	app.hostsFilePath = filepath.Join(runtimeRoot, "test-hosts")
	app.runHostsHelper = func(_ context.Context, _ string, _ string, domains []string) error {
		syncedDomains = append([]string(nil), domains...)
		return nil
	}
	app.openURLFn = func(_ context.Context, target string) error {
		openedURLs = append(openedURLs, target)
		return nil
	}
	app.stateMu.Unlock()

	res := app.OpenMailpit("alice+dev@example.test")
	if !fake.running || fake.startCalls != 1 {
		t.Fatalf("OpenMailpit harus menyalakan Mailpit secara on-demand: %+v", fake)
	}
	if len(openedURLs) != 1 || openedURLs[0] != "http://mail.test/search?q=to%3Aalice%2Bdev%40example.test" {
		t.Fatalf("URL OpenMailpit tidak sesuai: %+v (res=%+v)", openedURLs, res)
	}
	if _, statErr := os.Stat(filepath.Join(runtimeRoot, "etc", "nginx", "sites-enabled", "auto.mail.test.conf")); statErr != nil {
		t.Fatalf("auto.mail.test.conf harus tercipta saat OpenMailpit: %v", statErr)
	}
	foundMailDomain := false
	for _, d := range syncedDomains {
		if d == vhost.DefaultMailpitDomain {
			foundMailDomain = true
		}
	}
	if !foundMailDomain {
		t.Fatalf("collectManagedDomains harus menyertakan mail.test saat Mailpit terpasang: %+v", syncedDomains)
	}

	// 4. Ketika sertifikat mail.test ada, OpenMailpit memakai https://mail.test.
	if _, err := app.sslMgr.EnsureDomainCert(vhost.DefaultMailpitDomain); err != nil {
		t.Fatalf("EnsureDomainCert(mail.test): %v", err)
	}
	_ = app.OpenMailpit("")
	if len(openedURLs) != 2 || openedURLs[1] != "https://mail.test" {
		t.Fatalf("URL OpenMailpit HTTPS tidak sesuai: %+v", openedURLs)
	}
}

func TestAppClearMailpitInbox(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	var deleteCalls atomic.Int32
	var failDelete atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/v1/messages" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		deleteCalls.Add(1)
		if failDelete.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	port := serverPortFromURL(t, srv.URL)
	fake := &fakeMailpitService{installed: false, running: false, port: port}
	app.stateMu.Lock()
	app.mailpit = fake
	app.mailpitHTTPClient = srv.Client()
	app.stateMu.Unlock()

	if res := app.ClearMailpitInbox(); res.Success {
		t.Fatalf("ClearMailpitInbox saat belum terpasang seharusnya gagal")
	}

	fake.installed = true
	if res := app.ClearMailpitInbox(); res.Success {
		t.Fatalf("ClearMailpitInbox saat Mailpit mati seharusnya gagal")
	}

	fake.running = true
	if res := app.ClearMailpitInbox(); !res.Success || deleteCalls.Load() != 1 {
		t.Fatalf("ClearMailpitInbox sukses gagal: res=%+v calls=%d", res, deleteCalls.Load())
	}

	failDelete.Store(true)
	if res := app.ClearMailpitInbox(); res.Success || deleteCalls.Load() != 2 {
		t.Fatalf("ClearMailpitInbox pada HTTP 500 seharusnya gagal: res=%+v calls=%d", res, deleteCalls.Load())
	}
}

func TestAppSyncProjectMailEnv(t *testing.T) {
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	if res := app.SyncProjectMailEnv("missing-id"); res.Success {
		t.Fatalf("SyncProjectMailEnv untuk ID tidak dikenal seharusnya gagal")
	}

	projDir := filepath.Join(baseDir, "projects", "mail-app")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir proj: %v", err)
	}
	envPath := filepath.Join(projDir, ".env")
	initialEnv := "APP_KEY=base64:XYZ123==\nDB_DATABASE=mail_db\n# MAIL_HOST=127.0.0.1\nMAIL_PORT=2525\n"
	if err := os.WriteFile(envPath, []byte(initialEnv), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	addRes, err := app.AddProject(projDir, "")
	if err != nil || addRes.Project == nil {
		t.Fatalf("AddProject gagal: %v", err)
	}

	app.stateMu.Lock()
	app.cfg.MailpitSMTPPort = 1029
	app.stateMu.Unlock()

	syncRes := app.SyncProjectMailEnv(addRes.Project.ID)
	if !syncRes.Success {
		t.Fatalf("SyncProjectMailEnv gagal: %+v", syncRes)
	}
	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	got := string(raw)
	for _, want := range []string{
		"APP_KEY=base64:XYZ123==",
		"DB_DATABASE=mail_db",
		"MAIL_MAILER=smtp",
		"MAIL_HOST=127.0.0.1",
		"MAIL_PORT=1029",
		"MAIL_USERNAME=null",
		"MAIL_PASSWORD=null",
		"MAIL_ENCRYPTION=null",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf(".env proyek tidak memuat %q:\n%s", want, got)
		}
	}
}

func TestAppMailpitDiagnosticsAndPortConflictsConditional(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	snap, err := app.snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for _, d := range collectManagedDomains(snap.registry, snap.paths, snap.mailpit) {
		if d == vhost.DefaultMailpitDomain {
			t.Fatalf("mail.test tidak boleh masuk managed domains saat Mailpit belum terpasang")
		}
	}
	if shouldAuditMailpitSSL(snap.mailpit, snap.sslMgr) {
		t.Fatalf("shouldAuditMailpitSSL harus false saat Mailpit belum terpasang")
	}

	fake := &fakeMailpitService{installed: true, port: 8025}
	for _, d := range collectManagedDomains(snap.registry, snap.paths, fake) {
		if d == vhost.DefaultMailpitDomain {
			goto foundMailDomain
		}
	}
	t.Fatalf("mail.test harus masuk managed domains saat Mailpit terpasang")

foundMailDomain:
	if _, err := app.sslMgr.EnsureDomainCert(vhost.DefaultMailpitDomain); err != nil {
		t.Fatalf("EnsureDomainCert(mail.test): %v", err)
	}
	if !shouldAuditMailpitSSL(fake, snap.sslMgr) {
		t.Fatalf("shouldAuditMailpitSSL harus true saat Mailpit terpasang dan cert mail.test ada")
	}

	conflicts, err := detectMailpitPortConflicts(snap.cfg, nil, core.DefaultRuntimeBinDirs(snap.paths.BinDir), func(ports []int) ([]core.PortStatus, error) {
		out := make([]core.PortStatus, 0, len(ports))
		for _, p := range ports {
			switch p {
			case snap.cfg.MailpitSMTPPort:
				out = append(out, core.PortStatus{Port: p, InUse: true, PID: 99991, ProcessName: "smtp-other.exe"})
			case snap.cfg.MailpitHTTPPort:
				out = append(out, core.PortStatus{Port: p, InUse: true, PID: 99992, ProcessName: "http-other.exe"})
			default:
				out = append(out, core.PortStatus{Port: p, InUse: false})
			}
		}
		return out, nil
	})
	if err != nil {
		t.Fatalf("detectMailpitPortConflicts: %v", err)
	}
	if len(conflicts) != 2 || conflicts[0].ServiceID != "mailpit-smtp" || conflicts[1].ServiceID != "mailpit-http" {
		t.Fatalf("konflik port Mailpit tidak sesuai: %+v", conflicts)
	}
}

func makeTestMailpitPEBytes(tag string) []byte {
	buf := make([]byte, 128)
	buf[0] = 'M'
	buf[1] = 'Z'
	copy(buf[2:], tag)
	return buf
}

func TestAppImportMailpitBinary(t *testing.T) {
	tmp := t.TempDir()
	runtimeRoot := filepath.Join(tmp, "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	fake := &fakeMailpitService{installed: false, port: 8025, pid: 52525}
	app.stateMu.Lock()
	app.mailpit = fake
	app.stateMu.Unlock()

	// 1. Import lokal dari ZIP saat Mailpit berhenti.
	zipPE := makeTestMailpitPEBytes("IMPORT-ZIP-v1.25.0")
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	w, err := zw.Create("mailpit.exe")
	if err != nil {
		t.Fatalf("create zip entry: %v", err)
	}
	if _, err := w.Write(zipPE); err != nil {
		t.Fatalf("write zip entry: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	srcZip := filepath.Join(tmp, "mailpit-windows-amd64.zip")
	if err := os.WriteFile(srcZip, zipBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write srcZip: %v", err)
	}

	app.stateMu.Lock()
	app.selectMailpitFileFn = func(string) (string, error) {
		return srcZip, nil
	}
	app.stateMu.Unlock()

	res := app.ImportMailpitBinary()
	if !res.Success {
		t.Fatalf("ImportMailpitBinary zip gagal: %+v", res)
	}
	if fake.stopCalls != 0 || fake.startCalls != 0 {
		t.Fatalf("import saat berhenti tidak boleh stop/start: stop=%d start=%d", fake.stopCalls, fake.startCalls)
	}
	gotBin, readErr := os.ReadFile(app.paths.MailpitBinary())
	if readErr != nil || !bytes.Equal(gotBin, zipPE) {
		t.Fatalf("mailpit.exe hasil import zip tidak sesuai: readErr=%v", readErr)
	}

	// 2. Import lokal dari EXE saat Mailpit aktif wajib stop lalu start kembali.
	exePE := makeTestMailpitPEBytes("IMPORT-EXE-v1.25.1")
	srcExe := filepath.Join(tmp, "mailpit-custom.exe")
	if err := os.WriteFile(srcExe, exePE, 0o644); err != nil {
		t.Fatalf("write srcExe: %v", err)
	}

	fake.installed = true
	fake.running = true
	app.stateMu.Lock()
	app.selectMailpitFileFn = func(string) (string, error) {
		if !fake.running {
			t.Fatal("dialog seharusnya dipanggil sebelum menghentikan Mailpit")
		}
		return srcExe, nil
	}
	app.stateMu.Unlock()

	res2 := app.ImportMailpitBinary()
	if !res2.Success || !strings.Contains(res2.Message, "dinyalakan kembali") {
		t.Fatalf("ImportMailpitBinary saat aktif tidak sesuai: %+v", res2)
	}
	if !fake.running || fake.stopCalls != 1 || fake.startCalls != 1 {
		t.Fatalf("Mailpit wajib dihentikan lalu dinyalakan kembali: running=%v stop=%d start=%d", fake.running, fake.stopCalls, fake.startCalls)
	}
	gotBin2, readErr2 := os.ReadFile(app.paths.MailpitBinary())
	if readErr2 != nil || !bytes.Equal(gotBin2, exePE) {
		t.Fatalf("mailpit.exe hasil import exe tidak sesuai: readErr=%v", readErr2)
	}

	// 3. Pembatalan dialog tidak mengubah biner maupun memicu stop/start.
	app.stateMu.Lock()
	app.selectMailpitFileFn = func(string) (string, error) {
		return "", nil
	}
	app.stateMu.Unlock()

	resCancel := app.ImportMailpitBinary()
	if resCancel.Success || !strings.Contains(strings.ToLower(resCancel.Message), "batal") {
		t.Fatalf("hasil pembatalan dialog tidak sesuai: %+v", resCancel)
	}
	if fake.stopCalls != 1 || fake.startCalls != 1 {
		t.Fatalf("pembatalan dialog tidak boleh memanggil stop/start: stop=%d start=%d", fake.stopCalls, fake.startCalls)
	}
	gotBinAfterCancel, _ := os.ReadFile(app.paths.MailpitBinary())
	if !bytes.Equal(gotBinAfterCancel, exePE) {
		t.Fatal("biner mailpit.exe berubah setelah pembatalan dialog")
	}
}

func TestAppStopExternalPortProcess(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	var busy map[int]core.PortStatus
	var ownPIDs map[int]bool
	var exePaths map[int]string
	var killedPIDs []int

	app.stateMu.Lock()
	app.ownServicePIDsFn = func(appSnapshot) map[int]bool {
		return ownPIDs
	}
	app.inspectPortsFn = func(ports []int) ([]core.PortStatus, error) {
		out := make([]core.PortStatus, 0, len(ports))
		for _, p := range ports {
			if st, ok := busy[p]; ok {
				out = append(out, st)
			} else {
				out = append(out, core.PortStatus{Port: p, InUse: false})
			}
		}
		return out, nil
	}
	app.lookupProcessExeFn = func(pid int) (string, error) {
		return exePaths[pid], nil
	}
	app.terminateProcessFn = func(_ context.Context, pid int) error {
		killedPIDs = append(killedPIDs, pid)
		for port, st := range busy {
			if st.PID == pid {
				delete(busy, port)
			}
		}
		return nil
	}
	app.stateMu.Unlock()

	// 1. Sukses menghentikan proses eksternal pemegang port HTTP terkelola (port 80).
	killedPIDs = nil
	ownPIDs = map[int]bool{9001: true}
	exePaths = map[int]string{5510: `C:\Program Files\nodejs\node.exe`}
	busy = map[int]core.PortStatus{
		80: {Port: 80, InUse: true, PID: 5510, ProcessName: "node.exe"},
	}
	resOK := app.StopExternalPortProcess(5510, 80)
	if !resOK.Success || len(killedPIDs) != 1 || killedPIDs[0] != 5510 {
		t.Fatalf("StopExternalPortProcess sukses tidak sesuai: res=%+v killed=%v", resOK, killedPIDs)
	}

	// 2. Tolak proses sistem terlindungi (svchost.exe).
	killedPIDs = nil
	exePaths = map[int]string{1480: `C:\Windows\System32\svchost.exe`}
	busy = map[int]core.PortStatus{
		80: {Port: 80, InUse: true, PID: 1480, ProcessName: "svchost.exe"},
	}
	resSys := app.StopExternalPortProcess(1480, 80)
	if resSys.Success || len(killedPIDs) != 0 {
		t.Fatalf("StopExternalPortProcess harus menolak proses sistem terlindungi: res=%+v killed=%v", resSys, killedPIDs)
	}

	// 3. Tolak PID milik ownServicePIDs HavenAMP.
	killedPIDs = nil
	ownPIDs = map[int]bool{6120: true}
	exePaths = map[int]string{6120: filepath.Join(runtimeRoot, "bin", "nginx", "nginx.exe")}
	busy = map[int]core.PortStatus{
		80: {Port: 80, InUse: true, PID: 6120, ProcessName: "nginx.exe"},
	}
	resOwn := app.StopExternalPortProcess(6120, 80)
	if resOwn.Success || len(killedPIDs) != 0 {
		t.Fatalf("StopExternalPortProcess harus menolak PID layanan internal HavenAMP: res=%+v killed=%v", resOwn, killedPIDs)
	}

	// 4. Tolak pasangan (pid, port) yang tidak tercatat sebagai konflik port terkelola aktif.
	killedPIDs = nil
	ownPIDs = nil
	exePaths = map[int]string{7788: `C:\tools\demo.exe`}
	busy = map[int]core.PortStatus{
		80: {Port: 80, InUse: true, PID: 7788, ProcessName: "demo.exe"},
	}
	resMismatchPID := app.StopExternalPortProcess(9999, 80)
	if resMismatchPID.Success || len(killedPIDs) != 0 {
		t.Fatalf("StopExternalPortProcess harus menolak PID yang bukan pemegang port 80: res=%+v killed=%v", resMismatchPID, killedPIDs)
	}
	resUnmanagedPort := app.StopExternalPortProcess(7788, 55555)
	if resUnmanagedPort.Success || len(killedPIDs) != 0 {
		t.Fatalf("StopExternalPortProcess harus menolak port di luar layanan terkelola: res=%+v killed=%v", resUnmanagedPort, killedPIDs)
	}

	// 5. Tolak batas input tidak sah (pid <= 4, port == 0, pid == os.Getpid()).
	for _, tc := range []struct {
		pid  int
		port int
	}{
		{pid: 0, port: 80},
		{pid: 4, port: 80},
		{pid: os.Getpid(), port: 80},
		{pid: 7788, port: 0},
	} {
		resInvalid := app.StopExternalPortProcess(tc.pid, tc.port)
		if resInvalid.Success || len(killedPIDs) != 0 {
			t.Fatalf("StopExternalPortProcess(%d, %d) seharusnya ditolak: res=%+v killed=%v", tc.pid, tc.port, resInvalid, killedPIDs)
		}
	}
}

func TestAppDuplicateDatabaseValidationAndMySQLGuard(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	// 1. Tolak nama invalid, skema sistem, dan duplikasi nama yang sama.
	invalidCases := [][2]string{
		{"", "app_copy"},
		{"app_db", ""},
		{"mysql", "app_copy"},
		{"app_db", "sys"},
		{"app_db", "INFORMATION_SCHEMA"},
		{"bad-name", "app_copy"},
		{"app_db", "bad;drop"},
		{"app_db", "app_db"},
		{"app_db", "APP_DB"},
	}
	for _, tc := range invalidCases {
		res := app.DuplicateDatabase(tc[0], tc[1])
		if res.Success || strings.TrimSpace(res.Message) == "" {
			t.Fatalf("DuplicateDatabase(%q, %q) seharusnya ditolak dengan pesan jelas, dapat: %+v", tc[0], tc[1], res)
		}
	}

	// 2. Tolak saat layanan MySQL belum berjalan.
	resStopped := app.DuplicateDatabase("app_db", "app_db_copy")
	if resStopped.Success || !strings.Contains(strings.ToLower(resStopped.Message), "mysql") {
		t.Fatalf("DuplicateDatabase saat MySQL berhenti harus gagal dengan pesan MySQL, dapat: %+v", resStopped)
	}
}

func TestAppOpenProjectTerminal(t *testing.T) {
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	php82Dir := filepath.Join(runtimeRoot, "bin", "php", "php-8.2")
	php83Dir := filepath.Join(runtimeRoot, "bin", "php", "php-8.3")
	composerDir := filepath.Join(runtimeRoot, "bin", "composer")
	for _, dir := range []string{php82Dir, php83Dir, composerDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	for _, file := range []string{
		filepath.Join(php82Dir, "php.exe"),
		filepath.Join(php82Dir, "php-cgi.exe"),
		filepath.Join(php83Dir, "php.exe"),
		filepath.Join(php83Dir, "php-cgi.exe"),
		filepath.Join(composerDir, "composer.bat"),
	} {
		if err := os.WriteFile(file, []byte("stub"), 0o644); err != nil {
			t.Fatalf("write stub %s: %v", file, err)
		}
	}

	app := newAppWithRuntimeRoot(runtimeRoot)

	projDir := filepath.Join(baseDir, "projects", "shop-app")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir proj: %v", err)
	}
	addRes, err := app.AddProject(projDir, "")
	if err != nil || addRes.Project == nil {
		t.Fatalf("AddProject gagal: %v", err)
	}
	if _, err := app.registry.SetPHPVersion(addRes.Project.ID, "php-8.2"); err != nil {
		t.Fatalf("SetPHPVersion gagal: %v", err)
	}

	var gotDir string
	var gotPaths []string
	var launchCalls int
	app.stateMu.Lock()
	app.launchTerminalFn = func(projectDir string, prependedPaths []string) error {
		launchCalls++
		gotDir = projectDir
		gotPaths = append([]string(nil), prependedPaths...)
		return nil
	}
	app.stateMu.Unlock()

	res := app.OpenProjectTerminal(addRes.Project.ID)
	if !res.Success || launchCalls != 1 {
		t.Fatalf("OpenProjectTerminal sukses tidak sesuai: res=%+v calls=%d", res, launchCalls)
	}
	if !strings.EqualFold(filepath.Clean(gotDir), filepath.Clean(projDir)) {
		t.Fatalf("OpenProjectTerminal projectDir=%q, want %q", gotDir, projDir)
	}
	if len(gotPaths) < 2 || !strings.EqualFold(filepath.Clean(gotPaths[0]), filepath.Clean(php82Dir)) {
		t.Fatalf("prependedPaths harus diawali php-8.2 (%q), dapat: %v", php82Dir, gotPaths)
	}
	if !strings.EqualFold(filepath.Clean(gotPaths[1]), filepath.Clean(composerDir)) {
		t.Fatalf("prependedPaths harus menyertakan composer (%q), dapat: %v", composerDir, gotPaths)
	}

	snap, err := app.snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	resolvedByDomain, err := resolveProjectPHPBinDir(&snap, addRes.Project.Domain)
	if err != nil || !strings.EqualFold(filepath.Clean(resolvedByDomain), filepath.Clean(php82Dir)) {
		t.Fatalf("resolveProjectPHPBinDir by domain gagal: dir=%q err=%v", resolvedByDomain, err)
	}
	if _, err := resolveProjectPHPBinDir(&snap, "../evil"); err == nil {
		t.Fatalf("resolveProjectPHPBinDir seharusnya menolak traversal")
	}

	// Tolak proyek tidak ditemukan.
	if missingRes := app.OpenProjectTerminal("missing-project"); missingRes.Success || launchCalls != 1 {
		t.Fatalf("OpenProjectTerminal untuk proyek tidak ditemukan harus ditolak: res=%+v calls=%d", missingRes, launchCalls)
	}

	// Tolak saat biner php.exe untuk versi PHP proyek tidak terpasang.
	if err := os.Remove(filepath.Join(php82Dir, "php.exe")); err != nil {
		t.Fatalf("remove php.exe: %v", err)
	}
	noPHPErrRes := app.OpenProjectTerminal(addRes.Project.ID)
	if noPHPErrRes.Success || launchCalls != 1 {
		t.Fatalf("OpenProjectTerminal saat php.exe hilang harus gagal tanpa memanggil launcher: res=%+v calls=%d", noPHPErrRes, launchCalls)
	}

	// Verifikasi helper perintah PowerShell meng-escape kutip tunggal dan menolak newline.
	cmdStr, err := buildIsolatedPowerShellCommand([]string{`C:\Users\O'Brien\$env\php`})
	if err != nil {
		t.Fatalf("buildIsolatedPowerShellCommand gagal: %v", err)
	}
	if !strings.Contains(cmdStr, `'C:\Users\O''Brien\$env\php'`) {
		t.Fatalf("quoting PowerShell tidak aman: %s", cmdStr)
	}
	if _, err := buildIsolatedPowerShellCommand([]string{"C:\\php\nwhoami"}); err == nil {
		t.Fatalf("buildIsolatedPowerShellCommand seharusnya menolak newline")
	}
}

func TestAppSyncProjectFullEnv(t *testing.T) {
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	if missing := app.SyncProjectFullEnv("missing-id"); missing.Success {
		t.Fatalf("SyncProjectFullEnv untuk ID tidak dikenal harus gagal")
	}

	// 1. Seed dari .env.example, ganti DB_DATABASE=laravel dengan slug aman, pertahankan custom keys,
	// dan panggil stub pembuat database MySQL saat MySQL aktif.
	proj1Dir := filepath.Join(baseDir, "projects", "toko-kita")
	if err := os.MkdirAll(proj1Dir, 0o755); err != nil {
		t.Fatalf("mkdir proj1: %v", err)
	}
	exampleContent := "# Top comment\r\n" +
		"APP_NAME=TokoKita\r\n" +
		"APP_KEY=base64:KEEPKEY123==\r\n" +
		"APP_URL=http://localhost\r\n" +
		"CUSTOM_STRIPE_KEY=sk_test_12345\r\n" +
		"\r\n" +
		"DB_CONNECTION=sqlite\r\n" +
		"# DB_HOST=127.0.0.1\r\n" +
		"# DB_PORT=3306\r\n" +
		"# DB_DATABASE=laravel\r\n" +
		"# DB_USERNAME=root\r\n" +
		"# DB_PASSWORD=\r\n" +
		"\r\n" +
		"MAIL_MAILER=log\r\n"
	if err := os.WriteFile(filepath.Join(proj1Dir, ".env.example"), []byte(exampleContent), 0o644); err != nil {
		t.Fatalf("write .env.example: %v", err)
	}

	add1, err := app.AddProject(proj1Dir, "")
	if err != nil || add1.Project == nil {
		t.Fatalf("AddProject 1 gagal: %v", err)
	}

	var mysqlRunning bool
	var createdDBs []string
	app.stateMu.Lock()
	app.cfg.Ports.HTTP = 8080
	app.cfg.Ports.HTTPS = 8443
	app.cfg.Ports.MySQL = 3307
	app.cfg.MailpitSMTPPort = 1029
	app.mysqlRunningFn = func(appSnapshot) bool {
		return mysqlRunning
	}
	app.createProjectDBFn = func(_ context.Context, _ appSnapshot, dbName string) error {
		createdDBs = append(createdDBs, dbName)
		return nil
	}
	app.stateMu.Unlock()

	mysqlRunning = true
	res1 := app.SyncProjectFullEnv(add1.Project.ID)
	if !res1.Success {
		t.Fatalf("SyncProjectFullEnv 1 gagal: %+v", res1)
	}
	if len(createdDBs) != 1 || createdDBs[0] != "toko_kita" {
		t.Fatalf("database otomatis tidak dibuat sesuai slug: %v", createdDBs)
	}

	raw1, err := os.ReadFile(filepath.Join(proj1Dir, ".env"))
	if err != nil {
		t.Fatalf("read proj1 .env: %v", err)
	}
	got1 := string(raw1)
	for _, want := range []string{
		"# Top comment\r\n",
		"APP_KEY=base64:KEEPKEY123==\r\n",
		"CUSTOM_STRIPE_KEY=sk_test_12345\r\n",
		"APP_URL=http://toko-kita.test:8080\r\n",
		"DB_CONNECTION=mysql\r\n",
		"DB_HOST=127.0.0.1\r\n",
		"DB_PORT=3307\r\n",
		"DB_DATABASE=toko_kita\r\n",
		"DB_USERNAME=root\r\n",
		"DB_PASSWORD=\r\n",
		"MAIL_MAILER=smtp\r\n",
		"MAIL_HOST=127.0.0.1\r\n",
		"MAIL_PORT=1029\r\n",
		"MAIL_USERNAME=null\r\n",
		"MAIL_PASSWORD=null\r\n",
		"MAIL_ENCRYPTION=null\r\n",
	} {
		if !strings.Contains(got1, want) {
			t.Fatalf("proj1 .env missing %q:\n%s", want, got1)
		}
	}

	// 2. SSL aktif + DB_DATABASE kustom valid dipertahankan + MySQL berhenti -> .env tetap sinkron dengan warning.
	proj2Dir := filepath.Join(baseDir, "projects", "portal-ssl")
	if err := os.MkdirAll(proj2Dir, 0o755); err != nil {
		t.Fatalf("mkdir proj2: %v", err)
	}
	env2Path := filepath.Join(proj2Dir, ".env")
	if err := os.WriteFile(env2Path, []byte("APP_KEY=base64:SSL==\nDB_DATABASE=toko_custom_2026\nMY_VAR=stay\n"), 0o644); err != nil {
		t.Fatalf("write proj2 .env: %v", err)
	}
	add2, err := app.AddProject(proj2Dir, "")
	if err != nil || add2.Project == nil {
		t.Fatalf("AddProject 2 gagal: %v", err)
	}
	if _, err := app.registry.SetSSL(add2.Project.ID, true); err != nil {
		t.Fatalf("SetSSL: %v", err)
	}

	mysqlRunning = false
	createdDBs = nil
	res2 := app.SyncProjectFullEnv(add2.Project.ID)
	if !res2.Success || len(res2.Warnings) == 0 || len(createdDBs) != 0 {
		t.Fatalf("SyncProjectFullEnv saat MySQL berhenti tidak sesuai: res=%+v created=%v", res2, createdDBs)
	}
	raw2, err := os.ReadFile(env2Path)
	if err != nil {
		t.Fatalf("read proj2 .env: %v", err)
	}
	got2 := string(raw2)
	for _, want := range []string{
		"APP_URL=https://portal-ssl.test:8443",
		"DB_DATABASE=toko_custom_2026",
		"MY_VAR=stay",
		"MAIL_PORT=1029",
	} {
		if !strings.Contains(got2, want) {
			t.Fatalf("proj2 .env missing %q:\n%s", want, got2)
		}
	}

	// 3. Tolak DB_DATABASE tidak aman (sistem DB atau karakter injeksi) tanpa menyentuh MySQL/.env.
	mysqlRunning = true
	for _, badDB := range []string{"mysql", "information_schema", "bad;drop", "has-dash"} {
		unsafeContent := "APP_KEY=base64:SAFE==\nDB_DATABASE=" + badDB + "\n"
		if err := os.WriteFile(env2Path, []byte(unsafeContent), 0o644); err != nil {
			t.Fatalf("write unsafe .env: %v", err)
		}
		badRes := app.SyncProjectFullEnv(add2.Project.ID)
		if badRes.Success || len(createdDBs) != 0 {
			t.Fatalf("SyncProjectFullEnv harus menolak DB_DATABASE=%q: res=%+v created=%v", badDB, badRes, createdDBs)
		}
		afterRaw, _ := os.ReadFile(env2Path)
		if string(afterRaw) != unsafeContent {
			t.Fatalf("SyncProjectFullEnv tidak boleh mengubah .env saat validasi DB_DATABASE=%q gagal", badDB)
		}
	}
}

type fakeQueueWorkerProc struct {
	pid       int
	doneCh    chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	waitErr   error
	tail      string
	stopCalls int
}

func newFakeQueueWorkerProc(pid int) *fakeQueueWorkerProc {
	return &fakeQueueWorkerProc{
		pid:    pid,
		doneCh: make(chan struct{}),
	}
}

func (f *fakeQueueWorkerProc) PID() int { return f.pid }

func (f *fakeQueueWorkerProc) Wait() error {
	<-f.doneCh
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.waitErr
}

func (f *fakeQueueWorkerProc) Stop() error {
	f.mu.Lock()
	f.stopCalls++
	f.mu.Unlock()
	f.closeOnce.Do(func() { close(f.doneCh) })
	return nil
}

func (f *fakeQueueWorkerProc) Fail(err error, tail string) {
	f.mu.Lock()
	f.waitErr = err
	f.tail = tail
	f.mu.Unlock()
	f.closeOnce.Do(func() { close(f.doneCh) })
}

func (f *fakeQueueWorkerProc) TailOutput() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tail
}

func (f *fakeQueueWorkerProc) StopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopCalls
}

func TestAppProjectQueueWorkerLifecycle(t *testing.T) {
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	php82Dir := filepath.Join(runtimeRoot, "bin", "php", "php-8.2")
	php83Dir := filepath.Join(runtimeRoot, "bin", "php", "php-8.3")
	for _, dir := range []string{php82Dir, php83Dir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		for _, bin := range []string{"php.exe", "php-cgi.exe"} {
			if err := os.WriteFile(filepath.Join(dir, bin), []byte("stub"), 0o644); err != nil {
				t.Fatalf("write stub %s: %v", bin, err)
			}
		}
	}

	app := newAppWithRuntimeRoot(runtimeRoot)

	// Proyek non-Laravel tanpa berkas artisan.
	plainDir := filepath.Join(baseDir, "projects", "plain-site")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatalf("mkdir plain: %v", err)
	}
	plainRes, err := app.AddProject(plainDir, "")
	if err != nil || plainRes.Project == nil {
		t.Fatalf("AddProject plain gagal: %v", err)
	}

	// Proyek Laravel dengan artisan dan public/index.php.
	laravelDir := filepath.Join(baseDir, "projects", "lara-queue")
	if err := os.MkdirAll(filepath.Join(laravelDir, "public"), 0o755); err != nil {
		t.Fatalf("mkdir laravel: %v", err)
	}
	if err := os.WriteFile(filepath.Join(laravelDir, "artisan"), []byte("<?php\n"), 0o644); err != nil {
		t.Fatalf("write artisan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(laravelDir, "public", "index.php"), []byte("<?php\n"), 0o644); err != nil {
		t.Fatalf("write index.php: %v", err)
	}
	laraRes, err := app.AddProject(laravelDir, "")
	if err != nil || laraRes.Project == nil {
		t.Fatalf("AddProject laravel gagal: %v", err)
	}
	if _, err := app.registry.SetPHPVersion(laraRes.Project.ID, "php-8.2"); err != nil {
		t.Fatalf("SetPHPVersion gagal: %v", err)
	}

	var mu sync.Mutex
	var specs []queueWorkerSpec
	var created []*fakeQueueWorkerProc
	var failNext bool

	app.stateMu.Lock()
	app.nginxValidateFn = func(context.Context, appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: true}, nil
	}
	app.startQueueWorkerFn = func(spec queueWorkerSpec) (queueWorkerProcess, error) {
		mu.Lock()
		defer mu.Unlock()
		specs = append(specs, spec)
		proc := newFakeQueueWorkerProc(4000 + len(specs))
		created = append(created, proc)
		if failNext {
			proc.Fail(errors.New("exit status 1"), "SQLSTATE[HY000] [1049] Unknown database 'missing_db'")
		}
		return proc, nil
	}
	app.stateMu.Unlock()

	// 1. Tolak proyek non-Laravel tanpa artisan.
	if res := app.ToggleProjectQueueWorker(plainRes.Project.ID, true); res.Success {
		t.Fatalf("ToggleProjectQueueWorker harus menolak proyek tanpa artisan: %+v", res)
	}
	mu.Lock()
	if len(specs) != 0 {
		t.Fatalf("starter tidak boleh dipanggil untuk proyek non-Laravel")
	}
	mu.Unlock()

	// 2. Toggle ON proyek Laravel dan verifikasi argumen, versi PHP, serta status.
	onRes := app.ToggleProjectQueueWorker(laraRes.Project.ID, true)
	if !onRes.Success {
		t.Fatalf("ToggleProjectQueueWorker ON gagal: %+v", onRes)
	}
	mu.Lock()
	if len(specs) != 1 {
		t.Fatalf("expected 1 started worker, got %d", len(specs))
	}
	gotSpec := specs[0]
	firstProc := created[0]
	mu.Unlock()

	wantArgs := []string{"artisan", "queue:work", "--sleep=3", "--tries=3", "--max-time=3600", "--no-interaction"}
	if strings.Join(gotSpec.Args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("argumen queue worker tidak sesuai: got %v, want %v", gotSpec.Args, wantArgs)
	}
	if !strings.EqualFold(filepath.Clean(gotSpec.PHPExePath), filepath.Clean(filepath.Join(php82Dir, "php.exe"))) {
		t.Fatalf("PHPExePath=%q, want %q", gotSpec.PHPExePath, filepath.Join(php82Dir, "php.exe"))
	}

	statuses := app.GetProjectQueueStatuses()
	st, ok := statuses[laraRes.Project.ID]
	if !ok || !st.Running || st.PID != 4001 || st.PHPVersion != "php-8.2" || st.StartedAt == "" {
		t.Fatalf("status worker aktif tidak sesuai: %+v (ok=%v)", st, ok)
	}

	// 3. Toggle ON kedua saat masih aktif bersifat idempoten (tidak menggandakan proses).
	dupRes := app.ToggleProjectQueueWorker(laraRes.Project.ID, true)
	if !dupRes.Success {
		t.Fatalf("ToggleProjectQueueWorker ON kedua seharusnya idempoten sukses: %+v", dupRes)
	}
	mu.Lock()
	if len(specs) != 1 {
		t.Fatalf("worker tidak boleh digandakan, total start=%d", len(specs))
	}
	mu.Unlock()

	// 4. Toggle OFF menghentikan worker secara bersih.
	offRes := app.ToggleProjectQueueWorker(laraRes.Project.ID, false)
	if !offRes.Success || firstProc.StopCount() == 0 {
		t.Fatalf("ToggleProjectQueueWorker OFF gagal: res=%+v stopCalls=%d", offRes, firstProc.StopCount())
	}
	if stAfter := app.GetProjectQueueStatuses(); len(stAfter) != 0 {
		t.Fatalf("status worker seharusnya kosong setelah OFF, dapat: %+v", stAfter)
	}

	// 5. Worker yang langsung keluar dini merekam LastError ke status & pesan hasil.
	mu.Lock()
	failNext = true
	mu.Unlock()
	failRes := app.ToggleProjectQueueWorker(laraRes.Project.ID, true)
	if failRes.Success || !strings.Contains(failRes.Message, "Unknown database") {
		t.Fatalf("worker crash dini harus gagal dan membawa tail error: %+v", failRes)
	}
	errStatuses := app.GetProjectQueueStatuses()
	if errSt, hasErr := errStatuses[laraRes.Project.ID]; !hasErr || errSt.Running || !strings.Contains(errSt.LastError, "Unknown database") {
		t.Fatalf("LastError tidak terekam pada status: %+v", errStatuses)
	}

	// 6. Mengubah versi PHP proyek otomatis menghentikan worker aktif.
	mu.Lock()
	failNext = false
	mu.Unlock()
	if res := app.ToggleProjectQueueWorker(laraRes.Project.ID, true); !res.Success {
		t.Fatalf("restart worker sebelum pindah PHP gagal: %+v", res)
	}
	mu.Lock()
	secondProc := created[len(created)-1]
	mu.Unlock()
	if _, err := app.SetDomainPHPVersion(laraRes.Project.ID, "php-8.3"); err != nil {
		t.Fatalf("SetDomainPHPVersion gagal: %v", err)
	}
	if secondProc.StopCount() == 0 || app.GetProjectQueueStatuses()[laraRes.Project.ID].Running {
		t.Fatalf("worker seharusnya berhenti otomatis saat versi PHP proyek berubah")
	}

	// 7. Menghapus proyek otomatis menghentikan worker aktif.
	if res := app.ToggleProjectQueueWorker(laraRes.Project.ID, true); !res.Success {
		t.Fatalf("start worker sebelum RemoveProject gagal: %+v", res)
	}
	mu.Lock()
	thirdProc := created[len(created)-1]
	mu.Unlock()
	if _, err := app.RemoveProject(laraRes.Project.ID); err != nil {
		t.Fatalf("RemoveProject gagal: %v", err)
	}
	if thirdProc.StopCount() == 0 || app.GetProjectQueueStatuses()[laraRes.Project.ID].Running {
		t.Fatalf("worker seharusnya berhenti otomatis saat proyek dihapus")
	}

	// 8. App.shutdown membersihkan seluruh worker aktif.
	lara2Dir := filepath.Join(baseDir, "projects", "lara-shutdown")
	if err := os.MkdirAll(filepath.Join(lara2Dir, "public"), 0o755); err != nil {
		t.Fatalf("mkdir lara2: %v", err)
	}
	_ = os.WriteFile(filepath.Join(lara2Dir, "artisan"), []byte("<?php\n"), 0o644)
	_ = os.WriteFile(filepath.Join(lara2Dir, "public", "index.php"), []byte("<?php\n"), 0o644)
	add2, err := app.AddProject(lara2Dir, "")
	if err != nil || add2.Project == nil {
		t.Fatalf("AddProject 2 gagal: %v", err)
	}
	if res := app.ToggleProjectQueueWorker(add2.Project.ID, true); !res.Success {
		t.Fatalf("start worker sebelum shutdown gagal: %+v", res)
	}
	mu.Lock()
	shutdownProc := created[len(created)-1]
	mu.Unlock()
	app.shutdown(context.Background())
	if shutdownProc.StopCount() == 0 || len(app.GetProjectQueueStatuses()) != 0 {
		t.Fatalf("App.shutdown harus menghentikan dan membersihkan seluruh queue worker aktif")
	}
}

func TestAppProxyProjectLifecycleGuardsAndRollback(t *testing.T) {
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	app.runHostsHelper = func(context.Context, string, string, []string) error {
		return nil
	}

	proxyDir := filepath.Join(baseDir, "projects", "next-web")
	if err := os.MkdirAll(proxyDir, 0o755); err != nil {
		t.Fatalf("mkdir proxyDir: %v", err)
	}

	// 1. AddProxyProject tanpa public/ atau file PHP.
	addRes, err := app.AddProxyProject(proxyDir, "next-web", 3000)
	if err != nil || addRes.Project == nil {
		t.Fatalf("AddProxyProject gagal: %v", err)
	}
	proj := *addRes.Project
	if !proj.IsProxy() || proj.Type != vhost.ProjectTypeProxy || proj.Framework != vhost.FrameworkProxy || proj.ProxyPort != 3000 {
		t.Fatalf("AddProxyProject hasil tidak sesuai: %+v", proj)
	}
	vhostFile := filepath.Join(runtimeRoot, "etc", "nginx", "sites-enabled", "auto.next-web.test.conf")
	rawVHost, err := os.ReadFile(vhostFile)
	if err != nil {
		t.Fatalf("vhost proxy tidak terbentuk: %v", err)
	}
	if !strings.Contains(string(rawVHost), "proxy_pass http://127.0.0.1:3000;") || strings.Contains(string(rawVHost), "fastcgi_pass") {
		t.Fatalf("isi vhost proxy awal tidak sesuai:\n%s", string(rawVHost))
	}

	// 2. Tolak port bentrok / tidak valid saat AddProxyProject.
	otherDir := filepath.Join(baseDir, "projects", "other-web")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatalf("mkdir otherDir: %v", err)
	}
	if _, err := app.AddProxyProject(otherDir, "loop-http", 80); err == nil {
		t.Fatalf("AddProxyProject harus menolak port bentrok HTTP")
	}
	if _, err := app.AddProxyProject(otherDir, "loop-https", 443); err == nil {
		t.Fatalf("AddProxyProject harus menolak port bentrok HTTPS")
	}

	// 3. Guard metode khusus PHP.
	if _, err := app.SetDomainPHPVersion(proj.ID, "php-8.3"); err == nil {
		t.Fatalf("SetDomainPHPVersion harus menolak proyek proxy")
	}
	if res := app.SyncProjectFullEnv(proj.ID); res.Success {
		t.Fatalf("SyncProjectFullEnv harus menolak proyek proxy: %+v", res)
	}
	if res := app.SyncProjectMailEnv(proj.ID); res.Success {
		t.Fatalf("SyncProjectMailEnv harus menolak proyek proxy: %+v", res)
	}
	if res := app.ToggleProjectQueueWorker(proj.ID, true); res.Success {
		t.Fatalf("ToggleProjectQueueWorker harus menolak proyek proxy: %+v", res)
	}

	// 4. OpenProjectTerminal berjalan tanpa php.exe dan tanpa prependedPaths.
	var launchedDir string
	var launchedPaths []string
	var launchCalled bool
	app.stateMu.Lock()
	app.launchTerminalFn = func(projectDir string, prependedPaths []string) error {
		launchCalled = true
		launchedDir = projectDir
		launchedPaths = append([]string(nil), prependedPaths...)
		return nil
	}
	app.stateMu.Unlock()
	termRes := app.OpenProjectTerminal(proj.ID)
	if !termRes.Success || !launchCalled || launchedDir != proxyDir || len(launchedPaths) != 0 {
		t.Fatalf("OpenProjectTerminal proxy tidak sesuai: res=%+v called=%v dir=%q paths=%v", termRes, launchCalled, launchedDir, launchedPaths)
	}

	// 5. UpdateProjectProxyPort: same-port no-op, invalid/loop port, rollback on validation failure, dan success.
	var validateCalls int
	var failValidate bool
	app.stateMu.Lock()
	app.nginxValidateFn = func(context.Context, appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		validateCalls++
		if failValidate {
			return runtimecontrol.NginxValidationResult{Valid: false, ErrorMessage: "mock nginx -t gagal"}, nil
		}
		return runtimecontrol.NginxValidationResult{Valid: true}, nil
	}
	app.stateMu.Unlock()

	noopRes := app.UpdateProjectProxyPort(proj.ID, 3000)
	if !noopRes.Success || noopRes.Data != "127.0.0.1:3000" || validateCalls != 0 {
		t.Fatalf("UpdateProjectProxyPort same-port harus no-op: res=%+v validateCalls=%d", noopRes, validateCalls)
	}
	for _, badPort := range []int{0, 65536, 80, 443} {
		if badRes := app.UpdateProjectProxyPort(proj.ID, badPort); badRes.Success {
			t.Fatalf("UpdateProjectProxyPort(%d) harus gagal: %+v", badPort, badRes)
		}
	}

	failValidate = true
	rbRes := app.UpdateProjectProxyPort(proj.ID, 4000)
	if rbRes.Success {
		t.Fatalf("UpdateProjectProxyPort harus gagal dan rollback saat nginx -t gagal: %+v", rbRes)
	}
	afterRB, ok := app.registry.Get(proj.ID)
	if !ok || afterRB.ProxyPort != 3000 {
		t.Fatalf("port proxy di registry tidak rollback ke 3000: %+v", afterRB)
	}
	rawAfterRB, err := os.ReadFile(vhostFile)
	if err != nil {
		t.Fatalf("gagal membaca vhost setelah rollback: %v", err)
	}
	if !strings.Contains(string(rawAfterRB), "proxy_pass http://127.0.0.1:3000;") {
		t.Fatalf("vhost proxy tidak rollback ke port 3000:\n%s", string(rawAfterRB))
	}

	// Pastikan EnsureWebSocketMap memperbarui nginx.conf lama SEBELUM nginx -t, dan ikut rollback saat validasi gagal.
	nginxConfFile := filepath.Join(runtimeRoot, "etc", "nginx", "nginx.conf")
	if err := os.MkdirAll(filepath.Dir(nginxConfFile), 0o755); err != nil {
		t.Fatalf("mkdir nginx conf dir: %v", err)
	}
	legacyNginxConf := "events {}\nhttp {}\n"
	if err := os.WriteFile(nginxConfFile, []byte(legacyNginxConf), 0o644); err != nil {
		t.Fatalf("write legacy nginx.conf: %v", err)
	}
	sawWSMapBeforeValidate := false
	app.stateMu.Lock()
	app.nginxValidateFn = func(context.Context, appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		validateCalls++
		rawConf, readErr := os.ReadFile(nginxConfFile)
		if readErr == nil && strings.Contains(string(rawConf), "$connection_upgrade") {
			sawWSMapBeforeValidate = true
		}
		if failValidate {
			return runtimecontrol.NginxValidationResult{Valid: false, ErrorMessage: "mock nginx -t gagal"}, nil
		}
		return runtimecontrol.NginxValidationResult{Valid: true}, nil
	}
	app.stateMu.Unlock()

	failValidate = true
	if res := app.UpdateProjectProxyPort(proj.ID, 4001); res.Success {
		t.Fatalf("UpdateProjectProxyPort seharusnya gagal saat mock nginx -t gagal: %+v", res)
	}
	if !sawWSMapBeforeValidate {
		t.Fatalf("EnsureWebSocketMap harus dijalankan sebelum pra-validasi nginx -t")
	}
	restoredNginxConf, err := os.ReadFile(nginxConfFile)
	if err != nil {
		t.Fatalf("gagal membaca nginx.conf setelah rollback: %v", err)
	}
	if string(restoredNginxConf) != legacyNginxConf {
		t.Fatalf("nginx.conf tidak rollback ke kondisi awal:\n%s", string(restoredNginxConf))
	}

	failValidate = false
	okRes := app.UpdateProjectProxyPort(proj.ID, 5173)
	if !okRes.Success || okRes.Data != "127.0.0.1:5173" {
		t.Fatalf("UpdateProjectProxyPort(5173) gagal: %+v", okRes)
	}
	rawAfterOK, err := os.ReadFile(vhostFile)
	if err != nil {
		t.Fatalf("gagal membaca vhost setelah update: %v", err)
	}
	if !strings.Contains(string(rawAfterOK), "proxy_pass http://127.0.0.1:5173;") {
		t.Fatalf("vhost proxy belum diperbarui ke port 5173:\n%s", string(rawAfterOK))
	}

	// 6. ToggleProjectSSL pada proyek proxy.
	sslRes, err := app.ToggleProjectSSL(proj.ID, true)
	if err != nil || sslRes.Project == nil || !sslRes.Project.SSLEnabled {
		t.Fatalf("ToggleProjectSSL(true) pada proyek proxy gagal: %+v (%v)", sslRes, err)
	}
	rawSSL, err := os.ReadFile(vhostFile)
	if err != nil {
		t.Fatalf("gagal membaca vhost SSL proxy: %v", err)
	}
	if !strings.Contains(string(rawSSL), "listen 127.0.0.1:443 ssl;") || !strings.Contains(string(rawSSL), "proxy_pass http://127.0.0.1:5173;") || strings.Contains(string(rawSSL), "fastcgi_pass") {
		t.Fatalf("vhost SSL proxy tidak sesuai:\n%s", string(rawSSL))
	}

	// 7. UpdateSettings menolak port Nginx HTTP/HTTPS yang bertabrakan dengan proxy aktif,
	//    namun tidak memblokir perubahan unrelated jika ada proyek proxy lama berport 0.
	if _, err := app.UpdateSettings(SettingsPayload{
		HTTPPort:       5173,
		HTTPSPort:      443,
		MySQLPort:      3306,
		PHPCGIBasePort: 9001,
		PHPPoolWorkers: 4,
	}); err == nil {
		t.Fatalf("UpdateSettings harus menolak HTTPPort yang bentrok dengan proyek proxy")
	}
	if _, err := app.UpdateSettings(SettingsPayload{
		HTTPPort:       80,
		HTTPSPort:      5173,
		MySQLPort:      3306,
		PHPCGIBasePort: 9001,
		PHPPoolWorkers: 4,
	}); err == nil {
		t.Fatalf("UpdateSettings harus menolak HTTPSPort yang bentrok dengan proyek proxy")
	}
	if _, err := app.UpdateSettings(SettingsPayload{
		HTTPPort:       80,
		HTTPSPort:      443,
		MySQLPort:      3306,
		PHPCGIBasePort: 9001,
		PHPPoolWorkers: 4,
		MinimizeToTray: false,
	}); err != nil {
		t.Fatalf("UpdateSettings non-bentrok harus sukses: %v", err)
	}

	// 8. RemoveProject menghapus vhost proxy.
	if _, err := app.RemoveProject(proj.ID); err != nil {
		t.Fatalf("RemoveProject proxy gagal: %v", err)
	}
	if _, statErr := os.Stat(vhostFile); !os.IsNotExist(statErr) {
		t.Fatalf("file vhost proxy seharusnya terhapus setelah RemoveProject")
	}
}

func TestResolveRuntimeRootPrefersExeDirOverCWD(t *testing.T) {
	base := t.TempDir()
	exeDir := filepath.Join(base, "install")
	cwdDir := filepath.Join(base, "workspace")
	exeRuntime := filepath.Join(exeDir, "runtime")
	cwdRuntime := filepath.Join(cwdDir, "runtime")
	exePath := filepath.Join(exeDir, "HavenAMP.exe")

	if err := os.MkdirAll(exeRuntime, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwdRuntime, 0o755); err != nil {
		t.Fatal(err)
	}

	// Both exist -> must prefer <exeDir>\runtime.
	if got := resolveRuntimeRootFrom(exePath, cwdDir); got != exeRuntime {
		t.Fatalf("both exist: got %q, want %q", got, exeRuntime)
	}

	// Only <cwd>\runtime exists (dev go run mode) -> fallback to <cwd>\runtime.
	missingExePath := filepath.Join(base, "go-build-temp", "HavenAMP.exe")
	if got := resolveRuntimeRootFrom(missingExePath, cwdDir); got != cwdRuntime {
		t.Fatalf("only cwd exists: got %q, want %q", got, cwdRuntime)
	}

	// Neither exists -> default to <exeDir>\runtime.
	emptyCWD := filepath.Join(base, "empty")
	wantDefault := filepath.Join(filepath.Dir(missingExePath), "runtime")
	if got := resolveRuntimeRootFrom(missingExePath, emptyCWD); got != wantDefault {
		t.Fatalf("neither exists: got %q, want %q", got, wantDefault)
	}

	// <exeDir>\runtime is a regular file (not dir) while <cwd>\runtime is dir -> fallback to <cwd>\runtime.
	fileExeDir := filepath.Join(base, "file-exe")
	if err := os.MkdirAll(fileExeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fileExeDir, "runtime"), []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveRuntimeRootFrom(filepath.Join(fileExeDir, "HavenAMP.exe"), cwdDir); got != cwdRuntime {
		t.Fatalf("exe runtime is file: got %q, want %q", got, cwdRuntime)
	}

	// Empty exePath and empty cwd -> "runtime".
	if got := resolveRuntimeRootFrom("", ""); got != "runtime" {
		t.Fatalf("both empty: got %q, want %q", got, "runtime")
	}
}

func TestUpgradeV110PreservesRuntimeState(t *testing.T) {
	base := t.TempDir()
	appRoot := filepath.Join(base, "HavenAMP")
	runtimeRoot := filepath.Join(appRoot, "runtime")

	// Simulate an existing v1.10 installation with 5 sentinel runtime files.
	v110ConfigJSON := `{
  "version": "1.0.0",
  "firstRunCompleted": true,
  "activeWebServer": "nginx",
  "activePhpVersion": "php-8.2",
  "ports": {
    "http": 8080,
    "https": 8443,
    "mysql": 3307,
    "phpCgiBase": 9001
  },
  "phpPoolWorkers": 3,
  "syncUserPath": true,
  "minimizeToTray": true
}
`
	sentinels := map[string][]byte{
		filepath.Join(runtimeRoot, "bin", "php", "php-8.2", "php-cgi.exe"): []byte("MZ-v110-php-cgi-sentinel"),
		filepath.Join(runtimeRoot, "bin", "nginx", "nginx.exe"):           []byte("MZ-v110-nginx-sentinel"),
		filepath.Join(runtimeRoot, "bin", "mysql", "bin", "mysqld.exe"):   []byte("MZ-v110-mysqld-sentinel"),
		filepath.Join(runtimeRoot, "config", "app.json"):                  []byte(v110ConfigJSON),
		filepath.Join(runtimeRoot, "data", "mysql", "sentinel.ibd"):       {0x00, 0xFE, 0xED, 0xFA, 0xCE, 0x11, 0x00, 0x42, 'v', '1', '1', '0'},
	}
	for p, content := range sentinels {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Build a valid core release ZIP containing valid PE stubs for HavenAMP.exe and havenamp-hosts.exe.
	makePE := func(tag string) []byte {
		buf := make([]byte, 128)
		buf[0] = 'M'
		buf[1] = 'Z'
		copy(buf[2:], tag)
		return buf
	}
	zipPath := filepath.Join(base, "HavenAMP-v1.13.0-core-windows-amd64.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for name, data := range map[string][]byte{
		"HavenAMP.exe":       makePE("havenamp-v1.13.0"),
		"havenamp-hosts.exe": makePE("havenamp-hosts-v1.13.0"),
	} {
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			_ = zf.Close()
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			_ = zw.Close()
			_ = zf.Close()
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = zf.Close()
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(base, "update-work")
	pkg, err := updater.StageAndValidateZip(zipPath, workDir, nil)
	if err != nil {
		t.Fatalf("StageAndValidateZip failed: %v", err)
	}
	if pkg.Kind != updater.PackageKindCore || !pkg.HasCoreExe {
		t.Fatalf("unexpected staged package: %+v", pkg)
	}

	applied, err := updater.ApplyRuntimeComponents(pkg, appRoot, runtimeRoot, nil)
	if err != nil {
		t.Fatalf("ApplyRuntimeComponents failed: %v", err)
	}
	if len(applied) != 0 {
		t.Fatalf("core archive must not touch runtime components, applied: %v", applied)
	}

	// Simulate core binary swap into appRoot from pkg.CoreStageDir.
	for _, coreName := range []string{"HavenAMP.exe", "havenamp-hosts.exe"} {
		srcBytes, err := os.ReadFile(filepath.Join(pkg.CoreStageDir, coreName))
		if err != nil {
			t.Fatalf("read staged %s: %v", coreName, err)
		}
		if err := os.WriteFile(filepath.Join(appRoot, coreName), srcBytes, 0o755); err != nil {
			t.Fatalf("write core %s: %v", coreName, err)
		}
	}

	// Verify resolveRuntimeRootFrom still picks <appRoot>\runtime even when launched from another cwd containing a decoy runtime dir.
	decoyCWD := filepath.Join(base, "decoy-cwd")
	if err := os.MkdirAll(filepath.Join(decoyCWD, "runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveRuntimeRootFrom(filepath.Join(appRoot, "HavenAMP.exe"), decoyCWD); got != runtimeRoot {
		t.Fatalf("post-upgrade resolveRuntimeRootFrom = %q, want %q", got, runtimeRoot)
	}

	// Verify config.Load() preserves custom v1.10 configuration.
	cfgPath := filepath.Join(runtimeRoot, "config", "app.json")
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if !loaded.FirstRunCompleted || loaded.ActivePHPVersion != "php-8.2" || loaded.Ports.HTTP != 8080 || loaded.Ports.HTTPS != 8443 || loaded.Ports.MySQL != 3307 || loaded.PHPPoolWorkers != 3 {
		t.Fatalf("v1.10 config was not preserved: %+v", loaded)
	}

	// Verify 100% of sentinel runtime files remain byte-for-byte identical.
	for p, want := range sentinels {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("missing sentinel file %s: %v", p, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("sentinel file %s changed after upgrade:\ngot:  %x\nwant: %x", p, got, want)
		}
	}
}

func TestShutdownPreventsLateServiceAndTunnelStart(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	if app.initErr != nil {
		t.Fatalf("newAppWithRuntimeRoot: %v", app.initErr)
	}

	// Register a dummy Laravel project and proxy project to exercise queue/devserver/share guards.
	laravelDir := filepath.Join(t.TempDir(), "laravel-app")
	if err := os.MkdirAll(laravelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(laravelDir, "artisan"), []byte("<?php"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := app.registry.Add(laravelDir, "laravel-app")
	if err != nil {
		t.Fatal(err)
	}

	// Race shutdown against concurrent service/worker/share start attempts under -race.
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			_, _ = app.StartAllServices()
			_ = app.StartService("nginx")
			_ = app.ReloadService("nginx")
			_ = app.ToggleProjectQueueWorker(proj.ID, true)
			_ = app.ToggleProjectDevServer(proj.ID, true)
			_, _ = app.StartProjectShareWithProvider(proj.ID, "cloudflare")
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-gate
		app.shutdown(context.Background())
	}()

	close(gate)
	wg.Wait()

	if !app.quitting.Load() {
		t.Fatal("expected quitting flag true after shutdown")
	}
	if err := app.lifecycleContext().Err(); err == nil {
		t.Fatal("expected shutdownCtx canceled after shutdown")
	}

	// Post-shutdown starts must all be rejected cleanly.
	if _, err := app.StartAllServices(); err == nil || !strings.Contains(strings.ToLower(err.Error()), "ditutup") {
		t.Fatalf("StartAllServices after shutdown should fail with closing error, got: %v", err)
	}
	if err := app.StartService("nginx"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "ditutup") {
		t.Fatalf("StartService after shutdown should fail with closing error, got: %v", err)
	}
	if err := app.ReloadService("nginx"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "ditutup") {
		t.Fatalf("ReloadService after shutdown should fail with closing error, got: %v", err)
	}
	if res := app.ToggleProjectQueueWorker(proj.ID, true); res.Success || !strings.Contains(strings.ToLower(res.Message), "ditutup") {
		t.Fatalf("ToggleProjectQueueWorker after shutdown should fail, got: %+v", res)
	}
	if res := app.ToggleProjectDevServer(proj.ID, true); res.Success || !strings.Contains(strings.ToLower(res.Message), "ditutup") {
		t.Fatalf("ToggleProjectDevServer after shutdown should fail, got: %+v", res)
	}
	if _, err := app.StartProjectShareWithProvider(proj.ID, "cloudflare"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "ditutup") {
		t.Fatalf("StartProjectShareWithProvider after shutdown should fail, got: %v", err)
	}
	if st := app.shareMgr.Status(); st.ActiveCount != 0 {
		t.Fatalf("expected 0 active tunnels after shutdown, got %+v", st)
	}
}