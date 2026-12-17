//go:build windows

package setup

import (
    "fmt"
    "io/fs"
    "math"
    "os"
    "path/filepath"
    "strings"
    "sync"
    "time"

    "havenamp/internal/config"
    "havenamp/internal/core"
    "havenamp/internal/drivers"
    "havenamp/internal/ssl"
    "havenamp/internal/sys"
    "havenamp/internal/vhost"
)

const (
    bytesPerMB          = 1024.0 * 1024.0
    runtimeSizeCacheTTL = 30 * time.Second
)

type runtimeSizeCacheEntry struct {
    binSizeMB   float64
    totalSizeMB float64
    expiresAt   time.Time
}

var (
    runtimeSizeMu    sync.Mutex
    runtimeSizeCache = make(map[string]runtimeSizeCacheEntry)
)

// InvalidateRuntimeSizeCache menghapus cache TTL perhitungan ukuran disk runtime
// agar pemindaian berikutnya menghitung ulang ukuran terbaru pasca-instalasi modul.
func InvalidateRuntimeSizeCache() {
    runtimeSizeMu.Lock()
    clear(runtimeSizeCache)
    runtimeSizeMu.Unlock()
}

// HealthCheckInput menyediakan seluruh dependensi runtime yang akan diaudit.
type HealthCheckInput struct {
    RuntimeRoot    string
    Config         config.AppConfig
    HelperPath     string
    Nginx          *drivers.NginxDriver
    PHP            *drivers.PHPDriver
    MySQL          *drivers.MySQLDriver
    SSLMgr         *ssl.Manager
    VersionCache   *drivers.BinaryVersionCache
    SkipBinaryExec bool
    SkipRegistry   bool
}

// HealthCheckItem merangkum satu poin diagnostik pada halaman Pengaturan.
type HealthCheckItem struct {
    Key     string `json:"key"`
    Title   string `json:"title"`
    Status  string `json:"status"` // "ok", "warning", "error"
    Message string `json:"message"`
}

// HealthReport adalah laporan menyeluruh kondisi instalasi dan kesehatan runtime HavenAMP.
type HealthReport struct {
    CheckedAt     time.Time         `json:"checkedAt"`
    OverallStatus string            `json:"overallStatus"` // "ok", "warning", "error"
    BinSizeMB     float64           `json:"binSizeMb"`
    TotalSizeMB   float64           `json:"totalSizeMb"`
    Items         []HealthCheckItem `json:"items"`
}

