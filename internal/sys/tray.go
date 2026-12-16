//go:build windows

package sys

import (
    "encoding/binary"
    "fmt"
    "os"
    "runtime"
    "sync"
    "sync/atomic"
    "syscall"
    "time"
    "unsafe"

    "golang.org/x/sys/windows"
)

const (
    nimAdd    = 0x00000000
    nimModify = 0x00000001
    nimDelete = 0x00000002

    nifMessage = 0x00000001
    nifIcon    = 0x00000002
    nifTip     = 0x00000004

    wmNull             = 0x0000
    wmDestroy          = 0x0002
    wmClose            = 0x0010
    wmCancelMode       = 0x001F
    wmContextMenu      = 0x007B
    wmLButtonUp        = 0x0202
    wmLButtonDblClk    = 0x0203
    wmRButtonUp        = 0x0205
    wmWTSSessionChange = 0x02B1
    wmApp              = 0x8000
    wmTrayCallback     = wmApp + 1

    wtsSessionLock       = 0x7
    wtsSessionUnlock     = 0x8
    notifyForThisSession = 0

    mfString    = 0x00000000
    mfSeparator = 0x00000800

    tpmLeftAlign   = 0x0000
    tpmRightButton = 0x0002
    tpmBottomAlign = 0x0020
    tpmReturnCmd   = 0x0100

    idiApplication    = 32512
    imageIcon         = 1
    lrDefaultColor    = 0x0000
    lrLoadFromFile    = 0x0010
    smCxSmIcon        = 49
    smCySmIcon        = 50
    icoResourceVer    = 0x00030000
    wailsAppIconResID = 3

    menuIDShowWindow   = 1001
    menuIDStartAll     = 1002
    menuIDStopAll      = 1003
    menuIDOpenTerminal = 1004
    menuIDOpenRuntime  = 1005
    menuIDQuit         = 1006

    trayCloseTimeout = 3 * time.Second
)

var (
    kernel32DLL         = windows.NewLazySystemDLL("kernel32.dll")
    user32DLL           = windows.NewLazySystemDLL("user32.dll")
    shell32DLL          = windows.NewLazySystemDLL("shell32.dll")
    wtsapi32DLL         = windows.NewLazySystemDLL("wtsapi32.dll")
    procGetModuleHandle = kernel32DLL.NewProc("GetModuleHandleW")

    procRegisterClassEx        = user32DLL.NewProc("RegisterClassExW")
    procUnregisterClass        = user32DLL.NewProc("UnregisterClassW")
    procCreateWindowEx         = user32DLL.NewProc("CreateWindowExW")
    procDefWindowProc          = user32DLL.NewProc("DefWindowProcW")
    procDestroyWindow          = user32DLL.NewProc("DestroyWindow")
    procGetMessage             = user32DLL.NewProc("GetMessageW")
    procTranslateMessage       = user32DLL.NewProc("TranslateMessage")
    procDispatchMessage        = user32DLL.NewProc("DispatchMessageW")
    procPostMessage            = user32DLL.NewProc("PostMessageW")
    procPostQuitMessage        = user32DLL.NewProc("PostQuitMessage")
    procLoadIcon                 = user32DLL.NewProc("LoadIconW")
    procLoadImage                = user32DLL.NewProc("LoadImageW")
    procCreateIconFromResourceEx = user32DLL.NewProc("CreateIconFromResourceEx")
    procGetSystemMetrics         = user32DLL.NewProc("GetSystemMetrics")
    procDestroyIcon              = user32DLL.NewProc("DestroyIcon")
    procCreatePopupMenu        = user32DLL.NewProc("CreatePopupMenu")
    procAppendMenu             = user32DLL.NewProc("AppendMenuW")
    procDestroyMenu            = user32DLL.NewProc("DestroyMenu")
    procSetForegroundWindow    = user32DLL.NewProc("SetForegroundWindow")
    procGetCursorPos           = user32DLL.NewProc("GetCursorPos")
    procTrackPopupMenu         = user32DLL.NewProc("TrackPopupMenu")
    procRegisterWindowMessage            = user32DLL.NewProc("RegisterWindowMessageW")
    procShellNotifyIcon                  = shell32DLL.NewProc("Shell_NotifyIconW")
    procWTSRegisterSessionNotification   = wtsapi32DLL.NewProc("WTSRegisterSessionNotification")
    procWTSUnRegisterSessionNotification = wtsapi32DLL.NewProc("WTSUnRegisterSessionNotification")

    trayCallbackOnce sync.Once
    trayCallbackPtr  uintptr
    trayClassCounter atomic.Uint64

    trayInstancesMu sync.RWMutex
    trayInstances   = make(map[syscall.Handle]*Tray)
)

