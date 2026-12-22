//go:build windows

package drivers

import (
    "context"
    "fmt"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "time"

    "havenamp/internal/core"
)

const (
    mysqlProcessID       = "mysql"
    defaultMySQLPort     = 3306
    defaultBufferPool    = "128M"
    defaultMaxConn       = 100
    lowMemoryBufferPool  = "48M"
    lowMemoryMaxConn     = 32
    memoryProfileLow     = "low"
    defaultMySQLInitWait = 2 * time.Minute
    defaultMySQLStart    = 20 * time.Second
    defaultMySQLStop     = 8 * time.Second
    mysqlGracefulWait    = 5 * time.Second
)

// MySQLConfig menyimpan pengaturan portabel MySQL untuk penggunaan lokal.
type MySQLConfig struct {
    Paths          RuntimePaths
    Port           int
    MemoryProfile  string
    BufferPoolSize string
    MaxConnections int
    InitTimeout    time.Duration
    StartTimeout   time.Duration
    StopTimeout    time.Duration
}

// MySQLDriver mengelola inisialisasi data otomatis, konfigurasi my.ini,
// serta start/stop aman untuk MySQL resmi di Windows.
type MySQLDriver struct {
    pm  *core.ProcessManager
    cfg MySQLConfig
}

// NewMySQLDriver membuat driver MySQL dengan batas memori yang ramah laptop harian.
func NewMySQLDriver(pm *core.ProcessManager, cfg MySQLConfig) *MySQLDriver {
    if cfg.Port <= 0 {
        cfg.Port = defaultMySQLPort
    }
    cfg.MemoryProfile = strings.ToLower(strings.TrimSpace(cfg.MemoryProfile))
    lowMem := isLowMemoryProfile(cfg.MemoryProfile)
    if cfg.BufferPoolSize == "" {
        if lowMem {
            cfg.BufferPoolSize = lowMemoryBufferPool
        } else {
            cfg.BufferPoolSize = defaultBufferPool
        }
    }
    if cfg.MaxConnections <= 0 {
        if lowMem {
            cfg.MaxConnections = lowMemoryMaxConn
        } else {
            cfg.MaxConnections = defaultMaxConn
        }
    }
    if cfg.InitTimeout <= 0 {
        cfg.InitTimeout = defaultMySQLInitWait
    }
    if cfg.StartTimeout <= 0 {
        cfg.StartTimeout = defaultMySQLStart
    }
    if cfg.StopTimeout <= 0 {
        cfg.StopTimeout = defaultMySQLStop
    }

    return &MySQLDriver{
        pm:  pm,
        cfg: cfg,
    }
}

func (d *MySQLDriver) ID() string          { return mysqlProcessID }
func (d *MySQLDriver) DisplayName() string { return "MySQL" }
func (d *MySQLDriver) IsInstalled() bool   { return cachedFileExists(d.cfg.Paths.MySQLBinary()) }

func (d *MySQLDriver) LogFiles() []string {
    return []string{
        filepath.Join(d.cfg.Paths.LogsDir, "mysql-error.log"),
    }
}

// ValidateBinary memastikan mysqld.exe ada dan dapat dieksekusi dengan --version.
func (d *MySQLDriver) ValidateBinary() error {
    if !d.IsInstalled() {
        return fmt.Errorf("binary MySQL tidak ditemukan di %s", d.cfg.Paths.MySQLBinary())
    }

    ctx, cancel := context.WithTimeout(context.Background(), defaultCmdTimeout)
    defer cancel()

    out, err := runHiddenCommand(ctx, d.cfg.Paths.MySQLDir(), d.cfg.Paths.MySQLBinary(), "--version")
    if err != nil {
        return fmt.Errorf("validasi binary MySQL gagal (%s): %w", out, err)
    }
    return nil
}

