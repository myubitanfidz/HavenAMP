//go:build windows

package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestJobProcessHelperSubprocess(t *testing.T) {
	mode := os.Getenv("HAVENAMP_JOB_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "spawn_grandchild":
		selfExe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		cmd := exec.Command(selfExe, "-test.run=^TestJobProcessHelperSubprocess$")
		cmd.Env = append(os.Environ(), "HAVENAMP_JOB_HELPER_MODE=grandchild_sleep")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		_, _ = fmt.Fprintf(os.Stdout, "GRANDCHILD=%d\n", cmd.Process.Pid)
		_ = os.Stdout.Sync()
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "grandchild_sleep":
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "fast_exit_err":
		_, _ = os.Stderr.WriteString("fast-exit-stderr-sentinel\n")
		_ = os.Stderr.Sync()
		os.Exit(1)

	case "graceful_wait":
		sentinelPath := os.Getenv("HAVENAMP_GRACEFUL_SENTINEL")
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if sentinelPath != "" {
				if _, err := os.Stat(sentinelPath); err == nil {
					os.Exit(0)
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		os.Exit(4)
	}
}

func currentProcessHandleCount(t *testing.T) uint32 {
	t.Helper()
	procGetHandleCount := kernel32MemDLL.NewProc("GetProcessHandleCount")
	var count uint32
	if r, _, _ := procGetHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&count))); r == 0 {
		t.Fatal("GetProcessHandleCount failed")
	}
	return count
}

func TestStartCommandInJobStressNoOrphans(t *testing.T) {
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	env := append(os.Environ(), "HAVENAMP_JOB_HELPER_MODE=spawn_grandchild")

	runOnce := func() (int, int) {
		proc, err := StartCommandInJob(context.Background(), JobProcessSpec{
			Binary:     selfExe,
			Args:       []string{"-test.run=^TestJobProcessHelperSubprocess$"},
			Env:        env,
			StdoutPipe: true,
		})
		if err != nil {
			t.Fatalf("StartCommandInJob: %v", err)
		}
		parentPID := proc.PID()
		stdout := proc.StdoutPipe()

		type gcResult struct {
			pid int
			err error
		}
		gcCh := make(chan gcResult, 1)
		go func() {
			scanner := bufio.NewScanner(stdout)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if strings.HasPrefix(line, "GRANDCHILD=") {
					pid, convErr := strconv.Atoi(strings.TrimPrefix(line, "GRANDCHILD="))
					gcCh <- gcResult{pid: pid, err: convErr}
					return
				}
			}
			gcCh <- gcResult{err: errors.New("grandchild PID not observed")}
		}()

		var gcPID int
		select {
		case res := <-gcCh:
			if res.err != nil || res.pid <= 0 {
				_ = proc.Close()
				_ = stdout.Close()
				_ = proc.Wait()
				t.Fatalf("read grandchild PID failed: %+v", res)
			}
			gcPID = res.pid
		case <-time.After(10 * time.Second):
			_ = proc.Close()
			_ = stdout.Close()
			_ = proc.Wait()
			t.Fatal("timed out waiting for grandchild PID")
		}

		if err := proc.Close(); err != nil {
			t.Fatalf("proc.Close: %v", err)
		}
		_ = stdout.Close()
		_ = proc.Wait()
		return parentPID, gcPID
	}

	// Warm up 2 iterations before measuring handle count baseline.
	for i := 0; i < 2; i++ {
		runOnce()
	}
	handlesBefore := currentProcessHandleCount(t)

	const iterations = 50
	trackedPIDs := make([]int, 0, iterations*2)
	for i := 0; i < iterations; i++ {
		pPID, gcPID := runOnce()
		trackedPIDs = append(trackedPIDs, pPID, gcPID)
	}

	// Verify via CreateToolhelp32Snapshot that 0 parent or grandchild processes remain alive.
	procs, err := snapshotProcessNames()
	if err != nil {
		t.Fatalf("snapshotProcessNames: %v", err)
	}
	selfBase := filepath.Base(selfExe)
	for _, pid := range trackedPIDs {
		if exe, alive := procs[pid]; alive && strings.EqualFold(exe, selfBase) {
			t.Fatalf("orphan test process survived job.Close(): PID=%d (%s)", pid, exe)
		}
	}

	// Verify 0 Win32 handle leaks across 50 iterations.
	handlesAfter := currentProcessHandleCount(t)
	if handlesAfter > handlesBefore+10 {
		t.Fatalf("Win32 handle leak detected across %d iterations: before=%d after=%d", iterations, handlesBefore, handlesAfter)
	}
}

func TestStartCommandInJobFastExitPreservesStderr(t *testing.T) {
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	env := append(os.Environ(), "HAVENAMP_JOB_HELPER_MODE=fast_exit_err")

	for i := 0; i < 10; i++ {
		var stderrBuf bytes.Buffer
		proc, err := StartCommandInJob(context.Background(), JobProcessSpec{
			Binary: selfExe,
			Args:   []string{"-test.run=^TestJobProcessHelperSubprocess$"},
			Env:    env,
			Stderr: &stderrBuf,
		})
		if err != nil {
			t.Fatalf("iter %d: StartCommandInJob failed on fast-exit process: %v", i, err)
		}
		waitErr := proc.Wait()
		var exitErr *JobExitError
		if !errors.As(waitErr, &exitErr) || exitErr.ExitCode != 1 {
			t.Fatalf("iter %d: expected JobExitError(1), got %v", i, waitErr)
		}
		if !strings.Contains(stderrBuf.String(), "fast-exit-stderr-sentinel") {
			t.Fatalf("iter %d: fast-exit stderr lost, got %q", i, stderrBuf.String())
		}
	}
}

