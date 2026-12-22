//go:build windows

package drivers

import (
    "context"
    "errors"
    "fmt"
    "net"
    "os"
    "path/filepath"
    "reflect"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "havenamp/internal/core"
    "havenamp/internal/runtimecontrol"
)

// Pastikan seluruh driver memenuhi kontrak ServiceDriver saat kompilasi.
var (
    _ ServiceDriver = (*NginxDriver)(nil)
    _ ServiceDriver = (*PHPDriver)(nil)
    _ ServiceDriver = (*MySQLDriver)(nil)
    _ ServiceDriver = (*MailpitDriver)(nil)
)

func TestNginxDriverInitGeneratesConfigAndSupportFiles(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)

    if err := ensureDirs(filepath.Join(paths.NginxDir(), "conf")); err != nil {
        t.Fatalf("gagal menyiapkan folder nginx uji: %v", err)
    }
    if err := os.WriteFile(paths.NginxBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub nginx.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.NginxDir(), "conf", "mime.types"), []byte("types { text/plain txt; }\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat mime.types uji: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    driver := NewNginxDriver(pm, NginxConfig{
        Paths:          paths,
        HTTPPort:       8080,
        PHPWorkerPorts: []int{9001, 9002},
    })

    if !driver.IsInstalled() {
        t.Fatalf("IsInstalled seharusnya true saat stub nginx.exe ada")
    }
    if err := driver.InitIfNeeded(); err != nil {
        t.Fatalf("InitIfNeeded Nginx gagal: %v", err)
    }

    confRaw, err := os.ReadFile(paths.NginxConfFile())
    if err != nil {
        t.Fatalf("gagal membaca nginx.conf: %v", err)
    }
    conf := string(confRaw)

    for _, expected := range []string{
        "listen       127.0.0.1:8080 default_server;",
        "server 127.0.0.1:9001",
        "server 127.0.0.1:9002",
        "sites-enabled/*.conf",
        "combined buffer=32k flush=2s;",
        "gzip            on;",
        "text/plain text/css application/json application/javascript text/xml application/xml image/svg+xml",
        "map $http_upgrade $connection_upgrade",
        "default upgrade;",
        "''      close;",
    } {
        if !strings.Contains(conf, expected) {
            t.Fatalf("nginx.conf tidak memuat %q:\n%s", expected, conf)
        }
    }

    // Pastikan EnsureWebSocketMap memperbarui nginx.conf lama yang belum memiliki $connection_upgrade.
    legacyConf := "http {\n    server { listen 127.0.0.1:8080; }\n}\n"
    if err := os.WriteFile(paths.NginxConfFile(), []byte(legacyConf), 0o644); err != nil {
        t.Fatalf("gagal menulis legacy nginx.conf: %v", err)
    }
    if err := driver.EnsureWebSocketMap(); err != nil {
        t.Fatalf("EnsureWebSocketMap gagal: %v", err)
    }
    upgradedRaw, err := os.ReadFile(paths.NginxConfFile())
    if err != nil {
        t.Fatalf("gagal membaca nginx.conf setelah upgrade: %v", err)
    }
    if !strings.Contains(string(upgradedRaw), "map $http_upgrade $connection_upgrade") {
        t.Fatalf("nginx.conf seharusnya diperbarui dengan map WebSocket:\n%s", string(upgradedRaw))
    }

    if !core.FileExists(filepath.Join(paths.NginxConfDir(), "mime.types")) {
        t.Fatalf("mime.types seharusnya tersalin ke etc/nginx")
    }
    if !core.FileExists(filepath.Join(paths.NginxConfDir(), "fastcgi_params")) {
        t.Fatalf("fallback fastcgi_params seharusnya terbentuk di etc/nginx")
    }
}

func TestMySQLDriverConfigAndDataDirDetection(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)

    if err := ensureDirs(filepath.Dir(paths.MySQLBinary()), paths.MySQLDataDir()); err != nil {
        t.Fatalf("gagal menyiapkan folder mysql uji: %v", err)
    }
    if err := os.WriteFile(paths.MySQLBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub mysqld.exe: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    driver := NewMySQLDriver(pm, MySQLConfig{
        Paths:          paths,
        Port:           3307,
        BufferPoolSize: "64M",
    })

    if !driver.IsInstalled() {
        t.Fatalf("IsInstalled seharusnya true saat stub mysqld.exe ada")
    }
    if err := driver.WriteConfig(); err != nil {
        t.Fatalf("WriteConfig MySQL gagal: %v", err)
    }

    iniRaw, err := os.ReadFile(paths.MySQLConfFile())
    if err != nil {
        t.Fatalf("gagal membaca my.ini: %v", err)
    }
    ini := string(iniRaw)
    for _, expected := range []string{
        "port=3307",
        "bind-address=127.0.0.1",
        "innodb_buffer_pool_size=64M",
        "performance_schema=OFF",
        "skip-log-bin",
        "mysqlx=0",
        "innodb_redo_log_capacity=32M",
    } {
        if !strings.Contains(ini, expected) {
            t.Fatalf("my.ini tidak memuat %q:\n%s", expected, ini)
        }
    }
    if strings.Contains(ini, "skip-name-resolve") {
        t.Fatalf("my.ini tidak boleh memuat skip-name-resolve:\n%s", ini)
    }

    initialized, err := isMySQLDataInitialized(paths.MySQLDataDir())
    if err != nil {
        t.Fatalf("isMySQLDataInitialized error: %v", err)
    }
    if initialized {
        t.Fatalf("direktori data kosong seharusnya belum dianggap terinisialisasi")
    }

    if err := os.WriteFile(filepath.Join(paths.MySQLDataDir(), "mysql.ibd"), []byte("data"), 0o644); err != nil {
        t.Fatalf("gagal membuat penanda mysql.ibd: %v", err)
    }
    initialized, err = isMySQLDataInitialized(paths.MySQLDataDir())
    if err != nil || !initialized {
        t.Fatalf("direktori data dengan mysql.ibd seharusnya terdeteksi sudah terinisialisasi")
    }
}