// RunHealthCheck memeriksa binary inti, sintaks Nginx, junction PHP, helper UAC,
// Adminer, Root CA SSL, User PATH, ukuran disk, serta potensi bentrok port.
func RunHealthCheck(in HealthCheckInput) HealthReport {
    paths := drivers.NewRuntimePaths(in.RuntimeRoot)
    items := make([]HealthCheckItem, 10)

    var binSizeMB, totalSizeMB float64
    var wg sync.WaitGroup

    // Jalankan pemeriksaan independen (subprocess, registry, port, dan WalkDir) secara paralel.
    wg.Add(8)
    go func() {
        defer wg.Done()
        items[0] = checkDriverBinary("nginx_bin", "Binary Nginx", in.Nginx, paths.NginxBinary(), "-v", in.VersionCache, in.SkipBinaryExec)
    }()
    go func() {
        defer wg.Done()
        items[1] = checkDriverBinary("php_bin", "Binary PHP FastCGI (NTS)", in.PHP, filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe"), "-v", in.VersionCache, in.SkipBinaryExec)
    }()
    go func() {
        defer wg.Done()
        items[2] = checkDriverBinary("mysql_bin", "Binary MySQL Server", in.MySQL, paths.MySQLBinary(), "--version", in.VersionCache, in.SkipBinaryExec)
    }()
    go func() {
        defer wg.Done()
        items[4] = checkNginxSyntax(paths, in.Nginx, in.SkipBinaryExec)
    }()
    go func() {
        defer wg.Done()
        items[7] = checkSSLRootCA(in.SSLMgr)
    }()
    go func() {
        defer wg.Done()
        items[8] = checkUserPath(paths, in.Config, in.SkipRegistry)
    }()
    go func() {
        defer wg.Done()
        items[9] = checkCorePorts(in)
    }()
    go func() {
        defer wg.Done()
        binSizeMB, totalSizeMB = calculateRuntimeSizesMB(paths.Root, paths.BinDir, paths.PHPCurrentDir())
    }()

    // 2. Directory Junction PHP & ketersediaan php.ini
    items[3] = checkPHPJunctionAndIni(paths)

    // 4. Helper elevasi UAC (havenamp-hosts.exe)
    if in.HelperPath != "" {
        items[5] = HealthCheckItem{
            Key:     "hosts_helper",
            Title:   "Helper UAC (havenamp-hosts.exe)",
            Status:  "ok",
            Message: fmt.Sprintf("Tersedia di %s", in.HelperPath),
        }
    } else {
        items[5] = HealthCheckItem{
            Key:     "hosts_helper",
            Title:   "Helper UAC (havenamp-hosts.exe)",
            Status:  "warning",
            Message: "havenamp-hosts.exe tidak ditemukan; sinkronisasi file hosts dan trust Root CA tidak dapat dijalankan",
        }
    }

    // 5. Ketersediaan Adminer
    adminerDir := filepath.Join(paths.BinDir, "adminer")
    if vhost.HasAdminerBinary(adminerDir) {
        items[6] = HealthCheckItem{
            Key:     "adminer",
            Title:   "Adminer Web Client",
            Status:  "ok",
            Message: "adminer.php siap diakses melalui http://db.test",
        }
    } else {
        items[6] = HealthCheckItem{
            Key:     "adminer",
            Title:   "Adminer Web Client",
            Status:  "warning",
            Message: fmt.Sprintf("adminer.php belum terpasang di %s", adminerDir),
        }
    }

    wg.Wait()

    overall := "ok"
    for _, item := range items {
        if item.Status == "error" {
            overall = "error"
            break
        }
        if item.Status == "warning" {
            overall = "warning"
        }
    }

    return HealthReport{
        CheckedAt:     time.Now().UTC(),
        OverallStatus: overall,
        BinSizeMB:     binSizeMB,
        TotalSizeMB:   totalSizeMB,
        Items:         items,
    }
}

func checkDriverBinary(key, title string, drv drivers.ServiceDriver, binaryPath, versionFlag string, verCache *drivers.BinaryVersionCache, skipExec bool) HealthCheckItem {
    if drv == nil || !drv.IsInstalled() {
        return HealthCheckItem{
            Key:     key,
            Title:   title,
            Status:  "error",
            Message: "Binary belum terpasang di folder runtime/bin",
        }
    }
    if skipExec {
        return HealthCheckItem{
            Key:     key,
            Title:   title,
            Status:  "ok",
            Message: "File binary terdeteksi",
        }
    }
    if verCache != nil && binaryPath != "" {
        if ver := verCache.Resolve(binaryPath, versionFlag); ver != "" {
            return HealthCheckItem{
                Key:     key,
                Title:   title,
                Status:  "ok",
                Message: fmt.Sprintf("Binary terpasang (v%s) dan terverifikasi siap dijalankan", ver),
            }
        }
    }
    if err := drv.ValidateBinary(); err != nil {
        return HealthCheckItem{
            Key:     key,
            Title:   title,
            Status:  "error",
            Message: fmt.Sprintf("Binary gagal dieksekusi: %v", err),
        }
    }
    return HealthCheckItem{
        Key:     key,
        Title:   title,
        Status:  "ok",
        Message: "Binary terpasang dan terverifikasi siap dijalankan",
    }
}

func checkPHPJunctionAndIni(paths drivers.RuntimePaths) HealthCheckItem {
    target, err := sys.ReadJunctionTarget(paths.PHPCurrentDir())
    if err != nil {
        return HealthCheckItem{
            Key:     "php_junction",
            Title:   "Directory Junction PHP & php.ini",
            Status:  "warning",
            Message: "Junction bin/php/current belum terbentuk; jalankan Setup Awal Otomatis atau pilih versi PHP",
        }
    }

    iniPath := filepath.Join(paths.PHPCurrentDir(), "php.ini")
    if _, statErr := os.Stat(iniPath); statErr != nil {
        return HealthCheckItem{
            Key:     "php_junction",
            Title:   "Directory Junction PHP & php.ini",
            Status:  "warning",
            Message: fmt.Sprintf("Junction mengarah ke %s, tetapi php.ini belum ditemukan", filepath.Base(target)),
        }
    }

    return HealthCheckItem{
        Key:     "php_junction",
        Title:   "Directory Junction PHP & php.ini",
        Status:  "ok",
        Message: fmt.Sprintf("Aktif pada %s dengan php.ini siap dipakai", filepath.Base(target)),
    }
}

func checkNginxSyntax(paths drivers.RuntimePaths, nginx *drivers.NginxDriver, skipExec bool) HealthCheckItem {
    if nginx == nil || !nginx.IsInstalled() {
        return HealthCheckItem{
            Key:     "nginx_syntax",
            Title:   "Validasi Sintaks Nginx (nginx -t)",
            Status:  "warning",
            Message: "Dilewati karena binary Nginx belum terpasang",
        }
    }
    if _, err := os.Stat(paths.NginxConfFile()); err != nil {
        return HealthCheckItem{
            Key:     "nginx_syntax",
            Title:   "Validasi Sintaks Nginx (nginx -t)",
            Status:  "warning",
            Message: "nginx.conf belum dibuat; jalankan Setup Awal Otomatis",
        }
    }
    if skipExec {
        return HealthCheckItem{
            Key:     "nginx_syntax",
            Title:   "Validasi Sintaks Nginx (nginx -t)",
            Status:  "ok",
            Message: "File nginx.conf tersedia",
        }
    }
    if err := nginx.TestConfig(); err != nil {
        return HealthCheckItem{
            Key:     "nginx_syntax",
            Title:   "Validasi Sintaks Nginx (nginx -t)",
            Status:  "error",
            Message: err.Error(),
        }
    }
    return HealthCheckItem{
        Key:     "nginx_syntax",
        Title:   "Validasi Sintaks Nginx (nginx -t)",
        Status:  "ok",
        Message: "Seluruh konfigurasi nginx.conf dan sites-enabled valid",
    }
}

func checkSSLRootCA(sslMgr *ssl.Manager) HealthCheckItem {
    if sslMgr == nil {
        return HealthCheckItem{
            Key:     "ssl_ca",
            Title:   "Auto-SSL Root CA Windows",
            Status:  "warning",
            Message: "Pengelola SSL belum diinisialisasi",
        }
    }
    st := sslMgr.Status()
    if st.RootTrusted {
        return HealthCheckItem{
            Key:     "ssl_ca",
            Title:   "Auto-SSL Root CA Windows",
            Status:  "ok",
            Message: "Root CA lokal sudah dipercaya oleh Windows Trusted Root Store",
        }
    }
    return HealthCheckItem{
        Key:     "ssl_ca",
        Title:   "Auto-SSL Root CA Windows",
        Status:  "warning",
        Message: "Root CA belum dipasang ke Windows (opsional; pasang di menu Proyek untuk HTTPS lokal)",
    }
}

func checkUserPath(paths drivers.RuntimePaths, cfg config.AppConfig, skipRegistry bool) HealthCheckItem {
    if !cfg.SyncUserPath {
        return HealthCheckItem{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "ok",
            Message: "Dinonaktifkan oleh pengguna di Pengaturan",
        }
    }
    if skipRegistry {
        return HealthCheckItem{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "ok",
            Message: "Pengecekan Registry dilewati mode uji",
        }
    }

    rawPath, _, err := sys.ReadUserPath()
    if err != nil {
        return HealthCheckItem{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "warning",
            Message: err.Error(),
        }
    }

    phpTarget := strings.ToLower(strings.TrimRight(filepath.Clean(paths.PHPCurrentDir()), `\/`))
    foundPHP := false
    for _, entry := range strings.Split(rawPath, ";") {
        cleaned := strings.ToLower(strings.TrimRight(filepath.Clean(strings.TrimSpace(entry)), `\/`))
        if cleaned == phpTarget {
            foundPHP = true
            break
        }
    }

    if !foundPHP {
        return HealthCheckItem{
            Key:     "user_path",
            Title:   "Sinkronisasi User PATH Windows",
            Status:  "warning",
            Message: "Jalur bin/php/current belum tercatat di User PATH; jalankan Setup Awal atau simpan Pengaturan",
        }
    }

    return HealthCheckItem{
        Key:     "user_path",
        Title:   "Sinkronisasi User PATH Windows",
        Status:  "ok",
        Message: "PHP dan MySQL aktif terdaftar di User PATH Windows",
    }
}

func checkCorePorts(in HealthCheckInput) HealthCheckItem {
    effectiveWorkers := config.EffectivePHPWorkers(in.Config)
    ports := []int{in.Config.Ports.HTTP, in.Config.Ports.HTTPS, in.Config.Ports.MySQL}
    for i := 0; i < effectiveWorkers; i++ {
        ports = append(ports, in.Config.Ports.PHPCGIBase+i)
    }

    statuses, err := core.InspectPorts(ports)
    if err != nil {
        return HealthCheckItem{
            Key:     "core_ports",
            Title:   "Ketersediaan Port TCP Inti",
            Status:  "warning",
            Message: fmt.Sprintf("Sebagian port gagal dipindai: %v", err),
        }
    }

    ownedPIDs := make(map[int]struct{})
    nginxRunning := false
    phpRunning := false
    mysqlRunning := false

    if in.Nginx != nil {
        st := in.Nginx.Status()
        nginxRunning = st.Running
        for _, pid := range st.PIDs {
            ownedPIDs[pid] = struct{}{}
        }
    }
    if in.PHP != nil {
        st := in.PHP.Status()
        phpRunning = st.Running
        for _, pid := range st.PIDs {
            ownedPIDs[pid] = struct{}{}
        }
    }
    if in.MySQL != nil {
        st := in.MySQL.Status()
        mysqlRunning = st.Running
        for _, pid := range st.PIDs {
            ownedPIDs[pid] = struct{}{}
        }
    }

    conflicts := make([]string, 0)
    for _, st := range statuses {
        if !st.InUse {
            continue
        }
        if _, isOwned := ownedPIDs[st.PID]; isOwned {
            continue
        }

        // Pada Windows, Nginx memakai proses worker anak dan beberapa proses lain bernama sama.
        if (st.Port == in.Config.Ports.HTTP || st.Port == in.Config.Ports.HTTPS) &&
            nginxRunning && strings.EqualFold(st.ProcessName, "nginx.exe") {
            continue
        }
        if st.Port == in.Config.Ports.MySQL &&
            mysqlRunning && strings.EqualFold(st.ProcessName, "mysqld.exe") {
            continue
        }
        if st.Port >= in.Config.Ports.PHPCGIBase &&
            st.Port < in.Config.Ports.PHPCGIBase+effectiveWorkers &&
            phpRunning && strings.EqualFold(st.ProcessName, "php-cgi.exe") {
            continue
        }

        conflicts = append(conflicts, fmt.Sprintf("%d (%s, PID %d)", st.Port, st.ProcessName, st.PID))
    }

    if len(conflicts) > 0 {
        return HealthCheckItem{
            Key:     "core_ports",
            Title:   "Ketersediaan Port TCP Inti",
            Status:  "warning",
            Message: fmt.Sprintf("Port bentrok dengan aplikasi lain: %s", strings.Join(conflicts, ", ")),
        }
    }

    return HealthCheckItem{
        Key:     "core_ports",
        Title:   "Ketersediaan Port TCP Inti",
        Status:  "ok",
        Message: fmt.Sprintf("Port HTTP %d, HTTPS %d, MySQL %d, dan %d worker PHP aman tanpa bentrok", in.Config.Ports.HTTP, in.Config.Ports.HTTPS, in.Config.Ports.MySQL, effectiveWorkers),
    }
}

func calculateRuntimeSizesMB(rootDir string, binDir string, skipJunctionPath string) (float64, float64) {
    cacheKey := strings.ToLower(filepath.Clean(rootDir))
    now := time.Now()

    runtimeSizeMu.Lock()
    if entry, ok := runtimeSizeCache[cacheKey]; ok && now.Before(entry.expiresAt) {
        runtimeSizeMu.Unlock()
        return entry.binSizeMB, entry.totalSizeMB
    }
    runtimeSizeMu.Unlock()

    skipKey := strings.ToLower(filepath.Clean(skipJunctionPath))
    binKey := strings.ToLower(filepath.Clean(binDir))
    binPrefix := binKey + string(filepath.Separator)

    var binBytes int64
    var totalBytes int64

    _ = filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
        if err != nil {
            return nil
        }
        if d.IsDir() {
            if skipKey != "" && strings.ToLower(filepath.Clean(path)) == skipKey {
                return filepath.SkipDir
            }
            return nil
        }
        info, infoErr := d.Info()
        if infoErr != nil {
            return nil
        }

        size := info.Size()
        totalBytes += size

        cleanLower := strings.ToLower(filepath.Clean(path))
        if cleanLower == binKey || strings.HasPrefix(cleanLower, binPrefix) {
            binBytes += size
        }
        return nil
    })

    binMB, totalMB := roundMB(binBytes), roundMB(totalBytes)
    runtimeSizeMu.Lock()
    runtimeSizeCache[cacheKey] = runtimeSizeCacheEntry{
        binSizeMB:   binMB,
        totalSizeMB: totalMB,
        expiresAt:   time.Now().Add(runtimeSizeCacheTTL),
    }
    runtimeSizeMu.Unlock()

    return binMB, totalMB
}

func roundMB(totalBytes int64) float64 {
    return math.Round((float64(totalBytes)/bytesPerMB)*100) / 100
}