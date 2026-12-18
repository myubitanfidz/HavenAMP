//go:build windows

package core

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// KillOnCloseJob membungkus Windows Job Object dengan flag JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
// agar seluruh proses induk dan anak otomatis berhenti saat handle Job Object ditutup.
type KillOnCloseJob struct {
	mu     sync.Mutex
	handle windows.Handle
}

// NewKillOnCloseJob membuat Windows Job Object baru yang mematikan semua proses anggota saat Close.
func NewKillOnCloseJob() (*KillOnCloseJob, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create job object: %w", err)
	}

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		handle,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("set job object kill-on-close limit: %w", err)
	}

	return &KillOnCloseJob{handle: handle}, nil
}

// AssignPID mengikat proses target ke Job Object menggunakan hak akses minimal yang diperlukan.
func (j *KillOnCloseJob) AssignPID(pid int) error {
	if j == nil {
		return errors.New("job object is nil")
	}
	if pid < minKillablePID {
		return fmt.Errorf("refusing to assign protected Windows PID %d to job object", pid)
	}

	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open process %d for job assignment: %w", pid, err)
	}
	defer func() {
		_ = windows.CloseHandle(procHandle)
	}()

	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return errors.New("job object already closed")
	}
	if err := windows.AssignProcessToJobObject(j.handle, procHandle); err != nil {
		return fmt.Errorf("assign process %d to job object: %w", pid, err)
	}
	return nil
}

// Close menutup handle Job Object secara idempoten sehingga seluruh pohon proses anggota ikut mati.
func (j *KillOnCloseJob) Close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	h := j.handle
	j.handle = 0
	j.mu.Unlock()

	if h == 0 {
		return nil
	}
	return windows.CloseHandle(h)
}
