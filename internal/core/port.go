//go:build windows

package core

import (
    "fmt"
    "net"
    "os"
    "strconv"
    "strings"
    "unsafe"

    "golang.org/x/sys/windows"
)

const (
    minValidPort             = 1
    maxValidPort             = 65535
    afInet                   = 2
    afInet6                  = 23
    tcpTableOwnerPIDListener = 3
)

var (
    iphlpapiDLL           = windows.NewLazySystemDLL("iphlpapi.dll")
    procGetExtendedTcpTbl = iphlpapiDLL.NewProc("GetExtendedTcpTable")
)

type mibTCPRowOwnerPID struct {
    State      uint32
    LocalAddr  uint32
    LocalPort  uint32
    RemoteAddr uint32
    RemotePort uint32
    OwningPID  uint32
}

type mibTCP6RowOwnerPID struct {
    LocalAddr     [16]byte
    LocalScopeID  uint32
    LocalPort     uint32
    RemoteAddr    [16]byte
    RemoteScopeID uint32
    RemotePort    uint32
    State         uint32
    OwningPID     uint32
}

type tcpListener struct {
    pid       int
    localAddr string
}

// PortStatus menjelaskan apakah sebuah port TCP sedang dipakai serta identitas proses pemiliknya.
type PortStatus struct {
    Port        int    `json:"port"`
    InUse       bool   `json:"inUse"`
    PID         int    `json:"pid,omitempty"`
    ProcessName string `json:"processName,omitempty"`
    LocalAddr   string `json:"localAddr,omitempty"`
}

// InspectPort memeriksa apakah port TCP tersedia di antarmuka lokal Windows.
// Jika port terpakai, fungsi melacak PID dan nama aplikasi pemilik port lewat API Win32.
func InspectPort(port int) (PortStatus, error) {
    statuses, err := InspectPorts([]int{port})
    if err != nil {
        if len(statuses) > 0 {
            return statuses[0], err
        }
        return PortStatus{}, err
    }
    return statuses[0], nil
}

// InspectPorts memeriksa beberapa port sekaligus menggunakan satu snapshot tabel TCP
// dan satu snapshot proses Win32 untuk meminimalkan overhead panggilan OS.
func InspectPorts(ports []int) ([]PortStatus, error) {
    for _, port := range ports {
        if port < minValidPort || port > maxValidPort {
            return nil, fmt.Errorf("nomor port di luar rentang valid (%d-%d): %d", minValidPort, maxValidPort, port)
        }
    }

    results := make([]PortStatus, len(ports))
    if len(ports) == 0 {
        return results, nil
    }

    listeners, err := snapshotListeningTCP()
    if err != nil {
        return nil, err
    }

    inUseIndices := make([]int, 0, len(ports))
    needProcSnapshot := false
    for i, port := range ports {
        listener, ok := listeners[port]
        if !ok {
            results[i] = PortStatus{
                Port:  port,
                InUse: false,
            }
            continue
        }
        results[i] = PortStatus{
            Port:      port,
            InUse:     true,
            PID:       listener.pid,
            LocalAddr: listener.localAddr,
        }
        inUseIndices = append(inUseIndices, i)
        if listener.pid > 0 {
            needProcSnapshot = true
        }
    }

    if len(inUseIndices) == 0 {
        return results, nil
    }

    var procNames map[int]string
    var procErr error
    if needProcSnapshot {
        procNames, procErr = snapshotProcessNames()
    }

    for _, idx := range inUseIndices {
        pid := results[idx].PID
        if pid == 0 {
            results[idx].ProcessName = "Reservasi sistem atau Hyper-V/WSL"
            continue
        }
        if procErr == nil {
            if procName, exists := procNames[pid]; exists {
                results[idx].ProcessName = procName
                continue
            }
        }
        results[idx].ProcessName = "Proses tidak dikenali"
    }

    return results, nil
}

// FreePort menghentikan proses yang sedang menduduki port tujuan, kecuali PID sistem kritis Windows
// atau proses HavenAMP sendiri.
func FreePort(port int) error {
    return FreePortExcluding(port, nil)
}

// FreePortExcluding menghentikan proses pemilik port kecuali PID sistem Windows, PID HavenAMP saat
// ini, atau PID layanan aktif HavenAMP beserta proses anaknya (misalnya worker Nginx).
func FreePortExcluding(port int, protectedPIDs map[int]bool) error {
    status, err := InspectPort(port)
    if err != nil {
        return err
    }
    if !status.InUse {
        return nil
    }
    var expanded map[int]bool
    if len(protectedPIDs) > 0 {
        expanded = ExpandOwnPIDsWithChildren(protectedPIDs)
    }
    return validateAndFreePortStatus(status, os.Getpid(), expanded, KillProcessTree)
}

