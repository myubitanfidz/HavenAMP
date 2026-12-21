//go:build windows

package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// KillOnCloseJob membungkus Windows Job Object dengan flag JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
// agar seluruh proses induk dan anak otomatis berhenti saat handle Job Object ditutup.
type KillOnCloseJob struct {
	mu     sync.Mutex
	handle windows.Handle
}

// JobExitError merepresentasikan kode keluar non-nol dari proses anak di dalam Job Object.
type JobExitError struct {
	PID      int
	ExitCode uint32
}

func (e *JobExitError) Error() string {
	return fmt.Sprintf("exit status %d", e.ExitCode)
}

// JobProcessSpec mengatur parameter pembuatan proses Windows secara atomik di dalam Job Object.
type JobProcessSpec struct {
	Binary          string
	Args            []string
	RawCmdLine      string
	WorkDir         string
	Env             []string
	StdinPipe       bool
	StdoutPipe      bool
	Stdout          io.Writer
	Stderr          io.Writer
	NewProcessGroup bool
}

// JobProcess merepresentasikan proses anak yang lahir dalam keadaan tersuspensi,
// diikat ke KillOnCloseJob via handle langsung sebelum ResumeThread, dan bebas kebocoran handle.
type JobProcess struct {
	pid        int
	job        *KillOnCloseJob
	stdinPipe  *os.File
	stdoutPipe *os.File
	ioWg       sync.WaitGroup
	waitDone   chan struct{}
	waitErr    error
	closeOnce  sync.Once
	closeErr   error
}

// PID mengembalikan ID proses Windows milik proses anak.
func (p *JobProcess) PID() int {
	if p == nil {
		return 0
	}
	return p.pid
}

// StdinPipe mengembalikan writer stdin bila JobProcessSpec.StdinPipe diaktifkan.
func (p *JobProcess) StdinPipe() io.WriteCloser {
	if p == nil || p.stdinPipe == nil {
		return nil
	}
	return p.stdinPipe
}

// StdoutPipe mengembalikan reader stdout bila JobProcessSpec.StdoutPipe diaktifkan.
func (p *JobProcess) StdoutPipe() io.ReadCloser {
	if p == nil || p.stdoutPipe == nil {
		return nil
	}
	return p.stdoutPipe
}

// Done mengembalikan channel yang tertutup setelah proses berhenti dan seluruh pipe internal selesai dibaca.
func (p *JobProcess) Done() <-chan struct{} {
	if p == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return p.waitDone
}

// Wait menunggu proses berhenti penuh dan seluruh output stdout/stderr internal selesai dialirkan.
func (p *JobProcess) Wait() error {
	if p == nil {
		return nil
	}
	<-p.waitDone
	return p.waitErr
}

// Close menutup Job Object secara idempoten (mematikan seluruh pohon proses anggota).
func (p *JobProcess) Close() error {
	if p == nil {
		return nil
	}
	p.closeOnce.Do(func() {
		var stdinErr error
		if p.stdinPipe != nil {
			stdinErr = p.stdinPipe.Close()
		}
		jobErr := p.job.Close()
		p.closeErr = errors.Join(jobErr, stdinErr)
	})
	return p.closeErr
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

	return j.assignProcessHandle(procHandle)
}

func (j *KillOnCloseJob) assignProcessHandle(procHandle windows.Handle) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return errors.New("job object already closed")
	}
	if err := windows.AssignProcessToJobObject(j.handle, procHandle); err != nil {
		return fmt.Errorf("assign process handle to job object: %w", err)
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
	_ = windows.TerminateJobObject(h, 1)
	return windows.CloseHandle(h)
}