type winGUID struct {
    Data1 uint32
    Data2 uint16
    Data3 uint16
    Data4 [8]byte
}

type winPoint struct {
    X int32
    Y int32
}

type winMsg struct {
    HWnd    syscall.Handle
    Message uint32
    WParam  uintptr
    LParam  uintptr
    Time    uint32
    Pt      winPoint
}

type wndClassExW struct {
    CbSize        uint32
    Style         uint32
    LpfnWndProc   uintptr
    CbClsExtra    int32
    CbWndExtra    int32
    HInstance     syscall.Handle
    HIcon         syscall.Handle
    HCursor       syscall.Handle
    HbrBackground syscall.Handle
    LpszMenuName  *uint16
    LpszClassName *uint16
    HIconSm       syscall.Handle
}

type notifyIconDataW struct {
    CbSize           uint32
    HWnd             syscall.Handle
    UID              uint32
    UFlags           uint32
    UCallbackMessage uint32
    HIcon            syscall.Handle
    SzTip            [128]uint16
    DwState          uint32
    DwStateMask      uint32
    SzInfo           [256]uint16
    UVersion         uint32
    SzInfoTitle      [64]uint16
    DwInfoFlags      uint32
    GuidItem         winGUID
    HBalloonIcon     syscall.Handle
}

// TrayConfig mendefinisikan tooltip awal, data/path ikon opsional, dan callback menu klik kanan.
type TrayConfig struct {
    Tooltip             string
    IconData            []byte
    IconPath            string
    OnShowWindow        func()
    OnStartAll          func()
    OnStopAll           func()
    OnOpenTerminal      func()
    OnOpenRuntime       func()
    OnQuit              func()
    OnSessionLockChange func(locked bool)
}

// Tray mengelola ikon System Tray Windows di thread pesan Win32 terpisah
// agar berjalan mulus berdampingan dengan loop utama Wails.
type Tray struct {
    cfg               TrayConfig
    mu                sync.Mutex
    hwnd              syscall.Handle
    hInstance         syscall.Handle
    hIcon             syscall.Handle
    ownsIcon          bool
    nid               notifyIconDataW
    taskbarCreatedMsg uint32
    className         string
    sessionRegistered bool
    closed            bool
    closeOnce         sync.Once
    done              chan struct{}
}

// StartTray menyalakan ikon System Tray pada thread OS terpisah dan menunggu
// hingga ikon terpasang di taskbar Windows sebelum kembali.
func StartTray(cfg TrayConfig) (*Tray, error) {
    if cfg.Tooltip == "" {
        cfg.Tooltip = "HavenAMP - Lingkungan Pengembangan Lokal"
    }

    tray := &Tray{
        cfg:       cfg,
        className: fmt.Sprintf("HavenAMPTrayWindow_%d", trayClassCounter.Add(1)),
        done:      make(chan struct{}),
    }

    readyCh := make(chan error, 1)
    go tray.runMessageLoop(readyCh)

    if err := <-readyCh; err != nil {
        return nil, err
    }
    return tray, nil
}

