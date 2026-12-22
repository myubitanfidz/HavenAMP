package vhost

import (
    "context"
    "errors"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"
    "unsafe"

    "golang.org/x/sys/windows"

    "havenamp/internal/core"
)

func TestValidateDomainRejectsUnsafeInput(t *testing.T) {
    validCases := []string{
        "uks-digital.test",
        "api.proyek1.test",
        "db.test",
    }
    for _, domain := range validCases {
        if err := ValidateDomain(domain); err != nil {
            t.Fatalf("domain valid %q seharusnya lolos, dapat error: %v", domain, err)
        }
    }

    invalidCases := []string{
        "",
        "localhost",
        "UpperCase.test",
        "spasi nama.test",
        "injeksi.test\n127.0.0.1 evil.com",
        "-awal-dash.test",
        "tanda;titik-koma.test",
    }
    for _, domain := range invalidCases {
        if err := ValidateDomain(domain); err == nil {
            t.Fatalf("domain tidak valid %q seharusnya ditolak", domain)
        }
    }
}

func TestSyncHostsContentPreservesManualEntries(t *testing.T) {
    initial := "# Komentar bawaan Windows\r\n127.0.0.1 localhost\r\n192.168.1.50 nas.local\r\n"

    firstPass, err := SyncHostsContent(initial, []string{"proyek-b.test", "proyek-a.test", "proyek-a.test"})
    if err != nil {
        t.Fatalf("SyncHostsContent pertama gagal: %v", err)
    }

    for _, mustExist := range []string{
        "127.0.0.1 localhost",
        "192.168.1.50 nas.local",
        HostsBlockStart,
        "127.0.0.1   proyek-a.test",
        "127.0.0.1   proyek-b.test",
        HostsBlockEnd,
    } {
        if !strings.Contains(firstPass, mustExist) {
            t.Fatalf("hasil hosts tidak memuat %q:\n%s", mustExist, firstPass)
        }
    }

    cleared, err := SyncHostsContent(firstPass, nil)
    if err != nil {
        t.Fatalf("SyncHostsContent kosong gagal: %v", err)
    }
    if strings.Contains(cleared, HostsBlockStart) || strings.Contains(cleared, "proyek-a.test") {
        t.Fatalf("blok HavenAMP seharusnya terhapus saat daftar domain kosong:\n%s", cleared)
    }
    if !strings.Contains(cleared, "192.168.1.50 nas.local") {
        t.Fatalf("entri manual pengguna ikut terhapus:\n%s", cleared)
    }
}

func TestSyncHostsContentMigratesLegacyLiplBlocks(t *testing.T) {
    legacy := strings.Join([]string{
        "127.0.0.1 localhost",
        "192.168.1.50 nas.local",
        "",
        "# >>> LIPL_MANAGED_START",
        "127.0.0.1   lama.test",
        "127.0.0.1   db.test",
        "# <<< LIPL_MANAGED_END",
        "",
        "# Managed by lipl (START)",
        "127.0.0.1   lama2.test",
        "# Managed by lipl (END)",
    }, "\r\n") + "\r\n"

    migrated, err := SyncHostsContent(legacy, []string{"baru.test", "db.test"})
    if err != nil {
        t.Fatalf("SyncHostsContent migrasi gagal: %v", err)
    }
    for _, legacyToken := range []string{
        "LIPL_MANAGED_START",
        "LIPL_MANAGED_END",
        "Managed by lipl",
        "lama.test",
        "lama2.test",
    } {
        if strings.Contains(migrated, legacyToken) {
            t.Fatalf("blok legacy %q seharusnya sudah dibersihkan:\n%s", legacyToken, migrated)
        }
    }
    for _, want := range []string{
        "127.0.0.1 localhost",
        "192.168.1.50 nas.local",
        HostsBlockStart,
        "127.0.0.1   baru.test",
        "127.0.0.1   db.test",
        HostsBlockEnd,
    } {
        if !strings.Contains(migrated, want) {
            t.Fatalf("hasil migrasi hosts tidak memuat %q:\n%s", want, migrated)
        }
    }
}

func TestSyncHostsFileRejectsReparseAndReportsBackupOnError(t *testing.T) {
    tmp := t.TempDir()
    targetDir := filepath.Join(tmp, "target")
    if err := os.MkdirAll(targetDir, 0o755); err != nil {
        t.Fatal(err)
    }

    juncHosts := filepath.Join(tmp, "hosts-junc")
    if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", juncHosts, targetDir).CombinedOutput(); err != nil {
        t.Fatalf("mklink /J hosts failed: %v (%s)", err, string(out))
    }
    if err := SyncHostsFile(juncHosts, []string{"app.test"}); err == nil {
        t.Fatal("expected SyncHostsFile to reject reparse point hostsPath")
    }

    hostsFile := filepath.Join(tmp, "hosts")
    if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\r\n"), 0o644); err != nil {
        t.Fatal(err)
    }
    bakJunc := hostsFile + ".havenamp.bak"
    if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", bakJunc, targetDir).CombinedOutput(); err != nil {
        t.Fatalf("mklink /J bak failed: %v (%s)", err, string(out))
    }
    if err := SyncHostsFile(hostsFile, []string{"app.test"}); err == nil {
        t.Fatal("expected SyncHostsFile to reject reparse point backupPath")
    }
    _ = os.Remove(bakJunc)

    ptr, err := windows.UTF16PtrFromString(hostsFile)
    if err != nil {
        t.Fatal(err)
    }
    h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
    if err != nil {
        t.Fatalf("CreateFile lock failed: %v", err)
    }
    defer func() { _ = windows.CloseHandle(h) }()

    err = SyncHostsFile(hostsFile, []string{"app.test"})
    if err == nil || !strings.Contains(err.Error(), ".havenamp.bak") {
        t.Fatalf("expected write error to include .havenamp.bak path, got: %v", err)
    }
}

