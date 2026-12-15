//go:build windows

package vhost

import (
    "context"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "runtime"
    "strings"
    "syscall"
    "time"
    "unsafe"

    "golang.org/x/sys/windows"
)

const (
    uacCancelledCode             = 1223
    defaultHelperExpiry          = 30 * time.Second
    seeMaskNoCloseProcess uint32 = 0x00000040
    seeMaskNoAsync        uint32 = 0x00000100
    coinitApartment              = uintptr(0x2)
    coinitDisableOLE1DDE         = uintptr(0x4)
    waitPollSliceMs       uint32 = 50
)

var (
    modShell32          = windows.NewLazySystemDLL("shell32.dll")
    procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
    modOle32            = windows.NewLazySystemDLL("ole32.dll")
    procCoInitializeEx  = modOle32.NewProc("CoInitializeEx")
    procCoUninitialize  = modOle32.NewProc("CoUninitialize")
)

type shellExecuteInfoW struct {
    cbSize         uint32
    fMask          uint32
    hwnd           uintptr
    lpVerb         *uint16
    lpFile         *uint16
    lpParameters   *uint16
    lpDirectory    *uint16
    nShow          int32
    hInstApp       uintptr
    lpIDList       uintptr
    lpClass        *uint16
    hkeyClass      uintptr
    dwHotKey       uint32
    hIconOrMonitor uintptr
    hProcess       windows.Handle
}

// ErrUACCancelled menandakan pengguna menolak dialog persetujuan Administrator Windows.
var ErrUACCancelled = errors.New("elevasi UAC dibatalkan oleh pengguna")

// RunHostsHelperElevated menjalankan binary havenamp-hosts.exe dengan elevasi UAC
// untuk memperbarui file hosts Windows dan membersihkan cache DNS.
func RunHostsHelperElevated(ctx context.Context, helperExePath string, tmpDir string, domains []string) error {
    validated, err := sanitizeDomainList(domains)
    if err != nil {
        return err
    }

    if err := os.MkdirAll(tmpDir, 0o755); err != nil {
        return fmt.Errorf("gagal membuat folder sementara %s: %w", tmpDir, err)
    }

    tmpFile, err := os.CreateTemp(tmpDir, "havenamp-hosts-*.txt")
    if err != nil {
        return fmt.Errorf("gagal membuat file daftar domain sementara: %w", err)
    }
    tmpPath := tmpFile.Name()
    defer func() {
        _ = os.Remove(tmpPath)
    }()

    payload := strings.Join(validated, "\n")
    if payload != "" {
        payload += "\n"
    }
    if _, err := tmpFile.WriteString(payload); err != nil {
        _ = tmpFile.Close()
        return fmt.Errorf("gagal menulis daftar domain sementara: %w", err)
    }
    if err := tmpFile.Close(); err != nil {
        return fmt.Errorf("gagal menutup file daftar domain sementara: %w", err)
    }

    return runHelperElevated(ctx, helperExePath, []string{"-action", "sync", "-domains-file", tmpPath})
}

// RunTrustCAElevated memasang sertifikat Root CA lokal ke Windows Trusted Root Store via UAC.
func RunTrustCAElevated(ctx context.Context, helperExePath string, certPath string) error {
    if !fileExists(certPath) {
        return fmt.Errorf("file sertifikat Root CA tidak ditemukan di %s", certPath)
    }
    absCert, err := filepath.Abs(certPath)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path absolut sertifikat: %w", err)
    }

    return runHelperElevated(ctx, helperExePath, []string{"-action", "trust-ca", "-cert-file", absCert})
}

// RunHardenACLElevated mengunci ACL direktori sensitif runtime HavenAMP via helper berelevasi UAC.
func RunHardenACLElevated(ctx context.Context, helperExePath string, runtimeRoot string) error {
    trimmed := strings.TrimSpace(runtimeRoot)
    if trimmed == "" {
        return errors.New("path runtimeRoot tidak boleh kosong")
    }
    absRoot, err := filepath.Abs(trimmed)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path absolut runtimeRoot: %w", err)
    }
    info, statErr := os.Stat(absRoot)
    if statErr != nil || !info.IsDir() {
        return fmt.Errorf("direktori runtime tidak ditemukan di %s", absRoot)
    }

    return runHelperElevated(ctx, helperExePath, []string{"-action", "harden-acl", "-runtime-root", absRoot})
}

