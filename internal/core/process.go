//go:build windows

package core

import (
    "context"
    "errors"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "syscall"
    "time"
    "unsafe"

    "golang.org/x/sys/windows"
)

const (
    // createNoWindowFlag adalah flag Win32 CREATE_NO_WINDOW agar proses CLI
    // latar belakang tidak memunculkan jendela konsol yang berkedip.
    createNoWindowFlag uint32 = 0x08000000

    // minKillablePID mencegah aplikasi menghentikan PID sistem inti Windows (0 dan 4).
    minKillablePID = 5

    defaultStopTimeout   = 5 * time.Second
    systemCommandTimeout = 5 * time.Second
)

// ProcessSpec mendefinisikan konfigurasi proses latar belakang yang dikelola.
type ProcessSpec struct {
    ID               string
    BinaryPath       string
    Args             []string
    WorkDir          string
    Env              []string
    LogPath          string
    DisableJobObject bool
}

// ProcessInfo adalah ringkasan status proses yang aman dikirim ke UI Wails.
type ProcessInfo struct {
    ID        string    `json:"id"`
    PID       int       `json:"pid"`
    Running   bool      `json:"running"`
    StartedAt time.Time `json:"startedAt,omitempty"`
    LastError string    `json:"lastError,omitempty"`
}

type managedProcess struct {
    spec      ProcessSpec
    cmd       *exec.Cmd
    jobProc   *JobProcess
    logFile   *os.File
    pid       int
    running   bool
    startedAt time.Time
    done      chan struct{}
    exitErr   error
}

// ProcessManager mengatur siklus hidup proses server lokal secara non-blocking
// dan menyinkronkan PID aktif ke disk.
type ProcessManager struct {
    mu        sync.RWMutex
    pidStore  *PIDStore
    processes map[string]*managedProcess
    starting  map[string]struct{}
}

// NewProcessManager membuat instance ProcessManager yang terikat ke pidStorePath.
func NewProcessManager(pidStorePath string) (*ProcessManager, error) {
    store, err := NewPIDStore(pidStorePath)
    if err != nil {
        return nil, err
    }

    return &ProcessManager{
        pidStore:  store,
        processes: make(map[string]*managedProcess),
        starting:  make(map[string]struct{}),
    }, nil
}

// Start menjalankan proses baru di latar belakang tanpa jendela konsol dan
// langsung kembali begitu proses berhasil dinyalakan.
func (m *ProcessManager) Start(spec ProcessSpec) (ProcessInfo, error) {
    if strings.TrimSpace(spec.ID) == "" {
        return ProcessInfo{}, errors.New("ID proses tidak boleh kosong")
    }
    if strings.TrimSpace(spec.BinaryPath) == "" {
        return ProcessInfo{}, errors.New("path binary proses tidak boleh kosong")
    }

    resolvedBinary, err := resolveBinaryPath(spec.BinaryPath)
    if err != nil {
        return ProcessInfo{}, err
    }

    m.mu.Lock()
    if existing, ok := m.processes[spec.ID]; ok && existing.running {
        pid := existing.pid
        m.mu.Unlock()
        return ProcessInfo{}, fmt.Errorf("proses %q masih berjalan dengan PID %d", spec.ID, pid)
    }
    if _, busy := m.starting[spec.ID]; busy {
        m.mu.Unlock()
        return ProcessInfo{}, fmt.Errorf("proses %q sedang dalam proses dinyalakan", spec.ID)
    }
    if m.starting == nil {
        m.starting = make(map[string]struct{})
    }
    m.starting[spec.ID] = struct{}{}
    m.mu.Unlock()

    released := false
    defer func() {
        if released {
            return
        }
        m.mu.Lock()
        delete(m.starting, spec.ID)
        m.mu.Unlock()
    }()

    proc, err := startManagedProcess(spec, resolvedBinary)
    if err != nil {
        return ProcessInfo{}, err
    }

    record := PIDRecord{
        ID:             spec.ID,
        PID:            proc.pid,
        ExecutableName: filepath.Base(resolvedBinary),
        StartedAt:      proc.startedAt,
    }
    if err := m.pidStore.Set(record); err != nil {
        terminateManagedProcessRollback(proc)
        return ProcessInfo{}, fmt.Errorf("gagal mencatat PID proses %q: %w", spec.ID, err)
    }

    m.mu.Lock()
    m.processes[spec.ID] = proc
    delete(m.starting, spec.ID)
    released = true
    m.mu.Unlock()

    go m.waitProcess(proc)

    return ProcessInfo{
        ID:        spec.ID,
        PID:       proc.pid,
        Running:   true,
        StartedAt: proc.startedAt,
    }, nil
}