// UpdateTooltip memperbarui teks tooltip ikon tray saat status layanan berubah.
func (t *Tray) UpdateTooltip(text string) error {
    t.mu.Lock()
    if t.closed || t.hwnd == 0 {
        t.mu.Unlock()
        return nil
    }

    nid := t.nid
    nid.UFlags = nifTip
    copyUTF16(nid.SzTip[:], text)
    t.nid.SzTip = nid.SzTip
    t.mu.Unlock()

    ret, _, callErr := procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
    runtime.KeepAlive(&nid)
    if ret == 0 {
        return fmt.Errorf("gagal memperbarui tooltip System Tray: %w", callErr)
    }
    return nil
}

// Close menghapus ikon dari System Tray dan menutup loop pesan Win32 secara bersih.
func (t *Tray) Close() {
    if t == nil {
        return
    }

    t.closeOnce.Do(func() {
        t.mu.Lock()
        hwnd := t.hwnd
        t.closed = true
        t.mu.Unlock()

        if hwnd != 0 {
            _, _, _ = procPostMessage.Call(uintptr(hwnd), wmCancelMode, 0, 0)
            _, _, _ = procPostMessage.Call(uintptr(hwnd), wmClose, 0, 0)
        }

        timer := time.NewTimer(trayCloseTimeout)
        defer timer.Stop()
        select {
        case <-t.done:
        case <-timer.C:
        }
    })
}

func (t *Tray) runMessageLoop(readyCh chan<- error) {
    // Loop pesan Win32 wajib terikat ke satu thread OS yang sama sepanjang hidup jendela.
    runtime.LockOSThread()
    defer runtime.UnlockOSThread()
    defer close(t.done)

    hInst, _, _ := procGetModuleHandle.Call(0)
    t.hInstance = syscall.Handle(hInst)

    classNamePtr, err := syscall.UTF16PtrFromString(t.className)
    if err != nil {
        readyCh <- err
        return
    }

    wc := wndClassExW{
        CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
        LpfnWndProc:   getTrayWndProcCallback(),
        HInstance:     t.hInstance,
        LpszClassName: classNamePtr,
    }

    atom, _, regErr := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
    if atom == 0 {
        readyCh <- fmt.Errorf("RegisterClassExW gagal: %w", regErr)
        return
    }
    defer func() {
        _, _, _ = procUnregisterClass.Call(uintptr(unsafe.Pointer(classNamePtr)), uintptr(t.hInstance))
    }()

    titlePtr, _ := syscall.UTF16PtrFromString("HavenAMP tray host")
    hwndRaw, _, createErr := procCreateWindowEx.Call(
        0,
        uintptr(unsafe.Pointer(classNamePtr)),
        uintptr(unsafe.Pointer(titlePtr)),
        0,
        0, 0, 0, 0,
        0, 0,
        uintptr(t.hInstance),
        0,
    )
    runtime.KeepAlive(titlePtr)
    if hwndRaw == 0 {
        readyCh <- fmt.Errorf("CreateWindowExW gagal: %w", createErr)
        return
    }

    hwnd := syscall.Handle(hwndRaw)
    hIcon, ownsIcon := loadTrayIcon(t.hInstance, t.cfg.IconData, t.cfg.IconPath)

    taskbarPtr, _ := syscall.UTF16PtrFromString("TaskbarCreated")
    taskbarMsg, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(taskbarPtr)))
    runtime.KeepAlive(taskbarPtr)

    nid := notifyIconDataW{
        CbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
        HWnd:             hwnd,
        UID:              1,
        UFlags:           nifMessage | nifIcon | nifTip,
        UCallbackMessage: wmTrayCallback,
        HIcon:            hIcon,
    }
    copyUTF16(nid.SzTip[:], t.cfg.Tooltip)

    t.mu.Lock()
    t.hwnd = hwnd
    t.hIcon = hIcon
    t.ownsIcon = ownsIcon
    t.nid = nid
    t.taskbarCreatedMsg = uint32(taskbarMsg)
    t.mu.Unlock()

    registerTrayInstance(hwnd, t)

    ret, _, addErr := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
    if ret == 0 {
        unregisterTrayInstance(hwnd)
        _, _, _ = procDestroyWindow.Call(uintptr(hwnd))
        if ownsIcon && hIcon != 0 {
            _, _, _ = procDestroyIcon.Call(uintptr(hIcon))
        }
        readyCh <- fmt.Errorf("Shell_NotifyIconW(NIM_ADD) gagal: %w", addErr)
        return
    }

    if procWTSRegisterSessionNotification.Find() == nil {
        if regRet, _, _ := procWTSRegisterSessionNotification.Call(uintptr(hwnd), notifyForThisSession); regRet != 0 {
            t.mu.Lock()
            t.sessionRegistered = true
            t.mu.Unlock()
        }
    }

    readyCh <- nil

    var msg winMsg
    for {
        res, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
        code := int32(res)
        if code <= 0 {
            break
        }
        _, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
        _, _, _ = procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
    }

    t.unregisterSessionNotification(hwnd)
    unregisterTrayInstance(hwnd)
    if ownsIcon && hIcon != 0 {
        _, _, _ = procDestroyIcon.Call(uintptr(hIcon))
    }
}

