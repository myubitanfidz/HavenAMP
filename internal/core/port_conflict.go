//go:build windows

package core

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "time"
    "unsafe"

    "golang.org/x/sys/windows"
)

const orphanReleaseWaitTimeout = 2 * time.Second

var (
    defaultHTTPCandidates        = []int{8080, 8081, 8000, 8888, 8088}
    defaultHTTPSCandidates       = []int{8443, 8444, 9443, 8445}
    defaultMySQLCandidates       = []int{3307, 3308, 3309, 3310}
    defaultPHPCandidates         = []int{9000, 9001, 9002, 9003, 9004, 9005, 9006, 9007, 9008, 9009}
    defaultMailpitSMTPCandidates = []int{1025, 1026, 1027, 1028, 1029}
    defaultMailpitHTTPCandidates = []int{8025, 8026, 8027, 8028, 8029}

    managedOrphanExecutables = map[string]bool{
        "nginx.exe":   true,
        "mysqld.exe":  true,
        "php-cgi.exe": true,
        "mailpit.exe": true,
    }
)

// PortConflictInfo merangkum detail bentrok port beserta saran port pengganti.
type PortConflictInfo struct {
    ServiceID      string `json:"serviceId"`
    ServiceName    string `json:"serviceName"`
    Port           int    `json:"port"`
    PID            int    `json:"pid"`
    ProcessName    string `json:"processName"`
    ExecutablePath string `json:"executablePath,omitempty"`
    CanTerminate   bool   `json:"canTerminate"`
    BlockedReason  string `json:"blockedReason,omitempty"`
    SuggestedPort  int    `json:"suggestedPort,omitempty"`
    Message        string `json:"message"`
}

// EvaluatePortConflictPolicy menentukan apakah proses eksternal pemilik port boleh dihentikan dari UI.
func EvaluatePortConflictPolicy(pid int, processName string, exePath string, selfPID int) (bool, string) {
    if pid < minKillablePID {
        return false, "Proses sistem Windows atau reservasi port"
    }
    if selfPID > 0 && pid == selfPID {
        return false, "Proses HavenAMP sendiri"
    }
    if IsProtectedSystemProcess(pid, processName, exePath) {
        return false, "Proses sistem terlindungi"
    }
    return true, ""
}

// PortConflictError adalah error terstruktur ketika layanan gagal start karena port terpakai.
type PortConflictError struct {
    Info PortConflictInfo
}

func (e *PortConflictError) Error() string {
    return e.Info.Message
}

// FormatPortConflictMessage menyusun pesan bentrok port yang konsisten dan memuat
// identitas pemilik port serta saran resolusi aman.
func FormatPortConflictMessage(serviceName string, port, pid int, processName string, suggestedPort int) string {
    proc := strings.TrimSpace(processName)
    if proc == "" {
        proc = "proses lain"
    }
    base := fmt.Sprintf("Port %s %d sedang dipakai oleh %s (PID %d)", serviceName, port, proc, pid)
    if IsProtectedSystemProcess(pid, proc, "") {
        if suggestedPort > 0 {
            return fmt.Sprintf("%s (proses sistem terlindungi; ubah ke port alternatif %d)", base, suggestedPort)
        }
        return fmt.Sprintf("%s (proses sistem terlindungi; ubah port layanan di Pengaturan)", base)
    }
    if suggestedPort > 0 {
        return fmt.Sprintf("%s; hentikan aplikasi tersebut atau pindah ke port %d", base, suggestedPort)
    }
    return base
}