// StartCommandInJob men-spawn proses dalam keadaan CREATE_SUSPENDED dengan daftar pewarisan handle eksplisit
// (PROC_THREAD_ATTRIBUTE_HANDLE_LIST), mengikat handle pi.Process langsung ke KillOnCloseJob, lalu ResumeThread.
func StartCommandInJob(ctx context.Context, spec JobProcessSpec) (*JobProcess, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("context canceled before process start: %w", err)
		}
	}
	if isNilWriter(spec.Stdout) {
		spec.Stdout = nil
	}
	if isNilWriter(spec.Stderr) {
		spec.Stderr = nil
	}
	if spec.StdoutPipe && spec.Stdout != nil {
		return nil, errors.New("JobProcessSpec cannot set both StdoutPipe and Stdout")
	}
	if strings.TrimSpace(spec.Binary) == "" {
		return nil, errors.New("JobProcessSpec binary path cannot be empty")
	}

	resolvedBinary, err := resolveBinaryPath(spec.Binary)
	if err != nil {
		return nil, err
	}

	appNamePtr, err := windows.UTF16PtrFromString(resolvedBinary)
	if err != nil {
		return nil, fmt.Errorf("invalid binary path: %w", err)
	}

	cmdLine := spec.RawCmdLine
	if cmdLine == "" {
		fullArgs := make([]string, 0, 1+len(spec.Args))
		fullArgs = append(fullArgs, resolvedBinary)
		fullArgs = append(fullArgs, spec.Args...)
		cmdLine = windows.ComposeCommandLine(fullArgs)
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return nil, fmt.Errorf("invalid command line: %w", err)
	}

	var dirPtr *uint16
	if trimmedDir := strings.TrimSpace(spec.WorkDir); trimmedDir != "" {
		dirPtr, err = windows.UTF16PtrFromString(trimmedDir)
		if err != nil {
			return nil, fmt.Errorf("invalid workDir: %w", err)
		}
	}

	envPtr, envBlock, err := createUTF16EnvBlock(spec.Env)
	if err != nil {
		return nil, fmt.Errorf("build unicode environment block: %w", err)
	}

	job, err := NewKillOnCloseJob()
	if err != nil {
		return nil, err
	}

	type pipeCopyTask struct {
		reader *os.File
		dst    io.Writer
	}
	var (
		childHandlesToClose []windows.Handle
		parentFilesToClose  []*os.File
		copyTasks           []pipeCopyTask
		stdinPipe           *os.File
		stdoutPipe          *os.File
		stdIn               windows.Handle
		stdOut              windows.Handle
		stdErr              windows.Handle
		nulWriteHandle      windows.Handle
	)

	closeChildHandles := func() {
		for _, h := range childHandlesToClose {
			if h != 0 && h != windows.InvalidHandle {
				_ = windows.CloseHandle(h)
			}
		}
		childHandlesToClose = nil
	}
	closeParentFiles := func() {
		for _, f := range parentFilesToClose {
			if f != nil {
				_ = f.Close()
			}
		}
		parentFilesToClose = nil
	}
	cleanupAll := func() {
		closeChildHandles()
		closeParentFiles()
		_ = job.Close()
	}

	getNulWrite := func() (windows.Handle, error) {
		if nulWriteHandle != 0 {
			return nulWriteHandle, nil
		}
		h, openErr := openInheritableNul(windows.GENERIC_WRITE)
		if openErr != nil {
			return 0, openErr
		}
		nulWriteHandle = h
		childHandlesToClose = append(childHandlesToClose, h)
		return h, nil
	}

	// 1. Stdin handle
	if spec.StdinPipe {
		childR, parentW, pipeErr := createChildInheritablePipe(true)
		if pipeErr != nil {
			cleanupAll()
			return nil, fmt.Errorf("create stdin pipe: %w", pipeErr)
		}
		stdIn = childR
		stdinPipe = parentW
		childHandlesToClose = append(childHandlesToClose, childR)
		parentFilesToClose = append(parentFilesToClose, parentW)
	} else {
		h, openErr := openInheritableNul(windows.GENERIC_READ)
		if openErr != nil {
			cleanupAll()
			return nil, fmt.Errorf("open NUL stdin: %w", openErr)
		}
		stdIn = h
		childHandlesToClose = append(childHandlesToClose, h)
	}

	// 2. Stdout & Stderr handles
	attachWriter := func(w io.Writer) (windows.Handle, error) {
		if w == nil {
			return getNulWrite()
		}
		if f, ok := w.(*os.File); ok {
			dup, dupErr := duplicateInheritableHandle(windows.Handle(f.Fd()))
			if dupErr != nil {
				return 0, fmt.Errorf("duplicate file handle for child output: %w", dupErr)
			}
			childHandlesToClose = append(childHandlesToClose, dup)
			return dup, nil
		}
		childW, parentR, pipeErr := createChildInheritablePipe(false)
		if pipeErr != nil {
			return 0, fmt.Errorf("create output pipe: %w", pipeErr)
		}
		childHandlesToClose = append(childHandlesToClose, childW)
		parentFilesToClose = append(parentFilesToClose, parentR)
		copyTasks = append(copyTasks, pipeCopyTask{reader: parentR, dst: w})
		return childW, nil
	}

	if !spec.StdoutPipe && spec.Stdout != nil && spec.Stderr != nil && sameWriter(spec.Stdout, spec.Stderr) {
		sharedOut, attachErr := attachWriter(spec.Stdout)
		if attachErr != nil {
			cleanupAll()
			return nil, attachErr
		}
		stdOut = sharedOut
		stdErr = sharedOut
	} else {
		if spec.StdoutPipe {
			childW, parentR, pipeErr := createChildInheritablePipe(false)
			if pipeErr != nil {
				cleanupAll()
				return nil, fmt.Errorf("create stdout pipe: %w", pipeErr)
			}
			stdOut = childW
			stdoutPipe = parentR
			childHandlesToClose = append(childHandlesToClose, childW)
			parentFilesToClose = append(parentFilesToClose, parentR)
		} else {
			h, attachErr := attachWriter(spec.Stdout)
			if attachErr != nil {
				cleanupAll()
				return nil, attachErr
			}
			stdOut = h
		}

		h, attachErr := attachWriter(spec.Stderr)
		if attachErr != nil {
			cleanupAll()
			return nil, attachErr
		}
		stdErr = h
	}

	// Deduplicate inheritable child handles for PROC_THREAD_ATTRIBUTE_HANDLE_LIST.
	handleList := uniqueValidHandles(stdIn, stdOut, stdErr)
	if len(handleList) == 0 {
		cleanupAll()
		return nil, errors.New("no inheritable standard handles prepared")
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		cleanupAll()
		return nil, fmt.Errorf("initialize proc thread attribute list: %w", err)
	}
	defer attrList.Delete()

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(&handleList[0])

	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handleList[0]),
		uintptr(len(handleList))*unsafe.Sizeof(handleList[0]),
	); err != nil {
		cleanupAll()
		return nil, fmt.Errorf("update PROC_THREAD_ATTRIBUTE_HANDLE_LIST: %w", err)
	}

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW
	si.StartupInfo.ShowWindow = windows.SW_HIDE
	si.StartupInfo.StdInput = stdIn
	si.StartupInfo.StdOutput = stdOut
	si.StartupInfo.StdErr = stdErr
	si.ProcThreadAttributeList = attrList.List()

	creationFlags := uint32(
		windows.CREATE_SUSPENDED |
			windows.CREATE_NO_WINDOW |
			windows.EXTENDED_STARTUPINFO_PRESENT |
			windows.CREATE_UNICODE_ENVIRONMENT,
	)
	if spec.NewProcessGroup {
		creationFlags |= windows.CREATE_NEW_PROCESS_GROUP
	}

	var pi windows.ProcessInformation
	createErr := windows.CreateProcess(
		appNamePtr,
		cmdLinePtr,
		nil,
		nil,
		true,
		creationFlags,
		envPtr,
		dirPtr,
		&si.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(attrList)
	runtime.KeepAlive(handleList)
	runtime.KeepAlive(&si)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(appNamePtr)
	runtime.KeepAlive(cmdLinePtr)
	runtime.KeepAlive(dirPtr)

	// Tutup seluruh handle sisi anak di proses induk segera setelah CreateProcessW selesai
	// agar EOF pipe terdeteksi normal ketika proses anak berhenti.
	closeChildHandles()

	if createErr != nil {
		cleanupAll()
		return nil, fmt.Errorf("create suspended process %q: %w", spec.Binary, createErr)
	}

	// Ikat langsung handle pi.Process ke Job Object sebelum 1 instruksi user-mode pun dijalankan.
	if err := job.assignProcessHandle(pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupAll()
		return nil, fmt.Errorf("assign suspended process PID %d to job object: %w", pi.ProcessId, err)
	}

	prevSuspendCount, resumeErr := windows.ResumeThread(pi.Thread)
	_ = windows.CloseHandle(pi.Thread)
	if resumeErr != nil || prevSuspendCount == 0xFFFFFFFF {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		cleanupAll()
		if resumeErr == nil {
			resumeErr = errors.New("ResumeThread returned 0xFFFFFFFF")
		}
		return nil, fmt.Errorf("resume process PID %d: %w", pi.ProcessId, resumeErr)
	}

	proc := &JobProcess{
		pid:        int(pi.ProcessId),
		job:        job,
		stdinPipe:  stdinPipe,
		stdoutPipe: stdoutPipe,
		waitDone:   make(chan struct{}),
	}

	for _, task := range copyTasks {
		proc.ioWg.Add(1)
		go func(r *os.File, dst io.Writer) {
			defer proc.ioWg.Done()
			defer func() {
				_ = r.Close()
			}()
			_, _ = io.Copy(dst, r)
		}(task.reader, task.dst)
	}

	go func(hProcess windows.Handle) {
		event, waitErr := windows.WaitForSingleObject(hProcess, windows.INFINITE)
		var exitCode uint32
		var codeErr error
		if waitErr == nil && event == windows.WAIT_OBJECT_0 {
			codeErr = windows.GetExitCodeProcess(hProcess, &exitCode)
		}
		_ = windows.CloseHandle(hProcess)

		proc.ioWg.Wait()
		_ = proc.job.Close()

		switch {
		case waitErr != nil:
			proc.waitErr = fmt.Errorf("wait process PID %d: %w", proc.pid, waitErr)
		case event != windows.WAIT_OBJECT_0:
			proc.waitErr = fmt.Errorf("wait process PID %d unexpected status 0x%x", proc.pid, event)
		case codeErr != nil:
			proc.waitErr = fmt.Errorf("get exit code PID %d: %w", proc.pid, codeErr)
		case exitCode != 0:
			proc.waitErr = &JobExitError{PID: proc.pid, ExitCode: exitCode}
		}
		close(proc.waitDone)
	}(pi.Process)

	if ctx != nil && ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = proc.Close()
			case <-proc.waitDone:
			}
		}()
	}

	return proc, nil
}

