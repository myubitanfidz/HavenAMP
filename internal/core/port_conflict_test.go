//go:build windows

package core

import (
    "errors"
    "os"
    "path/filepath"
    "strings"
    "testing"
)

func TestFindNextAvailablePort(t *testing.T) {
    reserved := map[int]bool{8080: true}
    busy := map[int]bool{8081: true, 8000: true}

    port, err := FindNextAvailablePort(
        []int{8080, 8081, 8000, 8888},
        8090,
        reserved,
        func(p int) bool { return busy[p] },
    )
    if err != nil {
        t.Fatalf("FindNextAvailablePort gagal: %v", err)
    }
    if port != 8888 {
        t.Fatalf("port salah: dapat %d, ingin 8888", port)
    }

    // Jika semua kandidat sibuk, pakai fallbackStart..65535.
    port, err = FindNextAvailablePort(
        []int{8080, 8081},
        8090,
        map[int]bool{8090: true},
        func(p int) bool { return p == 8080 || p == 8081 || p == 8091 },
    )
    if err != nil {
        t.Fatalf("FindNextAvailablePort fallback gagal: %v", err)
    }
    if port != 8092 {
        t.Fatalf("port fallback salah: dapat %d, ingin 8092", port)
    }
}

func TestDetectPortConflictsSkipsOwnPIDAndSuggestsUniquePorts(t *testing.T) {
    busy := map[int]PortStatus{
        80:   {Port: 80, InUse: true, PID: 4001, ProcessName: "System"},
        443:  {Port: 443, InUse: true, PID: 1001, ProcessName: "nginx.exe"}, // milik sendiri -> abaikan
        3306: {Port: 3306, InUse: true, PID: 5002, ProcessName: "mysqld.exe"},
        8080: {Port: 8080, InUse: true, PID: 6001, ProcessName: "node.exe"},
        9000: {Port: 9000, InUse: true, PID: 7001, ProcessName: "php-cgi.exe"},
    }

    mockInspect := func(ports []int) ([]PortStatus, error) {
        out := make([]PortStatus, 0, len(ports))
        for _, p := range ports {
            if st, ok := busy[p]; ok {
                out = append(out, st)
            } else {
                out = append(out, PortStatus{Port: p, InUse: false})
            }
        }
        return out, nil
    }

    ownPIDs := map[int]bool{1001: true}
    conflicts, err := DetectPortConflicts(80, 443, 3306, true, []int{9000}, ownPIDs, mockInspect)
    if err != nil {
        t.Fatalf("DetectPortConflicts gagal: %v", err)
    }

    if len(conflicts) != 3 {
        t.Fatalf("seharusnya ada 3 bentrok (80, 3306, 9000), dapat %d: %+v", len(conflicts), conflicts)
    }

    if conflicts[0].ServiceID != "nginx" || conflicts[0].Port != 80 || conflicts[0].SuggestedPort != 8081 {
        t.Fatalf("bentrok HTTP tidak sesuai: %+v", conflicts[0])
    }
    if conflicts[1].ServiceID != "mysql" || conflicts[1].Port != 3306 || conflicts[1].SuggestedPort != 3307 {
        t.Fatalf("bentrok MySQL tidak sesuai: %+v", conflicts[1])
    }
    if conflicts[2].ServiceID != "php" || conflicts[2].Port != 9000 || conflicts[2].SuggestedPort != 9001 {
        t.Fatalf("bentrok PHP tidak sesuai: %+v", conflicts[2])
    }

    // Jika checkHTTPS == false dan port 443 milik proses lain, 443 tidak dilaporkan.
    busy[443] = PortStatus{Port: 443, InUse: true, PID: 9999, ProcessName: "vmware.exe"}
    conflictsNoHTTPS, err := DetectPortConflicts(80, 443, 3306, false, nil, ownPIDs, mockInspect)
    if err != nil {
        t.Fatalf("DetectPortConflicts tanpa HTTPS gagal: %v", err)
    }
    for _, c := range conflictsNoHTTPS {
        if c.Port == 443 {
            t.Fatalf("port 443 seharusnya tidak dicek saat checkHTTPS=false")
        }
    }
}