func TestSyncHostsFileHandlesReadOnlyAndHasManagedDomain(t *testing.T) {
    hostsPath := filepath.Join(t.TempDir(), "hosts")
    if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\r\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat file hosts uji: %v", err)
    }
    if err := os.Chmod(hostsPath, 0o444); err != nil {
        t.Fatalf("gagal mengatur atribut read-only: %v", err)
    }
    t.Cleanup(func() {
        _ = os.Chmod(hostsPath, 0o644)
    })

    if HasManagedDomain(hostsPath, "db.test") {
        t.Fatalf("db.test seharusnya belum terdeteksi sebelum sinkronisasi")
    }

    if err := SyncHostsFile(hostsPath, []string{"toko.test", "db.test"}); err != nil {
        t.Fatalf("SyncHostsFile gagal pada file read-only: %v", err)
    }

    if !HasManagedDomain(hostsPath, "db.test") || !HasManagedDomain(hostsPath, "toko.test") {
        t.Fatalf("HasManagedDomain gagal mendeteksi domain yang baru ditulis")
    }
    if !core.FileExists(hostsPath + ".havenamp.bak") {
        t.Fatalf("file cadangan .havenamp.bak seharusnya terbentuk")
    }
}

func TestHasManagedDomainRequiresIPv4Loopback(t *testing.T) {
    hostsPath := filepath.Join(t.TempDir(), "hosts")
    content := strings.Join([]string{
        "::1   ipv6only.test",
        "192.168.1.10   lanonly.test",
        "# 127.0.0.1   commented.test",
        "127.0.0.1   alias.test valid.test # inline comment",
    }, "\r\n") + "\r\n"
    if err := os.WriteFile(hostsPath, []byte(content), 0o644); err != nil {
        t.Fatalf("gagal menulis hosts uji: %v", err)
    }

    if HasManagedDomain(hostsPath, "ipv6only.test") {
        t.Fatalf("HasManagedDomain seharusnya mengembalikan false untuk entri ::1")
    }
    if HasManagedDomain(hostsPath, "lanonly.test") {
        t.Fatalf("HasManagedDomain seharusnya mengembalikan false untuk entri IP non-127.0.0.1")
    }
    if HasManagedDomain(hostsPath, "commented.test") {
        t.Fatalf("HasManagedDomain seharusnya mengabaikan baris komentar")
    }
    if !HasManagedDomain(hostsPath, "valid.test") {
        t.Fatalf("HasManagedDomain seharusnya mengembalikan true untuk entri 127.0.0.1 valid.test")
    }
}