func openInheritableNul(access uint32) (windows.Handle, error) {
	nulPtr, err := windows.UTF16PtrFromString("NUL")
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	h, err := windows.CreateFile(
		nulPtr,
		access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&sa,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return 0, err
	}
	return h, nil
}

func duplicateInheritableHandle(src windows.Handle) (windows.Handle, error) {
	cur := windows.CurrentProcess()
	var dup windows.Handle
	if err := windows.DuplicateHandle(cur, src, cur, &dup, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return 0, err
	}
	return dup, nil
}

func createChildInheritablePipe(childIsRead bool) (windows.Handle, *os.File, error) {
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 0); err != nil {
		return 0, nil, err
	}
	var childH, parentH windows.Handle
	var name string
	if childIsRead {
		childH, parentH, name = r, w, "|1"
	} else {
		childH, parentH, name = w, r, "|0"
	}
	if err := windows.SetHandleInformation(childH, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = windows.CloseHandle(r)
		_ = windows.CloseHandle(w)
		return 0, nil, err
	}
	return childH, os.NewFile(uintptr(parentH), name), nil
}

func uniqueValidHandles(handles ...windows.Handle) []windows.Handle {
	out := make([]windows.Handle, 0, len(handles))
	for _, h := range handles {
		if h == 0 || h == windows.InvalidHandle {
			continue
		}
		dup := false
		for _, existing := range out {
			if existing == h {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, h)
		}
	}
	return out
}

