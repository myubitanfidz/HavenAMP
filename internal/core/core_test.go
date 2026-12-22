//go:build windows

package core

import (
    "context"
    "net"
    "os"
    "path/filepath"
    "reflect"
    "runtime"
    "sync"
    "testing"
    "time"
    "unsafe"

    "golang.org/x/sys/windows"
)

func TestPIDStorePersistenceAndConditionalDelete(t *testing.T) {
    storePath := filepath.Join(t.TempDir(), "pids.json")

    store, err := NewPIDStore(storePath)
    if err != nil {
        t.Fatalf("gagal membuat PIDStore: %v", err)
    }

    want := PIDRecord{
        ID:             "nginx",
        PID:            4321,
        ExecutableName: "nginx.exe",
        StartedAt:      time.Now().UTC().Truncate(time.Second),
    }
    if err := store.Set(want); err != nil {
        t.Fatalf("gagal menyimpan PIDRecord: %v", err)
    }

    reloaded, err := NewPIDStore(storePath)
    if err != nil {
        t.Fatalf("gagal memuat ulang PIDStore: %v", err)
    }

    got, exists := reloaded.Get("nginx")
    if !exists || got.PID != want.PID || got.ExecutableName != want.ExecutableName {
        t.Fatalf("data muat ulang tidak cocok: dapat %+v, harap %+v", got, want)
    }

    // Menghapus dengan PID berbeda tidak boleh menghapus catatan aktif.
    if err := reloaded.DeleteIfPID("nginx", 9999); err != nil {
        t.Fatalf("DeleteIfPID gagal: %v", err)
    }
    if _, stillThere := reloaded.Get("nginx"); !stillThere {
        t.Fatalf("catatan seharusnya tetap ada saat PID tidak cocok")
    }

    if err := reloaded.DeleteIfPID("nginx", want.PID); err != nil {
        t.Fatalf("DeleteIfPID gagal untuk PID yang cocok: %v", err)
    }
    if _, stillThere := reloaded.Get("nginx"); stillThere {
        t.Fatalf("catatan seharusnya terhapus saat PID cocok")
    }
}

func TestInspectPortDetectsActiveListener(t *testing.T) {
    listener, err := net.Listen("tcp4", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal membuka TCP listener uji: %v", err)
    }

    port := listener.Addr().(*net.TCPAddr).Port

    status, err := InspectPort(port)
    if err != nil {
        _ = listener.Close()
        t.Fatalf("InspectPort mengembalikan error: %v", err)
    }

    if !status.InUse {
        _ = listener.Close()
        t.Fatalf("port %d seharusnya terdeteksi sedang dipakai", port)
    }
    if status.PID != os.Getpid() {
        _ = listener.Close()
        t.Fatalf("PID pemilik port tidak cocok: dapat %d, harap %d", status.PID, os.Getpid())
    }
    if status.ProcessName == "" {
        _ = listener.Close()
        t.Fatalf("ProcessName seharusnya terisi untuk PID %d", status.PID)
    }

    _ = listener.Close()

    afterClose, err := InspectPort(port)
    if err != nil {
        t.Fatalf("InspectPort setelah close gagal: %v", err)
    }
    if afterClose.InUse {
        t.Fatalf("port %d seharusnya sudah bebas setelah listener ditutup", port)
    }
}

func TestInspectPortsBatchDetectsMultipleListeners(t *testing.T) {
    l1, err := net.Listen("tcp4", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal membuka listener 1: %v", err)
    }
    defer func() { _ = l1.Close() }()

    l2, err := net.Listen("tcp4", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal membuka listener 2: %v", err)
    }
    defer func() { _ = l2.Close() }()

    // Cari satu port bebas dengan bind lalu close segera.
    lFree, err := net.Listen("tcp4", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal membuka listener sementara: %v", err)
    }
    freePort := lFree.Addr().(*net.TCPAddr).Port
    _ = lFree.Close()

    p1 := l1.Addr().(*net.TCPAddr).Port
    p2 := l2.Addr().(*net.TCPAddr).Port

    statuses, err := InspectPorts([]int{p1, freePort, p2})
    if err != nil {
        t.Fatalf("InspectPorts gagal: %v", err)
    }
    if len(statuses) != 3 {
        t.Fatalf("jumlah status port tidak cocok: dapat %d, harap 3", len(statuses))
    }

    for _, idx := range []int{0, 2} {
        if !statuses[idx].InUse || statuses[idx].PID != os.Getpid() || statuses[idx].ProcessName == "" {
            t.Fatalf("port aktif indeks %d tidak sesuai: %+v", idx, statuses[idx])
        }
    }
    if statuses[1].InUse {
        t.Fatalf("port bebas seharusnya InUse=false: %+v", statuses[1])
    }
}