func (t *Tray) handleMessage(hwnd syscall.Handle, msg uint32, wParam, lParam uintptr) uintptr {
    if t.taskbarCreatedMsg != 0 && msg == t.taskbarCreatedMsg {
        t.readdIconAfterExplorerRestart()
        return 0
    }

    switch msg {
    case wmTrayCallback:
        switch lParam {
        case wmLButtonUp, wmLButtonDblClk:
            t.dispatchAction(menuIDShowWindow)
        case wmRButtonUp, wmContextMenu:
            t.showContextMenu(hwnd)
        }
        return 0

    case wmWTSSessionChange:
        if fn := t.cfg.OnSessionLockChange; fn != nil {
            switch wParam {
            case wtsSessionLock:
                go fn(true)
            case wtsSessionUnlock:
                go fn(false)
            }
        }
        return 0

    case wmClose:
        t.removeIcon()
        _, _, _ = procDestroyWindow.Call(uintptr(hwnd))
        return 0

    case wmDestroy:
        t.removeIcon()
        t.unregisterSessionNotification(hwnd)
        _, _, _ = procPostQuitMessage.Call(0)
        return 0
    }

    ret, _, _ := procDefWindowProc.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
    return ret
}

func (t *Tray) showContextMenu(hwnd syscall.Handle) {
    menuRaw, _, _ := procCreatePopupMenu.Call()
    if menuRaw == 0 {
        return
    }
    defer func() {
        _, _, _ = procDestroyMenu.Call(menuRaw)
    }()

    appendMenuItem(menuRaw, menuIDShowWindow, "Buka Jendela HavenAMP")
    appendMenuSeparator(menuRaw)
    appendMenuItem(menuRaw, menuIDStartAll, "Start All (Nginx, PHP, MySQL)")
    appendMenuItem(menuRaw, menuIDStopAll, "Stop All")
    appendMenuSeparator(menuRaw)
    appendMenuItem(menuRaw, menuIDOpenTerminal, "Buka Terminal (PATH)")
    appendMenuItem(menuRaw, menuIDOpenRuntime, "Buka Folder Runtime")
    appendMenuSeparator(menuRaw)
    appendMenuItem(menuRaw, menuIDQuit, "Keluar (Hentikan Semua Layanan)")

    var pt winPoint
    _, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

    // Microsoft mensyaratkan SetForegroundWindow sebelum TrackPopupMenu
    // dan PostMessage(WM_NULL) sesudahnya agar menu menutup saat pengguna mengklik area lain.
    _, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
    cmdID, _, _ := procTrackPopupMenu.Call(
        menuRaw,
        tpmLeftAlign|tpmBottomAlign|tpmRightButton|tpmReturnCmd,
        uintptr(pt.X),
        uintptr(pt.Y),
        0,
        uintptr(hwnd),
        0,
    )
    _, _, _ = procPostMessage.Call(uintptr(hwnd), wmNull, 0, 0)

    if cmdID != 0 {
        t.dispatchAction(uint32(cmdID))
    }
}

