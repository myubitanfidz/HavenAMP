//go:build windows

package core

import (
	"context"
	"errors"
	"fmt"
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
	defaultElevatedExpiry        = 30 * time.Second
	seeMaskNoCloseProcess uint32 = 0x00000040
	seeMaskNoAsync        uint32 = 0x00000100
	coinitApartment              = uintptr(0x2)
	coinitDisableOLE1DDE         = uintptr(0x4)
	waitPollSliceMs       uint32 = 50
)

var (
	uacModShell32          = windows.NewLazySystemDLL("shell32.dll")
	uacProcShellExecuteExW = uacModShell32.NewProc("ShellExecuteExW")
	uacModOle32            = windows.NewLazySystemDLL("ole32.dll")
	uacProcCoInitializeEx  = uacModOle32.NewProc("CoInitializeEx")
	uacProcCoUninitialize  = uacModOle32.NewProc("CoUninitialize")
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

// RunElevatedProcess menjalankan executable dengan elevasi UAC melalui ShellExecuteExW("runas")
// dan menunggu hingga proses selesai atau konteks berakhir.
// Catatan UIPI Windows: proses pemanggil non-elevasi (Medium Integrity) ditolak
// ERROR_ACCESS_DENIED bila mencoba TerminateProcess terhadap proses berelevasi (High Integrity),
// sehingga biner helper seperti havenamp-hosts.exe wajib menegakkan batas waktu internal (-timeout).
func RunElevatedProcess(ctx context.Context, exePath, rawParams, workDir, label string) error {
	if strings.TrimSpace(label) == "" {
		label = "proses elevasi"
	}
	if strings.TrimSpace(workDir) == "" {
		workDir = filepath.Dir(exePath)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, defaultElevatedExpiry)
		defer cancel()
	}
	if err := runCtx.Err(); err != nil {
		return err
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(rawParams)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return err
	}

	type launchResult struct {
		handle windows.Handle
		err    error
	}
	launchCh := make(chan launchResult, 1)
	go func() {
		h, launchErr := launchElevatedProcess(verbPtr, filePtr, paramsPtr, dirPtr, label)
		launchCh <- launchResult{handle: h, err: launchErr}
	}()

	select {
	case res := <-launchCh:
		if res.err != nil {
			return res.err
		}
		defer func() {
			_ = windows.CloseHandle(res.handle)
		}()
		return waitProcessHandle(runCtx, res.handle, label)

	case <-runCtx.Done():
		go func() {
			res := <-launchCh
			if res.err == nil && res.handle != 0 {
				_ = windows.CloseHandle(res.handle)
			}
		}()
		return fmt.Errorf("elevasi UAC %s melebihi batas waktu: %w", label, runCtx.Err())
	}
}

func launchElevatedProcess(verbPtr, filePtr, paramsPtr, dirPtr *uint16, label string) (windows.Handle, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := uacProcCoInitializeEx.Call(0, coinitApartment|coinitDisableOLE1DDE)
	if hr == 0 || hr == 1 {
		defer func() {
			_, _, _ = uacProcCoUninitialize.Call()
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

	r1, _, callErr := uacProcShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(filePtr)
	runtime.KeepAlive(paramsPtr)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(&sei)

	if r1 == 0 {
		mapped := mapWin32UACError(callErr)
		if errors.Is(mapped, ErrUACCancelled) {
			return 0, ErrUACCancelled
		}
		return 0, fmt.Errorf("ShellExecuteExW gagal menjalankan %s: %w", label, mapped)
	}
	if sei.hProcess == 0 {
		return 0, fmt.Errorf("ShellExecuteExW berhasil menjalankan %s tetapi handle proses kosong", label)
	}
	return sei.hProcess, nil
}

func waitProcessHandle(ctx context.Context, handle windows.Handle, label string) error {
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("menunggu proses elevasi %s dibatalkan: %w", label, err)
		}

		sliceMs := waitPollSliceMs
		if deadline, ok := ctx.Deadline(); ok {
			rem := time.Until(deadline)
			if rem <= 0 {
				return fmt.Errorf("menunggu proses elevasi %s melebihi batas waktu: %w", label, context.DeadlineExceeded)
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
				return fmt.Errorf("gagal membaca exit code %s: %w", label, err)
			}
			if exitCode == uacCancelledCode {
				return ErrUACCancelled
			}
			if exitCode != 0 {
				return fmt.Errorf("%s gagal dijalankan dengan exit code %d", label, exitCode)
			}
			return nil

		case uint32(windows.WAIT_TIMEOUT):
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("menunggu proses elevasi %s melebihi batas waktu: %w", label, err)
			}

		default:
			if waitErr != nil {
				return fmt.Errorf("WaitForSingleObject %s gagal (status 0x%x): %w", label, event, waitErr)
			}
			return fmt.Errorf("WaitForSingleObject %s gagal (status 0x%x)", label, event)
		}
	}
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