func TestProcessManagerStartStopAndOrphanCleanup(t *testing.T) {
    tmpDir := t.TempDir()
    pidFile := filepath.Join(tmpDir, "pids.json")
    logFile := filepath.Join(tmpDir, "logs", "ping.log")

    pm, err := NewProcessManager(pidFile)
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    info, err := pm.Start(ProcessSpec{
        ID:         "test-ping",
        BinaryPath: "ping.exe",
        Args:       []string{"-n", "20", "127.0.0.1"},
        LogPath:    logFile,
    })
    if err != nil {
        t.Fatalf("gagal menjalankan proses uji: %v", err)
    }
    if !info.Running || info.PID <= 0 {
        t.Fatalf("status awal proses tidak valid: %+v", info)
    }

    if err := pm.Stop("test-ping", 5*time.Second); err != nil {
        t.Fatalf("gagal menghentikan proses uji: %v", err)
    }

    if pm.Status("test-ping").Running {
        t.Fatalf("status proses seharusnya sudah berhenti")
    }

    // Simulasi proses yatim (orphan) dari sesi sebelumnya.
    orphanCmd := newHiddenCommand(context.Background(), "ping.exe", "-n", "20", "127.0.0.1")
    if err := orphanCmd.Start(); err != nil {
        t.Fatalf("gagal membuat proses orphan simulasi: %v", err)
    }
    t.Cleanup(func() {
        _ = KillProcessTree(orphanCmd.Process.Pid)
        _ = orphanCmd.Wait()
    })

    store, err := NewPIDStore(pidFile)
    if err != nil {
        t.Fatalf("gagal membuka PIDStore untuk simulasi orphan: %v", err)
    }
    if err := store.Set(PIDRecord{
        ID:             "orphan-ping",
        PID:            orphanCmd.Process.Pid,
        ExecutableName: "ping.exe",
        StartedAt:      time.Now().UTC(),
    }); err != nil {
        t.Fatalf("gagal mencatat orphan simulasi: %v", err)
    }

    freshPM, err := NewProcessManager(pidFile)
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager baru: %v", err)
    }

    cleaned, err := freshPM.CleanupOrphans()
    if err != nil {
        t.Fatalf("CleanupOrphans gagal: %v", err)
    }
    if len(cleaned) != 1 || cleaned[0] != "orphan-ping" {
        t.Fatalf("hasil CleanupOrphans tidak sesuai: dapat %v, harap [orphan-ping]", cleaned)
    }
}

func TestProcessManagerStartBatchAndPIDStore(t *testing.T) {
    tmpDir := t.TempDir()
    pidFile := filepath.Join(tmpDir, "pids.json")
    logFile := filepath.Join(tmpDir, "logs", "batch.log")

    pm, err := NewProcessManager(pidFile)
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }

    specs := []ProcessSpec{
        {ID: "batch-1", BinaryPath: "ping.exe", Args: []string{"-n", "20", "127.0.0.1"}, LogPath: logFile},
        {ID: "batch-2", BinaryPath: "ping.exe", Args: []string{"-n", "20", "127.0.0.1"}, LogPath: logFile},
        {ID: "batch-3", BinaryPath: "ping.exe", Args: []string{"-n", "20", "127.0.0.1"}, LogPath: logFile},
    }
    t.Cleanup(func() {
        _ = pm.StopAll(5 * time.Second)
    })

    infos, err := pm.StartBatch(specs)
    if err != nil {
        t.Fatalf("StartBatch gagal: %v", err)
    }
    if len(infos) != 3 {
        t.Fatalf("jumlah info batch seharusnya 3, dapat %d", len(infos))
    }

    reloaded, err := NewPIDStore(pidFile)
    if err != nil {
        t.Fatalf("gagal memuat ulang PIDStore: %v", err)
    }
    for i, sp := range specs {
        if !infos[i].Running || infos[i].PID <= 0 || !pm.Status(sp.ID).Running {
            t.Fatalf("proses %s belum aktif: %+v", sp.ID, infos[i])
        }
        rec, ok := reloaded.Get(sp.ID)
        if !ok || rec.PID != infos[i].PID {
            t.Fatalf("PIDStore tidak mencatat %s dengan PID %d: %+v (ok=%v)", sp.ID, infos[i].PID, rec, ok)
        }
    }

    if err := pm.StopAll(5 * time.Second); err != nil {
        t.Fatalf("StopAll gagal: %v", err)
    }
    for _, sp := range specs {
        if pm.Status(sp.ID).Running {
            t.Fatalf("proses %s seharusnya sudah berhenti", sp.ID)
        }
    }
}