// SuggestSafePortForService memilih port alternatif bebas untuk layanan tertentu
// (nginx, nginx-https, mysql, php, mailpit-smtp, mailpit-http) dengan menghindari port pada reserved.
func SuggestSafePortForService(serviceID string, currentPort int, reserved map[int]bool, inspect func([]int) ([]PortStatus, error)) int {
    var candidates []int
    fallbackStart := 8090
    switch serviceID {
    case "nginx":
        candidates = defaultHTTPCandidates
        fallbackStart = 8090
    case "nginx-https":
        candidates = defaultHTTPSCandidates
        fallbackStart = 8450
    case "mysql":
        candidates = defaultMySQLCandidates
        fallbackStart = 3311
    case "php":
        candidates = defaultPHPCandidates
        fallbackStart = 9010
    case "mailpit-smtp":
        candidates = defaultMailpitSMTPCandidates
        fallbackStart = 1030
    case "mailpit-http":
        candidates = defaultMailpitHTTPCandidates
        fallbackStart = 8030
    default:
        candidates = defaultHTTPCandidates
    }

    if inspect == nil {
        inspect = InspectPorts
    }
    res := make(map[int]bool, len(reserved)+1)
    for p, v := range reserved {
        if v {
            res[p] = true
        }
    }
    if currentPort >= minValidPort && currentPort <= maxValidPort {
        res[currentPort] = true
    }

    statusByPort := make(map[int]PortStatus, len(candidates))
    if statuses, err := inspect(candidates); err == nil {
        for _, st := range statuses {
            statusByPort[st.Port] = st
        }
    }
    suggested, err := FindNextAvailablePort(candidates, fallbackStart, res, makePortInUseChecker(statusByPort, nil, inspect))
    if err != nil {
        return 0
    }
    return suggested
}

// SafePortPlan berisi hasil resolusi port non-bentrok untuk HTTP, HTTPS, dan MySQL.
type SafePortPlan struct {
    HTTP      int                `json:"http"`
    HTTPS     int                `json:"https"`
    MySQL     int                `json:"mysql"`
    Conflicts []PortConflictInfo `json:"conflicts"`
    Changed   bool               `json:"changed"`
}

// FindNextAvailablePort mencari port bebas pertama dari daftar candidates lalu fallbackStart..65535
// dengan melewati port pada reserved dan yang terdeteksi sedang dipakai.
func FindNextAvailablePort(candidates []int, fallbackStart int, reserved map[int]bool, isPortInUse func(int) bool) (int, error) {
    for _, port := range candidates {
        if port < minValidPort || port > maxValidPort {
            continue
        }
        if reserved != nil && reserved[port] {
            continue
        }
        if isPortInUse != nil && isPortInUse(port) {
            continue
        }
        return port, nil
    }

    if fallbackStart < minValidPort {
        fallbackStart = minValidPort
    }
    for port := fallbackStart; port <= maxValidPort; port++ {
        if reserved != nil && reserved[port] {
            continue
        }
        if isPortInUse != nil && isPortInUse(port) {
            continue
        }
        return port, nil
    }

    return 0, errors.New("tidak ada port TCP bebas yang tersedia")
}

// LookupProcessExecutablePath mengembalikan path executable penuh untuk sebuah PID
// menggunakan API Win32 QueryFullProcessImageNameW tanpa memanggil shell/PowerShell.
func LookupProcessExecutablePath(pid int) (string, error) {
    if pid < minKillablePID {
        return "", nil
    }

    handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
    if err != nil {
        return "", err
    }
    defer func() {
        _ = windows.CloseHandle(handle)
    }()

    for bufLen := 1024; bufLen <= 32768; bufLen *= 2 {
        buf := make([]uint16, bufLen)
        size := uint32(len(buf))
        err = windows.QueryFullProcessImageName(handle, 0, &buf[0], &size)
        if err == nil {
            return normalizeWindowsPath(windows.UTF16ToString(buf[:size])), nil
        }
        if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
            return "", err
        }
    }

    return "", fmt.Errorf("path executable PID %d melebihi batas buffer", pid)
}