func isNilWriter(w io.Writer) bool {
	if w == nil {
		return true
	}
	rv := reflect.ValueOf(w)
	return rv.Kind() == reflect.Ptr && rv.IsNil()
}

func sameWriter(a, b io.Writer) bool {
	if a == nil || b == nil {
		return false
	}
	ra := reflect.ValueOf(a)
	rb := reflect.ValueOf(b)
	return ra.Kind() == reflect.Ptr && rb.Kind() == reflect.Ptr &&
		ra.Type() == rb.Type() && ra.Pointer() == rb.Pointer()
}

func createUTF16EnvBlock(env []string) (*uint16, []uint16, error) {
	if len(env) == 0 {
		return nil, nil, nil
	}

	type envItem struct {
		upperKey string
		entry    string
	}
	dedup := make(map[string]int, len(env))
	items := make([]envItem, 0, len(env))

	for _, entry := range env {
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, nil, errors.New("environment entry contains NUL byte")
		}
		eqIdx := -1
		if strings.HasPrefix(entry, "=") {
			if next := strings.IndexByte(entry[1:], '='); next > 0 {
				eqIdx = next + 1
			}
		} else {
			eqIdx = strings.IndexByte(entry, '=')
		}
		if eqIdx <= 0 {
			continue
		}
		upperKey := strings.ToUpper(entry[:eqIdx])
		if pos, exists := dedup[upperKey]; exists {
			items[pos].entry = entry
		} else {
			dedup[upperKey] = len(items)
			items = append(items, envItem{upperKey: upperKey, entry: entry})
		}
	}

	if len(items) == 0 {
		block := []uint16{0, 0}
		return &block[0], block, nil
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].upperKey < items[j].upperKey
	})

	var block []uint16
	for _, it := range items {
		block = append(block, utf16.Encode([]rune(it.entry))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return &block[0], block, nil
}