func TestInspectPortDetectsIPv6Listener(t *testing.T) {
    listener, err := net.Listen("tcp6", "[::1]:0")
    if err != nil {
        t.Skipf("IPv6 loopback tidak tersedia di host ini: %v", err)
    }
    defer func() { _ = listener.Close() }()

    port := listener.Addr().(*net.TCPAddr).Port
    status, err := InspectPort(port)
    if err != nil {
        t.Fatalf("InspectPort IPv6 gagal: %v", err)
    }
    if !status.InUse || status.PID != os.Getpid() {
        t.Fatalf("listener IPv6 port %d tidak terdeteksi benar: %+v", port, status)
    }
}

func TestProcessManagerConcurrentStartSameID(t *testing.T) {
    tmpDir := t.TempDir()
    pm, err := NewProcessManager(filepath.Join(tmpDir, "pids.json"))
    if err != nil {
        t.Fatalf("gagal membuat ProcessManager: %v", err)
    }
    t.Cleanup(func() {
        _ = pm.StopAll(5 * time.Second)
    })

    spec := ProcessSpec{
        ID:         "race-proc",
        BinaryPath: "ping.exe",
        Args:       []string{"-n", "20", "127.0.0.1"},
    }

    const callers = 4
    var wg sync.WaitGroup
    errs := make([]error, callers)
    gate := make(chan struct{})
    wg.Add(callers)
    for i := 0; i < callers; i++ {
        go func(idx int) {
            defer wg.Done()
            <-gate
            _, errs[idx] = pm.Start(spec)
        }(i)
    }
    close(gate)
    wg.Wait()

    succeeded := 0
    for _, e := range errs {
        if e == nil {
            succeeded++
        }
    }
    if succeeded != 1 {
        t.Fatalf("seharusnya tepat 1 panggilan Start paralel berhasil, dapat %d (errs=%v)", succeeded, errs)
    }
}

func TestGetProcessWorkingSetMBAndNoHandleLeak(t *testing.T) {
    if got := GetProcessWorkingSetMB(0); got != 0 {
        t.Fatalf("PID 0 seharusnya mengembalikan 0, dapat %v", got)
    }
    if got := GetProcessWorkingSetMB(-1); got != 0 {
        t.Fatalf("PID negatif seharusnya mengembalikan 0, dapat %v", got)
    }
    if got := GetProcessWorkingSetMB(99999999); got != 0 {
        t.Fatalf("PID mati/tidak ada seharusnya mengembalikan 0, dapat %v", got)
    }

    selfPID := os.Getpid()
    mb := GetProcessWorkingSetMB(selfPID)
    if mb <= 0 {
        t.Fatalf("GetProcessWorkingSetMB(os.Getpid()) seharusnya > 0, dapat %v", mb)
    }

    procGetHandleCount := kernel32MemDLL.NewProc("GetProcessHandleCount")
    curProc := windows.CurrentProcess()

    var before uint32
    if r, _, _ := procGetHandleCount.Call(uintptr(curProc), uintptr(unsafe.Pointer(&before))); r == 0 {
        t.Fatalf("GetProcessHandleCount gagal membaca baseline")
    }

    for i := 0; i < 200; i++ {
        if v := GetProcessWorkingSetMB(selfPID); v <= 0 {
            t.Fatalf("iterasi %d mengembalikan <= 0: %v", i, v)
        }
    }

    var after uint32
    if r, _, _ := procGetHandleCount.Call(uintptr(curProc), uintptr(unsafe.Pointer(&after))); r == 0 {
        t.Fatalf("GetProcessHandleCount gagal membaca after")
    }
    if after > before+5 {
        t.Fatalf("terdeteksi indikasi kebocoran handle Win32: before=%d after=%d", before, after)
    }
}