func TestPHPDriverPoolLifecycleAndSupervisorRestart(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)

    if err := ensureDirs(paths.PHPCurrentDir()); err != nil {
        t.Fatalf("gagal membuat folder php current uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php-cgi.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.PHPCurrentDir(), "php.ini-development"), []byte("[PHP]\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat php.ini-development uji: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    driver := NewPHPDriver(pm, PHPConfig{
        Paths:         paths,
        BasePort:      19101,
        WorkerCount:   2,
        CheckInterval: 200 * time.Millisecond,
    })

    // Ganti command worker dengan ping.exe khusus untuk menguji pool & supervisor di Windows.
    driver.buildWorkerSpec = func(index int, port int) core.ProcessSpec {
        return core.ProcessSpec{
            ID:         workerProcessID(index),
            BinaryPath: "ping.exe",
            Args:       []string{"-n", "25", "127.0.0.1"},
            LogPath:    filepath.Join(paths.LogsDir, "php-cgi.log"),
        }
    }

    if err := driver.Start(); err != nil {
        t.Fatalf("PHPDriver.Start gagal: %v", err)
    }
    t.Cleanup(func() {
        _ = driver.Stop()
    })

    if !core.FileExists(filepath.Join(paths.PHPCurrentDir(), "php.ini")) {
        t.Fatalf("InitIfNeeded seharusnya menyalin php.ini-development ke php.ini")
    }

    status := driver.Status()
    if !status.Running || len(status.PIDs) != 2 {
        t.Fatalf("status pool PHP tidak sesuai: %+v", status)
    }

    firstPID := pm.Status("php-cgi-1").PID
    if err := pm.Stop("php-cgi-1", 5*time.Second); err != nil {
        t.Fatalf("gagal mensimulasikan crash worker 1: %v", err)
    }

    // Tunggu supervisor menghidupkan ulang worker 1 secara otomatis dengan PID baru.
    restarted := false
    deadline := time.Now().Add(3 * time.Second)
    for time.Now().Before(deadline) {
        info := pm.Status("php-cgi-1")
        if info.Running && info.PID > 0 && info.PID != firstPID {
            restarted = true
            break
        }
        time.Sleep(150 * time.Millisecond)
    }
    if !restarted {
        t.Fatalf("supervisor PHPDriver gagal menghidupkan ulang worker 1 yang mati")
    }

    if err := driver.Stop(); err != nil {
        t.Fatalf("PHPDriver.Stop gagal: %v", err)
    }
    if driver.Status().Running {
        t.Fatalf("seluruh worker PHP seharusnya sudah berhenti setelah Stop()")
    }
}

func TestPHPDriverHealDeadWorkersPortConflictBackoff(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    driver := NewPHPDriver(pm, PHPConfig{
        Paths:       paths,
        BasePort:    19301,
        WorkerCount: 1,
    })

    inspectCalls := 0
    portBusy := true
    driver.inspectPort = func(port int) (core.PortStatus, error) {
        inspectCalls++
        if portBusy {
            return core.PortStatus{Port: port, InUse: true, PID: 9999, ProcessName: "busy.exe"}, nil
        }
        return core.PortStatus{Port: port, InUse: false}, nil
    }
    driver.buildWorkerSpec = func(index int, port int) core.ProcessSpec {
        return core.ProcessSpec{
            ID:         workerProcessID(index),
            BinaryPath: "ping.exe",
            Args:       []string{"-n", "5", "127.0.0.1"},
        }
    }
    t.Cleanup(func() {
        _ = driver.Stop()
    })

    states := make(map[int]*workerHealState, 1)
    t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

    // Panggilan ke-1 bentrok -> set backoff 1s.
    driver.healDeadWorkers(states, t0)
    if inspectCalls != 1 {
        t.Fatalf("inspectCalls seharusnya 1, dapat %d", inspectCalls)
    }

    // Masih di dalam jendela 1s -> dilewati tanpa memanggil inspectPort.
    driver.healDeadWorkers(states, t0.Add(500*time.Millisecond))
    if inspectCalls != 1 {
        t.Fatalf("inspectPort seharusnya dilewati dalam jendela backoff 1s, dapat %d", inspectCalls)
    }

    // Lewat 1s -> inspectPort dipanggil (ke-2), set backoff 2s.
    driver.healDeadWorkers(states, t0.Add(1*time.Second))
    if inspectCalls != 2 {
        t.Fatalf("inspectCalls seharusnya 2 setelah 1s, dapat %d", inspectCalls)
    }

    // Di 2s total (baru 1s dari t0+1s, jendela 2s belum habis) -> dilewati.
    driver.healDeadWorkers(states, t0.Add(2*time.Second))
    if inspectCalls != 2 {
        t.Fatalf("inspectPort seharusnya dilewati dalam jendela backoff 2s, dapat %d", inspectCalls)
    }

    // Di t0+3s -> dipanggil (ke-3), set backoff 5s.
    driver.healDeadWorkers(states, t0.Add(3*time.Second))
    if inspectCalls != 3 {
        t.Fatalf("inspectCalls seharusnya 3 pada t0+3s, dapat %d", inspectCalls)
    }

    // Di t0+7s (baru 4s dari t0+3s) -> dilewati; di t0+8s -> dipanggil (ke-4), set backoff 10s.
    driver.healDeadWorkers(states, t0.Add(7*time.Second))
    if inspectCalls != 3 {
        t.Fatalf("inspectPort seharusnya dilewati sebelum 5s penuh, dapat %d", inspectCalls)
    }
    driver.healDeadWorkers(states, t0.Add(8*time.Second))
    if inspectCalls != 4 {
        t.Fatalf("inspectCalls seharusnya 4 pada t0+8s, dapat %d", inspectCalls)
    }

    // Di t0+18s -> port bebas, worker menyala lalu backoff di-reset saat Running=true.
    portBusy = false
    driver.healDeadWorkers(states, t0.Add(18*time.Second))
    if inspectCalls != 5 || !pm.Status("php-cgi-1").Running {
        t.Fatalf("worker seharusnya pulih saat port bebas (calls=%d, running=%v)", inspectCalls, pm.Status("php-cgi-1").Running)
    }

    driver.healDeadWorkers(states, t0.Add(19*time.Second))
    if states[0].conflictCount != 0 || !states[0].nextRetryAt.IsZero() {
        t.Fatalf("state backoff seharusnya ter-reset setelah worker aktif: %+v", states[0])
    }
}

func TestPHPDriverHealDeadWorkersAbortsWhenStopClosed(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)
    pidFile := filepath.Join(paths.TmpDir, "pids.json")

    pm, err := core.NewProcessManager(pidFile)
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    driver := NewPHPDriver(pm, PHPConfig{
        Paths:       paths,
        BasePort:    19401,
        WorkerCount: 4,
    })

    stopCh := make(chan struct{})
    var closeOnce sync.Once
    var buildCalls atomic.Int64

    driver.inspectPort = func(port int) (core.PortStatus, error) {
        closeOnce.Do(func() { close(stopCh) })
        return core.PortStatus{Port: port, InUse: false}, nil
    }
    driver.buildWorkerSpec = func(index int, port int) core.ProcessSpec {
        buildCalls.Add(1)
        return core.ProcessSpec{
            ID:         workerProcessID(index),
            BinaryPath: "ping.exe",
            Args:       []string{"-n", "5", "127.0.0.1"},
        }
    }

    states := make(map[int]*workerHealState, 4)
    driver.healDeadWorkersWithStop(stopCh, states, time.Now())

    if buildCalls.Load() != 0 {
        t.Fatalf("buildWorkerSpec tidak boleh dipanggil setelah stopCh ditutup, terhitung %d", buildCalls.Load())
    }
    if pm.Status("php-cgi-1").Running {
        t.Fatalf("worker php-cgi-1 tidak boleh menyala setelah stopCh ditutup")
    }
    store, err := core.NewPIDStore(pidFile)
    if err != nil {
        t.Fatalf("gagal membuka PIDStore: %v", err)
    }
    if len(store.All()) != 0 {
        t.Fatalf("PIDStore seharusnya kosong, dapat %+v", store.All())
    }
}