func TestCreateUTF16EnvBlockAndContextCancel(t *testing.T) {
	if _, _, err := createUTF16EnvBlock([]string{"BAD=a\x00b"}); err == nil {
		t.Fatal("expected NUL env value rejected")
	}

	ptr, block, err := createUTF16EnvBlock([]string{"z_key=1", "A_KEY=first", "a_key=second", "=C:=C:\\"})
	if err != nil || ptr == nil || len(block) < 4 {
		t.Fatalf("createUTF16EnvBlock failed: ptr=%v len=%d err=%v", ptr, len(block), err)
	}
	if block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatalf("expected double-NUL terminator, tail=%v", block[len(block)-2:])
	}

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	proc, err := StartCommandInJob(ctx, JobProcessSpec{
		Binary: selfExe,
		Args:   []string{"-test.run=^TestJobProcessHelperSubprocess$"},
		Env:    append(os.Environ(), "HAVENAMP_JOB_HELPER_MODE=grandchild_sleep"),
	})
	if err != nil {
		t.Fatalf("StartCommandInJob(ctx): %v", err)
	}
	if err := proc.Wait(); err == nil {
		t.Fatal("expected non-nil wait error after context timeout killed Job")
	}
}

func TestProcessManagerJobObjectKillsChildrenOnClose(t *testing.T) {
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	selfBase := filepath.Base(selfExe)

	t.Run("kills parent and grandchild via Job Object on Stop", func(t *testing.T) {
		tmp := t.TempDir()
		pm, err := NewProcessManager(filepath.Join(tmp, "pids.json"))
		if err != nil {
			t.Fatalf("NewProcessManager: %v", err)
		}

		logPath := filepath.Join(tmp, "svc.log")
		info, err := pm.Start(ProcessSpec{
			ID:         "job-svc",
			BinaryPath: selfExe,
			Args:       []string{"-test.run=^TestJobProcessHelperSubprocess$"},
			Env:        []string{"HAVENAMP_JOB_HELPER_MODE=spawn_grandchild"},
			LogPath:    logPath,
		})
		if err != nil {
			t.Fatalf("pm.Start: %v", err)
		}
		t.Cleanup(func() { _ = pm.Stop("job-svc", 5*time.Second) })

		var gcPID int
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			raw, readErr := os.ReadFile(logPath)
			if readErr == nil {
				for _, line := range strings.Split(string(raw), "\n") {
					trimmed := strings.TrimSpace(line)
					if strings.HasPrefix(trimmed, "GRANDCHILD=") {
						gcPID, _ = strconv.Atoi(strings.TrimPrefix(trimmed, "GRANDCHILD="))
						break
					}
				}
			}
			if gcPID > 0 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if gcPID <= 0 {
			t.Fatal("grandchild PID was not written to service log")
		}

		beforeProcs, err := snapshotProcessNames()
		if err != nil {
			t.Fatalf("snapshotProcessNames before: %v", err)
		}
		if _, ok := beforeProcs[gcPID]; !ok {
			t.Fatalf("expected grandchild PID %d alive before Stop", gcPID)
		}

		if err := pm.Stop("job-svc", 5*time.Second); err != nil {
			t.Fatalf("pm.Stop: %v", err)
		}

		afterProcs, err := snapshotProcessNames()
		if err != nil {
			t.Fatalf("snapshotProcessNames after: %v", err)
		}
		for _, pid := range []int{info.PID, gcPID} {
			if exe, alive := afterProcs[pid]; alive && strings.EqualFold(exe, selfBase) {
				t.Fatalf("expected PID %d (%s) terminated by ProcessManager Job Object", pid, exe)
			}
		}
	})

	t.Run("graceful exit completes cleanly before Job close", func(t *testing.T) {
		tmp := t.TempDir()
		pm, err := NewProcessManager(filepath.Join(tmp, "pids.json"))
		if err != nil {
			t.Fatalf("NewProcessManager: %v", err)
		}

		sentinel := filepath.Join(tmp, "stop.signal")
		if _, err := pm.Start(ProcessSpec{
			ID:         "graceful-svc",
			BinaryPath: selfExe,
			Args:       []string{"-test.run=^TestJobProcessHelperSubprocess$"},
			Env: []string{
				"HAVENAMP_JOB_HELPER_MODE=graceful_wait",
				"HAVENAMP_GRACEFUL_SENTINEL=" + sentinel,
			},
		}); err != nil {
			t.Fatalf("pm.Start(graceful): %v", err)
		}
		t.Cleanup(func() { _ = pm.Stop("graceful-svc", 5*time.Second) })

		// Trigger graceful exit BEFORE calling pm.Stop (simulating mysqladmin shutdown / nginx -s quit).
		if err := os.WriteFile(sentinel, []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}

		deadline := time.Now().Add(5 * time.Second)
		for pm.Status("graceful-svc").Running && time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
		}
		st := pm.Status("graceful-svc")
		if st.Running || st.LastError != "" {
			t.Fatalf("expected clean graceful exit without error, got %+v", st)
		}
		if err := pm.Stop("graceful-svc", 5*time.Second); err != nil {
			t.Fatalf("pm.Stop after graceful exit should succeed, got: %v", err)
		}
	})
}