func TestFreePortBlocksSelfAndProtectedPIDs(t *testing.T) {
    killed := 0
    killFn := func(pid int) error {
        killed++
        return nil
    }

    if err := validateAndFreePortStatus(PortStatus{Port: 80, InUse: true, PID: 1234, ProcessName: "HavenAMP.exe"}, 1234, nil, killFn); err == nil {
        t.Fatalf("validateAndFreePortStatus seharusnya memblokir PID HavenAMP sendiri")
    }
    if err := validateAndFreePortStatus(PortStatus{Port: 3306, InUse: true, PID: 5678, ProcessName: "mysqld.exe"}, 1234, map[int]bool{5678: true}, killFn); err == nil {
        t.Fatalf("validateAndFreePortStatus seharusnya memblokir PID layanan aktif HavenAMP")
    }
    if killed != 0 {
        t.Fatalf("killFn tidak boleh dipanggil untuk PID terlindungi, terhitung %d", killed)
    }
    if err := validateAndFreePortStatus(PortStatus{Port: 8080, InUse: true, PID: 9999, ProcessName: "conflict.exe"}, 1234, map[int]bool{5678: true}, killFn); err != nil || killed != 1 {
        t.Fatalf("PID konflik eksternal seharusnya diizinkan: err=%v killed=%d", err, killed)
    }

    ln, err := net.Listen("tcp", "127.0.0.1:0")
    if err != nil {
        t.Fatalf("gagal membuka listener uji: %v", err)
    }
    defer func() { _ = ln.Close() }()

    port := ln.Addr().(*net.TCPAddr).Port
    if err := FreePort(port); err == nil {
        t.Fatalf("FreePort seharusnya menolak menghentikan proses pemilik port milik os.Getpid()")
    }
}

func TestProtectedSystemProcessGuardBlocksCriticalProcesses(t *testing.T) {
    killed := 0
    killFn := func(pid int) error {
        killed++
        return nil
    }

    cases := []struct {
        name    string
        status  PortStatus
        exePath string
    }{
        {"PID 0 reservation", PortStatus{Port: 80, InUse: true, PID: 0, ProcessName: "Reservasi sistem atau Hyper-V/WSL"}, ""},
        {"PID 4 System", PortStatus{Port: 80, InUse: true, PID: 4, ProcessName: "System"}, ""},
        {"svchost by name", PortStatus{Port: 443, InUse: true, PID: 1480, ProcessName: "svchost.exe"}, ""},
        {"lsass by name", PortStatus{Port: 445, InUse: true, PID: 720, ProcessName: "LSASS.EXE"}, ""},
        {"System32 executable path", PortStatus{Port: 5000, InUse: true, PID: 3333, ProcessName: "customsvc.exe"}, `C:\Windows\System32\customsvc.exe`},
    }

    for _, tc := range cases {
        t.Run(tc.name, func(t *testing.T) {
            err := validateAndFreePortStatusWithLookup(
                tc.status,
                9999,
                nil,
                func(int) (string, error) { return tc.exePath, nil },
                killFn,
            )
            if err == nil {
                t.Fatalf("seharusnya memblokir terminasi proses sistem %s", tc.name)
            }
        })
    }

    if killed != 0 {
        t.Fatalf("killFn tidak boleh pernah dipanggil untuk proses sistem kritis, terhitung %d", killed)
    }
}

