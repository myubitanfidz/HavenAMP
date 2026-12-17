//go:build windows

package setup

import (
    "fmt"
    "os"
    "path/filepath"

    "havenamp/internal/config"
    "havenamp/internal/core"
    "havenamp/internal/drivers"
    "havenamp/internal/sys"
)

// DefaultPHPExtensions adalah ekstensi standar agar Laravel dan Adminer langsung berjalan.
var DefaultPHPExtensions = []string{
    "curl",
    "fileinfo",
    "gd",
    "intl",
    "mbstring",
    "mysqli",
    "openssl",
    "pdo_mysql",
    "pdo_sqlite",
    "zip",
}

// Options mengatur perilaku First-Run Setup (flag skip berguna untuk pengujian terisolasi).
type Options struct {
    RuntimeRoot      string
    SkipRegistrySync bool
    SkipMySQLInit    bool
}

// StepResult mencatat hasil tiap tahapan inisialisasi untuk ditampilkan di UI.
type StepResult struct {
    Key     string `json:"key"`
    Title   string `json:"title"`
    Status  string `json:"status"` // "ok", "skipped", "warning", "error"
    Message string `json:"message"`
}

// Report merangkum status kesiapan runtime HavenAMP setelah First-Run Setup dijalankan.
type Report struct {
    Ready           bool             `json:"ready"`
    Config          config.AppConfig `json:"config"`
    MissingBinaries []string         `json:"missingBinaries"`
    Steps           []StepResult     `json:"steps"`
}