func TestRegistryAddDetectLaravelAndRelocate(t *testing.T) {
    baseDir := t.TempDir()
    registryPath := filepath.Join(baseDir, "config", "projects.json")

    laravelDir := filepath.Join(baseDir, "drive_d", "UKS Digital")
    if err := os.MkdirAll(filepath.Join(laravelDir, "public"), 0o755); err != nil {
        t.Fatalf("gagal membuat struktur Laravel uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(laravelDir, "artisan"), []byte("#!/usr/bin/env php\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat file artisan uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(laravelDir, "public", "index.php"), []byte("<?php echo 'ok';"), 0o644); err != nil {
        t.Fatalf("gagal membuat public/index.php uji: %v", err)
    }

    reg, err := NewRegistry(registryPath)
    if err != nil {
        t.Fatalf("gagal membuat Registry: %v", err)
    }

    project, err := reg.Add(laravelDir, "")
    if err != nil {
        t.Fatalf("Add proyek Laravel gagal: %v", err)
    }
    if project.Domain != "uks-digital.test" {
        t.Fatalf("domain tidak sesuai: dapat %q, harap %q", project.Domain, "uks-digital.test")
    }
    if project.Framework != FrameworkLaravel {
        t.Fatalf("framework tidak terdeteksi Laravel: dapat %q", project.Framework)
    }
    if filepath.Base(project.DocumentRoot) != "public" {
        t.Fatalf("documentRoot Laravel seharusnya mengarah ke folder public: dapat %q", project.DocumentRoot)
    }

    relocatedDir := filepath.Join(baseDir, "drive_e", "uks-moved")
    if err := os.MkdirAll(relocatedDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder relokasi: %v", err)
    }
    if err := os.WriteFile(filepath.Join(relocatedDir, "index.php"), []byte("<?php"), 0o644); err != nil {
        t.Fatalf("gagal membuat index.php relokasi: %v", err)
    }

    moved, err := reg.Relocate(project.ID, relocatedDir)
    if err != nil {
        t.Fatalf("Relocate proyek gagal: %v", err)
    }
    if moved.Domain != project.Domain {
        t.Fatalf("Relocate tidak boleh mengubah domain proyek: dapat %q", moved.Domain)
    }
    if moved.Framework != FrameworkPHP || moved.DocumentRoot != relocatedDir {
        t.Fatalf("Relocate seharusnya memperbarui documentRoot & framework: %+v", moved)
    }

    sslUpdated, err := reg.SetSSL(project.ID, true)
    if err != nil || !sslUpdated.SSLEnabled {
        t.Fatalf("SetSSL(true) gagal: %+v (%v)", sslUpdated, err)
    }

    reloaded, err := NewRegistry(registryPath)
    if err != nil {
        t.Fatalf("gagal memuat ulang Registry: %v", err)
    }
    got, ok := reloaded.Get(project.ID)
    if !ok || got.RootPath != relocatedDir || !got.SSLEnabled {
        t.Fatalf("proyek setelah reload tidak cocok: %+v", got)
    }
}

func TestNginxGeneratorSyncHTTPHTTPSAndAdminer(t *testing.T) {
    baseDir := t.TempDir()
    sitesDir := filepath.Join(baseDir, "etc", "nginx", "sites-enabled")
    confDir := filepath.Join(baseDir, "etc", "nginx")
    sslDir := filepath.Join(baseDir, "etc", "ssl")
    adminerDir := filepath.Join(baseDir, "bin", "adminer")

    for _, dir := range []string{sitesDir, adminerDir} {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder uji: %v", err)
        }
    }

    if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php // stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub adminer.php: %v", err)
    }

    customFile := filepath.Join(sitesDir, "custom-manual.conf")
    staleFile := filepath.Join(sitesDir, "auto.proyek-lama.test.conf")
    if err := os.WriteFile(customFile, []byte("# aturan manual"), 0o644); err != nil {
        t.Fatalf("gagal membuat file custom: %v", err)
    }
    if err := os.WriteFile(staleFile, []byte("# vhost lama"), 0o644); err != nil {
        t.Fatalf("gagal membuat file stale: %v", err)
    }

    gen, err := NewNginxGenerator(NginxGeneratorConfig{
        SitesEnabledDir: sitesDir,
        NginxConfDir:    confDir,
        SSLDir:          sslDir,
        AdminerDir:      adminerDir,
        HTTPPort:        80,
        HTTPSPort:       443,
    })
    if err != nil {
        t.Fatalf("gagal membuat NginxGenerator: %v", err)
    }

    projects := []Project{
        {
            ID:           "prj_app",
            Name:         "app",
            Domain:       "app.test",
            RootPath:     filepath.Join(baseDir, "app"),
            DocumentRoot: filepath.Join(baseDir, "app", "public"),
            Framework:    FrameworkLaravel,
            SSLEnabled:   true,
            AutoManaged:  true,
        },
    }

    changed, err := gen.SyncAll(projects)
    if err != nil {
        t.Fatalf("SyncAll Nginx gagal: %v", err)
    }
    if !changed {
        t.Fatalf("SyncAll pertama seharusnya melaporkan changed=true")
    }

    generatedPath := filepath.Join(sitesDir, "auto.app.test.conf")
    raw, err := os.ReadFile(generatedPath)
    if err != nil {
        t.Fatalf("vhost auto.app.test.conf tidak terbentuk: %v", err)
    }
    content := string(raw)
    for _, expected := range []string{
        "return 301 https://$host$request_uri;",
        "listen 127.0.0.1:443 ssl;",
        "http2 on;",
        "app.test.crt",
        "app.test.key",
        "fastcgi_param HTTPS on;",
        "fastcgi_pass havenamp_php_pool;",
    } {
        if !strings.Contains(content, expected) {
            t.Fatalf("vhost HTTPS tidak memuat %q:\n%s", expected, content)
        }
    }

    adminerVHost := filepath.Join(sitesDir, "auto.db.test.conf")
    adminerRaw, err := os.ReadFile(adminerVHost)
    if err != nil {
        t.Fatalf("vhost auto.db.test.conf seharusnya terbentuk otomatis: %v", err)
    }
    adminerConf := string(adminerRaw)
    for _, expected := range []string{
        "listen 127.0.0.1:80;",
        "server_name db.test;",
        "try_files $uri $uri/ /index.php?$query_string;",
        `location ~ \.php$`,
    } {
        if !strings.Contains(adminerConf, expected) {
            t.Fatalf("vhost Adminer tidak memuat %q:\n%s", expected, adminerConf)
        }
    }
    if !core.FileExists(filepath.Join(adminerDir, "index.php")) {
        t.Fatalf("peluncur index.php Adminer seharusnya otomatis dibuat")
    }
    if !core.FileExists(filepath.Join(adminerDir, "adminer.css")) {
        t.Fatalf("tema adminer.css Adminer seharusnya otomatis dibuat di sebelah index.php")
    }

    if core.FileExists(staleFile) {
        t.Fatalf("file stale %s seharusnya otomatis dihapus", staleFile)
    }
    if !core.FileExists(customFile) {
        t.Fatalf("file konfigurasi manual %s tidak boleh dihapus", customFile)
    }
}

func TestReservedDomainsRejected(t *testing.T) {
    for _, d := range []string{"db.test", "DB.TEST", "db.test.", "mail.test", "MAIL.TEST", "mail.test.", "localhost", "localhost.test", "app.localhost"} {
        if !IsReservedDomain(d) {
            t.Fatalf("IsReservedDomain(%q) seharusnya true", d)
        }
    }
    for _, d := range []string{"app.test", "mydb.test", "db.example.test"} {
        if IsReservedDomain(d) {
            t.Fatalf("IsReservedDomain(%q) seharusnya false", d)
        }
    }

    baseDir := t.TempDir()
    reg, err := NewRegistry(filepath.Join(baseDir, "projects.json"))
    if err != nil {
        t.Fatalf("gagal membuat Registry: %v", err)
    }
    dbDir := filepath.Join(baseDir, "db")
    if err := os.MkdirAll(dbDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder uji: %v", err)
    }
    if _, err := reg.Add(dbDir, ""); err == nil {
        t.Fatalf("Add folder bernama db seharusnya ditolak (bentrok db.test)")
    }
    mailDir := filepath.Join(baseDir, "mail")
    if err := os.MkdirAll(mailDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder mail uji: %v", err)
    }
    if _, err := reg.Add(mailDir, ""); err == nil {
        t.Fatalf("Add folder bernama mail seharusnya ditolak (bentrok mail.test)")
    }
    if _, err := reg.Add(dbDir, "localhost"); err == nil {
        t.Fatalf("Add dengan domain localhost seharusnya ditolak")
    }
    if _, err := reg.Add(dbDir, "db-app"); err != nil {
        t.Fatalf("Add dengan domain non-reserved seharusnya lolos: %v", err)
    }
}

func TestAdminerLauncherRejectsProxyHeaders(t *testing.T) {
    for _, header := range []string{"HTTP_CF_CONNECTING_IP", "HTTP_CF_RAY", "HTTP_X_FORWARDED_FOR", "HTTP_X_REAL_IP", "HTTP_FORWARDED", "HTTP_CDN_LOOP"} {
        if !strings.Contains(adminerLauncherPHP, "'"+header+"'") {
            t.Fatalf("peluncur Adminer seharusnya menolak header %s", header)
        }
    }
    if strings.Index(adminerLauncherPHP, "HTTP_CF_CONNECTING_IP") > strings.Index(adminerLauncherPHP, "require __DIR__") {
        t.Fatalf("cek header proxy harus terjadi sebelum adminer.php dimuat")
    }
}