// StartBatch menyalakan sekumpulan proses secara paralel dan mencatat seluruh PID
// dalam satu penulisan atomik pids.json.
func (m *ProcessManager) StartBatch(specs []ProcessSpec) ([]ProcessInfo, error) {
    if len(specs) == 0 {
        return nil, nil
    }

    resolvedBinaries := make([]string, len(specs))
    seenIDs := make(map[string]struct{}, len(specs))
    for i, spec := range specs {
        if strings.TrimSpace(spec.ID) == "" {
            return nil, errors.New("ID proses tidak boleh kosong")
        }
        if strings.TrimSpace(spec.BinaryPath) == "" {
            return nil, errors.New("path binary proses tidak boleh kosong")
        }
        if _, dup := seenIDs[spec.ID]; dup {
            return nil, fmt.Errorf("ID proses %q duplikat dalam batch", spec.ID)
        }
        seenIDs[spec.ID] = struct{}{}

        resolved, err := resolveBinaryPath(spec.BinaryPath)
        if err != nil {
            return nil, err
        }
        resolvedBinaries[i] = resolved
    }

    m.mu.Lock()
    for _, spec := range specs {
        if existing, ok := m.processes[spec.ID]; ok && existing.running {
            pid := existing.pid
            m.mu.Unlock()
            return nil, fmt.Errorf("proses %q masih berjalan dengan PID %d", spec.ID, pid)
        }
        if _, busy := m.starting[spec.ID]; busy {
            m.mu.Unlock()
            return nil, fmt.Errorf("proses %q sedang dalam proses dinyalakan", spec.ID)
        }
    }
    if m.starting == nil {
        m.starting = make(map[string]struct{})
    }
    for _, spec := range specs {
        m.starting[spec.ID] = struct{}{}
    }
    m.mu.Unlock()

    released := false
    defer func() {
        if released {
            return
        }
        m.mu.Lock()
        for _, spec := range specs {
            delete(m.starting, spec.ID)
        }
        m.mu.Unlock()
    }()

    procs := make([]*managedProcess, len(specs))
    records := make([]PIDRecord, len(specs))
    startErrs := make([]error, len(specs))

    var wg sync.WaitGroup
    wg.Add(len(specs))
    for i, spec := range specs {
        go func(idx int, sp ProcessSpec, resolved string) {
            defer wg.Done()

            proc, err := startManagedProcess(sp, resolved)
            if err != nil {
                startErrs[idx] = err
                return
            }

            procs[idx] = proc
            records[idx] = PIDRecord{
                ID:             sp.ID,
                PID:            proc.pid,
                ExecutableName: filepath.Base(resolved),
                StartedAt:      proc.startedAt,
            }
        }(i, spec, resolvedBinaries[i])
    }
    wg.Wait()

    rollback := func() {
        for _, proc := range procs {
            if proc == nil {
                continue
            }
            terminateManagedProcessRollback(proc)
        }
    }

    for _, err := range startErrs {
        if err != nil {
            rollback()
            return nil, err
        }
    }

    if err := m.pidStore.SetBatch(records); err != nil {
        rollback()
        return nil, fmt.Errorf("gagal mencatat batch PID proses: %w", err)
    }

    infos := make([]ProcessInfo, len(procs))
    m.mu.Lock()
    for i, proc := range procs {
        m.processes[proc.spec.ID] = proc
        delete(m.starting, proc.spec.ID)
        infos[i] = ProcessInfo{
            ID:        proc.spec.ID,
            PID:       proc.pid,
            Running:   true,
            StartedAt: proc.startedAt,
        }
    }
    released = true
    m.mu.Unlock()

    for _, proc := range procs {
        go m.waitProcess(proc)
    }
    return infos, nil
}