func TestPHPDriverStartStopReloadNoOrphanWorkers(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)

    if err := ensureDirs(paths.PHPCurrentDir()); err != nil {
        t.Fatalf("gagal membuat folder php current uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php-cgi.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.PHPCurrentDir(), "php.ini-development"), []byte("[PHP]\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat php.ini-development uji: %v", err)
    }

    pidFile := filepath.Join(paths.TmpDir, "pids.json")
    pm, err := core.NewProcessManager(pidFile)
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    driver := NewPHPDriver(pm, PHPConfig{
        Paths:         paths,
        BasePort:      19501,
        WorkerCount:   4,
        CheckInterval: 10 * time.Millisecond,
    })

    var specBuilds atomic.Int64
    driver.inspectPort = func(port int) (core.PortStatus, error) {
        return core.PortStatus{Port: port, InUse: false}, nil
    }
    driver.buildWorkerSpec = func(index int, port int) core.ProcessSpec {
        specBuilds.Add(1)
        return core.ProcessSpec{
            ID:         workerProcessID(index),
            BinaryPath: "ping.exe",
            Args:       []string{"-n", "25", "127.0.0.1"},
            LogPath:    filepath.Join(paths.LogsDir, "php-cgi.log"),
        }
    }
    t.Cleanup(func() {
        _ = driver.Stop()
    })

    for cycle := 1; cycle <= 4; cycle++ {
        if err := driver.Start(); err != nil {
            t.Fatalf("siklus %d Start gagal: %v", cycle, err)
        }
        // Matikan 1 worker untuk memicu tick supervisor aktif selama transisi shutdown/reload.
        _ = pm.Stop("php-cgi-2", 5*time.Second)
        time.Sleep(25 * time.Millisecond)

        if cycle%2 == 0 {
            if err := driver.Reload(); err != nil {
                t.Fatalf("siklus %d Reload gagal: %v", cycle, err)
            }
        }

        if err := driver.Stop(); err != nil {
            t.Fatalf("siklus %d Stop gagal: %v", cycle, err)
        }
        // Panggilan Stop kedua harus idempoten.
        if err := driver.Stop(); err != nil {
            t.Fatalf("siklus %d Stop kedua gagal: %v", cycle, err)
        }

        buildsAtStop := specBuilds.Load()
        time.Sleep(60 * time.Millisecond)
        if after := specBuilds.Load(); after != buildsAtStop {
            t.Fatalf("siklus %d supervisor masih membuat worker setelah Stop(): before=%d after=%d", cycle, buildsAtStop, after)
        }

        if driver.Status().Running {
            t.Fatalf("siklus %d driver masih berstatus Running setelah Stop()", cycle)
        }
        for i := 0; i < 4; i++ {
            id := workerProcessID(i)
            if pm.Status(id).Running {
                t.Fatalf("siklus %d worker %s masih Running setelah Stop()", cycle, id)
            }
        }

        var remaining []core.PIDRecord
        deadline := time.Now().Add(500 * time.Millisecond)
        for {
            store, loadErr := core.NewPIDStore(pidFile)
            if loadErr != nil {
                t.Fatalf("siklus %d gagal membaca PIDStore: %v", cycle, loadErr)
            }
            remaining = store.All()
            if len(remaining) == 0 || time.Now().After(deadline) {
                break
            }
            time.Sleep(20 * time.Millisecond)
        }
        if len(remaining) != 0 {
            t.Fatalf("siklus %d pids.json masih menyisakan entri setelah Stop(): %+v", cycle, remaining)
        }
    }
}