func TestFormatWin32CommandLineQuoting(t *testing.T) {
    args := []string{
        "-action",
        "sync",
        "-domains-file",
        `C:\Program Files\My App\havenamp-hosts.txt`,
        `C:\folder with space\`,
        `hello "world"`,
        `a\"b`,
        "",
    }

    cmdLine := formatWin32CommandLine(args)
    if !strings.Contains(cmdLine, `"C:\Program Files\My App\havenamp-hosts.txt"`) {
        t.Fatalf("path berspasi tidak ter-quote dengan benar: %s", cmdLine)
    }

    fullCmdLine := "havenamp-hosts.exe " + cmdLine
    ptr, err := windows.UTF16PtrFromString(fullCmdLine)
    if err != nil {
        t.Fatalf("UTF16PtrFromString gagal: %v", err)
    }
    var argc int32
    argv, err := windows.CommandLineToArgv(ptr, &argc)
    if err != nil {
        t.Fatalf("CommandLineToArgv gagal: %v", err)
    }
    defer func() {
        _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(argv)))
    }()

    if int(argc) != len(args)+1 {
        t.Fatalf("jumlah argumen hasil parse tidak cocok: dapat %d, harap %d (%s)", argc, len(args)+1, cmdLine)
    }
    for i, want := range args {
        got := windows.UTF16ToString(argv[i+1][:])
        if got != want {
            t.Fatalf("argumen indeks %d tidak cocok: dapat %q, harap %q (cmdLine=%s)", i, got, want, cmdLine)
        }
    }
}

func TestRunHelperElevatedRespectsCancelledContext(t *testing.T) {
    dummyExe := filepath.Join(t.TempDir(), "havenamp-hosts.exe")
    if err := os.WriteFile(dummyExe, []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat dummy exe: %v", err)
    }

    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    err := runHelperElevated(ctx, dummyExe, []string{"-action", "sync"})
    if !errors.Is(err, context.Canceled) {
        t.Fatalf("runHelperElevated dengan context dibatalkan seharusnya mengembalikan context.Canceled, dapat %v", err)
    }
}

func assertValidAdminerCSS(t *testing.T, cssPath string) {
    t.Helper()
    raw, err := os.ReadFile(cssPath)
    if err != nil {
        t.Fatalf("adminer.css seharusnya ditulis di %s: %v", cssPath, err)
    }
    css := strings.TrimSpace(string(raw))
    if css == "" {
        t.Fatalf("adminer.css tidak boleh kosong")
    }
    for _, token := range []string{
        "#menu",
        "#breadcrumb",
        "prefers-color-scheme: dark",
        `:root[data-theme="dark"]`,
        `:root[data-theme="light"]`,
        "#09090b",
        "#f8fafc",
        "position: sticky;",
        "tabular-nums",
        "scrollbar-width: thin;",
        "@supports not (scrollbar-color: auto)",
        "min-height: 160px;",
        `[value="Drop"]`,
        "@media",
    } {
        if !strings.Contains(css, token) {
            t.Fatalf("adminer.css seharusnya memuat aturan tema %q", token)
        }
    }
}