func runHelperElevated(ctx context.Context, helperExePath string, args []string) error {
    if !fileExists(helperExePath) {
        return fmt.Errorf("binary helper hosts tidak ditemukan di %s", helperExePath)
    }

    absHelper, err := filepath.Abs(helperExePath)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path absolut helper: %w", err)
    }

    runCtx := ctx
    var cancel context.CancelFunc
    if _, hasDeadline := ctx.Deadline(); !hasDeadline {
        runCtx, cancel = context.WithTimeout(ctx, defaultHelperExpiry)
        defer cancel()
    }

    if err := runCtx.Err(); err != nil {
        return err
    }

    verbPtr, err := windows.UTF16PtrFromString("runas")
    if err != nil {
        return err
    }
    filePtr, err := windows.UTF16PtrFromString(absHelper)
    if err != nil {
        return err
    }
    paramsPtr, err := windows.UTF16PtrFromString(formatWin32CommandLine(args))
    if err != nil {
        return err
    }
    dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(absHelper))
    if err != nil {
        return err
    }

    type launchResult struct {
        handle windows.Handle
        err    error
    }
    launchCh := make(chan launchResult, 1)
    go func() {
        h, err := launchElevatedProcess(verbPtr, filePtr, paramsPtr, dirPtr)
        launchCh <- launchResult{handle: h, err: err}
    }()

    select {
    case res := <-launchCh:
        if res.err != nil {
            return res.err
        }
        defer func() {
            _ = windows.CloseHandle(res.handle)
        }()
        return waitProcessHandle(runCtx, res.handle)

    case <-runCtx.Done():
        go func() {
            res := <-launchCh
            if res.err == nil && res.handle != 0 {
                _ = windows.CloseHandle(res.handle)
            }
        }()
        return fmt.Errorf("elevasi UAC havenamp-hosts melebihi batas waktu: %w", runCtx.Err())
    }
}

func launchElevatedProcess(verbPtr, filePtr, paramsPtr, dirPtr *uint16) (windows.Handle, error) {
    runtime.LockOSThread()
    defer runtime.UnlockOSThread()

    hr, _, _ := procCoInitializeEx.Call(0, coinitApartment|coinitDisableOLE1DDE)
    if hr == 0 || hr == 1 {
        defer func() {
            _, _, _ = procCoUninitialize.Call()
        }()
    }

    sei := shellExecuteInfoW{
        cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
        fMask:        seeMaskNoCloseProcess | seeMaskNoAsync,
        lpVerb:       verbPtr,
        lpFile:       filePtr,
        lpParameters: paramsPtr,
        lpDirectory:  dirPtr,
        nShow:        windows.SW_HIDE,
    }

    r1, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
    if r1 == 0 {
        mapped := mapWin32UACError(callErr)
        if errors.Is(mapped, ErrUACCancelled) {
            return 0, ErrUACCancelled
        }
        return 0, fmt.Errorf("ShellExecuteExW gagal menjalankan havenamp-hosts: %w", mapped)
    }
    if sei.hProcess == 0 {
        return 0, errors.New("ShellExecuteExW berhasil tetapi handle proses kosong")
    }
    return sei.hProcess, nil
}

func waitProcessHandle(ctx context.Context, handle windows.Handle) error {
    for {
        if err := ctx.Err(); err != nil {
            return fmt.Errorf("menunggu proses elevasi havenamp-hosts dibatalkan: %w", err)
        }

        sliceMs := waitPollSliceMs
        if deadline, ok := ctx.Deadline(); ok {
            rem := time.Until(deadline)
            if rem <= 0 {
                return fmt.Errorf("menunggu proses elevasi havenamp-hosts melebihi batas waktu: %w", context.DeadlineExceeded)
            }
            if remMs := uint32(rem.Milliseconds()); remMs < sliceMs {
                if remMs == 0 {
                    remMs = 1
                }
                sliceMs = remMs
            }
        }

        event, waitErr := windows.WaitForSingleObject(handle, sliceMs)
        switch event {
        case windows.WAIT_OBJECT_0:
            var exitCode uint32
            if err := windows.GetExitCodeProcess(handle, &exitCode); err != nil {
                return fmt.Errorf("gagal membaca exit code havenamp-hosts: %w", err)
            }
            if exitCode == uacCancelledCode {
                return ErrUACCancelled
            }
            if exitCode != 0 {
                return fmt.Errorf("havenamp-hosts gagal dijalankan dengan exit code %d", exitCode)
            }
            return nil

        case uint32(windows.WAIT_TIMEOUT):
            if err := ctx.Err(); err != nil {
                return fmt.Errorf("menunggu proses elevasi havenamp-hosts melebihi batas waktu: %w", err)
            }

        default:
            return fmt.Errorf("WaitForSingleObject gagal (status 0x%x): %w", event, waitErr)
        }
    }
}

func formatWin32CommandLine(args []string) string {
    quoted := make([]string, 0, len(args))
    for _, arg := range args {
        quoted = append(quoted, syscall.EscapeArg(arg))
    }
    return strings.Join(quoted, " ")
}

func mapWin32UACError(err error) error {
    if err == nil {
        return nil
    }
    if errors.Is(err, windows.ERROR_CANCELLED) {
        return ErrUACCancelled
    }
    var errno syscall.Errno
    if errors.As(err, &errno) && errno == syscall.Errno(uacCancelledCode) {
        return ErrUACCancelled
    }
    return err
}