// WriteConfig menulis file my.ini portabel dengan jalur absolut forward-slash
// dan mengikat alamat ke 127.0.0.1 agar tidak memicu dialog Windows Firewall.
func (d *MySQLDriver) WriteConfig() error {
    checks := []struct {
        label string
        path  string
    }{
        {"mysqlDir", d.cfg.Paths.MySQLDir()},
        {"dataDir", d.cfg.Paths.MySQLDataDir()},
        {"tmpDir", d.cfg.Paths.MySQLTmpDir()},
        {"logsDir", d.cfg.Paths.LogsDir},
        {"mysqlConfFile", d.cfg.Paths.MySQLConfFile()},
    }
    for _, item := range checks {
        if err := validateConfigPath(item.path); err != nil {
            return fmt.Errorf("path konfigurasi MySQL (%s) tidak aman: %w", item.label, err)
        }
    }

    if err := ensureDirs(d.cfg.Paths.MySQLConfDir(), d.cfg.Paths.MySQLDataDir(), d.cfg.Paths.MySQLTmpDir(), d.cfg.Paths.LogsDir); err != nil {
        return err
    }

    content := d.renderConfig()
    if err := core.WriteFileAtomic(d.cfg.Paths.MySQLConfFile(), []byte(content), 0o644); err != nil {
        return fmt.Errorf("gagal menulis konfigurasi MySQL %s: %w", d.cfg.Paths.MySQLConfFile(), err)
    }
    return nil
}

// InitIfNeeded menyiapkan my.ini serta menjalankan --initialize-insecure sekali jalan
// apabila direktori data MySQL masih kosong.
func (d *MySQLDriver) InitIfNeeded() error {
    if err := ensureDirs(d.cfg.Paths.MySQLConfDir(), d.cfg.Paths.MySQLDataDir(), d.cfg.Paths.MySQLTmpDir(), d.cfg.Paths.LogsDir); err != nil {
        return err
    }

    if !core.FileExists(d.cfg.Paths.MySQLConfFile()) {
        if err := d.WriteConfig(); err != nil {
            return err
        }
    }

    initialized, err := isMySQLDataInitialized(d.cfg.Paths.MySQLDataDir())
    if err != nil {
        return err
    }
    if initialized {
        return nil
    }

    if !d.IsInstalled() {
        return fmt.Errorf("tidak bisa inisialisasi data karena mysqld.exe belum terpasang di %s", d.cfg.Paths.MySQLBinary())
    }

    ctx, cancel := context.WithTimeout(context.Background(), d.cfg.InitTimeout)
    defer cancel()

    out, err := runHiddenCommand(
        ctx,
        d.cfg.Paths.MySQLDir(),
        d.cfg.Paths.MySQLBinary(),
        "--defaults-file="+toForwardSlash(d.cfg.Paths.MySQLConfFile()),
        "--initialize-insecure",
        "--basedir="+toForwardSlash(d.cfg.Paths.MySQLDir()),
        "--datadir="+toForwardSlash(d.cfg.Paths.MySQLDataDir()),
    )
    if err != nil {
        return fmt.Errorf("inisialisasi direktori data MySQL gagal (%s): %w", out, err)
    }

    return nil
}

// Start menyalakan mysqld.exe di latar belakang dan menunggu hingga port siap menerima koneksi.
func (d *MySQLDriver) Start() error {
    if !d.IsInstalled() {
        return fmt.Errorf("MySQL belum terpasang di %s", d.cfg.Paths.MySQLBinary())
    }
    if d.pm.Status(mysqlProcessID).Running {
        return nil
    }
    if err := d.InitIfNeeded(); err != nil {
        return err
    }

    portStatus, err := core.InspectPort(d.cfg.Port)
    if err != nil {
        return fmt.Errorf("gagal memeriksa port MySQL %d: %w", d.cfg.Port, err)
    }
    if err := ensurePortAvailableOrConflict(
        mysqlProcessID,
        "MySQL",
        portStatus,
        nil,
        core.DefaultRuntimeBinDirs(d.cfg.Paths.BinDir),
    ); err != nil {
        return err
    }

    _, err = d.pm.Start(core.ProcessSpec{
        ID:         mysqlProcessID,
        BinaryPath: d.cfg.Paths.MySQLBinary(),
        Args: []string{
            "--defaults-file=" + toForwardSlash(d.cfg.Paths.MySQLConfFile()),
        },
        WorkDir: d.cfg.Paths.MySQLDir(),
        LogPath: filepath.Join(d.cfg.Paths.LogsDir, "mysql-stdout.log"),
    })
    if err != nil {
        return err
    }

    if err := waitForPortState(d.cfg.Port, true, d.cfg.StartTimeout, func() bool {
        return d.pm.Status(mysqlProcessID).Running
    }); err != nil {
        _ = d.pm.Stop(mysqlProcessID, d.cfg.StopTimeout)
        return fmt.Errorf("MySQL gagal siap pada port %d: %w", d.cfg.Port, err)
    }

    return nil
}