// Run mengeksekusi inisialisasi otomatis satu kali (struktur folder, junction PHP,
// ekstensi php.ini standar, konfigurasi Nginx/MySQL, serta sinkronisasi User PATH).
func Run(opts Options) (Report, error) {
    paths := drivers.NewRuntimePaths(opts.RuntimeRoot)
    configPath := filepath.Join(paths.Root, "config", "app.json")

    report := Report{
        MissingBinaries: make([]string, 0),
        Steps:           make([]StepResult, 0),
    }

    if err := ensureRuntimeLayout(paths); err != nil {
        report.Steps = append(report.Steps, StepResult{
            Key:     "directories",
            Title:   "Struktur Direktori Runtime",
            Status:  "error",
            Message: err.Error(),
        })
        return report, err
    }
    report.Steps = append(report.Steps, StepResult{
        Key:     "directories",
        Title:   "Struktur Direktori Runtime",
        Status:  "ok",
        Message: "Direktori portabel runtime siap digunakan",
    })

    cfg, err := config.Load(configPath)
    if err != nil {
        return report, err
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        return report, err
    }

    // 1. Deteksi & inisialisasi PHP (Directory Junction + php.ini + ekstensi standar)
    phpReady, activePHP, phpStep := setupPHP(paths, pm, cfg)
    report.Steps = append(report.Steps, phpStep)
    if phpReady {
        cfg.ActivePHPVersion = activePHP
    } else {
        report.MissingBinaries = append(report.MissingBinaries, "php")
    }

    // 2. Deteksi & inisialisasi Nginx
    phpDriver := drivers.NewPHPDriver(pm, drivers.PHPConfig{
        Paths:       paths,
        BasePort:    cfg.Ports.PHPCGIBase,
        WorkerCount: config.EffectivePHPWorkers(cfg),
    })
    nginxDriver := drivers.NewNginxDriver(pm, drivers.NginxConfig{
        Paths:          paths,
        HTTPPort:       cfg.Ports.HTTP,
        HTTPSPort:      cfg.Ports.HTTPS,
        PHPWorkerPorts: phpDriver.WorkerPorts(),
    })

    nginxReady := false
    if !nginxDriver.IsInstalled() {
        report.MissingBinaries = append(report.MissingBinaries, "nginx")
        report.Steps = append(report.Steps, StepResult{
            Key:     "nginx",
            Title:   "Konfigurasi Nginx",
            Status:  "warning",
            Message: fmt.Sprintf("nginx.exe belum ditemukan di %s", paths.NginxBinary()),
        })
    } else if err := nginxDriver.InitIfNeeded(); err != nil {
        report.Steps = append(report.Steps, StepResult{
            Key:     "nginx",
            Title:   "Konfigurasi Nginx",
            Status:  "error",
            Message: err.Error(),
        })
        return report, err
    } else {
        nginxReady = true
        report.Steps = append(report.Steps, StepResult{
            Key:     "nginx",
            Title:   "Konfigurasi Nginx",
            Status:  "ok",
            Message: "nginx.conf dan file pendukung siap",
        })
    }

    // 3. Deteksi & inisialisasi MySQL
    mysqlDriver := drivers.NewMySQLDriver(pm, drivers.MySQLConfig{
        Paths:         paths,
        Port:          cfg.Ports.MySQL,
        MemoryProfile: cfg.MemoryProfile,
    })

    mysqlReady := false
    if !mysqlDriver.IsInstalled() {
        report.MissingBinaries = append(report.MissingBinaries, "mysql")
        report.Steps = append(report.Steps, StepResult{
            Key:     "mysql",
            Title:   "Konfigurasi & Data MySQL",
            Status:  "warning",
            Message: fmt.Sprintf("mysqld.exe belum ditemukan di %s", paths.MySQLBinary()),
        })
    } else if opts.SkipMySQLInit {
        if err := mysqlDriver.WriteConfig(); err != nil {
            return report, err
        }
        mysqlReady = true
        report.Steps = append(report.Steps, StepResult{
            Key:     "mysql",
            Title:   "Konfigurasi & Data MySQL",
            Status:  "ok",
            Message: "my.ini terbentuk (inisialisasi data dilewati mode uji)",
        })
    } else if err := mysqlDriver.InitIfNeeded(); err != nil {
        report.Steps = append(report.Steps, StepResult{
            Key:     "mysql",
            Title:   "Konfigurasi & Data MySQL",
            Status:  "error",
            Message: err.Error(),
        })
        return report, err
    } else {
        mysqlReady = true
        report.Steps = append(report.Steps, StepResult{
            Key:     "mysql",
            Title:   "Konfigurasi & Data MySQL",
            Status:  "ok",
            Message: "my.ini dan direktori data MySQL siap",
        })
    }

    // 4. Sinkronisasi User PATH Windows tanpa memerlukan hak Administrator
    pathStep, err := syncPathStep(paths, cfg, phpReady, mysqlReady, opts.SkipRegistrySync)
    report.Steps = append(report.Steps, pathStep)
    if err != nil {
        return report, err
    }

    allCoreReady := phpReady && nginxReady && mysqlReady
    cfg.FirstRunCompleted = allCoreReady

    if err := config.Save(configPath, cfg); err != nil {
        return report, err
    }

    report.Config = cfg
    report.Ready = allCoreReady
    return report, nil
}