func TestSelectDescendantPIDsByNameFiltersOnlyUIProcessTree(t *testing.T) {
    entries := []ProcessSnapshotEntry{
        {PID: 100, ParentPID: 1, ExeName: "HavenAMP.exe"},
        {PID: 200, ParentPID: 100, ExeName: "msedgewebview2.exe"},
        {PID: 201, ParentPID: 200, ExeName: "MSEDGEWEBVIEW2.EXE"},
        {PID: 202, ParentPID: 201, ExeName: "msedgewebview2.exe"},
        {PID: 300, ParentPID: 100, ExeName: "mysqld.exe"},
        {PID: 400, ParentPID: 100, ExeName: "nginx.exe"},
        {PID: 401, ParentPID: 400, ExeName: "nginx.exe"},
        {PID: 500, ParentPID: 100, ExeName: "php-cgi.exe"},
        {PID: 600, ParentPID: 100, ExeName: "cloudflared.exe"},
        {PID: 700, ParentPID: 100, ExeName: "ngrok.exe"},
        {PID: 900, ParentPID: 1, ExeName: "other.exe"},
        {PID: 901, ParentPID: 900, ExeName: "msedgewebview2.exe"},
    }

    got := SelectDescendantPIDsByName(entries, 100, []string{"msedgewebview2.exe"})
    want := []int{100, 200, 201, 202}
    if !reflect.DeepEqual(got, want) {
        t.Fatalf("SelectDescendantPIDsByName = %v, harap %v", got, want)
    }

    if empty := SelectDescendantPIDsByName(entries, 0, []string{"msedgewebview2.exe"}); len(empty) != 0 {
        t.Fatalf("rootPID 0 seharusnya menghasilkan slice kosong, dapat %v", empty)
    }

    cyclic := []ProcessSnapshotEntry{
        {PID: 10, ParentPID: 11, ExeName: "msedgewebview2.exe"},
        {PID: 11, ParentPID: 10, ExeName: "msedgewebview2.exe"},
    }
    gotCyclic := SelectDescendantPIDsByName(cyclic, 10, []string{"msedgewebview2.exe"})
    if !reflect.DeepEqual(gotCyclic, []int{10, 11}) {
        t.Fatalf("siklus pohon proses tidak ditangani dengan aman: %v", gotCyclic)
    }
}

func TestTrimUIProcessTreeWorkingSetNoHandleLeak(t *testing.T) {
    if got := TrimUIProcessTreeWorkingSet(0); got != 0 {
        t.Fatalf("TrimUIProcessTreeWorkingSet(0) = %d, harap 0", got)
    }
    if got := TrimUIProcessTreeWorkingSet(-1); got != 0 {
        t.Fatalf("TrimUIProcessTreeWorkingSet(-1) = %d, harap 0", got)
    }

    selfPID := os.Getpid()
    for i := 0; i < 10; i++ {
        if got := TrimUIProcessTreeWorkingSet(selfPID); got < 1 {
            t.Fatalf("warmup %d TrimUIProcessTreeWorkingSet(os.Getpid()) = %d, harap >= 1", i, got)
        }
    }
    runtime.GC()
    time.Sleep(25 * time.Millisecond)

    procGetHandleCount := kernel32MemDLL.NewProc("GetProcessHandleCount")
    curProc := windows.CurrentProcess()

    var before uint32
    if r, _, _ := procGetHandleCount.Call(uintptr(curProc), uintptr(unsafe.Pointer(&before))); r == 0 {
        t.Fatalf("GetProcessHandleCount gagal membaca baseline")
    }

    for i := 0; i < 30; i++ {
        if got := TrimUIProcessTreeWorkingSet(selfPID); got < 1 {
            t.Fatalf("iterasi %d TrimUIProcessTreeWorkingSet(selfPID) = %d, harap >= 1", i, got)
        }
    }

    var after uint32
    if r, _, _ := procGetHandleCount.Call(uintptr(curProc), uintptr(unsafe.Pointer(&after))); r == 0 {
        t.Fatalf("GetProcessHandleCount gagal membaca after")
    }
    if after > before+5 {
        t.Fatalf("terdeteksi kebocoran handle Win32 saat trim: before=%d after=%d", before, after)
    }
}

