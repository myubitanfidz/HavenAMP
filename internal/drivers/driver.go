//go:build windows

package drivers

import (
    "context"
    "fmt"
    "net"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "sync"
    "syscall"
    "time"

    "havenamp/internal/core"
)

const (
    createNoWindowFlag uint32 = 0x08000000
    defaultCmdTimeout         = 10 * time.Second
    portPollInterval          = 50 * time.Millisecond
    installedCacheTTL         = 4 * time.Second
)

var emptyPIDs = []int{}

type installedCacheEntry struct {
    installed bool
    checkedAt time.Time
}

var (
    installedCacheMu sync.RWMutex
    installedCache   = make(map[string]installedCacheEntry, 8)
)

// InvalidateInstalledCache menghapus cache TTL hasil IsInstalled() untuk path tertentu
// (atau seluruh cache bila dipanggil tanpa argumen).
func InvalidateInstalledCache(paths ...string) {
    installedCacheMu.Lock()
    defer installedCacheMu.Unlock()
    if len(paths) == 0 {
        clear(installedCache)
        return
    }
    for _, p := range paths {
        if p == "" {
            continue
        }
        delete(installedCache, p)
        delete(installedCache, filepath.Clean(p))
    }
}

func cachedFileExists(path string) bool {
    if path == "" {
        return false
    }
    now := time.Now()
    installedCacheMu.RLock()
    entry, ok := installedCache[path]
    installedCacheMu.RUnlock()
    if ok && now.Sub(entry.checkedAt) < installedCacheTTL {
        return entry.installed
    }

    exists := fileExists(path)
    installedCacheMu.Lock()
    installedCache[path] = installedCacheEntry{
        installed: exists,
        checkedAt: now,
    }
    installedCacheMu.Unlock()
    return exists
}

// ServiceStatus merangkum kondisi terkini sebuah layanan server untuk UI Wails.
type ServiceStatus struct {
    ID        string  `json:"id"`
    Name      string  `json:"name"`
    Installed bool    `json:"installed"`
    Running   bool    `json:"running"`
    Port      int     `json:"port"`
    PIDs      []int   `json:"pids"`
    Version   string  `json:"version"`
    MemoryMB  float64 `json:"memoryMB"`
    LastError string  `json:"lastError,omitempty"`
}

// ServiceDriver adalah kontrak seragam untuk setiap layanan (Nginx, PHP, MySQL,
// serta modul masa depan seperti PostgreSQL dan Apache).
type ServiceDriver interface {
    ID() string
    DisplayName() string
    IsInstalled() bool
    ValidateBinary() error
    InitIfNeeded() error
    Start() error
    Stop() error
    Reload() error
    Status() ServiceStatus
    LogFiles() []string
}

// RuntimePaths memusatkan seluruh lokasi folder dan binary di bawah direktori runtime/
// agar seluruh driver berbagi struktur direktori portabel yang konsisten.
type RuntimePaths struct {
    Root    string
    BinDir  string
    EtcDir  string
    DataDir string
    LogsDir string
    TmpDir  string
}

// NewRuntimePaths membangun struktur direktori runtime berbasis rootDir absolut.
func NewRuntimePaths(rootDir string) RuntimePaths {
    absRoot, err := filepath.Abs(rootDir)
    if err != nil {
        absRoot = rootDir
    }

    return RuntimePaths{
        Root:    absRoot,
        BinDir:  filepath.Join(absRoot, "bin"),
        EtcDir:  filepath.Join(absRoot, "etc"),
        DataDir: filepath.Join(absRoot, "data"),
        LogsDir: filepath.Join(absRoot, "logs"),
        TmpDir:  filepath.Join(absRoot, "tmp"),
    }
}

func (p RuntimePaths) NginxDir() string             { return filepath.Join(p.BinDir, "nginx") }
func (p RuntimePaths) NginxBinary() string          { return filepath.Join(p.NginxDir(), "nginx.exe") }
func (p RuntimePaths) NginxConfDir() string         { return filepath.Join(p.EtcDir, "nginx") }
func (p RuntimePaths) NginxConfFile() string        { return filepath.Join(p.NginxConfDir(), "nginx.conf") }
func (p RuntimePaths) NginxSitesEnabledDir() string { return filepath.Join(p.NginxConfDir(), "sites-enabled") }
func (p RuntimePaths) NginxTmpDir() string          { return filepath.Join(p.TmpDir, "nginx") }

func (p RuntimePaths) PHPDir() string        { return filepath.Join(p.BinDir, "php") }
func (p RuntimePaths) PHPCurrentDir() string { return filepath.Join(p.PHPDir(), "current") }

func (p RuntimePaths) MySQLDir() string         { return filepath.Join(p.BinDir, "mysql") }
func (p RuntimePaths) MySQLBinary() string      { return filepath.Join(p.MySQLDir(), "bin", "mysqld.exe") }
func (p RuntimePaths) MySQLAdminBinary() string { return filepath.Join(p.MySQLDir(), "bin", "mysqladmin.exe") }
func (p RuntimePaths) MariaDBDir() string       { return filepath.Join(p.BinDir, "mariadb") }
func (p RuntimePaths) MySQLConfDir() string     { return filepath.Join(p.EtcDir, "mysql") }
func (p RuntimePaths) MySQLConfFile() string    { return filepath.Join(p.MySQLConfDir(), "my.ini") }
func (p RuntimePaths) MySQLDataDir() string     { return filepath.Join(p.DataDir, "mysql") }
func (p RuntimePaths) MySQLTmpDir() string      { return filepath.Join(p.TmpDir, "mysql") }