func normalizeWindowsPath(p string) string {
    trimmed := strings.TrimSpace(p)
    if trimmed == "" {
        return ""
    }
    if strings.HasPrefix(trimmed, `\\?\`) {
        rest := trimmed[len(`\\?\`):]
        if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
            trimmed = `\\` + rest[4:]
        } else {
            trimmed = rest
        }
    }
    return filepath.Clean(trimmed)
}

func isValidRuntimeBinDir(dir string) bool {
    cleaned := normalizeWindowsPath(dir)
    if cleaned == "" || !filepath.IsAbs(cleaned) {
        return false
    }
    return strings.HasSuffix(strings.ToLower(cleaned), `\runtime\bin`)
}

// DefaultRuntimeBinDirs mengembalikan daftar direktori runtime\bin yang tervalidasi
// dan terdeduplikasi untuk membedakan proses orphan milik HavenAMP/legacy lipl dari proses luar.
func DefaultRuntimeBinDirs(currentRuntimeBinDir string) []string {
    seen := make(map[string]struct{}, 4)
    dirs := make([]string, 0, 4)
    addDir := func(raw string) {
        cleaned := normalizeWindowsPath(raw)
        if !isValidRuntimeBinDir(cleaned) {
            return
        }
        key := strings.ToLower(cleaned)
        if _, exists := seen[key]; exists {
            return
        }
        seen[key] = struct{}{}
        dirs = append(dirs, cleaned)
    }

    addDir(currentRuntimeBinDir)
    cleanedCurrent := normalizeWindowsPath(currentRuntimeBinDir)
    const havenAMPSuffix = `\havenamp\runtime\bin`
    if isValidRuntimeBinDir(cleanedCurrent) && strings.HasSuffix(strings.ToLower(cleanedCurrent), havenAMPSuffix) {
        prefix := cleanedCurrent[:len(cleanedCurrent)-len(havenAMPSuffix)]
        addDir(prefix + `\lipl\runtime\bin`)
    }
    addDir(`C:\HavenAMP\runtime\bin`)
    addDir(`C:\lipl\runtime\bin`)

    return dirs
}

func filterValidRuntimeBinDirs(runtimeBinDirs []string) []string {
    valid := make([]string, 0, len(runtimeBinDirs))
    seen := make(map[string]struct{}, len(runtimeBinDirs))
    for _, dir := range runtimeBinDirs {
        cleaned := normalizeWindowsPath(dir)
        if !isValidRuntimeBinDir(cleaned) {
            continue
        }
        key := strings.ToLower(cleaned)
        if _, exists := seen[key]; exists {
            continue
        }
        seen[key] = struct{}{}
        valid = append(valid, cleaned)
    }
    return valid
}

func isPathWithinRuntimeBinDirs(cleanExe string, validDirs []string) bool {
    if cleanExe == "" || !filepath.IsAbs(cleanExe) {
        return false
    }
    if !managedOrphanExecutables[strings.ToLower(filepath.Base(cleanExe))] {
        return false
    }

    lowerExe := strings.ToLower(cleanExe)
    for _, cleanDir := range validDirs {
        prefix := strings.TrimRight(cleanDir, `\/`) + `\`
        if !strings.HasPrefix(lowerExe, strings.ToLower(prefix)) {
            continue
        }
        rel, err := filepath.Rel(cleanDir, cleanExe)
        if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
            continue
        }
        return true
    }
    return false
}

// IsOwnRuntimeBinaryPath memastikan executable berada di dalam salah satu runtimeBinDirs yang sah,
// termasuk setelah resolusi symlink/directory junction, dan termasuk dalam allowlist biner terkelola.
func IsOwnRuntimeBinaryPath(exePath string, runtimeBinDirs []string) bool {
    validDirs := filterValidRuntimeBinDirs(runtimeBinDirs)
    if len(validDirs) == 0 {
        return false
    }

    cleanExe := normalizeWindowsPath(exePath)
    if !isPathWithinRuntimeBinDirs(cleanExe, validDirs) {
        return false
    }

    if resolved, err := filepath.EvalSymlinks(cleanExe); err == nil {
        cleanResolved := normalizeWindowsPath(resolved)
        if !strings.EqualFold(cleanResolved, cleanExe) {
            if !isPathWithinRuntimeBinDirs(cleanResolved, validDirs) {
                return false
            }
        }
    }

    return true
}

// ExpandOwnPIDsWithChildren memperluas himpunan PID milik aplikasi dengan seluruh
// proses turunan aktif (misalnya worker Nginx) menggunakan snapshot proses Win32.
func ExpandOwnPIDsWithChildren(ownPIDs map[int]bool) map[int]bool {
    expanded := make(map[int]bool, len(ownPIDs))
    queue := make([]int, 0, len(ownPIDs))
    for pid, owned := range ownPIDs {
        if owned && pid > 0 {
            expanded[pid] = true
            queue = append(queue, pid)
        }
    }
    if len(queue) == 0 {
        return expanded
    }

    snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
    if err != nil {
        return expanded
    }
    defer func() {
        _ = windows.CloseHandle(snap)
    }()

    var entry windows.ProcessEntry32
    entry.Size = uint32(unsafe.Sizeof(entry))
    if err := windows.Process32First(snap, &entry); err != nil {
        return expanded
    }

    childrenByParent := make(map[int][]int, 128)
    for {
        pid := int(entry.ProcessID)
        ppid := int(entry.ParentProcessID)
        if pid > 0 && ppid > 0 && pid != ppid {
            childrenByParent[ppid] = append(childrenByParent[ppid], pid)
        }
        if err := windows.Process32Next(snap, &entry); err != nil {
            break
        }
    }

    for len(queue) > 0 {
        parent := queue[0]
        queue = queue[1:]
        for _, child := range childrenByParent[parent] {
            if !expanded[child] {
                expanded[child] = true
                queue = append(queue, child)
            }
        }
    }

    return expanded
}

// ReclaimOrphanPort menghentikan proses orphan milik runtime HavenAMP/legacy lipl secara aman
// apabila executable terverifikasi berada di dalam runtimeBinDirs.
func ReclaimOrphanPort(st PortStatus, runtimeBinDirs []string) (bool, error) {
    return reclaimOrphanPortWithHooks(st, runtimeBinDirs, LookupProcessExecutablePath, KillProcessTree)
}

func reclaimOrphanPortWithHooks(
    st PortStatus,
    runtimeBinDirs []string,
    lookupExe func(int) (string, error),
    killPID func(int) error,
) (bool, error) {
    if !st.InUse || st.PID == os.Getpid() || IsProtectedSystemProcess(st.PID, st.ProcessName, "") {
        return false, nil
    }
    if lookupExe == nil {
        lookupExe = LookupProcessExecutablePath
    }
    if killPID == nil {
        killPID = KillProcessTree
    }

    exePath, err := lookupExe(st.PID)
    if err != nil || IsProtectedSystemProcess(st.PID, st.ProcessName, exePath) || !IsOwnRuntimeBinaryPath(exePath, runtimeBinDirs) {
        return false, nil
    }

    if err := killPID(st.PID); err != nil {
        return false, err
    }
    return true, nil
}

func waitUntilPortReleased(port int, inspect func([]int) ([]PortStatus, error), timeout time.Duration) {
    deadline := time.Now().Add(timeout)
    for {
        statuses, err := inspect([]int{port})
        if err == nil && len(statuses) > 0 && !statuses[0].InUse {
            return
        }
        if time.Now().After(deadline) {
            return
        }
        time.Sleep(50 * time.Millisecond)
    }
}

// DetectPortConflicts memeriksa port layanan aktif serta memberi saran port pengganti bila bentrok
// dengan proses lain (PID pada ownPIDs diabaikan, dan proses orphan runtime direclaim otomatis).
func DetectPortConflicts(
    httpPort, httpsPort, mysqlPort int,
    checkHTTPS bool,
    phpWorkerPorts []int,
    ownPIDs map[int]bool,
    inspect func([]int) ([]PortStatus, error),
) ([]PortConflictInfo, error) {
    return DetectPortConflictsWithRuntime(httpPort, httpsPort, mysqlPort, checkHTTPS, phpWorkerPorts, ownPIDs, DefaultRuntimeBinDirs(""), inspect)
}

// DetectPortConflictsWithRuntime memeriksa konflik port layanan dengan daftar runtimeBinDirs
// tertentu untuk reklamasi aman proses orphan sebelum melaporkan konflik ke pengguna.
func DetectPortConflictsWithRuntime(
    httpPort, httpsPort, mysqlPort int,
    checkHTTPS bool,
    phpWorkerPorts []int,
    ownPIDs map[int]bool,
    runtimeBinDirs []string,
    inspect func([]int) ([]PortStatus, error),
) ([]PortConflictInfo, error) {
    return detectPortConflictsWithHooks(httpPort, httpsPort, mysqlPort, checkHTTPS, phpWorkerPorts, ownPIDs, runtimeBinDirs, inspect, nil, nil)
}

func detectPortConflictsWithHooks(
    httpPort, httpsPort, mysqlPort int,
    checkHTTPS bool,
    phpWorkerPorts []int,
    ownPIDs map[int]bool,
    runtimeBinDirs []string,
    inspect func([]int) ([]PortStatus, error),
    lookupExe func(int) (string, error),
    killPID func(int) error,
) ([]PortConflictInfo, error) {
    realOS := inspect == nil
    if realOS {
        inspect = InspectPorts
        if lookupExe == nil {
            lookupExe = LookupProcessExecutablePath
        }
        if len(ownPIDs) > 0 {
            ownPIDs = ExpandOwnPIDsWithChildren(ownPIDs)
        }
    }
    selfPID := os.Getpid()
    exeByPID := make(map[int]string)

    targetPorts := collectValidPorts(httpPort, condPort(checkHTTPS, httpsPort), mysqlPort, phpWorkerPorts)
    statusByPort := make(map[int]PortStatus, len(targetPorts)+20)
    if len(targetPorts) > 0 {
        statuses, err := inspect(targetPorts)
        if err != nil {
            return nil, err
        }
        for _, st := range statuses {
            statusByPort[st.Port] = st
        }
    }

    reserved := make(map[int]bool, len(targetPorts)+4)
    for _, p := range targetPorts {
        reserved[p] = true
    }

    candidatesLoaded := false
    ensureCandidatesLoaded := func() error {
        if candidatesLoaded {
            return nil
        }
        candidatesLoaded = true
        candidateSeed := make([]int, 0, len(defaultHTTPCandidates)+len(defaultHTTPSCandidates)+len(defaultMySQLCandidates)+len(defaultPHPCandidates))
        candidateSeed = append(candidateSeed, defaultHTTPCandidates...)
        if checkHTTPS {
            candidateSeed = append(candidateSeed, defaultHTTPSCandidates...)
        }
        candidateSeed = append(candidateSeed, defaultMySQLCandidates...)
        if len(phpWorkerPorts) > 0 {
            candidateSeed = append(candidateSeed, defaultPHPCandidates...)
        }
        if missing := filterMissingPorts(candidateSeed, statusByPort); len(missing) > 0 {
            candStatuses, err := inspect(missing)
            if err != nil {
                return err
            }
            for _, st := range candStatuses {
                statusByPort[st.Port] = st
            }
        }
        return nil
    }

    isPortInUse := makePortInUseChecker(statusByPort, ownPIDs, inspect)

    type portCheck struct {
        serviceID     string
        serviceName   string
        port          int
        candidates    []int
        fallbackStart int
    }

    checks := make([]portCheck, 0, 3+len(phpWorkerPorts))
    if httpPort > 0 {
        checks = append(checks, portCheck{"nginx", "Nginx", httpPort, defaultHTTPCandidates, 8090})
    }
    if checkHTTPS && httpsPort > 0 {
        checks = append(checks, portCheck{"nginx-https", "Nginx HTTPS", httpsPort, defaultHTTPSCandidates, 8450})
    }
    if mysqlPort > 0 {
        checks = append(checks, portCheck{"mysql", "MySQL", mysqlPort, defaultMySQLCandidates, 3311})
    }
    for _, phpPort := range phpWorkerPorts {
        if phpPort > 0 {
            checks = append(checks, portCheck{"php", "PHP-CGI", phpPort, defaultPHPCandidates, 9010})
        }
    }

    conflicts := make([]PortConflictInfo, 0)
    for _, item := range checks {
        st, ok := statusByPort[item.port]
        if !ok || !st.InUse || (ownPIDs != nil && ownPIDs[st.PID]) {
            continue
        }

        if reclaimed, recErr := reclaimOrphanPortWithHooks(st, runtimeBinDirs, lookupExe, killPID); recErr == nil && reclaimed {
            if realOS {
                waitUntilPortReleased(item.port, inspect, orphanReleaseWaitTimeout)
            }
            statusByPort[item.port] = PortStatus{Port: item.port, InUse: false}
            continue
        }

        if err := ensureCandidatesLoaded(); err != nil {
            return nil, err
        }

        suggested, err := FindNextAvailablePort(item.candidates, item.fallbackStart, reserved, isPortInUse)
        if err == nil {
            reserved[suggested] = true
        }

        procName := st.ProcessName
        if procName == "" {
            procName = "proses lain"
        }
        exePath := lookupCachedExePath(st.PID, lookupExe, exeByPID)
        canTerm, blockedReason := EvaluatePortConflictPolicy(st.PID, procName, exePath, selfPID)
        conflicts = append(conflicts, PortConflictInfo{
            ServiceID:      item.serviceID,
            ServiceName:    item.serviceName,
            Port:           item.port,
            PID:            st.PID,
            ProcessName:    procName,
            ExecutablePath: exePath,
            CanTerminate:   canTerm,
            BlockedReason:  blockedReason,
            SuggestedPort:  suggested,
            Message:        FormatPortConflictMessage(item.serviceName, item.port, st.PID, procName, suggested),
        })
    }

    return conflicts, nil
}

// ResolveSafePorts menghitung port aman non-bentrok untuk HTTP, HTTPS, dan MySQL
// tanpa menabrak port worker PHP maupun satu sama lain.
func ResolveSafePorts(
    httpPort, httpsPort, mysqlPort int,
    phpWorkerPorts []int,
    ownPIDs map[int]bool,
    inspect func([]int) ([]PortStatus, error),
) (SafePortPlan, error) {
    return ResolveSafePortsWithRuntime(httpPort, httpsPort, mysqlPort, phpWorkerPorts, ownPIDs, DefaultRuntimeBinDirs(""), inspect)
}

// ResolveSafePortsWithRuntime menghitung port aman sekaligus mereklamasi proses orphan runtime
// pada port target sebelum memindahkan port ke kandidat pengganti.
func ResolveSafePortsWithRuntime(
    httpPort, httpsPort, mysqlPort int,
    phpWorkerPorts []int,
    ownPIDs map[int]bool,
    runtimeBinDirs []string,
    inspect func([]int) ([]PortStatus, error),
) (SafePortPlan, error) {
    return resolveSafePortsWithHooks(httpPort, httpsPort, mysqlPort, phpWorkerPorts, ownPIDs, runtimeBinDirs, inspect, nil, nil)
}

func resolveSafePortsWithHooks(
    httpPort, httpsPort, mysqlPort int,
    phpWorkerPorts []int,
    ownPIDs map[int]bool,
    runtimeBinDirs []string,
    inspect func([]int) ([]PortStatus, error),
    lookupExe func(int) (string, error),
    killPID func(int) error,
) (SafePortPlan, error) {
    realOS := inspect == nil
    if realOS {
        inspect = InspectPorts
        if lookupExe == nil {
            lookupExe = LookupProcessExecutablePath
        }
        if len(ownPIDs) > 0 {
            ownPIDs = ExpandOwnPIDsWithChildren(ownPIDs)
        }
    }
    selfPID := os.Getpid()
    exeByPID := make(map[int]string)

    plan := SafePortPlan{
        HTTP:  httpPort,
        HTTPS: httpsPort,
        MySQL: mysqlPort,
    }

    toInspect := collectValidPorts(httpPort, httpsPort, mysqlPort, nil)
    toInspect = append(toInspect, defaultHTTPCandidates...)
    toInspect = append(toInspect, defaultHTTPSCandidates...)
    toInspect = append(toInspect, defaultMySQLCandidates...)
    toInspect = dedupeValidPorts(toInspect)

    statusByPort := make(map[int]PortStatus, len(toInspect))
    if len(toInspect) > 0 {
        statuses, err := inspect(toInspect)
        if err != nil {
            return SafePortPlan{}, err
        }
        for _, st := range statuses {
            statusByPort[st.Port] = st
        }
    }

    isPortInUse := makePortInUseChecker(statusByPort, ownPIDs, inspect)

    reserved := make(map[int]bool, len(phpWorkerPorts)+3)
    for _, phpPort := range phpWorkerPorts {
        if phpPort >= minValidPort && phpPort <= maxValidPort {
            reserved[phpPort] = true
        }
    }

    resolveOne := func(serviceID, serviceName string, current int, candidates []int, fallbackStart int) (int, error) {
        inRange := current >= minValidPort && current <= maxValidPort
        if inRange && !reserved[current] {
            if st, ok := statusByPort[current]; ok && st.InUse && !(ownPIDs != nil && ownPIDs[st.PID]) {
                if reclaimed, recErr := reclaimOrphanPortWithHooks(st, runtimeBinDirs, lookupExe, killPID); recErr == nil && reclaimed {
                    if realOS {
                        waitUntilPortReleased(current, inspect, orphanReleaseWaitTimeout)
                    }
                    statusByPort[current] = PortStatus{Port: current, InUse: false}
                }
            }
        }

        occupied := !inRange || reserved[current] || isPortInUse(current)
        if !occupied {
            reserved[current] = true
            return current, nil
        }

        nextPort, err := FindNextAvailablePort(candidates, fallbackStart, reserved, isPortInUse)
        if err != nil {
            return 0, err
        }
        reserved[nextPort] = true
        plan.Changed = true

        st := statusByPort[current]
        pid := 0
        procName := "Konfigurasi port internal"
        var exePath string
        canTerm := false
        blockedReason := "Alokasi port internal"
        msg := fmt.Sprintf("Port %s %d bentrok dengan alokasi port layanan lain", serviceName, current)
        if st.InUse && !(ownPIDs != nil && ownPIDs[st.PID]) {
            pid = st.PID
            procName = st.ProcessName
            if procName == "" {
                procName = "proses lain"
            }
            exePath = lookupCachedExePath(st.PID, lookupExe, exeByPID)
            canTerm, blockedReason = EvaluatePortConflictPolicy(st.PID, procName, exePath, selfPID)
            msg = FormatPortConflictMessage(serviceName, current, st.PID, procName, nextPort)
        }

        plan.Conflicts = append(plan.Conflicts, PortConflictInfo{
            ServiceID:      serviceID,
            ServiceName:    serviceName,
            Port:           current,
            PID:            pid,
            ProcessName:    procName,
            ExecutablePath: exePath,
            CanTerminate:   canTerm,
            BlockedReason:  blockedReason,
            SuggestedPort:  nextPort,
            Message:        msg,
        })
        return nextPort, nil
    }

    var err error
    if plan.HTTP, err = resolveOne("nginx", "Nginx", plan.HTTP, defaultHTTPCandidates, 8090); err != nil {
        return SafePortPlan{}, err
    }
    if plan.HTTPS, err = resolveOne("nginx-https", "Nginx HTTPS", plan.HTTPS, defaultHTTPSCandidates, 8450); err != nil {
        return SafePortPlan{}, err
    }
    if plan.MySQL, err = resolveOne("mysql", "MySQL", plan.MySQL, defaultMySQLCandidates, 3311); err != nil {
        return SafePortPlan{}, err
    }

    return plan, nil
}

func lookupCachedExePath(pid int, lookupExe func(int) (string, error), cache map[int]string) string {
    if pid < minKillablePID || lookupExe == nil {
        return ""
    }
    if cached, ok := cache[pid]; ok {
        return cached
    }
    exePath, _ := lookupExe(pid)
    exePath = normalizeWindowsPath(exePath)
    cache[pid] = exePath
    return exePath
}

func makePortInUseChecker(statusByPort map[int]PortStatus, ownPIDs map[int]bool, inspect func([]int) ([]PortStatus, error)) func(int) bool {
    return func(port int) bool {
        if st, ok := statusByPort[port]; ok {
            return st.InUse && !(ownPIDs != nil && ownPIDs[st.PID])
        }
        statuses, err := inspect([]int{port})
        if err != nil || len(statuses) == 0 {
            return true
        }
        st := statuses[0]
        statusByPort[port] = st
        return st.InUse && !(ownPIDs != nil && ownPIDs[st.PID])
    }
}

func condPort(enabled bool, port int) int {
    if !enabled {
        return 0
    }
    return port
}

func collectValidPorts(httpPort, httpsPort, mysqlPort int, extra []int) []int {
    raw := make([]int, 0, 3+len(extra))
    raw = append(raw, httpPort, httpsPort, mysqlPort)
    raw = append(raw, extra...)
    return dedupeValidPorts(raw)
}

func dedupeValidPorts(ports []int) []int {
    seen := make(map[int]struct{}, len(ports))
    out := make([]int, 0, len(ports))
    for _, p := range ports {
        if p < minValidPort || p > maxValidPort {
            continue
        }
        if _, ok := seen[p]; ok {
            continue
        }
        seen[p] = struct{}{}
        out = append(out, p)
    }
    return out
}

func filterMissingPorts(ports []int, existing map[int]PortStatus) []int {
    seen := make(map[int]struct{}, len(ports))
    out := make([]int, 0, len(ports))
    for _, p := range ports {
        if p < minValidPort || p > maxValidPort {
            continue
        }
        if _, ok := existing[p]; ok {
            continue
        }
        if _, dup := seen[p]; dup {
            continue
        }
        seen[p] = struct{}{}
        out = append(out, p)
    }
    return out
}