func TestMailpitPortSuggestionAndManagedOrphanBinary(t *testing.T) {
    mockInspectWithBusy := func(busy map[int]bool) func([]int) ([]PortStatus, error) {
        return func(ports []int) ([]PortStatus, error) {
            out := make([]PortStatus, 0, len(ports))
            for _, p := range ports {
                out = append(out, PortStatus{Port: p, InUse: busy[p]})
            }
            return out, nil
        }
    }

    if got := SuggestSafePortForService("mailpit-smtp", 0, nil, mockInspectWithBusy(nil)); got != 1025 {
        t.Fatalf("mailpit-smtp default candidate = %d, harap 1025", got)
    }
    if got := SuggestSafePortForService("mailpit-smtp", 1025, map[int]bool{1027: true}, mockInspectWithBusy(map[int]bool{1026: true})); got != 1028 {
        t.Fatalf("mailpit-smtp skip busy/reserved = %d, harap 1028", got)
    }
    if got := SuggestSafePortForService("mailpit-smtp", 1025, nil, mockInspectWithBusy(map[int]bool{1026: true, 1027: true, 1028: true, 1029: true})); got != 1030 {
        t.Fatalf("mailpit-smtp fallbackStart = %d, harap 1030 (bukan 8090)", got)
    }

    if got := SuggestSafePortForService("mailpit-http", 0, nil, mockInspectWithBusy(nil)); got != 8025 {
        t.Fatalf("mailpit-http default candidate = %d, harap 8025", got)
    }
    if got := SuggestSafePortForService("mailpit-http", 8025, map[int]bool{8027: true}, mockInspectWithBusy(map[int]bool{8026: true})); got != 8028 {
        t.Fatalf("mailpit-http skip busy/reserved = %d, harap 8028", got)
    }
    if got := SuggestSafePortForService("mailpit-http", 8025, nil, mockInspectWithBusy(map[int]bool{8026: true, 8027: true, 8028: true, 8029: true})); got != 8030 {
        t.Fatalf("mailpit-http fallbackStart = %d, harap 8030 (bukan 8090)", got)
    }

    binDirs := []string{`C:\HavenAMP\runtime\bin`}
    if !IsOwnRuntimeBinaryPath(`C:\HavenAMP\runtime\bin\mailpit\mailpit.exe`, binDirs) {
        t.Fatalf("mailpit.exe di runtime\\bin\\mailpit seharusnya diakui sebagai binary terkelola")
    }
}

func TestKillOnCloseJobTerminatesAssignedProcess(t *testing.T) {
    job, err := NewKillOnCloseJob()
    if err != nil {
        t.Fatalf("NewKillOnCloseJob: %v", err)
    }
    defer func() { _ = job.Close() }()

    cmd := newHiddenCommand(context.Background(), "cmd.exe", "/c", "ping", "-n", "30", "127.0.0.1")
    if err := cmd.Start(); err != nil {
        t.Fatalf("start child process: %v", err)
    }
    t.Cleanup(func() {
        if cmd.Process != nil {
            _ = cmd.Process.Kill()
        }
    })

    if err := job.AssignPID(cmd.Process.Pid); err != nil {
        t.Fatalf("AssignPID(%d): %v", cmd.Process.Pid, err)
    }

    waitCh := make(chan error, 1)
    go func() {
        waitCh <- cmd.Wait()
    }()

    if err := job.Close(); err != nil {
        t.Fatalf("job.Close: %v", err)
    }
    if err := job.Close(); err != nil {
        t.Fatalf("second job.Close should be no-op: %v", err)
    }

    timer := time.NewTimer(4 * time.Second)
    defer timer.Stop()
    select {
    case <-waitCh:
    case <-timer.C:
        t.Fatalf("assigned process PID %d did not exit after job.Close", cmd.Process.Pid)
    }
}

func TestWaitCmdWithTimeoutNoGoroutineLeak(t *testing.T) {
    // Stabilize baseline goroutines before measurement.
    runtime.GC()
    time.Sleep(30 * time.Millisecond)
    before := runtime.NumGoroutine()

    cmd := newHiddenCommand(context.Background(), "ping.exe", "-n", "30", "127.0.0.1")
    if err := cmd.Start(); err != nil {
        t.Fatalf("start ping.exe: %v", err)
    }
    pid := cmd.Process.Pid
    t.Cleanup(func() {
        _ = KillProcessTree(pid)
    })

    start := time.Now()
    waitCmdWithTimeout(cmd, 80*time.Millisecond)
    elapsed := time.Since(start)
    if elapsed > 4*time.Second {
        t.Fatalf("waitCmdWithTimeout blocked too long: %s", elapsed)
    }

    if _, alive, err := LookupProcessName(pid); err == nil && alive {
        t.Fatalf("timed-out process PID %d should have been terminated", pid)
    }

    // Wait briefly for the internal cmd.Wait goroutine to exit cleanly.
    deadline := time.Now().Add(2 * time.Second)
    var after int
    for time.Now().Before(deadline) {
        runtime.GC()
        after = runtime.NumGoroutine()
        if after <= before+2 {
            break
        }
        time.Sleep(25 * time.Millisecond)
    }
    if after > before+2 {
        t.Fatalf("goroutine leak in waitCmdWithTimeout: before=%d after=%d", before, after)
    }
}