func TestEnsureAdminerLauncherWritesThemeCSS(t *testing.T) {
    t.Run("fresh_dir", func(t *testing.T) {
        adminerDir := t.TempDir()
        adminerOrig := "<?php // original adminer"
        if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte(adminerOrig), 0o644); err != nil {
            t.Fatalf("gagal membuat stub adminer.php: %v", err)
        }

        ok, err := EnsureAdminerAssets(adminerDir)
        if err != nil || !ok {
            t.Fatalf("EnsureAdminerAssets gagal: ok=%v err=%v", ok, err)
        }
        indexRaw, err := os.ReadFile(filepath.Join(adminerDir, "index.php"))
        if err != nil {
            t.Fatalf("index.php seharusnya dibuat: %v", err)
        }
        indexContent := string(indexRaw)
        for _, token := range []string{
            "havenamp_adminer_theme",
            "data-theme",
            "ob_start",
            "Cerah",
            "Gelap",
            "Sistem",
            "require __DIR__ . '/adminer.php';",
        } {
            if !strings.Contains(indexContent, token) {
                t.Fatalf("index.php seharusnya memuat %q", token)
            }
        }
        assertValidAdminerCSS(t, filepath.Join(adminerDir, "adminer.css"))

        gotAdminer, err := os.ReadFile(filepath.Join(adminerDir, "adminer.php"))
        if err != nil || string(gotAdminer) != adminerOrig {
            t.Fatalf("adminer.php asli tidak boleh dimodifikasi")
        }
    })

    t.Run("updates_stale_havenamp_managed_assets", func(t *testing.T) {
        adminerDir := t.TempDir()
        if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php // stub"), 0o644); err != nil {
            t.Fatalf("gagal membuat stub adminer.php: %v", err)
        }
        indexPath := filepath.Join(adminerDir, "index.php")
        cssPath := filepath.Join(adminerDir, "adminer.css")
        staleIndex := "<?php\n// HAVENAMP_ADMINER_LAUNCHER\ninclude __DIR__ . '/adminer.php';\n"
        if err := os.WriteFile(indexPath, []byte(staleIndex), 0o644); err != nil {
            t.Fatalf("gagal membuat index.php lama: %v", err)
        }
        if err := os.WriteFile(cssPath, []byte("/* stale */"), 0o644); err != nil {
            t.Fatalf("gagal membuat adminer.css lama: %v", err)
        }

        ok, err := EnsureAdminerLauncher(adminerDir)
        if err != nil || !ok {
            t.Fatalf("EnsureAdminerLauncher gagal memperbarui aset lama: ok=%v err=%v", ok, err)
        }
        gotIndex, err := os.ReadFile(indexPath)
        if err != nil || string(gotIndex) != adminerLauncherPHP {
            t.Fatalf("index.php kelolaan HavenAMP seharusnya diperbarui otomatis")
        }
        assertValidAdminerCSS(t, cssPath)
    })

    t.Run("upgrades_legacy_lipl_launcher_assets", func(t *testing.T) {
        adminerDir := t.TempDir()
        if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php // stub"), 0o644); err != nil {
            t.Fatalf("gagal membuat stub adminer.php: %v", err)
        }
        indexPath := filepath.Join(adminerDir, "index.php")
        legacyIndex := "<?php\n// LIPL_ADMINER_LAUNCHER\ninclude __DIR__ . '/adminer.php';\n"
        if err := os.WriteFile(indexPath, []byte(legacyIndex), 0o644); err != nil {
            t.Fatalf("gagal membuat index.php legacy: %v", err)
        }

        ok, err := EnsureAdminerLauncher(adminerDir)
        if err != nil || !ok {
            t.Fatalf("EnsureAdminerLauncher gagal upgrade aset legacy: ok=%v err=%v", ok, err)
        }
        gotIndex, err := os.ReadFile(indexPath)
        if err != nil || string(gotIndex) != adminerLauncherPHP {
            t.Fatalf("index.php legacy LIPL seharusnya otomatis di-upgrade ke HavenAMP")
        }
    })

    t.Run("existing_custom_user_index", func(t *testing.T) {
        adminerDir := t.TempDir()
        if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php // stub"), 0o644); err != nil {
            t.Fatalf("gagal membuat stub adminer.php: %v", err)
        }
        customIndex := "<?php\n// custom user launcher\ninclude __DIR__ . '/adminer.php';\n"
        indexPath := filepath.Join(adminerDir, "index.php")
        if err := os.WriteFile(indexPath, []byte(customIndex), 0o644); err != nil {
            t.Fatalf("gagal membuat index.php kustom: %v", err)
        }

        ok, err := EnsureAdminerLauncher(adminerDir)
        if err != nil || !ok {
            t.Fatalf("EnsureAdminerLauncher gagal saat index.php kustom ada: ok=%v err=%v", ok, err)
        }
        gotIndex, err := os.ReadFile(indexPath)
        if err != nil {
            t.Fatalf("gagal membaca ulang index.php kustom: %v", err)
        }
        if string(gotIndex) != customIndex {
            t.Fatalf("index.php kustom pengguna tidak boleh ditimpa")
        }
        assertValidAdminerCSS(t, filepath.Join(adminerDir, "adminer.css"))
    })

    t.Run("no_adminer_binary", func(t *testing.T) {
        adminerDir := t.TempDir()
        ok, err := EnsureAdminerLauncher(adminerDir)
        if err != nil || ok {
            t.Fatalf("tanpa adminer.php seharusnya mengembalikan (false, nil), dapat (%v, %v)", ok, err)
        }
        if core.FileExists(filepath.Join(adminerDir, "adminer.css")) {
            t.Fatalf("adminer.css tidak boleh dibuat jika adminer.php tidak ada")
        }
    })
}

func TestRenderAdminerConfigServesStaticAssetsLocally(t *testing.T) {
    baseDir := t.TempDir()
    gen, err := NewNginxGenerator(NginxGeneratorConfig{
        SitesEnabledDir: filepath.Join(baseDir, "sites-enabled"),
        NginxConfDir:    filepath.Join(baseDir, "nginx"),
        AdminerDir:      filepath.Join(baseDir, "adminer"),
        HTTPPort:        8080,
    })
    if err != nil {
        t.Fatalf("gagal membuat NginxGenerator: %v", err)
    }

    conf, err := gen.RenderAdminerConfig()
    if err != nil {
        t.Fatalf("RenderAdminerConfig gagal: %v", err)
    }

    for _, expected := range []string{
        "listen 127.0.0.1:8080;",
        "server_name db.test;",
        "location / {\n        try_files $uri $uri/ /index.php?$query_string;",
        "location ~ \\.php$ {\n        try_files $uri =404;\n        fastcgi_pass havenamp_php_pool;",
        "location = /adminer.php {\n        deny all;\n    }",
    } {
        if !strings.Contains(conf, expected) {
            t.Fatalf("konfigurasi Adminer tidak memuat %q:\n%s", expected, conf)
        }
    }

    if strings.Contains(conf, "listen 8080;") || strings.Contains(conf, "listen 0.0.0.0") {
        t.Fatalf("konfigurasi Adminer harus tetap terisolasi di 127.0.0.1:\n%s", conf)
    }
    if strings.Contains(conf, `\.css$`) {
        t.Fatalf("aset statis .css tidak boleh diarahkan ke PHP-CGI:\n%s", conf)
    }
}