// Stop menghentikan pohon proses berdasarkan ID dan menunggu hingga keluar
// atau batas waktu timeout tercapai.
func (m *ProcessManager) Stop(id string, timeout time.Duration) error {
    if timeout <= 0 {
        timeout = defaultStopTimeout
    }

    m.mu.RLock()
    proc, exists := m.processes[id]
    var isRunning bool
    var pid int
    var done chan struct{}
    if exists {
        isRunning = proc.running
        pid = proc.pid
        done = proc.done
    }
    m.mu.RUnlock()

    if !exists || !isRunning {
        return m.stopTrackedOrphan(id)
    }

    deadline := time.Now().Add(timeout)
    var killErr error
    if proc.jobProc != nil {
        killErr = proc.jobProc.Close()
    } else {
        killTimeout := timeout * 2 / 3
        if killTimeout <= 0 {
            killTimeout = timeout
        }
        killErr = killProcessTreeWithTimeout(pid, killTimeout)
        if killErr != nil && proc.cmd != nil && proc.cmd.Process != nil {
            killErr = proc.cmd.Process.Kill()
        }
    }

    remaining := time.Until(deadline)
    if remaining <= 0 {
        select {
        case <-done:
            return nil
        default:
            if killErr != nil {
                return fmt.Errorf("gagal menghentikan proses %q (PID %d): %w", id, pid, killErr)
            }
            return fmt.Errorf("proses %q (PID %d) melebihi batas waktu berhenti (%s)", id, pid, timeout)
        }
    }

    timer := time.NewTimer(remaining)
    defer timer.Stop()

    select {
    case <-done:
        return nil
    case <-timer.C:
        if killErr != nil {
            return fmt.Errorf("gagal menghentikan proses %q (PID %d): %w", id, pid, killErr)
        }
        return fmt.Errorf("proses %q (PID %d) melebihi batas waktu berhenti (%s)", id, pid, timeout)
    }
}

// StopAll menghentikan seluruh proses aktif yang dikelola saat ini.
func (m *ProcessManager) StopAll(timeout time.Duration) error {
    m.mu.RLock()
    activeIDs := make([]string, 0, len(m.processes))
    for id, proc := range m.processes {
        if proc.running {
            activeIDs = append(activeIDs, id)
        }
    }
    m.mu.RUnlock()

    if len(activeIDs) == 0 {
        return nil
    }

    errs := make([]error, len(activeIDs))
    var wg sync.WaitGroup
    wg.Add(len(activeIDs))
    for i, id := range activeIDs {
        go func(idx int, procID string) {
            defer wg.Done()
            errs[idx] = m.Stop(procID, timeout)
        }(i, id)
    }
    wg.Wait()
    return errors.Join(errs...)
}

// CleanupOrphans membersihkan proses sisa dari sesi HavenAMP sebelumnya yang mati mendadak.
// Verifikasi nama executable mencegah HavenAMP salah mematikan aplikasi lain jika PID didaur ulang OS.
func (m *ProcessManager) CleanupOrphans() ([]string, error) {
    records := m.pidStore.All()
    cleaned := make([]string, 0)
    var errs []error

    var procs map[int]string
    for _, rec := range records {
        if m.isManagedRunning(rec.ID) {
            continue
        }

        if procs == nil {
            var err error
            procs, err = snapshotProcessNames()
            if err != nil {
                return cleaned, fmt.Errorf("gagal mengambil snapshot proses untuk pembersihan orphan: %w", err)
            }
        }

        actualName, exists := procs[rec.PID]
        if rec.PID <= 0 {
            exists = false
        }

        if exists && strings.EqualFold(actualName, rec.ExecutableName) {
            if err := KillProcessTree(rec.PID); err != nil {
                errs = append(errs, fmt.Errorf("gagal menghentikan orphan %q (PID %d): %w", rec.ID, rec.PID, err))
                continue
            }
            cleaned = append(cleaned, rec.ID)
        }

        if err := m.pidStore.DeleteIfPID(rec.ID, rec.PID); err != nil {
            errs = append(errs, err)
        }
    }

    return cleaned, errors.Join(errs...)
}

// Status mengembalikan status terkini untuk satu ID proses.
func (m *ProcessManager) Status(id string) ProcessInfo {
    m.mu.RLock()
    defer m.mu.RUnlock()

    proc, exists := m.processes[id]
    if !exists {
        return ProcessInfo{ID: id, Running: false}
    }

    return buildProcessInfo(proc)
}

// List mengembalikan status seluruh proses yang pernah didaftarkan pada sesi ini.
func (m *ProcessManager) List() []ProcessInfo {
    m.mu.RLock()
    defer m.mu.RUnlock()

    list := make([]ProcessInfo, 0, len(m.processes))
    for _, proc := range m.processes {
        list = append(list, buildProcessInfo(proc))
    }
    return list
}