func (t *Tray) dispatchAction(cmdID uint32) {
    var fn func()
    switch cmdID {
    case menuIDShowWindow:
        fn = t.cfg.OnShowWindow
    case menuIDStartAll:
        fn = t.cfg.OnStartAll
    case menuIDStopAll:
        fn = t.cfg.OnStopAll
    case menuIDOpenTerminal:
        fn = t.cfg.OnOpenTerminal
    case menuIDOpenRuntime:
        fn = t.cfg.OnOpenRuntime
    case menuIDQuit:
        fn = t.cfg.OnQuit
    }
    if fn != nil {
        go fn()
    }
}

func (t *Tray) readdIconAfterExplorerRestart() {
    t.mu.Lock()
    if t.closed || t.hwnd == 0 {
        t.mu.Unlock()
        return
    }
    nid := t.nid
    nid.UFlags = nifMessage | nifIcon | nifTip
    t.mu.Unlock()

    _, _, _ = procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) removeIcon() {
    t.mu.Lock()
    hwnd := t.hwnd
    nid := t.nid
    t.hwnd = 0
    t.closed = true
    t.mu.Unlock()

    if hwnd != 0 {
        _, _, _ = procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
    }
}

func (t *Tray) unregisterSessionNotification(hwnd syscall.Handle) {
    t.mu.Lock()
    registered := t.sessionRegistered
    t.sessionRegistered = false
    t.mu.Unlock()

    if registered && hwnd != 0 && procWTSUnRegisterSessionNotification.Find() == nil {
        _, _, _ = procWTSUnRegisterSessionNotification.Call(uintptr(hwnd))
    }
}

func getTrayWndProcCallback() uintptr {
    trayCallbackOnce.Do(func() {
        trayCallbackPtr = syscall.NewCallback(trayWndProc)
    })
    return trayCallbackPtr
}

// Semua parameter wajib bertipe uintptr agar sesuai kontrak syscall.NewCallback di Windows amd64.
func trayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
    trayInstancesMu.RLock()
    tray := trayInstances[syscall.Handle(hwnd)]
    trayInstancesMu.RUnlock()

    if tray == nil {
        ret, _, _ := procDefWindowProc.Call(hwnd, msg, wParam, lParam)
        return ret
    }
    return tray.handleMessage(syscall.Handle(hwnd), uint32(msg), wParam, lParam)
}

func registerTrayInstance(hwnd syscall.Handle, tray *Tray) {
    trayInstancesMu.Lock()
    trayInstances[hwnd] = tray
    trayInstancesMu.Unlock()
}

func unregisterTrayInstance(hwnd syscall.Handle) {
    trayInstancesMu.Lock()
    delete(trayInstances, hwnd)
    trayInstancesMu.Unlock()
}

func traySmallIconSize() (int, int) {
    cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
    cy, _, _ := procGetSystemMetrics.Call(smCySmIcon)
    w, h := int(cx), int(cy)
    if w <= 0 {
        w = 16
    }
    if h <= 0 {
        h = 16
    }
    return w, h
}

