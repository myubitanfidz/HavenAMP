//go:build windows

package setup

import (
    "os"
    "path/filepath"
    "testing"

    "havenamp/internal/config"
    "havenamp/internal/core"
    "havenamp/internal/drivers"
    "havenamp/internal/ssl"
)

func TestRunHealthCheckReportsInstalledRuntimeAndDiskSize(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := drivers.NewRuntimePaths(runtimeRoot)

    // Siapkan stub binary lengkap dan jalankan First-Run Setup mode uji.
    phpDir := filepath.Join(paths.PHPDir(), "php-8.5")
    for _, dir := range []string{
        paths.NginxDir(),
        phpDir,
        filepath.Dir(paths.MySQLBinary()),
        filepath.Join(paths.BinDir, "adminer"),
    } {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder stub: %v", err)
        }
    }

    _ = os.WriteFile(paths.NginxBinary(), make([]byte, 1024*50), 0o644)
    _ = os.WriteFile(filepath.Join(phpDir, "php-cgi.exe"), make([]byte, 1024*50), 0o644)
    _ = os.WriteFile(filepath.Join(phpDir, "php.ini-development"), []byte("[PHP]\r\n"), 0o644)
    _ = os.WriteFile(paths.MySQLBinary(), make([]byte, 1024*50), 0o644)
    _ = os.WriteFile(filepath.Join(paths.BinDir, "adminer", "adminer.php"), []byte("<?php"), 0o644)
    _ = os.MkdirAll(paths.LogsDir, 0o755)
    _ = os.WriteFile(filepath.Join(paths.LogsDir, "sample.log"), make([]byte, 1024*128), 0o644)

    setupRep, err := Run(Options{
        RuntimeRoot:      runtimeRoot,
        SkipRegistrySync: true,
        SkipMySQLInit:    true,
    })
    if err != nil {
        t.Fatalf("setup.Run gagal: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("NewProcessManager gagal: %v", err)
    }
    phpDrv := drivers.NewPHPDriver(pm, drivers.PHPConfig{Paths: paths, BasePort: 19201, WorkerCount: 2})
    nginxDrv := drivers.NewNginxDriver(pm, drivers.NginxConfig{Paths: paths, HTTPPort: 18080, HTTPSPort: 18443, PHPWorkerPorts: phpDrv.WorkerPorts()})
    mysqlDrv := drivers.NewMySQLDriver(pm, drivers.MySQLConfig{Paths: paths, Port: 13306})
    sslMgr, _ := ssl.NewManager(filepath.Join(paths.EtcDir, "ssl"))

    cfg := setupRep.Config
    cfg.Ports = config.PortsConfig{HTTP: 18080, HTTPS: 18443, MySQL: 13306, PHPCGIBase: 19201}
    cfg.PHPPoolWorkers = 2

    report := RunHealthCheck(HealthCheckInput{
        RuntimeRoot:    runtimeRoot,
        Config:         cfg,
        HelperPath:     filepath.Join(runtimeRoot, "havenamp-hosts.exe"),
        Nginx:          nginxDrv,
        PHP:            phpDrv,
        MySQL:          mysqlDrv,
        SSLMgr:         sslMgr,
        SkipBinaryExec: true,
        SkipRegistry:   true,
    })

    if len(report.Items) < 8 {
        t.Fatalf("jumlah item kesehatan terlalu sedikit: %d", len(report.Items))
    }
    if report.BinSizeMB <= 0 || report.TotalSizeMB <= report.BinSizeMB {
        t.Fatalf("perhitungan ukuran disk tidak valid: bin=%.2f total=%.2f", report.BinSizeMB, report.TotalSizeMB)
    }
    if report.OverallStatus == "error" {
        t.Fatalf("OverallStatus tidak seharusnya error saat semua stub terpasang: %+v", report.Items)
    }
}

func TestRuntimeSizeCacheTTLAndInvalidation(t *testing.T) {
    InvalidateRuntimeSizeCache()
    t.Cleanup(InvalidateRuntimeSizeCache)

    rootDir := filepath.Join(t.TempDir(), "runtime")
    binDir := filepath.Join(rootDir, "bin")
    logsDir := filepath.Join(rootDir, "logs")
    if err := os.MkdirAll(binDir, 0o755); err != nil {
        t.Fatalf("mkdir bin: %v", err)
    }
    if err := os.MkdirAll(logsDir, 0o755); err != nil {
        t.Fatalf("mkdir logs: %v", err)
    }
    if err := os.WriteFile(filepath.Join(binDir, "stub.bin"), make([]byte, 1024*1024), 0o644); err != nil {
        t.Fatalf("write stub.bin: %v", err)
    }

    bin1, total1 := calculateRuntimeSizesMB(rootDir, binDir, "")
    if bin1 != 1.0 || total1 != 1.0 {
        t.Fatalf("ukuran awal salah: bin=%.2f total=%.2f", bin1, total1)
    }

    // Tambah file 2 MB baru: selama TTL aktif, hasil harus berasal dari cache tanpa WalkDir ulang.
    if err := os.WriteFile(filepath.Join(logsDir, "extra.log"), make([]byte, 2*1024*1024), 0o644); err != nil {
        t.Fatalf("write extra.log: %v", err)
    }
    binCached, totalCached := calculateRuntimeSizesMB(rootDir, binDir, "")
    if binCached != 1.0 || totalCached != 1.0 {
        t.Fatalf("seharusnya masih membaca cache TTL (1.0 MB), dapat bin=%.2f total=%.2f", binCached, totalCached)
    }

    // Setelah InvalidateRuntimeSizeCache, ukuran terbaru harus langsung terbaca.
    InvalidateRuntimeSizeCache()
    binFresh, totalFresh := calculateRuntimeSizesMB(rootDir, binDir, "")
    if binFresh != 1.0 || totalFresh != 3.0 {
        t.Fatalf("ukuran pasca-invalidasi salah: bin=%.2f total=%.2f (ingin 1.0 dan 3.0)", binFresh, totalFresh)
    }
}