// LookupProcessName mencari nama file executable dari sebuah PID aktif di Windows.
func LookupProcessName(pid int) (string, bool, error) {
    if pid <= 0 {
        return "", false, nil
    }

    procs, err := snapshotProcessNames()
    if err != nil {
        return "", false, err
    }

    name, ok := procs[pid]
    return name, ok, nil
}

func snapshotProcessNames() (map[int]string, error) {
    snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
    if err != nil {
        return nil, fmt.Errorf("gagal mengambil snapshot proses Windows: %w", err)
    }
    defer func() {
        _ = windows.CloseHandle(snap)
    }()

    var entry windows.ProcessEntry32
    entry.Size = uint32(unsafe.Sizeof(entry))

    procs := make(map[int]string, 128)
    if err := windows.Process32First(snap, &entry); err != nil {
        if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
            return procs, nil
        }
        return nil, fmt.Errorf("gagal membaca proses pertama dari snapshot: %w", err)
    }

    for {
        procs[int(entry.ProcessID)] = windows.UTF16ToString(entry.ExeFile[:])
        if err := windows.Process32Next(snap, &entry); err != nil {
            if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
                break
            }
            return nil, fmt.Errorf("gagal membaca proses berikutnya dari snapshot: %w", err)
        }
    }

    return procs, nil
}

// KillProcessTree menghentikan proses beserta seluruh child process di Windows.
func KillProcessTree(pid int) error {
    return killProcessTreeWithTimeout(pid, systemCommandTimeout)
}

func killProcessTreeWithTimeout(pid int, timeout time.Duration) error {
    if pid < minKillablePID {
        return fmt.Errorf("menolak menghentikan PID sistem kritis Windows: %d", pid)
    }
    if timeout <= 0 {
        timeout = systemCommandTimeout
    }

    ctx, cancel := context.WithTimeout(context.Background(), timeout)
    defer cancel()

    cmd := newHiddenCommand(ctx, System32Exe("taskkill.exe"), "/PID", strconv.Itoa(pid), "/T", "/F")
    output, err := cmd.CombinedOutput()
    if err == nil {
        return nil
    }

    _, stillAlive, lookupErr := LookupProcessName(pid)
    if lookupErr == nil && !stillAlive {
        return nil
    }

    if termErr := terminateProcessWin32(pid); termErr == nil {
        return nil
    }
    _, stillAlive, lookupErr = LookupProcessName(pid)
    if lookupErr == nil && !stillAlive {
        return nil
    }

    detail := strings.TrimSpace(string(output))
    return fmt.Errorf("taskkill gagal untuk PID %d (%s): %w", pid, detail, err)
}

func terminateProcessWin32(pid int) error {
    handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
    if err != nil {
        return err
    }
    defer func() {
        _ = windows.CloseHandle(handle)
    }()

    return windows.TerminateProcess(handle, 1)
}

