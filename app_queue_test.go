//go:build windows

package main

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"havenamp/internal/core"
)

type bufferedQueueWorkerProc struct {
	pid       int
	tail      *core.RingBuffer
	doneCh    chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	waitErr   error
}

func newBufferedQueueWorkerProc(pid int) *bufferedQueueWorkerProc {
	return &bufferedQueueWorkerProc{
		pid:    pid,
		tail:   core.NewRingBuffer(queueWorkerMaxOutputBytes),
		doneCh: make(chan struct{}),
	}
}

func (p *bufferedQueueWorkerProc) PID() int { return p.pid }

func (p *bufferedQueueWorkerProc) Wait() error {
	<-p.doneCh
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr
}

func (p *bufferedQueueWorkerProc) Stop() error {
	p.closeOnce.Do(func() { close(p.doneCh) })
	return nil
}

func (p *bufferedQueueWorkerProc) Fail(err error) {
	p.mu.Lock()
	p.waitErr = err
	p.mu.Unlock()
	p.closeOnce.Do(func() { close(p.doneCh) })
}

func (p *bufferedQueueWorkerProc) TailOutput() string {
	return p.tail.TailSummary(queueWorkerMaxOutputLines)
}

func TestQueueWorkerLiveAndCrashLastOutput(t *testing.T) {
	mgr := newQueueWorkerManager()
	var activeProc *bufferedQueueWorkerProc
	startFn := func(spec queueWorkerSpec) (queueWorkerProcess, error) {
		activeProc = newBufferedQueueWorkerProc(5150)
		return activeProc, nil
	}

	spec := queueWorkerSpec{ProjectID: "proj-q", PHPVersion: "php-8.3"}
	st, already, err := mgr.Start(spec, startFn, 20*time.Millisecond)
	if err != nil || already || !st.Running {
		t.Fatalf("Start failed: st=%+v already=%v err=%v", st, already, err)
	}

	// Write more than 4 KB to prove ring buffer drops oldest bytes while keeping tail.
	if _, err := activeProc.tail.Write([]byte(strings.Repeat("a", queueWorkerMaxOutputBytes+600) + "\nPROCESSING App\\Jobs\\SendMail\n")); err != nil {
		t.Fatal(err)
	}
	live := mgr.Statuses()["proj-q"]
	if !live.Running {
		t.Fatalf("expected worker running, got %+v", live)
	}
	if len(live.LastOutput) > queueWorkerMaxOutputBytes {
		t.Fatalf("live LastOutput exceeded 4KB cap: len=%d", len(live.LastOutput))
	}
	if !strings.Contains(live.LastOutput, `PROCESSING App\Jobs\SendMail`) {
		t.Fatalf("expected live LastOutput to contain latest marker, got %q", live.LastOutput)
	}

	// Explicit Stop clears LastOutput and leaves status map empty.
	stopped, err := mgr.Stop("proj-q", time.Second)
	if err != nil || !stopped {
		t.Fatalf("Stop failed: stopped=%v err=%v", stopped, err)
	}
	if after := mgr.Statuses(); len(after) != 0 {
		t.Fatalf("expected empty statuses after Stop, got %+v", after)
	}

	// Crash retains LastOutput and LastError after unexpected exit.
	crashProc := newBufferedQueueWorkerProc(5151)
	_, _, err = mgr.Start(spec, func(queueWorkerSpec) (queueWorkerProcess, error) {
		if _, wErr := crashProc.tail.Write([]byte("FATAL: redis connection refused\n")); wErr != nil {
			t.Fatal(wErr)
		}
		crashProc.Fail(errors.New("exit status 1"))
		return crashProc, nil
	}, 500*time.Millisecond)
	if err == nil {
		t.Fatal("expected Start to report early exit failure")
	}

	crashed := mgr.Statuses()["proj-q"]
	if crashed.Running {
		t.Fatalf("crashed worker must not be running: %+v", crashed)
	}
	if !strings.Contains(crashed.LastOutput, "redis connection refused") || !strings.Contains(crashed.LastError, "exit status 1") {
		t.Fatalf("expected crash LastOutput and LastError retained, got %+v", crashed)
	}

	// Stop on already-stopped worker clears retained LastOutput/LastError.
	if _, err := mgr.Stop("proj-q", time.Second); err != nil {
		t.Fatalf("Stop cleanup failed: %v", err)
	}
	if after := mgr.Statuses(); len(after) != 0 {
		t.Fatalf("expected empty statuses after cleanup Stop, got %+v", after)
	}

	// Clean exit-0 with stdout must NOT populate LastError.
	cleanProc := newBufferedQueueWorkerProc(5152)
	_, _, err = mgr.Start(spec, func(queueWorkerSpec) (queueWorkerProcess, error) {
		if _, wErr := cleanProc.tail.Write([]byte("Processed job cleanly\n")); wErr != nil {
			t.Fatal(wErr)
		}
		_ = cleanProc.Stop()
		return cleanProc, nil
	}, 200*time.Millisecond)
	if err == nil {
		t.Fatal("expected Start to report immediate exit even with exit code 0")
	}
	if st := mgr.Statuses()["proj-q"]; st.LastError != "" || st.LastOutput != "" {
		t.Fatalf("clean exit-0 stdout must not be recorded as crash error: %+v", st)
	}
}
