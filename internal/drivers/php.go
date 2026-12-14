//go:build windows

package drivers

import (
    "context"
    "errors"
    "fmt"
    "path/filepath"
    "sync"
    "time"

    "havenamp/internal/core"
    "havenamp/internal/sys"
)

const (
    phpDriverID            = "php"
    defaultPHPBasePort     = 9001
    defaultPHPWorkerCount  = 4
    defaultPHPCheckPeriod  = 1 * time.Second
    defaultPHPStopTimeout  = 5 * time.Second
    maxConsecutiveRestarts = 5
)

var portConflictBackoff = []time.Duration{
    1 * time.Second,
    2 * time.Second,
    5 * time.Second,
    10 * time.Second,
}

type workerHealState struct {
    restartCount  int
    conflictCount int
    nextRetryAt   time.Time
}

// PHPConfig mengatur lokasi versi PHP aktif, port awal pool FastCGI, dan jumlah worker.
type PHPConfig struct {
    Paths         RuntimePaths
    VersionDir    string
    BasePort      int
    WorkerCount   int
    CheckInterval time.Duration
    StopTimeout   time.Duration
}

// PHPDriver mengelola kumpulan proses php-cgi.exe di Windows lengkap dengan
// supervisor yang menghidupkan ulang worker jika berhenti tiba-tiba.
type PHPDriver struct {
    pm              *core.ProcessManager
    cfg             PHPConfig
    mu              sync.Mutex
    running         bool
    lastError       string
    stopCh          chan struct{}
    doneCh          chan struct{}
    buildWorkerSpec func(index int, port int) core.ProcessSpec
    inspectPort     func(port int) (core.PortStatus, error)
}

// NewPHPDriver membuat driver pool PHP-CGI dengan 4 worker bawaan pada port 9001-9004.
func NewPHPDriver(pm *core.ProcessManager, cfg PHPConfig) *PHPDriver {
    if cfg.BasePort <= 0 {
        cfg.BasePort = defaultPHPBasePort
    }
    if cfg.WorkerCount <= 0 {
        cfg.WorkerCount = defaultPHPWorkerCount
    }
    if cfg.CheckInterval <= 0 {
        cfg.CheckInterval = defaultPHPCheckPeriod
    }
    if cfg.StopTimeout <= 0 {
        cfg.StopTimeout = defaultPHPStopTimeout
    }

    driver := &PHPDriver{
        pm:  pm,
        cfg: cfg,
    }
    driver.buildWorkerSpec = driver.defaultWorkerSpec
    // inspectPort sengaja nil: supervisor memakai batch core.InspectPorts; unit test boleh meng-override.
    return driver
}

func (d *PHPDriver) ID() string          { return phpDriverID }
func (d *PHPDriver) DisplayName() string { return "PHP FastCGI Pool" }
func (d *PHPDriver) IsInstalled() bool   { return fileExists(d.cgiBinaryPath()) }

func (d *PHPDriver) LogFiles() []string {
    return []string{
        filepath.Join(d.cfg.Paths.LogsDir, "php-cgi.log"),
    }
}

// WorkerPorts mengembalikan daftar port TCP yang digunakan oleh seluruh worker php-cgi.
func (d *PHPDriver) WorkerPorts() []int {
    ports := make([]int, 0, d.cfg.WorkerCount)
    for i := 0; i < d.cfg.WorkerCount; i++ {
        ports = append(ports, d.cfg.BasePort+i)
    }
    return ports
}

// ValidateBinary memastikan php-cgi.exe tersedia dan merespons perintah -v.
func (d *PHPDriver) ValidateBinary() error {
    if !d.IsInstalled() {
        return fmt.Errorf("binary php-cgi.exe tidak ditemukan di %s", d.cgiBinaryPath())
    }

    ctx, cancel := context.WithTimeout(context.Background(), defaultCmdTimeout)
    defer cancel()

    out, err := runHiddenCommand(ctx, d.activePHPDir(), d.cgiBinaryPath(), "-v")
    if err != nil {
        return fmt.Errorf("validasi binary PHP gagal (%s): %w", out, err)
    }
    return nil
}

// InitIfNeeded menyiapkan folder log, menyalin php.ini-development bila belum ada,
// serta memastikan extension_dir dan default dev PHP aktif.
func (d *PHPDriver) InitIfNeeded() error {
    if err := ensureDirs(d.cfg.Paths.LogsDir); err != nil {
        return err
    }

    phpDir := d.activePHPDir()
    iniPath := filepath.Join(phpDir, "php.ini")
    devIniPath := filepath.Join(phpDir, "php.ini-development")
    if _, err := copyFileIfMissing(devIniPath, iniPath); err != nil {
        return err
    }
    if fileExists(iniPath) {
        if _, err := sys.EnsurePHPDevDefaults(iniPath); err != nil {
            return err
        }
    }
    return nil
}