func TestRegistryCountAndNginxSyncAllNoOpWrite(t *testing.T) {
    baseDir := t.TempDir()
    reg, err := NewRegistry(filepath.Join(baseDir, "projects.json"))
    if err != nil {
        t.Fatalf("NewRegistry gagal: %v", err)
    }
    if got := reg.Count(); got != 0 {
        t.Fatalf("Count awal = %d, ingin 0", got)
    }

    p1Dir := filepath.Join(baseDir, "proj1")
    p2Dir := filepath.Join(baseDir, "proj2")
    for _, d := range []string{p1Dir, p2Dir} {
        if err := os.MkdirAll(d, 0o755); err != nil {
            t.Fatalf("mkdir %s: %v", d, err)
        }
        if err := os.WriteFile(filepath.Join(d, "index.php"), []byte("<?php"), 0o644); err != nil {
            t.Fatalf("write index.php: %v", err)
        }
    }

    added1, err := reg.Add(p1Dir, "alpha.test")
    if err != nil {
        t.Fatalf("reg.Add 1: %v", err)
    }
    if got := reg.Count(); got != 1 {
        t.Fatalf("Count setelah Add 1 = %d, ingin 1", got)
    }
    if _, err := reg.Add(p2Dir, "beta.test"); err != nil {
        t.Fatalf("reg.Add 2: %v", err)
    }
    if got := reg.Count(); got != 2 {
        t.Fatalf("Count setelah Add 2 = %d, ingin 2", got)
    }

    if allocs := testing.AllocsPerRun(100, func() { _ = reg.Count() }); allocs != 0 {
        t.Fatalf("Registry.Count() seharusnya 0 alokasi, dapat %.1f", allocs)
    }

    if _, err := reg.Remove(added1.ID); err != nil {
        t.Fatalf("reg.Remove: %v", err)
    }
    if got := reg.Count(); got != 1 {
        t.Fatalf("Count setelah Remove = %d, ingin 1", got)
    }

    sitesDir := filepath.Join(baseDir, "sites-enabled")
    adminerDir := filepath.Join(baseDir, "adminer")
    if err := os.MkdirAll(adminerDir, 0o755); err != nil {
        t.Fatalf("mkdir adminer: %v", err)
    }
    if err := os.WriteFile(filepath.Join(adminerDir, "adminer.php"), []byte("<?php"), 0o644); err != nil {
        t.Fatalf("write adminer.php: %v", err)
    }

    gen, err := NewNginxGenerator(NginxGeneratorConfig{
        SitesEnabledDir: sitesDir,
        NginxConfDir:    filepath.Join(baseDir, "nginx"),
        SSLDir:          filepath.Join(baseDir, "ssl"),
        AdminerDir:      adminerDir,
    })
    if err != nil {
        t.Fatalf("NewNginxGenerator: %v", err)
    }

    projects := reg.List()
    changed, err := gen.SyncAll(projects)
    if err != nil || !changed {
        t.Fatalf("SyncAll awal ingin (true, nil), dapat (%v, %v)", changed, err)
    }

    betaConfPath := filepath.Join(sitesDir, "auto.beta.test.conf")
    dbConfPath := filepath.Join(sitesDir, "auto.db.test.conf")
    pastTime := added1.CreatedAt.Add(-2 * 3600 * 1e9)
    for _, p := range []string{betaConfPath, dbConfPath} {
        if err := os.Chtimes(p, pastTime, pastTime); err != nil {
            t.Fatalf("Chtimes %s: %v", p, err)
        }
    }
    beforeBetaInfo, err := os.Stat(betaConfPath)
    if err != nil {
        t.Fatalf("Stat beta conf: %v", err)
    }
    beforeDBInfo, err := os.Stat(dbConfPath)
    if err != nil {
        t.Fatalf("Stat db conf: %v", err)
    }

    // Pemanggilan ulang dengan proyek identik wajib no-op (tanpa tulis ulang disk).
    changed, err = gen.SyncAll(projects)
    if err != nil || changed {
        t.Fatalf("SyncAll ulang identik ingin (false, nil), dapat (%v, %v)", changed, err)
    }

    afterBetaInfo, _ := os.Stat(betaConfPath)
    afterDBInfo, _ := os.Stat(dbConfPath)
    if !afterBetaInfo.ModTime().Equal(beforeBetaInfo.ModTime()) || !afterDBInfo.ModTime().Equal(beforeDBInfo.ModTime()) {
        t.Fatalf("SyncAll no-op tidak boleh memodifikasi file yang isinya tidak berubah")
    }

    // Penghapusan proyek usang harus melaporkan changed=true.
    changed, err = gen.SyncAll(nil)
    if err != nil || !changed {
        t.Fatalf("SyncAll penghapusan stale ingin (true, nil), dapat (%v, %v)", changed, err)
    }
}

func TestSyncHostsContentDeduplicatesUnmanagedEntries(t *testing.T) {
    t.Parallel()

    tests := []struct {
        name           string
        existing       string
        domains        []string
        wantExact      string
        wantContains   []string
        wantNotContain []string
        wantLineEnding string
    }{
        {
            name: "duplikat db.test di luar blok dibersihkan tanpa sentuh domain lain",
            existing: strings.Join([]string{
                "# Komentar sistem",
                "127.0.0.1\tlocalhost",
                "127.0.0.1   ayyubitanfidz.test",
                "127.0.0.1   masyubi-web.test",
                "127.0.0.1   db.test",
                HostsBlockStart,
                "127.0.0.1   db.test",
                HostsBlockEnd,
            }, "\r\n") + "\r\n",
            domains: []string{"db.test"},
            wantExact: strings.Join([]string{
                "# Komentar sistem",
                "127.0.0.1\tlocalhost",
                "127.0.0.1   ayyubitanfidz.test",
                "127.0.0.1   masyubi-web.test",
                HostsBlockStart,
                "127.0.0.1   db.test",
                HostsBlockEnd,
            }, "\r\n") + "\r\n",
            wantLineEnding: "\r\n",
        },
        {
            name: "duplikat dengan komentar inline, tab campuran, uppercase, dan IPv6",
            existing: strings.Join([]string{
                "127.0.0.1\t  db.test   # lama",
                "127.0.0.1   DB.TEST",
                "::1\tdb.test",
                "127.0.0.1   ayyubitanfidz.test",
            }, "\r\n") + "\r\n",
            domains: []string{"db.test"},
            wantExact: strings.Join([]string{
                "127.0.0.1   ayyubitanfidz.test",
                "",
                HostsBlockStart,
                "127.0.0.1   db.test",
                HostsBlockEnd,
            }, "\r\n") + "\r\n",
            wantLineEnding: "\r\n",
        },
        {
            name: "baris multi-hostname hanya hapus domain terkelola dan jaga token lain",
            existing: strings.Join([]string{
                "127.0.0.1   keep.test db.test",
                "::1\tkeep6.test\tDB.TEST # note",
                "127.0.0.1 localhost db.test",
            }, "\r\n") + "\r\n",
            domains: []string{"db.test"},
            wantContains: []string{
                "127.0.0.1   keep.test\r\n",
                "::1   keep6.test # note\r\n",
                "127.0.0.1   localhost\r\n",
                HostsBlockStart + "\r\n127.0.0.1   db.test\r\n" + HostsBlockEnd,
            },
            wantLineEnding: "\r\n",
        },
        {
            name: "baris komentar dan non-loopback tidak disentuh",
            existing: strings.Join([]string{
                "# 127.0.0.1 db.test",
                "192.168.1.50 db.test",
            }, "\r\n") + "\r\n",
            domains: []string{"db.test"},
            wantExact: strings.Join([]string{
                "# 127.0.0.1 db.test",
                "192.168.1.50 db.test",
                "",
                HostsBlockStart,
                "127.0.0.1   db.test",
                HostsBlockEnd,
            }, "\r\n") + "\r\n",
            wantLineEnding: "\r\n",
        },
        {
            name: "preservasi line ending LF",
            existing: strings.Join([]string{
                "127.0.0.1 localhost",
                "127.0.0.1   db.test",
            }, "\n") + "\n",
            domains: []string{"db.test"},
            wantExact: strings.Join([]string{
                "127.0.0.1 localhost",
                "",
                HostsBlockStart,
                "127.0.0.1   db.test",
                HostsBlockEnd,
            }, "\n") + "\n",
            wantLineEnding: "\n",
        },
    }

    for _, tc := range tests {
        tc := tc
        t.Run(tc.name, func(t *testing.T) {
            t.Parallel()
            got, err := SyncHostsContent(tc.existing, tc.domains)
            if err != nil {
                t.Fatalf("SyncHostsContent gagal: %v", err)
            }
            if tc.wantLineEnding == "\n" && strings.Contains(got, "\r\n") {
                t.Fatalf("output seharusnya mempertahankan LF tanpa CRLF:\n%q", got)
            }
            if tc.wantLineEnding == "\r\n" && !strings.Contains(got, "\r\n") {
                t.Fatalf("output seharusnya mempertahankan CRLF:\n%q", got)
            }
            if tc.wantExact != "" && got != tc.wantExact {
                t.Fatalf("hasil tidak cocok:\ngot:\n%q\nwant:\n%q", got, tc.wantExact)
            }
            for _, sub := range tc.wantContains {
                if !strings.Contains(got, sub) {
                    t.Fatalf("hasil seharusnya memuat %q:\n%q", sub, got)
                }
            }
            for _, sub := range tc.wantNotContain {
                if strings.Contains(got, sub) {
                    t.Fatalf("hasil tidak boleh memuat %q:\n%q", sub, got)
                }
            }
        })
    }
}

