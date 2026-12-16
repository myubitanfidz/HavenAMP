//go:build windows

package sys

import (
    "os"
    "path/filepath"
    "runtime"
    "strings"
    "testing"
    "time"
    "unsafe"
)

func TestWin64TrayStructAlignment(t *testing.T) {
    if runtime.GOARCH != "amd64" {
        t.Skip("pemeriksaan ukuran struct khusus windows/amd64")
    }

    if got := unsafe.Sizeof(wndClassExW{}); got != 80 {
        t.Fatalf("ukuran WNDCLASSEXW tidak sesuai ABI x64: dapat %d, harap 80", got)
    }
    if got := unsafe.Sizeof(winMsg{}); got != 48 {
        t.Fatalf("ukuran MSG tidak sesuai ABI x64: dapat %d, harap 48", got)
    }
    if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
        t.Fatalf("ukuran NOTIFYICONDATAW tidak sesuai ABI x64: dapat %d, harap 976", got)
    }
}

func TestTrayLifecycleStartUpdateAndClose(t *testing.T) {
    tray, err := StartTray(TrayConfig{
        Tooltip: "HavenAMP - Uji System Tray",
    })
    if err != nil {
        if strings.Contains(err.Error(), "Shell_NotifyIconW(NIM_ADD)") {
            t.Skipf("melewati uji System Tray pada sesi non-interaktif/tanpa Explorer taskbar: %v", err)
        }
        t.Fatalf("StartTray gagal: %v", err)
    }
    t.Cleanup(func() {
        tray.Close()
    })

    if err := tray.UpdateTooltip("HavenAMP - 2 layanan aktif"); err != nil {
        t.Fatalf("UpdateTooltip gagal: %v", err)
    }

    // Memanggil Close dua kali harus aman (idempoten).
    tray.Close()
    tray.Close()
}

func TestLoadTrayIconFromEmbeddedICO(t *testing.T) {
    icoPath := filepath.Join("..", "..", "build", "windows", "icon.ico")
    raw, err := os.ReadFile(icoPath)
    if err != nil {
        t.Fatalf("gagal membaca %s: %v", icoPath, err)
    }

    hIcon, owns := loadTrayIconFromICOBytes(raw)
    if hIcon == 0 || !owns {
        t.Fatalf("loadTrayIconFromICOBytes gagal membuat HICON dari icon.ico (hIcon=%v, owns=%v)", hIcon, owns)
    }
    _, _, _ = procDestroyIcon.Call(uintptr(hIcon))

    if badH, badOwns := loadTrayIconFromICOBytes([]byte("not-an-ico")); badH != 0 || badOwns {
        t.Fatalf("data bukan ICO seharusnya ditolak (hIcon=%v, owns=%v)", badH, badOwns)
    }
}

func TestTrayHandleMessageWTSSessionChange(t *testing.T) {
    events := make(chan bool, 4)
    tray := &Tray{
        cfg: TrayConfig{
            OnSessionLockChange: func(locked bool) {
                events <- locked
            },
        },
        sessionRegistered: true,
    }

    if ret := tray.handleMessage(0, wmWTSSessionChange, wtsSessionLock, 0); ret != 0 {
        t.Fatalf("handleMessage(wtsSessionLock) mengembalikan %d, harap 0", ret)
    }
    select {
    case got := <-events:
        if !got {
            t.Fatalf("wtsSessionLock seharusnya memicu OnSessionLockChange(true), dapat false")
        }
    case <-time.After(2 * time.Second):
        t.Fatal("timeout menunggu callback wtsSessionLock")
    }

    if ret := tray.handleMessage(0, wmWTSSessionChange, wtsSessionUnlock, 0); ret != 0 {
        t.Fatalf("handleMessage(wtsSessionUnlock) mengembalikan %d, harap 0", ret)
    }
    select {
    case got := <-events:
        if got {
            t.Fatalf("wtsSessionUnlock seharusnya memicu OnSessionLockChange(false), dapat true")
        }
    case <-time.After(2 * time.Second):
        t.Fatal("timeout menunggu callback wtsSessionUnlock")
    }

    for _, other := range []uintptr{0x1, 0x5, 0x99} {
        if ret := tray.handleMessage(0, wmWTSSessionChange, other, 0); ret != 0 {
            t.Fatalf("handleMessage(%#x) mengembalikan %d, harap 0", other, ret)
        }
    }
    select {
    case got := <-events:
        t.Fatalf("wParam selain lock/unlock seharusnya diabaikan, namun memicu callback(%v)", got)
    case <-time.After(50 * time.Millisecond):
    }

    // Callback nil tidak boleh panic.
    nilTray := &Tray{}
    if ret := nilTray.handleMessage(0, wmWTSSessionChange, wtsSessionLock, 0); ret != 0 {
        t.Fatalf("nilTray handleMessage(wtsSessionLock) mengembalikan %d, harap 0", ret)
    }
    if ret := nilTray.handleMessage(0, wmWTSSessionChange, wtsSessionUnlock, 0); ret != 0 {
        t.Fatalf("nilTray handleMessage(wtsSessionUnlock) mengembalikan %d, harap 0", ret)
    }

    // unregisterSessionNotification harus mereset sessionRegistered secara idempoten.
    tray.unregisterSessionNotification(0)
    if tray.sessionRegistered {
        t.Fatalf("sessionRegistered seharusnya false setelah unregisterSessionNotification")
    }
    tray.unregisterSessionNotification(0)
    if tray.sessionRegistered {
        t.Fatalf("sessionRegistered harus tetap false pada panggilan kedua")
    }
}