// Start menyalakan seluruh worker php-cgi.exe pada port berurutan dan mengaktifkan supervisor.
func (d *PHPDriver) Start() error {
    if !d.IsInstalled() {
        return fmt.Errorf("PHP belum terpasang di %s", d.cgiBinaryPath())
    }
    if err := d.InitIfNeeded(); err != nil {
        return err
    }

    d.mu.Lock()
    running := d.running
    d.mu.Unlock()
    if running {
        if len(d.Status().PIDs) > 0 {
            return nil
        }
        // Supervisor masih tercatat aktif tapi seluruh worker mati (mis. menyerah setelah
        // maxConsecutiveRestarts): hentikan supervisor lama lalu start bersih.
        if err := d.Stop(); err != nil {
            return fmt.Errorf("gagal mereset pool PHP yang macet: %w", err)
        }
    }

    d.mu.Lock()
    prevDone := d.doneCh
    d.mu.Unlock()

    if prevDone != nil {
        <-prevDone
    }

    ports := d.WorkerPorts()
    portStatuses, err := core.InspectPorts(ports)
    if err != nil {
        return fmt.Errorf("gagal memeriksa port PHP pool: %w", err)
    }
    runtimeBinDirs := core.DefaultRuntimeBinDirs(d.cfg.Paths.BinDir)
    for _, st := range portStatuses {
        if st.InUse {
            if reclaimed, recErr := core.ReclaimOrphanPort(st, runtimeBinDirs); recErr == nil && reclaimed {
                _ = waitForPortState(st.Port, false, 3*time.Second, nil)
                recheck, reErr := core.InspectPort(st.Port)
                if reErr != nil {
                    return fmt.Errorf("gagal memeriksa ulang port PHP worker %d: %w", st.Port, reErr)
                }
                st = recheck
            }
            if st.InUse {
                reserved := make(map[int]bool, len(ports))
                for _, p := range ports {
                    reserved[p] = true
                }
                suggested := core.SuggestSafePortForService(phpDriverID, st.Port, reserved, nil)
                return &core.PortConflictError{
                    Info: core.PortConflictInfo{
                        ServiceID:     phpDriverID,
                        ServiceName:   "PHP-CGI",
                        Port:          st.Port,
                        PID:           st.PID,
                        ProcessName:   st.ProcessName,
                        SuggestedPort: suggested,
                        Message:       core.FormatPortConflictMessage("PHP-CGI", st.Port, st.PID, st.ProcessName, suggested),
                    },
                }
            }
        }
    }

    specs := make([]core.ProcessSpec, len(ports))
    for idx, port := range ports {
        specs[idx] = d.buildWorkerSpec(idx, port)
    }
    if _, err := d.pm.StartBatch(specs); err != nil {
        return fmt.Errorf("gagal menyalakan pool PHP worker: %w", err)
    }

    d.mu.Lock()
    stopCh := make(chan struct{})
    doneCh := make(chan struct{})
    d.stopCh = stopCh
    d.doneCh = doneCh
    d.running = true
    d.lastError = ""
    d.mu.Unlock()

    go d.superviseWorkers(stopCh, doneCh)
    return nil
}

// Stop mematikan supervisor terlebih dahulu, lalu menghentikan seluruh worker php-cgi.exe.
func (d *PHPDriver) Stop() error {
    d.mu.Lock()
    if d.stopCh != nil {
        close(d.stopCh)
        d.stopCh = nil
    }
    doneCh := d.doneCh
    d.running = false
    d.mu.Unlock()

    if doneCh != nil {
        <-doneCh
    }

    errs := make([]error, d.cfg.WorkerCount)
    var wg sync.WaitGroup
    wg.Add(d.cfg.WorkerCount)
    for i := 0; i < d.cfg.WorkerCount; i++ {
        go func(idx int) {
            defer wg.Done()
            errs[idx] = d.pm.Stop(workerProcessID(idx), d.cfg.StopTimeout)
        }(i)
    }
    wg.Wait()
    return errors.Join(errs...)
}

// Reload memulai ulang seluruh worker agar perubahan versi PHP atau php.ini langsung berlaku.
func (d *PHPDriver) Reload() error {
    if err := d.Stop(); err != nil {
        return err
    }
    return d.Start()
}

func (d *PHPDriver) Status() ServiceStatus {
    pids := make([]int, 0, d.cfg.WorkerCount)
    for i := 0; i < d.cfg.WorkerCount; i++ {
        info := d.pm.Status(workerProcessID(i))
        if info.Running && info.PID > 0 {
            pids = append(pids, info.PID)
        }
    }

    d.mu.Lock()
    lastErr := d.lastError
    d.mu.Unlock()

    return ServiceStatus{
        ID:        d.ID(),
        Name:      d.DisplayName(),
        Installed: d.IsInstalled(),
        Running:   len(pids) > 0,
        Port:      d.cfg.BasePort,
        PIDs:      pids,
        LastError: lastErr,
    }
}