func TestRegistryProxyLifecycleAndLegacyBackwardCompat(t *testing.T) {
    baseDir := t.TempDir()
    registryPath := filepath.Join(baseDir, "config", "projects.json")
    if err := os.MkdirAll(filepath.Dir(registryPath), 0o755); err != nil {
        t.Fatalf("mkdir config: %v", err)
    }

    legacyDir := filepath.Join(baseDir, "legacy-app")
    if err := os.MkdirAll(legacyDir, 0o755); err != nil {
        t.Fatalf("mkdir legacy-app: %v", err)
    }
    legacyJSON := fmt.Sprintf(`{"projects":[{"id":"prj_legacy","name":"legacy-app","domain":"legacy-app.test","rootPath":%q,"documentRoot":%q,"framework":"php","sslEnabled":false,"autoManaged":true}]}`, legacyDir, legacyDir)
    if err := os.WriteFile(registryPath, []byte(legacyJSON), 0o644); err != nil {
        t.Fatalf("write legacy projects.json: %v", err)
    }

    reg, err := NewRegistry(registryPath)
    if err != nil {
        t.Fatalf("NewRegistry legacy: %v", err)
    }
    legacy, ok := reg.Get("prj_legacy")
    if !ok {
        t.Fatalf("proyek legacy tidak ditemukan")
    }
    if legacy.EffectiveProjectType() != ProjectTypePHP || legacy.IsProxy() {
        t.Fatalf("proyek legacy tanpa field type harus default ke php: %+v", legacy)
    }

    if _, err := reg.SetProxyPort(legacy.ID, 3000, 80, 443); err == nil {
        t.Fatalf("SetProxyPort harus menolak proyek non-proxy")
    }

    nodeDir := filepath.Join(baseDir, "node-api")
    if err := os.MkdirAll(nodeDir, 0o755); err != nil {
        t.Fatalf("mkdir node-api: %v", err)
    }
    if _, err := reg.AddProxy(nodeDir, "api-loop", 80, 80, 443); err == nil {
        t.Fatalf("AddProxy harus menolak port bentrok HTTP")
    }
    if _, err := reg.AddProxy(nodeDir, "api-ssl-loop", 443, 80, 443); err == nil {
        t.Fatalf("AddProxy harus menolak port bentrok HTTPS")
    }
    if _, err := reg.AddProxy(nodeDir, "api-zero", 0, 80, 443); err == nil {
        t.Fatalf("AddProxy harus menolak port 0")
    }

    proxyProj, err := reg.AddProxy(nodeDir, "node-api", 3000, 80, 443)
    if err != nil {
        t.Fatalf("AddProxy valid gagal: %v", err)
    }
    if !proxyProj.IsProxy() || proxyProj.Type != ProjectTypeProxy || proxyProj.Framework != FrameworkProxy || proxyProj.ProxyPort != 3000 || proxyProj.PHPVersion != "" {
        t.Fatalf("proyek proxy tidak sesuai: %+v", proxyProj)
    }

    if _, err := reg.SetPHPVersion(proxyProj.ID, "php-8.3"); err == nil {
        t.Fatalf("SetPHPVersion harus menolak proyek proxy")
    }
    if _, err := reg.SetProxyPort(proxyProj.ID, 443, 80, 443); err == nil {
        t.Fatalf("SetProxyPort harus menolak port bentrok HTTPS")
    }
    updated, err := reg.SetProxyPort(proxyProj.ID, 5173, 80, 443)
    if err != nil || updated.ProxyPort != 5173 {
        t.Fatalf("SetProxyPort(5173) gagal: %+v (%v)", updated, err)
    }

    movedDir := filepath.Join(baseDir, "node-api-moved")
    if err := os.MkdirAll(filepath.Join(movedDir, "public"), 0o755); err != nil {
        t.Fatalf("mkdir movedDir: %v", err)
    }
    if err := os.WriteFile(filepath.Join(movedDir, "public", "index.php"), []byte("<?php"), 0o644); err != nil {
        t.Fatalf("write dummy index.php: %v", err)
    }
    relocated, err := reg.Relocate(proxyProj.ID, movedDir)
    if err != nil {
        t.Fatalf("Relocate proyek proxy gagal: %v", err)
    }
    if relocated.Framework != FrameworkProxy || relocated.DocumentRoot != movedDir || relocated.ProxyPort != 5173 || !relocated.IsProxy() {
        t.Fatalf("Relocate proyek proxy harus mempertahankan FrameworkProxy dan DocumentRoot=absRoot: %+v", relocated)
    }

    reloaded, err := NewRegistry(registryPath)
    if err != nil {
        t.Fatalf("reload Registry: %v", err)
    }
    got, ok := reloaded.Get(proxyProj.ID)
    if !ok || !got.IsProxy() || got.ProxyPort != 5173 || got.Framework != FrameworkProxy {
        t.Fatalf("proyek proxy setelah reload tidak cocok: %+v", got)
    }
}