func TestResolveSafePortsAvoidsWorkerAndSiblingCollisions(t *testing.T) {
    busy := map[int]PortStatus{
        80:   {Port: 80, InUse: true, PID: 4, ProcessName: "System"},
        8080: {Port: 8080, InUse: true, PID: 777, ProcessName: "iis.exe"},
    }

    mockInspect := func(ports []int) ([]PortStatus, error) {
        out := make([]PortStatus, 0, len(ports))
        for _, p := range ports {
            if st, ok := busy[p]; ok {
                out = append(out, st)
            } else {
                out = append(out, PortStatus{Port: p, InUse: false})
            }
        }
        return out, nil
    }

    // Port 8081 dipakai sebagai phpWorkerPort sehingga HTTP harus melompat ke 8000.
    plan, err := ResolveSafePorts(80, 443, 3306, []int{8081, 9000}, nil, mockInspect)
    if err != nil {
        t.Fatalf("ResolveSafePorts gagal: %v", err)
    }
    if !plan.Changed {
        t.Fatalf("plan.Changed seharusnya true")
    }
    if plan.HTTP != 8000 || plan.HTTPS != 443 || plan.MySQL != 3306 {
        t.Fatalf("rencana port tidak sesuai: %+v", plan)
    }
    if len(plan.Conflicts) != 1 || plan.Conflicts[0].SuggestedPort != 8000 {
        t.Fatalf("daftar konflik tidak sesuai: %+v", plan.Conflicts)
    }

    // Jika tidak ada bentrok, Changed == false.
    cleanPlan, err := ResolveSafePorts(8088, 8443, 3307, []int{9000}, nil, mockInspect)
    if err != nil {
        t.Fatalf("ResolveSafePorts bersih gagal: %v", err)
    }
    if cleanPlan.Changed || len(cleanPlan.Conflicts) != 0 {
        t.Fatalf("seharusnya tidak ada perubahan: %+v", cleanPlan)
    }

    // Uji error dari inspect diteruskan.
    _, err = ResolveSafePorts(80, 443, 3306, nil, nil, func([]int) ([]PortStatus, error) {
        return nil, errors.New("inspect gagal")
    })
    if err == nil {
        t.Fatalf("ResolveSafePorts seharusnya meneruskan error inspect")
    }
}

func TestPortConflictErrorMessage(t *testing.T) {
    err := &PortConflictError{
        Info: PortConflictInfo{
            ServiceID:   "nginx",
            ServiceName: "Nginx",
            Port:        80,
            PID:         4,
            ProcessName: "System",
            Message:     "port 80 sedang dipakai oleh System (PID 4)",
        },
    }
    if err.Error() != "port 80 sedang dipakai oleh System (PID 4)" {
        t.Fatalf("pesan error tidak sesuai: %q", err.Error())
    }
}