func setupPHP(paths drivers.RuntimePaths, pm *core.ProcessManager, cfg config.AppConfig) (bool, string, StepResult) {
    versions, err := sys.ListPHPVersions(paths.PHPDir())
    if err != nil {
        return false, "", StepResult{
            Key:     "php",
            Title:   "Versi PHP & Ekstensi",
            Status:  "error",
            Message: err.Error(),
        }
    }
    if len(versions) == 0 {
        return false, "", StepResult{
            Key:     "php",
            Title:   "Versi PHP & Ekstensi",
            Status:  "warning",
            Message: fmt.Sprintf("Belum ada folder PHP NTS di %s", paths.PHPDir()),
        }
    }

    selected := pickPHPVersion(versions, cfg.ActivePHPVersion)
    targetDir, err := sys.SwitchPHPVersion(paths.PHPDir(), selected)
    if err != nil {
        return false, "", StepResult{
            Key:     "php",
            Title:   "Versi PHP & Ekstensi",
            Status:  "error",
            Message: err.Error(),
        }
    }

    phpDriver := drivers.NewPHPDriver(pm, drivers.PHPConfig{
        Paths:       paths,
        BasePort:    cfg.Ports.PHPCGIBase,
        WorkerCount: config.EffectivePHPWorkers(cfg),
    })
    if err := phpDriver.InitIfNeeded(); err != nil {
        return false, "", StepResult{
            Key:     "php",
            Title:   "Versi PHP & Ekstensi",
            Status:  "error",
            Message: err.Error(),
        }
    }

    iniPath := filepath.Join(targetDir, "php.ini")
    if _, err := os.Stat(iniPath); err == nil {
        enabledExts, extErr := sys.EnableAvailableExtensions(iniPath, targetDir, DefaultPHPExtensions)
        if extErr != nil {
            return false, "", StepResult{
                Key:     "php",
                Title:   "Versi PHP & Ekstensi",
                Status:  "error",
                Message: extErr.Error(),
            }
        }
        return true, selected, StepResult{
            Key:     "php",
            Title:   "Versi PHP & Ekstensi",
            Status:  "ok",
            Message: fmt.Sprintf("Aktif %s (%d ekstensi standar siap)", selected, len(enabledExts)),
        }
    }

    return true, selected, StepResult{
        Key:     "php",
        Title:   "Versi PHP & Ekstensi",
        Status:  "ok",
        Message: fmt.Sprintf("Aktif %s (junction current terpasang)", selected),
    }
}

func syncPathStep(paths drivers.RuntimePaths, cfg config.AppConfig, phpReady, mysqlReady, skip bool) (StepResult, error) {
    if !cfg.SyncUserPath || skip {
        return StepResult{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "skipped",
            Message: "Sinkronisasi User PATH dilewati sesuai konfigurasi",
        }, nil
    }

    desired := make([]string, 0, 2)
    if phpReady {
        desired = append(desired, paths.PHPCurrentDir())
    }
    if mysqlReady {
        desired = append(desired, filepath.Join(paths.MySQLDir(), "bin"))
    }
    if len(desired) == 0 {
        return StepResult{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "skipped",
            Message: "Belum ada binary PHP atau MySQL untuk didaftarkan ke PATH",
        }, nil
    }

    changed, err := sys.SyncUserPath(desired, paths.BinDir)
    if err != nil {
        return StepResult{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "error",
            Message: err.Error(),
        }, err
    }

    msg := "User PATH sudah sinkron"
    if changed {
        msg = "User PATH diperbarui (PHP & MySQL siap dipakai di terminal IDE baru)"
    }
    return StepResult{
        Key:     "user_path",
        Title:   "Sinkronisasi User PATH Windows",
        Status:  "ok",
        Message: msg,
    }, nil
}

func pickPHPVersion(versions []sys.PHPVersion, preferred string) string {
    for _, v := range versions {
        if preferred != "" && v.Name == preferred && v.HasCGI {
            return v.Name
        }
    }
    for _, v := range versions {
        if v.HasCGI {
            return v.Name
        }
    }
    return versions[0].Name
}

func ensureRuntimeLayout(paths drivers.RuntimePaths) error {
    dirs := []string{
        paths.NginxDir(),
        paths.PHPDir(),
        paths.MySQLDir(),
        filepath.Join(paths.BinDir, "adminer"),
        filepath.Join(paths.Root, "config"),
        paths.MySQLDataDir(),
        paths.NginxSitesEnabledDir(),
        paths.MySQLConfDir(),
        filepath.Join(paths.EtcDir, "ssl"),
        paths.LogsDir,
        paths.TmpDir,
    }

    for _, dir := range dirs {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            return fmt.Errorf("gagal membuat direktori %s: %w", dir, err)
        }
    }
    if err := sys.HardenSensitiveRuntimePaths(paths.Root); err != nil {
        return fmt.Errorf("gagal mengunci ACL direktori sensitif runtime: %w", err)
    }
    return nil
}