// Stop mencoba shutdown halus via mysqladmin terlebih dahulu agar tabel InnoDB
// tidak korup, lalu menggunakan penghentian paksa hanya sebagai cadangan.
func (d *MySQLDriver) Stop() error {
    if d.pm.Status(mysqlProcessID).Running && core.FileExists(d.cfg.Paths.MySQLAdminBinary()) {
        ctx, cancel := context.WithTimeout(context.Background(), mysqlGracefulWait)
        _, err := runHiddenCommand(
            ctx,
            d.cfg.Paths.MySQLDir(),
            d.cfg.Paths.MySQLAdminBinary(),
            "--protocol=tcp",
            "--ssl-mode=DISABLED",
            "-h", "127.0.0.1",
            "-P", strconv.Itoa(d.cfg.Port),
            "-u", "root",
            "shutdown",
        )
        cancel()

        if err == nil {
            deadline := time.Now().Add(mysqlGracefulWait)
            for d.pm.Status(mysqlProcessID).Running && time.Now().Before(deadline) {
                time.Sleep(10 * time.Millisecond)
            }
        }
    }

    return d.pm.Stop(mysqlProcessID, d.cfg.StopTimeout)
}

func (d *MySQLDriver) Reload() error {
    if err := d.Stop(); err != nil {
        return err
    }
    return d.Start()
}

func (d *MySQLDriver) Status() ServiceStatus {
    info := d.pm.Status(mysqlProcessID)
    pids := emptyPIDs
    if info.Running && info.PID > 0 {
        pids = []int{info.PID}
    }

    return ServiceStatus{
        ID:        d.ID(),
        Name:      d.DisplayName(),
        Installed: d.IsInstalled(),
        Running:   info.Running,
        Port:      d.cfg.Port,
        PIDs:      pids,
        LastError: info.LastError,
    }
}

func isLowMemoryProfile(profile string) bool {
    return strings.EqualFold(strings.TrimSpace(profile), memoryProfileLow)
}

func (d *MySQLDriver) renderConfig() string {
    lowMem := isLowMemoryProfile(d.cfg.MemoryProfile)
    bufferPool := strings.TrimSpace(d.cfg.BufferPoolSize)
    if bufferPool == "" {
        if lowMem {
            bufferPool = lowMemoryBufferPool
        } else {
            bufferPool = defaultBufferPool
        }
    }
    maxConn := d.cfg.MaxConnections
    if maxConn <= 0 {
        if lowMem {
            maxConn = lowMemoryMaxConn
        } else {
            maxConn = defaultMaxConn
        }
    }

    extra := ""
    if lowMem {
        // loose- prefix keeps MariaDB 11.4 startup working while applying temptable cap in MySQL 8.4.
        extra = `table_open_cache=128
table_definition_cache=256
tmp_table_size=32M
max_heap_table_size=32M
loose-temptable_max_ram=32M
`
    }

    return fmt.Sprintf(`[mysqld]
port=%d
bind-address=127.0.0.1
basedir="%s"
datadir="%s"
tmpdir="%s"
log-error="%s/mysql-error.log"

character-set-server=utf8mb4
collation-server=utf8mb4_unicode_ci
default-storage-engine=INNODB
innodb_buffer_pool_size=%s
max_connections=%d
max_allowed_packet=64M
performance_schema=OFF
skip-log-bin
mysqlx=0
innodb_redo_log_capacity=32M
%s`,
        d.cfg.Port,
        toForwardSlash(d.cfg.Paths.MySQLDir()),
        toForwardSlash(d.cfg.Paths.MySQLDataDir()),
        toForwardSlash(d.cfg.Paths.MySQLTmpDir()),
        toForwardSlash(d.cfg.Paths.LogsDir),
        bufferPool,
        maxConn,
        extra,
    )
}

func isMySQLDataInitialized(dataDir string) (bool, error) {
    if core.FileExists(filepath.Join(dataDir, "mysql.ibd")) || core.FileExists(filepath.Join(dataDir, "ibdata1")) {
        return true, nil
    }

    entries, err := os.ReadDir(dataDir)
    if err != nil {
        return false, fmt.Errorf("gagal membaca direktori data MySQL %s: %w", dataDir, err)
    }

    for _, entry := range entries {
        if entry.IsDir() && entry.Name() == "mysql" {
            return true, nil
        }
    }
    return false, nil
}