func TestPHPDriverStartRecoversWhenAllWorkersDead(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)
    if err := ensureDirs(paths.PHPCurrentDir()); err != nil {
        t.Fatalf("gagal membuat folder php current uji: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub php-cgi.exe: %v", err)
    }
    if err := os.WriteFile(filepath.Join(paths.PHPCurrentDir(), "php.ini-development"), []byte("[PHP]\n"), 0o644); err != nil {
        t.Fatalf("gagal membuat php.ini-development uji: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }
    // CheckInterval panjang: supervisor tidak sempat heal, meniru kondisi supervisor yang sudah menyerah.
    driver := NewPHPDriver(pm, PHPConfig{Paths: paths, BasePort: 19601, WorkerCount: 2, CheckInterval: time.Hour})
    if driver.inspectPort != nil {
        t.Fatalf("inspectPort default harus nil agar batch core.InspectPorts aktif di produksi")
    }
    driver.buildWorkerSpec = func(index int, port int) core.ProcessSpec {
        return core.ProcessSpec{ID: workerProcessID(index), BinaryPath: "ping.exe", Args: []string{"-n", "25", "127.0.0.1"}}
    }
    t.Cleanup(func() { _ = driver.Stop() })

    if err := driver.Start(); err != nil {
        t.Fatalf("Start pertama gagal: %v", err)
    }
    for i := 0; i < 2; i++ {
        if err := pm.Stop(workerProcessID(i), 5*time.Second); err != nil {
            t.Fatalf("gagal mematikan worker %d: %v", i, err)
        }
    }
    if driver.Status().Running {
        t.Fatalf("seluruh worker seharusnya mati sebelum Start ulang")
    }

    if err := driver.Start(); err != nil {
        t.Fatalf("Start ulang gagal: %v", err)
    }
    if st := driver.Status(); len(st.PIDs) != 2 {
        t.Fatalf("Start ulang seharusnya menghidupkan 2 worker, dapat %+v", st)
    }
}

func TestBinaryVersionCacheResolvesOncePerPathAndInvalidates(t *testing.T) {
    tmpDir := t.TempDir()
    nginxBin := filepath.Join(tmpDir, "nginx.exe")
    mysqlBin := filepath.Join(tmpDir, "mysqld.exe")
    if err := os.WriteFile(nginxBin, []byte("stub-nginx"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub nginx: %v", err)
    }
    if err := os.WriteFile(mysqlBin, []byte("stub-mysql"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub mysql: %v", err)
    }

    var calls atomic.Int32
    cache := NewBinaryVersionCache()
    cache.probeFn = func(_ context.Context, binaryPath string, _ ...string) (string, error) {
        calls.Add(1)
        if strings.HasSuffix(binaryPath, "nginx.exe") {
            return "nginx version: nginx/1.30.8", nil
        }
        return "C:\\runtime\\bin\\mysql\\bin\\mysqld.exe  Ver 8.4.13 for Win64 on x86_64 (MySQL Community Server - GPL)", nil
    }

    if got := cache.Resolve(nginxBin, "-v"); got != "1.30.8" {
        t.Fatalf("versi nginx tidak sesuai: dapat %q, harap 1.30.8", got)
    }
    if got := cache.Resolve(nginxBin, "-v"); got != "1.30.8" {
        t.Fatalf("versi nginx kedua tidak sesuai: %q", got)
    }
    if v, ok := cache.Lookup(nginxBin); !ok || v != "1.30.8" {
        t.Fatalf("Lookup nginx seharusnya cache-hit 1.30.8, dapat %q (%v)", v, ok)
    }
    if calls.Load() != 1 {
        t.Fatalf("probeFn seharusnya dipanggil tepat 1 kali untuk path sama, dapat %d", calls.Load())
    }

    if got := cache.Resolve(mysqlBin, "--version"); got != "8.4.13" {
        t.Fatalf("versi mysql tidak sesuai: dapat %q, harap 8.4.13", got)
    }
    if got := cache.Resolve(mysqlBin, "--version"); got != "8.4.13" {
        t.Fatalf("versi mysql kedua tidak sesuai: %q", got)
    }
    if calls.Load() != 2 {
        t.Fatalf("probeFn seharusnya total 2 kali (1 nginx + 1 mysql), dapat %d", calls.Load())
    }

    // Perubahan ukuran/modtime binary harus otomatis memicu ekstraksi ulang.
    if err := os.WriteFile(nginxBin, []byte("stub-nginx-updated-binary"), 0o644); err != nil {
        t.Fatalf("gagal memperbarui stub nginx: %v", err)
    }
    if _, ok := cache.Lookup(nginxBin); ok {
        t.Fatalf("Lookup seharusnya miss setelah file binary berubah")
    }
    _ = cache.Resolve(nginxBin, "-v")
    if calls.Load() != 3 {
        t.Fatalf("probeFn seharusnya dipanggil ulang setelah file berubah, dapat %d", calls.Load())
    }

    cache.Reset()
    if _, ok := cache.Lookup(mysqlBin); ok {
        t.Fatalf("Lookup seharusnya kosong sesudah Reset()")
    }
}

func TestNginxCheckPortBeforeStartAndHTTPSVHostDetection(t *testing.T) {
    paths := NewRuntimePaths(filepath.Join(t.TempDir(), "runtime"))
    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("NewProcessManager: %v", err)
    }

    // Buka listener lokal untuk menyimulasikan konflik port HTTPS.
    ln, err := net.Listen("tcp4", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("net.Listen: %v", err)
    }
    defer func() { _ = ln.Close() }()
    busyPort := ln.Addr().(*net.TCPAddr).Port

    drv := NewNginxDriver(pm, NginxConfig{
        Paths:     paths,
        HTTPPort:  18080,
        HTTPSPort: busyPort,
    })

    if drv.hasHTTPSVHost() {
        t.Fatal("hasHTTPSVHost seharusnya false saat sites-enabled belum ada")
    }

    if err := os.MkdirAll(paths.NginxSitesEnabledDir(), 0o755); err != nil {
        t.Fatalf("MkdirAll sites-enabled: %v", err)
    }
    vhostConf := fmt.Sprintf("server {\n    listen 127.0.0.1:%d ssl;\n    ssl_certificate \"cert.crt\";\n}\n", busyPort)
    if err := os.WriteFile(filepath.Join(paths.NginxSitesEnabledDir(), "auto.demo.test.conf"), []byte(vhostConf), 0o644); err != nil {
        t.Fatalf("WriteFile vhostConf: %v", err)
    }
    if !drv.hasHTTPSVHost() {
        t.Fatal("hasHTTPSVHost seharusnya true saat vhost SSL aktif")
    }

    err = drv.checkPortBeforeStart("nginx-https", "Nginx HTTPS", busyPort, core.DefaultRuntimeBinDirs(paths.BinDir))
    var pce *core.PortConflictError
    if !errors.As(err, &pce) {
        t.Fatalf("seharusnya mengembalikan *core.PortConflictError, dapat: %v", err)
    }
    if pce.Info.Port != busyPort || pce.Info.PID != os.Getpid() || pce.Info.SuggestedPort <= 0 {
        t.Fatalf("detail PortConflictError tidak lengkap: %+v", pce.Info)
    }
}

func TestNginxDriverReloadAndRestartBlockedWhenConfigInvalid(t *testing.T) {
    paths := NewRuntimePaths(filepath.Join(t.TempDir(), "runtime"))
    if err := ensureDirs(paths.NginxDir(), paths.TmpDir); err != nil {
        t.Fatalf("ensureDirs: %v", err)
    }
    if err := os.WriteFile(paths.NginxBinary(), []byte("stub"), 0o644); err != nil {
        t.Fatalf("WriteFile nginx.exe: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("NewProcessManager: %v", err)
    }

    drv := NewNginxDriver(pm, NginxConfig{
        Paths:    paths,
        HTTPPort: 18081,
    })
    drv.validateConfigFn = func(ctx context.Context) (runtimecontrol.NginxValidationResult, error) {
        return runtimecontrol.NginxValidationResult{
            Valid:        false,
            Output:       `nginx: [emerg] unexpected end of file in C:\HavenAMP\runtime\etc\nginx\sites-enabled\app.conf:18`,
            ErrorFile:    `C:\HavenAMP\runtime\etc\nginx\sites-enabled\app.conf`,
            ErrorLine:    18,
            ErrorMessage: "unexpected end of file",
        }, nil
    }

    err = drv.TestConfig()
    var cfgErr *runtimecontrol.NginxConfigError
    if !errors.As(err, &cfgErr) {
        t.Fatalf("TestConfig seharusnya mengembalikan *NginxConfigError, dapat: %v", err)
    }
    if cfgErr.Result.ErrorLine != 18 || !strings.Contains(cfgErr.Error(), "app.conf:18") {
        t.Fatalf("detail NginxConfigError tidak sesuai: %+v", cfgErr)
    }

    // Restart harus gagal di gate TestConfig sebelum menyentuh Stop/Start.
    err = drv.Restart()
    if !errors.As(err, &cfgErr) {
        t.Fatalf("Restart seharusnya tertahan oleh gate TestConfig (*NginxConfigError), dapat: %v", err)
    }
}

func TestMySQLDriverRenderConfigMemoryProfiles(t *testing.T) {
    paths := NewRuntimePaths(filepath.Join(t.TempDir(), "runtime"))
    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("NewProcessManager: %v", err)
    }

    balanced := NewMySQLDriver(pm, MySQLConfig{
        Paths:         paths,
        Port:          3306,
        MemoryProfile: "balanced",
    }).renderConfig()

    for _, expected := range []string{
        "innodb_buffer_pool_size=128M",
        "max_connections=100",
        "performance_schema=OFF",
        "skip-log-bin",
        "mysqlx=0",
        "innodb_redo_log_capacity=32M",
    } {
        if !strings.Contains(balanced, expected) {
            t.Fatalf("balanced my.ini tidak memuat %q:\n%s", expected, balanced)
        }
    }
    for _, forbidden := range []string{
        "table_open_cache=128",
        "loose-temptable_max_ram=32M",
    } {
        if strings.Contains(balanced, forbidden) {
            t.Fatalf("balanced my.ini tidak boleh memuat %q:\n%s", forbidden, balanced)
        }
    }

    low := NewMySQLDriver(pm, MySQLConfig{
        Paths:         paths,
        Port:          3306,
        MemoryProfile: "low",
    }).renderConfig()

    for _, expected := range []string{
        "innodb_buffer_pool_size=48M",
        "max_connections=32",
        "table_open_cache=128",
        "table_definition_cache=256",
        "tmp_table_size=32M",
        "max_heap_table_size=32M",
        "loose-temptable_max_ram=32M",
        "performance_schema=OFF",
        "skip-log-bin",
        "mysqlx=0",
        "innodb_redo_log_capacity=32M",
    } {
        if !strings.Contains(low, expected) {
            t.Fatalf("low-memory my.ini tidak memuat %q:\n%s", expected, low)
        }
    }

    lowCustom := NewMySQLDriver(pm, MySQLConfig{
        Paths:          paths,
        Port:           3306,
        MemoryProfile:  "low",
        BufferPoolSize: "64M",
        MaxConnections: 40,
    }).renderConfig()

    for _, expected := range []string{
        "innodb_buffer_pool_size=64M",
        "max_connections=40",
        "loose-temptable_max_ram=32M",
    } {
        if !strings.Contains(lowCustom, expected) {
            t.Fatalf("low-memory custom override my.ini tidak memuat %q:\n%s", expected, lowCustom)
        }
    }
}

func TestMailpitHelperProcess(t *testing.T) {
    if os.Getenv("HAVENAMP_MAILPIT_HELPER") != "1" {
        return
    }
    var smtpAddr, listenAddr, dbPath string
    args := os.Args
    for i := 0; i < len(args); i++ {
        switch args[i] {
        case "--smtp":
            if i+1 < len(args) {
                smtpAddr = args[i+1]
            }
        case "--listen":
            if i+1 < len(args) {
                listenAddr = args[i+1]
            }
        case "--database":
            if i+1 < len(args) {
                dbPath = args[i+1]
            }
        }
    }

    if dbPath != "" {
        _ = os.MkdirAll(filepath.Dir(dbPath), 0o755)
        for _, suffix := range []string{"", "-wal", "-shm"} {
            f, err := os.OpenFile(dbPath+suffix, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
            if err != nil {
                os.Exit(2)
            }
            _, _ = f.WriteString("locked-db-data")
            // Sengaja tahan handle terbuka hingga proses dihentikan paksa oleh Stop().
            defer func(file *os.File) { _ = file.Close() }(f)
        }
    }

    smtpLn, err := net.Listen("tcp4", smtpAddr)
    if err != nil {
        os.Exit(3)
    }
    defer func() { _ = smtpLn.Close() }()

    httpLn, err := net.Listen("tcp4", listenAddr)
    if err != nil {
        os.Exit(4)
    }
    defer func() { _ = httpLn.Close() }()

    time.Sleep(30 * time.Second)
}

func freeLocalPortForDriverTest(t *testing.T) int {
    t.Helper()
    ln, err := net.Listen("tcp4", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal mencari port bebas uji: %v", err)
    }
    port := ln.Addr().(*net.TCPAddr).Port
    _ = ln.Close()
    return port
}

func TestMailpitDriverPathsSpecPersistentAndEphemeralCleanup(t *testing.T) {
    runtimeRoot := filepath.Join(t.TempDir(), "runtime")
    paths := NewRuntimePaths(runtimeRoot)

    if got, want := paths.MailpitDir(), filepath.Join(paths.BinDir, "mailpit"); got != want {
        t.Fatalf("MailpitDir = %q, harap %q", got, want)
    }
    if got, want := paths.MailpitBinary(), filepath.Join(paths.BinDir, "mailpit", "mailpit.exe"); got != want {
        t.Fatalf("MailpitBinary = %q, harap %q", got, want)
    }
    if got, want := paths.MailpitDataDir(), filepath.Join(paths.DataDir, "mailpit"); got != want {
        t.Fatalf("MailpitDataDir = %q, harap %q", got, want)
    }
    if got, want := paths.MailpitDBPath("persistent"), filepath.Join(paths.MailpitDataDir(), "mailpit.db"); got != want {
        t.Fatalf("MailpitDBPath(persistent) = %q, harap %q", got, want)
    }
    if got, want := paths.MailpitDBPath("ephemeral"), filepath.Join(paths.MailpitDataDir(), "ephemeral.db"); got != want {
        t.Fatalf("MailpitDBPath(ephemeral) = %q, harap %q", got, want)
    }

    if err := ensureDirs(paths.MailpitDir(), paths.MailpitDataDir()); err != nil {
        t.Fatalf("ensureDirs gagal: %v", err)
    }
    if err := os.WriteFile(paths.MailpitBinary(), []byte("stub-mailpit"), 0o644); err != nil {
        t.Fatalf("gagal menulis stub mailpit.exe: %v", err)
    }

    pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("NewProcessManager: %v", err)
    }

    smtpPort := freeLocalPortForDriverTest(t)
    httpPort := freeLocalPortForDriverTest(t)
    for httpPort == smtpPort {
        httpPort = freeLocalPortForDriverTest(t)
    }

    persistDrv := NewMailpitDriver(pm, MailpitConfig{
        Paths:       paths,
        SMTPPort:    smtpPort,
        HTTPPort:    httpPort,
        StorageMode: "persistent",
        MaxMessages: 750,
    })

    if persistDrv.ID() != "mailpit" || persistDrv.DisplayName() != "Mailpit" || persistDrv.Name() != "Mailpit" {
        t.Fatalf("identitas MailpitDriver tidak sesuai: id=%q display=%q name=%q", persistDrv.ID(), persistDrv.DisplayName(), persistDrv.Name())
    }
    if !persistDrv.IsInstalled() || persistDrv.BinaryPath() != paths.MailpitBinary() {
        t.Fatalf("IsInstalled/BinaryPath tidak sesuai: installed=%v path=%q", persistDrv.IsInstalled(), persistDrv.BinaryPath())
    }
    if !reflect.DeepEqual(persistDrv.Ports(), []int{smtpPort, httpPort}) {
        t.Fatalf("Ports() = %v, harap [%d %d]", persistDrv.Ports(), smtpPort, httpPort)
    }

    spec := persistDrv.defaultProcessSpec()
    wantArgs := []string{
        "--smtp", fmt.Sprintf("127.0.0.1:%d", smtpPort),
        "--listen", fmt.Sprintf("127.0.0.1:%d", httpPort),
        "--database", paths.MailpitDBPath("persistent"),
        "--max", "750",
        "--disable-version-check",
    }
    if spec.ID != "mailpit" || spec.BinaryPath != paths.MailpitBinary() || !reflect.DeepEqual(spec.Args, wantArgs) {
        t.Fatalf("defaultProcessSpec persistent tidak sesuai:\ngot=%+v\nwantArgs=%v", spec, wantArgs)
    }

    exeSelf, err := os.Executable()
    if err != nil {
        t.Fatalf("os.Executable: %v", err)
    }
    hookWithHelper := func(drv *MailpitDriver) {
        rawSpec := drv.defaultProcessSpec()
        drv.buildSpec = func() core.ProcessSpec {
            args := append([]string{"-test.run=^TestMailpitHelperProcess$", "--"}, rawSpec.Args...)
            return core.ProcessSpec{
                ID:         rawSpec.ID,
                BinaryPath: exeSelf,
                Args:       args,
                WorkDir:    rawSpec.WorkDir,
                Env:        []string{"HAVENAMP_MAILPIT_HELPER=1"},
                LogPath:    rawSpec.LogPath,
            }
        }
    }

    hookWithHelper(persistDrv)
    t.Cleanup(func() { _ = persistDrv.Stop() })

    if err := persistDrv.Start(); err != nil {
        t.Fatalf("persistent Start() gagal: %v", err)
    }
    st := persistDrv.Status()
    if !st.Running || st.Port != httpPort || len(st.PIDs) != 1 {
        t.Fatalf("status Mailpit persistent aktif tidak sesuai: %+v", st)
    }
    if err := persistDrv.Stop(); err != nil {
        t.Fatalf("persistent Stop() gagal: %v", err)
    }
    if persistDrv.Status().Running {
        t.Fatalf("Mailpit seharusnya berhenti setelah Stop()")
    }
    persistDB := paths.MailpitDBPath("persistent")
    if !core.FileExists(persistDB) {
        t.Fatalf("mode persistent harus mempertahankan %s setelah Stop()", persistDB)
    }

    // Siapkan sisa file ephemeral pasca-crash sebelum menyalakan mode ephemeral.
    ephemDB := paths.MailpitDBPath("ephemeral")
    for _, stale := range []string{ephemDB, ephemDB + "-wal", ephemDB + "-shm"} {
        if err := os.WriteFile(stale, []byte("stale-crash-data"), 0o644); err != nil {
            t.Fatalf("gagal membuat file sisa crash %s: %v", stale, err)
        }
    }

    ephemDrv := NewMailpitDriver(pm, MailpitConfig{
        Paths:       paths,
        SMTPPort:    smtpPort,
        HTTPPort:    httpPort,
        StorageMode: "ephemeral",
        MaxMessages: 300,
    })
    ephemSpec := ephemDrv.defaultProcessSpec()
    if ephemSpec.Args[5] != ephemDB || ephemSpec.Args[7] != "300" {
        t.Fatalf("argumen ephemeral tidak sesuai: %v", ephemSpec.Args)
    }

    // Mode ephemeral harus menghapus sisa file crash saat Start(), dan proses baru tidak membaca data lama.
    hookWithHelper(ephemDrv)
    t.Cleanup(func() { _ = ephemDrv.Stop() })

    if err := ephemDrv.Start(); err != nil {
        t.Fatalf("ephemeral Start() gagal: %v", err)
    }
    contentDuringRun, err := os.ReadFile(ephemDB)
    if err != nil {
        t.Fatalf("gagal membaca ephemeral.db saat berjalan: %v", err)
    }
    if strings.Contains(string(contentDuringRun), "stale-crash-data") {
        t.Fatalf("ephemeral Start() tidak membersihkan file sisa crash sebelumnya: %q", string(contentDuringRun))
    }

    if err := ephemDrv.Stop(); err != nil {
        t.Fatalf("ephemeral Stop() gagal: %v", err)
    }
    for _, gone := range []string{ephemDB, ephemDB + "-wal", ephemDB + "-shm"} {
        if _, statErr := os.Stat(gone); !os.IsNotExist(statErr) {
            t.Fatalf("ephemeral Stop() harus menghapus %s (statErr=%v)", gone, statErr)
        }
    }
    if !core.FileExists(persistDB) {
        t.Fatalf("mode ephemeral tidak boleh menghapus mailpit.db milik mode persistent")
    }
}

func TestConfigWritersRejectUnsafeChars(t *testing.T) {
    pm, err := core.NewProcessManager(filepath.Join(t.TempDir(), "pids.json"))
    if err != nil {
        t.Fatalf("NewProcessManager: %v", err)
    }

    for _, bad := range []string{";", `"`, "{", "}", "\r", "\n", "\x00"} {
        root := filepath.Join(t.TempDir(), "bad"+bad+"dir")
        paths := NewRuntimePaths(root)
        ng := NewNginxDriver(pm, NginxConfig{Paths: paths})
        if err := ng.WriteConfig(); err == nil {
            t.Fatalf("NginxDriver.WriteConfig should reject path containing %q", bad)
        }
        my := NewMySQLDriver(pm, MySQLConfig{Paths: paths})
        if err := my.WriteConfig(); err == nil {
            t.Fatalf("MySQLDriver.WriteConfig should reject path containing %q", bad)
        }
    }
}