// ResolveMySQLClientBinDirs mengembalikan urutan direktori biner klien SQL (mysql/bin lalu mariadb/bin).
func ResolveMySQLClientBinDirs(paths RuntimePaths) []string {
    mysqlBin := filepath.Join(paths.MySQLDir(), "bin")
    mariaBin := filepath.Join(paths.MariaDBDir(), "bin")
    if strings.EqualFold(filepath.Clean(mysqlBin), filepath.Clean(mariaBin)) {
        return []string{mysqlBin}
    }
    return []string{mysqlBin, mariaBin}
}

// ResolveMySQLClientBinDir memilih direktori biner klien SQL yang tersedia dengan prioritas
// runtime/bin/mysql/bin lalu fallback runtime/bin/mariadb/bin.
func ResolveMySQLClientBinDir(paths RuntimePaths) string {
    candidates := ResolveMySQLClientBinDirs(paths)
    binaries := []string{"mysql.exe", "mariadb.exe", "mysqldump.exe", "mariadb-dump.exe"}
    for _, dir := range candidates {
        for _, name := range binaries {
            if fileExists(filepath.Join(dir, name)) {
                return dir
            }
        }
    }
    if len(candidates) > 0 {
        return candidates[0]
    }
    return filepath.Join(paths.MySQLDir(), "bin")
}

func (p RuntimePaths) MailpitDir() string     { return filepath.Join(p.BinDir, "mailpit") }
func (p RuntimePaths) MailpitBinary() string  { return filepath.Join(p.MailpitDir(), "mailpit.exe") }
func (p RuntimePaths) MailpitDataDir() string { return filepath.Join(p.DataDir, "mailpit") }

// MailpitDBPath mengembalikan lokasi database SQLite Mailpit sesuai mode penyimpanan aktif.
func (p RuntimePaths) MailpitDBPath(storageMode string) string {
    if strings.EqualFold(strings.TrimSpace(storageMode), mailpitStorageEphemeral) {
        return filepath.Join(p.MailpitDataDir(), "ephemeral.db")
    }
    return filepath.Join(p.MailpitDataDir(), "mailpit.db")
}

func runHiddenCommand(ctx context.Context, workDir string, binary string, args ...string) (string, error) {
    cmd := exec.CommandContext(ctx, binary, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    if workDir != "" {
        cmd.Dir = workDir
    }

    output, err := cmd.CombinedOutput()
    return strings.TrimSpace(string(output)), err
}

func waitForPortState(port int, wantOpen bool, timeout time.Duration, checkStillAlive func() bool) error {
    deadline := time.Now().Add(timeout)
    address := fmt.Sprintf("127.0.0.1:%d", port)

    for {
        conn, err := net.DialTimeout("tcp4", address, portPollInterval)
        isOpen := err == nil
        if conn != nil {
            _ = conn.Close()
        }

        if isOpen == wantOpen {
            return nil
        }

        if wantOpen && checkStillAlive != nil && !checkStillAlive() {
            return fmt.Errorf("proses berhenti sebelum port %d siap menerima koneksi", port)
        }

        if time.Now().After(deadline) {
            state := "terbuka"
            if !wantOpen {
                state = "tertutup"
            }
            return fmt.Errorf("melebihi batas waktu (%s) menunggu port %d %s", timeout, port, state)
        }

        time.Sleep(portPollInterval)
    }
}

func fileExists(path string) bool {
    info, err := os.Stat(path)
    return err == nil && !info.IsDir()
}

func ensureDirs(dirs ...string) error {
    for _, dir := range dirs {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            return fmt.Errorf("gagal membuat direktori %s: %w", dir, err)
        }
    }
    return nil
}

func copyFileIfMissing(srcPath, dstPath string) (bool, error) {
    if fileExists(dstPath) {
        return false, nil
    }
    if !fileExists(srcPath) {
        return false, nil
    }

    raw, err := os.ReadFile(srcPath)
    if err != nil {
        return false, fmt.Errorf("gagal membaca %s: %w", srcPath, err)
    }
    if err := core.WriteFileAtomic(dstPath, raw, 0o644); err != nil {
        return false, fmt.Errorf("gagal menyalin ke %s: %w", dstPath, err)
    }
    return true, nil
}

func toForwardSlash(path string) string {
    return filepath.ToSlash(filepath.Clean(path))
}

func ensurePortAvailableOrConflict(
    serviceID string,
    serviceName string,
    st core.PortStatus,
    reserved map[int]bool,
    runtimeBinDirs []string,
) error {
    if !st.InUse {
        return nil
    }
    if reclaimed, recErr := core.ReclaimOrphanPort(st, runtimeBinDirs); recErr == nil && reclaimed {
        _ = waitForPortState(st.Port, false, 3*time.Second, nil)
        recheck, reErr := core.InspectPort(st.Port)
        if reErr != nil {
            return fmt.Errorf("gagal memeriksa ulang port %s %d: %w", serviceName, st.Port, reErr)
        }
        st = recheck
    }
    if !st.InUse {
        return nil
    }
    suggested := core.SuggestSafePortForService(serviceID, st.Port, reserved, nil)
    var exePath string
    if st.PID >= 5 {
        exePath, _ = core.LookupProcessExecutablePath(st.PID)
    }
    canTerm, blockedReason := core.EvaluatePortConflictPolicy(st.PID, st.ProcessName, exePath, os.Getpid())
    return &core.PortConflictError{
        Info: core.PortConflictInfo{
            ServiceID:      serviceID,
            ServiceName:    serviceName,
            Port:           st.Port,
            PID:            st.PID,
            ProcessName:    st.ProcessName,
            ExecutablePath: exePath,
            CanTerminate:   canTerm,
            BlockedReason:  blockedReason,
            SuggestedPort:  suggested,
            Message:        core.FormatPortConflictMessage(serviceName, st.Port, st.PID, st.ProcessName, suggested),
        },
    }
}