func validateAndFreePortStatus(status PortStatus, selfPID int, protectedPIDs map[int]bool, killFn func(int) error) error {
    if !status.InUse {
        return nil
    }
    if status.PID < minKillablePID {
        return fmt.Errorf("port %d dipakai oleh proses sistem (%s, PID %d) dan tidak boleh dihentikan paksa", status.Port, status.ProcessName, status.PID)
    }
    if (selfPID > 0 && status.PID == selfPID) || protectedPIDs[status.PID] {
        return fmt.Errorf("port %d sedang digunakan oleh proses HavenAMP sendiri (%s, PID %d); hentikan layanan lewat tombol Stop", status.Port, status.ProcessName, status.PID)
    }
    return killFn(status.PID)
}

func getExtendedTCPTable(family uintptr) ([]byte, error) {
    var size uint32
    r1, _, _ := procGetExtendedTcpTbl.Call(
        0,
        uintptr(unsafe.Pointer(&size)),
        0,
        family,
        tcpTableOwnerPIDListener,
        0,
    )
    if r1 != 0 && r1 != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
        return nil, fmt.Errorf("gagal mengukur tabel TCP listening: %w", windows.Errno(r1))
    }

    var buf []byte
    for attempt := 0; attempt < 5; attempt++ {
        if size < 4 {
            size = 4
        }
        buf = make([]byte, size)
        r1, _, _ = procGetExtendedTcpTbl.Call(
            uintptr(unsafe.Pointer(&buf[0])),
            uintptr(unsafe.Pointer(&size)),
            0,
            family,
            tcpTableOwnerPIDListener,
            0,
        )
        if r1 == 0 {
            return buf, nil
        }
        if r1 != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
            return nil, fmt.Errorf("gagal membaca tabel TCP listening: %w", windows.Errno(r1))
        }
    }
    return nil, fmt.Errorf("gagal membaca tabel TCP listening setelah resize: %w", windows.Errno(r1))
}

func isLocalBindAddr(addr string) bool {
    return strings.HasPrefix(addr, "127.0.0.1:") ||
        strings.HasPrefix(addr, "0.0.0.0:") ||
        strings.HasPrefix(addr, "[::1]:") ||
        strings.HasPrefix(addr, "[::]:")
}

func recordListener(listeners map[int]tcpListener, port int, pid int, addr string) {
    if existing, exists := listeners[port]; exists {
        if isLocalBindAddr(existing.localAddr) || !isLocalBindAddr(addr) {
            return
        }
    }
    listeners[port] = tcpListener{
        pid:       pid,
        localAddr: addr,
    }
}

func snapshotListeningTCP() (map[int]tcpListener, error) {
    buf4, err := getExtendedTCPTable(afInet)
    if err != nil {
        return nil, err
    }

    listeners := make(map[int]tcpListener)
    if len(buf4) >= 4 {
        count := *(*uint32)(unsafe.Pointer(&buf4[0]))
        rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
        if count > 0 && 4+int(count)*rowSize <= len(buf4) {
            rows := unsafe.Slice((*mibTCPRowOwnerPID)(unsafe.Pointer(&buf4[4])), count)
            for _, row := range rows {
                port := int((row.LocalPort&0xff)<<8 | (row.LocalPort>>8)&0xff)
                ip := net.IPv4(
                    byte(row.LocalAddr),
                    byte(row.LocalAddr>>8),
                    byte(row.LocalAddr>>16),
                    byte(row.LocalAddr>>24),
                ).String()
                recordListener(listeners, port, int(row.OwningPID), ip+":"+strconv.Itoa(port))
            }
        }
    }

    if buf6, err6 := getExtendedTCPTable(afInet6); err6 == nil && len(buf6) >= 4 {
        count := *(*uint32)(unsafe.Pointer(&buf6[0]))
        rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
        if count > 0 && 4+int(count)*rowSize <= len(buf6) {
            rows := unsafe.Slice((*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf6[4])), count)
            for _, row := range rows {
                port := int((row.LocalPort&0xff)<<8 | (row.LocalPort>>8)&0xff)
                ip := net.IP(row.LocalAddr[:]).String()
                recordListener(listeners, port, int(row.OwningPID), net.JoinHostPort(ip, strconv.Itoa(port)))
            }
        }
    }

    return listeners, nil
}