func selectBestICOFrame(data []byte, desiredW, desiredH int) ([]byte, bool) {
    // ICONDIR: reserved(2), type(2 == 1 untuk ICO), count(2)
    if len(data) < 6 {
        return nil, false
    }
    if binary.LittleEndian.Uint16(data[0:2]) != 0 || binary.LittleEndian.Uint16(data[2:4]) != 1 {
        return nil, false
    }
    count := int(binary.LittleEndian.Uint16(data[4:6]))
    if count <= 0 || len(data) < 6+count*16 {
        return nil, false
    }

    bestIdx := -1
    bestScore := int(^uint(0) >> 1)
    bestBPP := -1
    var bestSlice []byte

    for i := 0; i < count; i++ {
        off := 6 + i*16
        w := int(data[off])
        if w == 0 {
            w = 256
        }
        h := int(data[off+1])
        if h == 0 {
            h = 256
        }
        bpp := int(binary.LittleEndian.Uint16(data[off+6 : off+8]))
        size := binary.LittleEndian.Uint32(data[off+8 : off+12])
        imgOff := binary.LittleEndian.Uint32(data[off+12 : off+16])
        if size == 0 || uint64(imgOff)+uint64(size) > uint64(len(data)) {
            continue
        }

        dw := w - desiredW
        if dw < 0 {
            dw = -dw
        }
        dh := h - desiredH
        if dh < 0 {
            dh = -dh
        }
        // Prioritaskan ukuran yang sama atau sedikit lebih besar daripada memperbesar ikon kecil.
        score := (dw + dh) * 2
        if w < desiredW || h < desiredH {
            score++
        }

        if bestIdx == -1 || score < bestScore || (score == bestScore && bpp > bestBPP) {
            bestIdx = i
            bestScore = score
            bestBPP = bpp
            bestSlice = data[imgOff : imgOff+size]
        }
    }

    if bestIdx == -1 || len(bestSlice) == 0 {
        return nil, false
    }
    return bestSlice, true
}

func loadTrayIconFromICOBytes(data []byte) (syscall.Handle, bool) {
    cx, cy := traySmallIconSize()
    frame, ok := selectBestICOFrame(data, cx, cy)
    if !ok {
        return 0, false
    }
    h, _, _ := procCreateIconFromResourceEx.Call(
        uintptr(unsafe.Pointer(&frame[0])),
        uintptr(len(frame)),
        1, // fIcon = TRUE
        icoResourceVer,
        uintptr(cx),
        uintptr(cy),
        lrDefaultColor,
    )
    runtime.KeepAlive(frame)
    if h == 0 {
        return 0, false
    }
    return syscall.Handle(h), true
}

func loadTrayIcon(hInst syscall.Handle, iconData []byte, iconPath string) (syscall.Handle, bool) {
    if h, owns := loadTrayIconFromICOBytes(iconData); h != 0 {
        return h, owns
    }

    cx, cy := traySmallIconSize()
    if iconPath != "" {
        if info, err := os.Stat(iconPath); err == nil && !info.IsDir() {
            if ptr, err := syscall.UTF16PtrFromString(iconPath); err == nil {
                h, _, _ := procLoadImage.Call(
                    0,
                    uintptr(unsafe.Pointer(ptr)),
                    imageIcon,
                    uintptr(cx),
                    uintptr(cy),
                    lrLoadFromFile,
                )
                runtime.KeepAlive(ptr)
                if h != 0 {
                    return syscall.Handle(h), true
                }
            }
        }
    }

    if hInst != 0 {
        h, _, _ := procLoadImage.Call(
            uintptr(hInst),
            uintptr(wailsAppIconResID),
            imageIcon,
            uintptr(cx),
            uintptr(cy),
            lrDefaultColor,
        )
        if h != 0 {
            return syscall.Handle(h), true
        }
    }

    h, _, _ := procLoadIcon.Call(0, idiApplication)
    return syscall.Handle(h), false
}

func appendMenuItem(menu uintptr, id uint32, label string) {
    ptr, err := syscall.UTF16PtrFromString(label)
    if err != nil {
        return
    }
    _, _, _ = procAppendMenu.Call(menu, mfString, uintptr(id), uintptr(unsafe.Pointer(ptr)))
    runtime.KeepAlive(ptr)
}

func appendMenuSeparator(menu uintptr) {
    _, _, _ = procAppendMenu.Call(menu, mfSeparator, 0, 0)
}

func copyUTF16(dst []uint16, src string) {
    if len(dst) == 0 {
        return
    }
    encoded, err := syscall.UTF16FromString(src)
    if err != nil {
        dst[0] = 0
        return
    }
    maxCopy := len(dst) - 1
    if len(encoded) < len(dst) {
        copy(dst, encoded)
        return
    }
    copy(dst[:maxCopy], encoded[:maxCopy])
    dst[maxCopy] = 0
}