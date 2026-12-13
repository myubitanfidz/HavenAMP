//go:build windows

package main

import (
    "archive/zip"
    "context"
    "net"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "time"

    "havenamp/internal/project"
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

    // 2. Security boundary: OpenProjectTerminal & OpenProjectInVSCode menolak path tidak terdaftar
    unregisteredDir := filepath.Join(baseDir, "outside-project")
    if err := os.MkdirAll(unregisteredDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder luar: %v", err)
    }
    if err := app.OpenProjectTerminal(unregisteredDir); err == nil {
        t.Fatalf("OpenProjectTerminal seharusnya menolak folder yang belum terdaftar di registry")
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