func TestIsOwnRuntimeBinaryPath(t *testing.T) {
    binDirs := DefaultRuntimeBinDirs(`D:\Custom\HavenAMP\runtime\bin`)

    // Memastikan sibling legacy lipl dir ditambahkan otomatis.
    var hasSiblingLipl bool
    for _, d := range binDirs {
        if strings.EqualFold(d, `D:\Custom\lipl\runtime\bin`) {
            hasSiblingLipl = true
        }
    }
    if !hasSiblingLipl {
        t.Fatalf("DefaultRuntimeBinDirs seharusnya menyertakan sibling legacy lipl dir: %v", binDirs)
    }

    allowedCases := []struct {
        name string
        path string
        dirs []string
    }{
        {"havenamp nginx", `C:\HavenAMP\runtime\bin\nginx\nginx.exe`, binDirs},
        {"havenamp mysql case-insensitive", `c:\havenamp\runtime\bin\mysql\bin\MYSQLD.EXE`, binDirs},
        {"legacy lipl php-cgi", `C:\lipl\runtime\bin\php\current\php-cgi.exe`, binDirs},
        {"extended prefix", `\\?\D:\Custom\HavenAMP\runtime\bin\nginx\nginx.exe`, binDirs},
        {"custom sibling legacy", `D:\Custom\lipl\runtime\bin\mysql\bin\mysqld.exe`, binDirs},
    }
    for _, tc := range allowedCases {
        if !IsOwnRuntimeBinaryPath(tc.path, tc.dirs) {
            t.Errorf("kasus %q (%s) seharusnya diizinkan", tc.name, tc.path)
        }
    }

    rejectedCases := []struct {
        name string
        path string
        dirs []string
    }{
        {"empty path", "", binDirs},
        {"relative path", `runtime\bin\nginx\nginx.exe`, binDirs},
        {"sibling prefix attack", `C:\HavenAMP\runtime\bin_evil\nginx\nginx.exe`, binDirs},
        {"traversal out of bin", `C:\HavenAMP\runtime\bin\..\..\Windows\System32\nginx.exe`, binDirs},
        {"external xampp", `C:\xampp\apache\bin\httpd.exe`, binDirs},
        {"external xampp mysqld", `C:\xampp\mysql\bin\mysqld.exe`, binDirs},
        {"windows system", `C:\Windows\System32\cmd.exe`, binDirs},
        {"non-allowlisted exe inside runtime", `C:\HavenAMP\runtime\bin\cmd.exe`, binDirs},
        {"invalid root dir C:\\", `C:\Windows\nginx.exe`, []string{`C:\`}},
        {"invalid root dir C:\\Windows", `C:\Windows\System32\nginx.exe`, []string{`C:\Windows`}},
        {"empty dirs", `C:\HavenAMP\runtime\bin\nginx\nginx.exe`, nil},
    }
    for _, tc := range rejectedCases {
        if IsOwnRuntimeBinaryPath(tc.path, tc.dirs) {
            t.Errorf("kasus %q (%s) dengan dirs=%v seharusnya DITOLAK", tc.name, tc.path, tc.dirs)
        }
    }
}

func TestLookupProcessExecutablePathCurrentProcess(t *testing.T) {
    if got, err := LookupProcessExecutablePath(4); err != nil || got != "" {
        t.Fatalf("PID sistem 4 seharusnya mengembalikan kosong tanpa error, dapat (%q, %v)", got, err)
    }

    exe, err := LookupProcessExecutablePath(os.Getpid())
    if err != nil {
        t.Fatalf("LookupProcessExecutablePath(os.Getpid()) gagal: %v", err)
    }
    if exe == "" || !filepath.IsAbs(exe) {
        t.Fatalf("path executable proses saat ini tidak valid: %q", exe)
    }
}

func TestDetectPortConflictsReclaimsOrphansAndReportsExternal(t *testing.T) {
    binDirs := DefaultRuntimeBinDirs(`C:\HavenAMP\runtime\bin`)
    busy := map[int]PortStatus{
        80:   {Port: 80, InUse: true, PID: 2001, ProcessName: "nginx.exe"},
        443:  {Port: 443, InUse: true, PID: 1001, ProcessName: "nginx.exe"}, // own active PID
        3306: {Port: 3306, InUse: true, PID: 3001, ProcessName: "httpd.exe"}, // external XAMPP
        9001: {Port: 9001, InUse: true, PID: 2002, ProcessName: "php-cgi.exe"},
        9002: {Port: 9002, InUse: true, PID: 2003, ProcessName: "mysqld.exe"},
    }

    exeByPID := map[int]string{
        2001: `C:\HavenAMP\runtime\bin\nginx\nginx.exe`,
        2002: `C:\lipl\runtime\bin\php\current\php-cgi.exe`,
        2003: `C:\HavenAMP\runtime\bin\mysql\bin\mysqld.exe`,
        3001: `C:\xampp\apache\bin\httpd.exe`,
    }
    killed := make(map[int]bool)

    mockInspect := func(ports []int) ([]PortStatus, error) {
        out := make([]PortStatus, 0, len(ports))
        for _, p := range ports {
            if st, ok := busy[p]; ok {
                out = append(out, st)
            } else {
                out = append(out, PortStatus{Port: p, InUse: false})
            }
        }
        return out, nil
    }
    mockLookup := func(pid int) (string, error) {
        p, ok := exeByPID[pid]
        if !ok {
            return "", errors.New("not found")
        }
        return p, nil
    }
    mockKill := func(pid int) error {
        killed[pid] = true
        return nil
    }

    ownPIDs := map[int]bool{1001: true}
    conflicts, err := detectPortConflictsWithHooks(
        80, 443, 3306, true, []int{9001, 9002},
        ownPIDs, binDirs, mockInspect, mockLookup, mockKill,
    )
    if err != nil {
        t.Fatalf("detectPortConflictsWithHooks gagal: %v", err)
    }

    if !killed[2001] || !killed[2002] || !killed[2003] {
        t.Fatalf("semua proses orphan seharusnya direclaim, killed=%v", killed)
    }
    if killed[1001] {
        t.Fatalf("own active PID 1001 tidak boleh dihentikan")
    }
    if killed[3001] {
        t.Fatalf("proses eksternal XAMPP PID 3001 tidak boleh dihentikan")
    }

    if len(conflicts) != 1 {
        t.Fatalf("seharusnya hanya ada 1 konflik (external 3306), dapat %d: %+v", len(conflicts), conflicts)
    }
    if conflicts[0].ServiceID != "mysql" || conflicts[0].Port != 3306 || conflicts[0].PID != 3001 {
        t.Fatalf("detail konflik eksternal tidak sesuai: %+v", conflicts[0])
    }
}

func TestResolveSafePortsReclaimsOrphans(t *testing.T) {
    binDirs := DefaultRuntimeBinDirs(`C:\HavenAMP\runtime\bin`)
    busy := map[int]PortStatus{
        80:   {Port: 80, InUse: true, PID: 4001, ProcessName: "nginx.exe"},
        443:  {Port: 443, InUse: true, PID: 4001, ProcessName: "nginx.exe"},
        3306: {Port: 3306, InUse: true, PID: 4002, ProcessName: "mysqld.exe"},
    }
    exeByPID := map[int]string{
        4001: `C:\HavenAMP\runtime\bin\nginx\nginx.exe`,
        4002: `C:\lipl\runtime\bin\mysql\bin\mysqld.exe`,
    }
    killed := make(map[int]bool)

    mockInspect := func(ports []int) ([]PortStatus, error) {
        out := make([]PortStatus, 0, len(ports))
        for _, p := range ports {
            if st, ok := busy[p]; ok {
                out = append(out, st)
            } else {
                out = append(out, PortStatus{Port: p, InUse: false})
            }
        }
        return out, nil
    }
    mockLookup := func(pid int) (string, error) {
        return exeByPID[pid], nil
    }
    mockKill := func(pid int) error {
        killed[pid] = true
        return nil
    }

    plan, err := resolveSafePortsWithHooks(
        80, 443, 3306, []int{9001, 9002}, nil, binDirs, mockInspect, mockLookup, mockKill,
    )
    if err != nil {
        t.Fatalf("resolveSafePortsWithHooks gagal: %v", err)
    }
    if plan.Changed || len(plan.Conflicts) != 0 {
        t.Fatalf("Changed seharusnya false ketika hanya orphan yang menempati port target: %+v", plan)
    }
    if plan.HTTP != 80 || plan.HTTPS != 443 || plan.MySQL != 3306 {
        t.Fatalf("port target seharusnya tetap dipertahankan: %+v", plan)
    }
    if !killed[4001] || !killed[4002] {
        t.Fatalf("orphan PID seharusnya telah direclaim: %v", killed)
    }
}

func TestReclaimOrphanPortNeverKillsSystemOrExternalAndSuggestsAlternative(t *testing.T) {
    binDirs := DefaultRuntimeBinDirs(`C:\HavenAMP\runtime\bin`)
    killed := 0
    mockKill := func(int) error {
        killed++
        return nil
    }

    // 1. Proses sistem kritis (PID 0/4/svchost/System32) dan proses eksternal dilarang auto-kill.
    blocked := []struct {
        st  PortStatus
        exe string
    }{
        {PortStatus{Port: 80, InUse: true, PID: 0, ProcessName: "Reservasi sistem atau Hyper-V/WSL"}, ""},
        {PortStatus{Port: 80, InUse: true, PID: 4, ProcessName: "System"}, ""},
        {PortStatus{Port: 443, InUse: true, PID: 1200, ProcessName: "svchost.exe"}, `C:\Windows\System32\svchost.exe`},
        {PortStatus{Port: 3306, InUse: true, PID: 8888, ProcessName: "mysqld.exe"}, `C:\xampp\mysql\bin\mysqld.exe`},
        {PortStatus{Port: 8080, InUse: true, PID: os.Getpid(), ProcessName: "HavenAMP.exe"}, `C:\HavenAMP\runtime\bin\nginx\nginx.exe`},
    }
    for _, tc := range blocked {
        reclaimed, err := reclaimOrphanPortWithHooks(
            tc.st,
            binDirs,
            func(int) (string, error) { return tc.exe, nil },
            mockKill,
        )
        if err != nil || reclaimed {
            t.Fatalf("tidak boleh mereclaim %+v (exe=%q): reclaimed=%v err=%v", tc.st, tc.exe, reclaimed, err)
        }
    }
    if killed != 0 {
        t.Fatalf("mockKill tidak boleh dipanggil untuk proses sistem/eksternal, terhitung %d", killed)
    }

    // 2. Pesan konflik terstruktur harus memuat port, PID, proses, dan saran port alternatif.
    msg := FormatPortConflictMessage("Nginx", 80, 4, "System", 8080)
    for _, want := range []string{"80", "System", "PID 4", "8080", "sistem terlindungi"} {
        if !strings.Contains(msg, want) {
            t.Fatalf("FormatPortConflictMessage kurang %q: %s", want, msg)
        }
    }

    // 3. SuggestSafePortForService menemukan port alternatif bebas melewati port sibuk & reserved.
    busy := map[int]bool{8080: true, 8081: true}
    suggested := SuggestSafePortForService("nginx", 80, map[int]bool{8000: true}, func(ports []int) ([]PortStatus, error) {
        out := make([]PortStatus, 0, len(ports))
        for _, p := range ports {
            out = append(out, PortStatus{Port: p, InUse: busy[p]})
        }
        return out, nil
    })
    if suggested != 8888 {
        t.Fatalf("SuggestSafePortForService = %d, ingin 8888", suggested)
    }
}