func TestRegistryLANAccessLegacyJSONAndSyncAll(t *testing.T) {
    baseDir := t.TempDir()
    registryPath := filepath.Join(baseDir, "projects.json")

    legacyJSON := `{"projects":[{"id":"prj_legacy","name":"legacy","domain":"legacy.test","rootPath":"C:\\legacy","documentRoot":"C:\\legacy","framework":"php","sslEnabled":false,"autoManaged":true}]}`
    if err := os.WriteFile(registryPath, []byte(legacyJSON), 0o644); err != nil {
        t.Fatalf("write legacy projects.json: %v", err)
    }

    reg, err := NewRegistry(registryPath)
    if err != nil {
        t.Fatalf("NewRegistry legacy gagal: %v", err)
    }
    legacy, ok := reg.Get("prj_legacy")
    if !ok || legacy.LANAccess || legacy.LANIP != "" {
        t.Fatalf("legacy project harus default LANAccess=false, LANIP='': %+v", legacy)
    }

    p2Dir := filepath.Join(baseDir, "lan-app")
    if err := os.MkdirAll(p2Dir, 0o755); err != nil {
        t.Fatalf("mkdir p2Dir: %v", err)
    }
    p2, err := reg.Add(p2Dir, "lan-app")
    if err != nil {
        t.Fatalf("Add lan-app gagal: %v", err)
    }

    if _, err := reg.SetLANAccess(p2.ID, true, "127.0.0.1"); err == nil {
        t.Fatalf("SetLANAccess harus menolak loopback 127.0.0.1")
    }
    enabled, err := reg.SetLANAccess(p2.ID, true, "192.168.1.10")
    if err != nil || !enabled.LANAccess || enabled.LANIP != "192.168.1.10" {
        t.Fatalf("SetLANAccess(true) gagal: %+v (%v)", enabled, err)
    }

    if _, _, err := reg.SyncLANIPForAll("169.254.0.1"); err == nil {
        t.Fatalf("SyncLANIPForAll harus menolak APIPA")
    }

    list, changed, err := reg.SyncLANIPForAll("192.168.1.55")
    if err != nil || changed != 1 {
        t.Fatalf("SyncLANIPForAll ingin changed=1, dapat changed=%d err=%v", changed, err)
    }
    for _, item := range list {
        if item.ID == "prj_legacy" && (item.LANAccess || item.LANIP != "") {
            t.Fatalf("proyek non-LAN tidak boleh ikut berubah: %+v", item)
        }
        if item.ID == p2.ID && (!item.LANAccess || item.LANIP != "192.168.1.55") {
            t.Fatalf("proyek LAN seharusnya diperbarui ke 192.168.1.55: %+v", item)
        }
    }

    if _, changedAgain, err := reg.SyncLANIPForAll("192.168.1.55"); err != nil || changedAgain != 0 {
        t.Fatalf("SyncLANIPForAll idempoten ingin changed=0, dapat %d (%v)", changedAgain, err)
    }

    disabled, err := reg.SetLANAccess(p2.ID, false, "192.168.1.55")
    if err != nil || disabled.LANAccess || disabled.LANIP != "" {
        t.Fatalf("SetLANAccess(false) harus mengosongkan LANIP: %+v (%v)", disabled, err)
    }

    // RestoreLANAccess memulihkan LANAccess/LANIP lama atau kosong tanpa validasi ulang IPv4.
    if err := reg.RestoreLANAccess(p2.ID, true, ""); err != nil {
        t.Fatalf("RestoreLANAccess(true, '') gagal: %v", err)
    }
    restoredEmpty, _ := reg.Get(p2.ID)
    if !restoredEmpty.LANAccess || restoredEmpty.LANIP != "" {
        t.Fatalf("hasil RestoreLANAccess kosong tidak cocok: %+v", restoredEmpty)
    }
    if err := reg.RestoreLANAccess(p2.ID, true, "legacy-invalid-ip"); err != nil {
        t.Fatalf("RestoreLANAccess(true, legacy-invalid-ip) gagal: %v", err)
    }
    reloadedLegacy, err := NewRegistry(registryPath)
    if err != nil {
        t.Fatalf("reload Registry setelah RestoreLANAccess: %v", err)
    }
    if got, _ := reloadedLegacy.Get(p2.ID); !got.LANAccess || got.LANIP != "legacy-invalid-ip" {
        t.Fatalf("RestoreLANAccess tidak tersimpan persisten: %+v", got)
    }
    if err := reg.RestoreLANAccess("prj_missing", false, ""); err == nil {
        t.Fatalf("RestoreLANAccess untuk ID tidak ada harus error")
    }
}