func (d *PHPDriver) superviseWorkers(stopCh <-chan struct{}, doneCh chan<- struct{}) {
    defer close(doneCh)

    ticker := time.NewTicker(d.cfg.CheckInterval)
    defer ticker.Stop()

    states := make(map[int]*workerHealState, d.cfg.WorkerCount)

    for {
        select {
        case <-stopCh:
            return
        case <-ticker.C:
            if isChannelClosed(stopCh) {
                return
            }
            d.healDeadWorkersWithStop(stopCh, states, time.Now())
        }
    }
}

func (d *PHPDriver) healDeadWorkers(states map[int]*workerHealState, now time.Time) {
    d.healDeadWorkersWithStop(nil, states, now)
}

func (d *PHPDriver) healDeadWorkersWithStop(stopCh <-chan struct{}, states map[int]*workerHealState, now time.Time) {
    ports := d.WorkerPorts()
    inspect := d.inspectPort

    // Ketika memakai scanner OS bawaan, kumpulkan seluruh port worker mati lalu pindai sekali saja.
    var batchedPorts map[int]core.PortStatus
    if inspect == nil {
        var deadPorts []int
        for idx, port := range ports {
            st := states[idx]
            if st != nil && (st.restartCount >= maxConsecutiveRestarts || (!st.nextRetryAt.IsZero() && now.Before(st.nextRetryAt))) {
                continue
            }
            if !d.pm.Status(workerProcessID(idx)).Running {
                deadPorts = append(deadPorts, port)
            }
        }
        if len(deadPorts) > 0 {
            if statuses, err := core.InspectPorts(deadPorts); err == nil {
                batchedPorts = make(map[int]core.PortStatus, len(statuses))
                for _, s := range statuses {
                    batchedPorts[s.Port] = s
                }
            }
        }
    }

    for idx, port := range ports {
        if isChannelClosed(stopCh) {
            return
        }

        st := states[idx]
        if st == nil {
            st = &workerHealState{}
            states[idx] = st
        }

        id := workerProcessID(idx)
        if d.pm.Status(id).Running {
            st.restartCount = 0
            st.conflictCount = 0
            st.nextRetryAt = time.Time{}
            continue
        }

        // Cegah loop restart tanpa henti jika binary rusak atau konfigurasi php.ini keliru.
        if st.restartCount >= maxConsecutiveRestarts {
            d.setLastError(fmt.Sprintf("worker %s berhenti berulang kali (maks %d percobaan)", id, maxConsecutiveRestarts))
            continue
        }

        if !st.nextRetryAt.IsZero() && now.Before(st.nextRetryAt) {
            continue
        }

        var (
            portStatus core.PortStatus
            err        error
        )
        if batchedPorts != nil {
            portStatus = batchedPorts[port]
        } else if inspect != nil {
            portStatus, err = inspect(port)
        } else {
            portStatus, err = core.InspectPort(port)
        }
        if isChannelClosed(stopCh) {
            return
        }
        if err != nil || portStatus.InUse {
            step := st.conflictCount
            if step >= len(portConflictBackoff) {
                step = len(portConflictBackoff) - 1
            }
            st.nextRetryAt = now.Add(portConflictBackoff[step])
            st.conflictCount++
            continue
        }

        st.conflictCount = 0
        st.nextRetryAt = time.Time{}

        spec := d.buildWorkerSpec(idx, port)
        if isChannelClosed(stopCh) {
            return
        }
        if _, err := d.pm.Start(spec); err != nil {
            st.restartCount++
            d.setLastError(fmt.Sprintf("gagal menghidupkan ulang %s: %v", id, err))
            continue
        }

        st.restartCount++
    }
}

func isChannelClosed(ch <-chan struct{}) bool {
    if ch == nil {
        return false
    }
    select {
    case <-ch:
        return true
    default:
        return false
    }
}

func (d *PHPDriver) setLastError(msg string) {
    d.mu.Lock()
    d.lastError = msg
    d.mu.Unlock()
}

func (d *PHPDriver) activePHPDir() string {
    if d.cfg.VersionDir != "" {
        return d.cfg.VersionDir
    }
    return d.cfg.Paths.PHPCurrentDir()
}

func (d *PHPDriver) cgiBinaryPath() string {
    return filepath.Join(d.activePHPDir(), "php-cgi.exe")
}

func (d *PHPDriver) defaultWorkerSpec(index int, port int) core.ProcessSpec {
    phpDir := d.activePHPDir()
    return core.ProcessSpec{
        ID:         workerProcessID(index),
        BinaryPath: d.cgiBinaryPath(),
        Args:       []string{"-b", fmt.Sprintf("127.0.0.1:%d", port)},
        WorkDir:    phpDir,
        Env: []string{
            "PHP_FCGI_MAX_REQUESTS=0",
            "PHPRC=" + phpDir,
        },
        LogPath: filepath.Join(d.cfg.Paths.LogsDir, "php-cgi.log"),
    }
}

func workerProcessID(index int) string {
    return fmt.Sprintf("php-cgi-%d", index+1)
}