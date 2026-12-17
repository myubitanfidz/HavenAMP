//go:build windows

package setup

import (
    "os"
    "path/filepath"
    "strings"
    "testing"

    "havenamp/internal/config"
    "havenamp/internal/drivers"
    "havenamp/internal/sys"
)

func TestFirstRunSetupWithStubBinaries(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := drivers.NewRuntimePaths(runtimeRoot)

    // Siapkan stub binary Nginx, PHP 8.3 (lengkap dengan php.ini-development & ext), dan MySQL.
    php83Dir := filepath.Join(paths.PHPDir(), "php-8.3")
    php83Ext := filepath.Join(php83Dir, "ext")
    for _, dir := range []string{
        paths.NginxDir(),
        php83Ext,
        filepath.Dir(paths.MySQLBinary()),
    } {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder stub: %v", err)
        }
    }

    if err := os.WriteFile(paths.NginxBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub nginx.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(php83Dir, "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php-cgi.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(php83Ext, "php_pdo_mysql.dll"), []byte("dll"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php_pdo_mysql.dll: %v", err)
    }
    if err := os.WriteFile(filepath.Join(php83Dir, "php.ini-development"), []byte("[PHP]\r\n;extension_dir = \"ext\"\r\n;extension=pdo_mysql\r\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat php.ini-development stub: %v", err)
    }
    if err := os.WriteFile(paths.MySQLBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub mysqld.exe: %v", err)
    }

    report, err := Run(Options{
        RuntimeRoot:      runtimeRoot,
        SkipRegistrySync: true,
        SkipMySQLInit:    true,
    })
    if err != nil {
        t.Fatalf("First-Run Setup gagal: %v", err)
    }

    if !report.Ready {
        t.Fatalf("report.Ready seharusnya true, missing: %v, steps: %+v", report.MissingBinaries, report.Steps)
    }
    if !report.Config.FirstRunCompleted || report.Config.ActivePHPVersion != "php-8.3" {
        t.Fatalf("konfigurasi hasil setup tidak sesuai: %+v", report.Config)
    }

    // Pastikan app.json tersimpan permanen.
    savedCfg, err := config.Load(filepath.Join(runtimeRoot, "config", "app.json"))
    if err != nil || !savedCfg.FirstRunCompleted {
        t.Fatalf("app.json gagal dimuat atau belum ditandai selesai: %+v (%v)", savedCfg, err)
    }

    // Pastikan Directory Junction PHP aktif dan php.ini memiliki pdo_mysql aktif.
    target, err := sys.ReadJunctionTarget(paths.PHPCurrentDir())
    if err != nil || filepath.Base(target) != "php-8.3" {
        t.Fatalf("junction current tidak menunjuk ke php-8.3: %q (%v)", target, err)
    }

    iniRaw, err := os.ReadFile(filepath.Join(php83Dir, "php.ini"))
    if err != nil {
        t.Fatalf("php.ini tidak terbentuk: %v", err)
    }
    iniText := string(iniRaw)
    if !strings.Contains(iniText, `extension_dir = "ext"`) || !strings.Contains(iniText, "extension=pdo_mysql") {
        t.Fatalf("php.ini belum mengaktifkan extension_dir dan pdo_mysql:\n%s", iniText)
    }

    if _, err := os.Stat(paths.NginxConfFile()); err != nil {
        t.Fatalf("nginx.conf seharusnya terbentuk: %v", err)
    }
    if _, err := os.Stat(paths.MySQLConfFile()); err != nil {
        t.Fatalf("my.ini seharusnya terbentuk: %v", err)
    }
}

func TestFirstRunSetupReportsMissingBinariesGracefully(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")

    report, err := Run(Options{
        RuntimeRoot:      runtimeRoot,
        SkipRegistrySync: true,
    })
    if err != nil {
        t.Fatalf("setup dengan binary kosong tidak boleh error fatal: %v", err)
    }
    if report.Ready {
        t.Fatalf("report.Ready seharusnya false saat semua binary belum dipasang")
    }
    if len(report.MissingBinaries) != 3 {
        t.Fatalf("seharusnya melaporkan 3 binary hilang (php, nginx, mysql), dapat: %v", report.MissingBinaries)
    }
}

func TestFirstRunSetupLowMemoryUsesEffectivePHPWorkersAndPreservesConfig(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := drivers.NewRuntimePaths(runtimeRoot)

    php83Dir := filepath.Join(paths.PHPDir(), "php-8.3")
    for _, dir := range []string{
        paths.NginxDir(),
        php83Dir,
        filepath.Dir(paths.MySQLBinary()),
    } {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder stub: %v", err)
        }
    }

    if err := os.WriteFile(paths.NginxBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub nginx.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(php83Dir, "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php-cgi.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(php83Dir, "php.ini-development"), []byte("[PHP]\r\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php.ini-development: %v", err)
    }
    if err := os.WriteFile(paths.MySQLBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub mysqld.exe: %v", err)
    }

    cfgPath := filepath.Join(runtimeRoot, "config", "app.json")
    initialCfg := config.DefaultAppConfig()
    initialCfg.MemoryProfile = config.MemoryProfileLow
    initialCfg.PHPPoolWorkers = 4
    if err := config.Save(cfgPath, initialCfg); err != nil {
        t.Fatalf("gagal menyimpan app.json awal: %v", err)
    }

    report, err := Run(Options{
        RuntimeRoot:      runtimeRoot,
        SkipRegistrySync: true,
        SkipMySQLInit:    true,
    })
    if err != nil {
        t.Fatalf("setup.Run low-memory gagal: %v", err)
    }
    if !report.Ready {
        t.Fatalf("report.Ready seharusnya true, missing: %v, steps: %+v", report.MissingBinaries, report.Steps)
    }
    if report.Config.PHPPoolWorkers != 4 {
        t.Fatalf("PHPPoolWorkers pada report tidak boleh tertimpa: dapat %d, harap 4", report.Config.PHPPoolWorkers)
    }
    if report.Config.MemoryProfile != config.MemoryProfileLow {
        t.Fatalf("MemoryProfile tidak sesuai: dapat %q, harap %q", report.Config.MemoryProfile, config.MemoryProfileLow)
    }

    savedCfg, err := config.Load(cfgPath)
    if err != nil {
        t.Fatalf("gagal memuat ulang app.json: %v", err)
    }
    if savedCfg.PHPPoolWorkers != 4 || savedCfg.MemoryProfile != config.MemoryProfileLow {
        t.Fatalf("app.json tidak mempertahankan PHPPoolWorkers=4 / MemoryProfile=low: %+v", savedCfg)
    }

    nginxRaw, err := os.ReadFile(paths.NginxConfFile())
    if err != nil {
        t.Fatalf("gagal membaca nginx.conf: %v", err)
    }
    nginxConf := string(nginxRaw)
    for _, expected := range []string{"server 127.0.0.1:9001", "server 127.0.0.1:9002"} {
        if !strings.Contains(nginxConf, expected) {
            t.Fatalf("nginx.conf mode low harus memuat %q:\n%s", expected, nginxConf)
        }
    }
    for _, forbidden := range []string{"server 127.0.0.1:9003", "server 127.0.0.1:9004"} {
        if strings.Contains(nginxConf, forbidden) {
            t.Fatalf("nginx.conf mode low tidak boleh memuat %q:\n%s", forbidden, nginxConf)
        }
    }
}