func newHiddenCommand(ctx context.Context, binary string, args ...string) *exec.Cmd {
    cmd := exec.CommandContext(ctx, binary, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    return cmd
}

func startManagedProcess(spec ProcessSpec, resolvedBinary string) (*managedProcess, error) {
    logFile, err := openLogFile(spec.LogPath)
    if err != nil {
        return nil, err
    }

    var env []string
    if len(spec.Env) > 0 {
        env = append(os.Environ(), spec.Env...)
    }

    if !spec.DisableJobObject {
        jobProc, startErr := StartCommandInJob(context.Background(), JobProcessSpec{
            Binary:  resolvedBinary,
            Args:    spec.Args,
            WorkDir: spec.WorkDir,
            Env:     env,
            Stdout:  logFile,
            Stderr:  logFile,
        })
        if startErr != nil {
            closeQuietly(logFile)
            return nil, fmt.Errorf("gagal menjalankan proses %q: %w", spec.ID, startErr)
        }
        return &managedProcess{
            spec:      spec,
            jobProc:   jobProc,
            logFile:   logFile,
            pid:       jobProc.PID(),
            running:   true,
            startedAt: time.Now().UTC(),
            done:      make(chan struct{}),
        }, nil
    }

    cmd := newHiddenCommand(context.Background(), resolvedBinary, spec.Args...)
    if spec.WorkDir != "" {
        cmd.Dir = spec.WorkDir
    }
    if len(env) > 0 {
        cmd.Env = env
    }
    if logFile != nil {
        cmd.Stdout = logFile
        cmd.Stderr = logFile
    }

    if err := cmd.Start(); err != nil {
        closeQuietly(logFile)
        return nil, fmt.Errorf("gagal menjalankan proses %q: %w", spec.ID, err)
    }

    return &managedProcess{
        spec:      spec,
        cmd:       cmd,
        logFile:   logFile,
        pid:       cmd.Process.Pid,
        running:   true,
        startedAt: time.Now().UTC(),
        done:      make(chan struct{}),
    }, nil
}

func terminateManagedProcessRollback(proc *managedProcess) {
    if proc == nil {
        return
    }
    if proc.jobProc != nil {
        _ = proc.jobProc.Close()
        timer := time.NewTimer(3 * time.Second)
        select {
        case <-proc.jobProc.Done():
        case <-timer.C:
        }
        timer.Stop()
    } else {
        _ = KillProcessTree(proc.pid)
        waitCmdWithTimeout(proc.cmd, 3*time.Second)
    }
    closeQuietly(proc.logFile)
}

func (m *ProcessManager) waitProcess(proc *managedProcess) {
    var exitErr error
    if proc.jobProc != nil {
        exitErr = proc.jobProc.Wait()
    } else if proc.cmd != nil {
        exitErr = proc.cmd.Wait()
    }
    closeQuietly(proc.logFile)
    _ = m.pidStore.DeleteIfPID(proc.spec.ID, proc.pid)

    m.mu.Lock()
    proc.running = false
    proc.exitErr = exitErr
    close(proc.done)
    m.mu.Unlock()
}

func (m *ProcessManager) isManagedRunning(id string) bool {
    m.mu.RLock()
    defer m.mu.RUnlock()

    proc, exists := m.processes[id]
    return exists && proc.running
}

func (m *ProcessManager) stopTrackedOrphan(id string) error {
    rec, exists := m.pidStore.Get(id)
    if !exists {
        return nil
    }

    actualName, alive, err := LookupProcessName(rec.PID)
    if err != nil {
        return err
    }

    if alive && strings.EqualFold(actualName, rec.ExecutableName) {
        if err := KillProcessTree(rec.PID); err != nil {
            return err
        }
    }

    return m.pidStore.DeleteIfPID(rec.ID, rec.PID)
}

func buildProcessInfo(proc *managedProcess) ProcessInfo {
    info := ProcessInfo{
        ID:        proc.spec.ID,
        PID:       proc.pid,
        Running:   proc.running,
        StartedAt: proc.startedAt,
    }
    if proc.exitErr != nil && !proc.running {
        info.LastError = proc.exitErr.Error()
    }
    return info
}

func resolveBinaryPath(binaryPath string) (string, error) {
    if filepath.IsAbs(binaryPath) || strings.ContainsAny(binaryPath, `\/`) {
        info, err := os.Stat(binaryPath)
        if err != nil {
            return "", fmt.Errorf("binary tidak ditemukan di %s: %w", binaryPath, err)
        }
        if info.IsDir() {
            return "", fmt.Errorf("path binary %s mengarah ke direktori, bukan file", binaryPath)
        }
        return binaryPath, nil
    }

    resolved, err := exec.LookPath(binaryPath)
    if err != nil {
        return "", fmt.Errorf("binary %q tidak ditemukan di PATH: %w", binaryPath, err)
    }
    return resolved, nil
}

func openLogFile(logPath string) (*os.File, error) {
    if strings.TrimSpace(logPath) == "" {
        return nil, nil
    }

    if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
        return nil, fmt.Errorf("gagal membuat folder log %s: %w", logPath, err)
    }

    file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
    if err != nil {
        return nil, fmt.Errorf("gagal membuka file log %s: %w", logPath, err)
    }
    return file, nil
}

func closeQuietly(file *os.File) {
    if file != nil {
        _ = file.Close()
    }
}

func waitCmdWithTimeout(cmd *exec.Cmd, timeout time.Duration) {
    if cmd == nil || cmd.Process == nil {
        return
    }
    if timeout <= 0 {
        timeout = defaultStopTimeout
    }
    done := make(chan struct{})
    go func() {
        _ = cmd.Wait()
        close(done)
    }()
    timer := time.NewTimer(timeout)
    defer timer.Stop()
    select {
    case <-done:
        return
    case <-timer.C:
    }

    pid := cmd.Process.Pid
    if pid >= minKillablePID {
        _ = killProcessTreeWithTimeout(pid, 2*time.Second)
    }
    _ = cmd.Process.Kill()

    reapTimer := time.NewTimer(2 * time.Second)
    defer reapTimer.Stop()
    select {
    case <-done:
    case <-reapTimer.C:
    }
}