//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"havenamp/internal/drivers"
)

func TestHelperLogcatExitProcess(t *testing.T) {
	rawCode := os.Getenv("HAVENAMP_LOGCAT_TEST_EXIT_CODE")
	if rawCode == "" {
		return
	}
	code, err := strconv.Atoi(rawCode)
	if err != nil {
		os.Exit(2)
	}
	os.Exit(code)
}

func logcatExitErrorWithCode(t *testing.T, code int) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperLogcatExitProcess$")
	cmd.Env = append(os.Environ(), "HAVENAMP_LOGCAT_TEST_EXIT_CODE="+strconv.Itoa(code))
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != code {
		t.Fatalf("expected *exec.ExitError code %d, got %v", code, err)
	}
	return err
}

type fakeLogcatStream struct {
	pr        *io.PipeReader
	pw        *io.PipeWriter
	closeOnce sync.Once
	closed    atomic.Bool
	waited    atomic.Bool
	waitErr   error
}

func newFakeLogcatStream() *fakeLogcatStream {
	pr, pw := io.Pipe()
	return &fakeLogcatStream{pr: pr, pw: pw}
}

func (f *fakeLogcatStream) ReadCloser() io.ReadCloser {
	return f.pr
}

func (f *fakeLogcatStream) Close() error {
	f.closeOnce.Do(func() {
		f.closed.Store(true)
		_ = f.pw.Close()
		_ = f.pr.Close()
	})
	return nil
}

func (f *fakeLogcatStream) Wait() error {
	f.waited.Store(true)
	return f.waitErr
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func TestAppLogcatStartSnapshotFilterClearStop(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return "4242\n", nil
	}

	var activeStream *fakeLogcatStream
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		if serial != "USB123" || pid != 4242 {
			t.Fatalf("unexpected stream args: serial=%q pid=%d", serial, pid)
		}
		activeStream = newFakeLogcatStream()
		return activeStream, nil
	}

	startSnap := app.StartAppLogcat("USB123", "com.example.demo")
	if !startSnap.Running || startSnap.PID != 4242 || startSnap.ApplicationID != "com.example.demo" || startSnap.Error != "" {
		t.Fatalf("unexpected start snapshot: %+v", startSnap)
	}

	_, _ = io.WriteString(activeStream.pw,
		"12-20 08:54:18.100  4242  4242 I App: boot ok\n"+
			"12-20 08:54:18.200  4242  4242 W App: slow io\n"+
			"12-20 08:54:18.300  4242  4242 E App: boom: bad state\n",
	)

	waitForCondition(t, 2*time.Second, func() bool {
		return app.GetAppLogcatSnapshot("all").TotalBuffered == 3
	}, "3 logcat entries buffered")

	allSnap := app.GetAppLogcatSnapshot("all")
	if !allSnap.Running || len(allSnap.Entries) != 3 || allSnap.LevelFilter != drivers.LogcatFilterAll {
		t.Fatalf("unexpected all snapshot: %+v", allSnap)
	}
	warnSnap := app.GetAppLogcatSnapshot("warn")
	if len(warnSnap.Entries) != 2 || warnSnap.TotalBuffered != 3 || warnSnap.LevelFilter != drivers.LogcatFilterWarn {
		t.Fatalf("unexpected warn snapshot: %+v", warnSnap)
	}
	errSnap := app.GetAppLogcatSnapshot("error")
	if len(errSnap.Entries) != 1 || errSnap.Entries[0].Message != "boom: bad state" {
		t.Fatalf("unexpected error snapshot: %+v", errSnap)
	}
	badSnap := app.GetAppLogcatSnapshot("debug")
	if badSnap.Error == "" || badSnap.Entries == nil || len(badSnap.Entries) != 0 || badSnap.LevelFilter != drivers.LogcatFilterAll {
		t.Fatalf("unexpected invalid filter snapshot: %+v", badSnap)
	}

	if res := app.ClearAppLogcat(); !res.Success {
		t.Fatalf("ClearAppLogcat failed: %+v", res)
	}
	afterClear := app.GetAppLogcatSnapshot("all")
	if afterClear.TotalBuffered != 0 || len(afterClear.Entries) != 0 || !afterClear.Running {
		t.Fatalf("unexpected snapshot after clear: %+v", afterClear)
	}

	_, _ = io.WriteString(activeStream.pw, "12-20 08:54:19.000  4242  4242 I App: after clear\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return app.GetAppLogcatSnapshot("all").TotalBuffered == 1
	}, "entry buffered after clear")

	if res := app.StopAppLogcat(); !res.Success {
		t.Fatalf("StopAppLogcat failed: %+v", res)
	}
	if !activeStream.closed.Load() || !activeStream.waited.Load() {
		t.Fatalf("expected stream closed and waited, closed=%v waited=%v", activeStream.closed.Load(), activeStream.waited.Load())
	}
	// Buffered entries remain inspectable after stopping.
	afterStop := app.GetAppLogcatSnapshot("all")
	if afterStop.Running || afterStop.TotalBuffered != 1 || afterStop.Error != "" {
		t.Fatalf("unexpected snapshot after stop: %+v", afterStop)
	}
	// Stop is idempotent.
	if res := app.StopAppLogcat(); !res.Success {
		t.Fatalf("second StopAppLogcat failed: %+v", res)
	}
}

func TestAppLogcatAppNotRunningAndValidation(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	exit1 := logcatExitErrorWithCode(t, 1)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return "", exit1
	}

	snap := app.StartAppLogcat("USB123", "com.example.missing")
	if snap.Running || !snap.AppNotRunning || snap.Error == "" || snap.Entries == nil {
		t.Fatalf("expected AppNotRunning snapshot, got %+v", snap)
	}

	badSerial := app.StartAppLogcat("-bad-serial", "com.example.demo")
	if badSerial.Running || badSerial.Error == "" || badSerial.Entries == nil {
		t.Fatalf("expected invalid serial rejection, got %+v", badSerial)
	}
	badApp := app.StartAppLogcat("USB123", "bad app id")
	if badApp.Running || badApp.Error == "" || badApp.Entries == nil {
		t.Fatalf("expected invalid appID rejection, got %+v", badApp)
	}
}

func TestAppLogcatRestartAutoStopsPriorSession(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	pid := "1001"
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return pid + "\n", nil
	}

	var streams []*fakeLogcatStream
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		s := newFakeLogcatStream()
		streams = append(streams, s)
		return s, nil
	}

	first := app.StartAppLogcat("USB123", "com.example.one")
	if !first.Running || len(streams) != 1 {
		t.Fatalf("first start failed: %+v", first)
	}

	pid = "2002"
	second := app.StartAppLogcat("USB123", "com.example.two")
	if !second.Running || second.PID != 2002 || len(streams) != 2 {
		t.Fatalf("second start failed: %+v", second)
	}
	if !streams[0].closed.Load() || !streams[0].waited.Load() {
		t.Fatalf("expected first stream stopped before second started")
	}

	if res := app.StopAppLogcat(); !res.Success {
		t.Fatalf("StopAppLogcat failed: %+v", res)
	}
	if !streams[1].closed.Load() || !streams[1].waited.Load() {
		t.Fatalf("expected second stream stopped")
	}
}

func TestAppLogcatShutdownCleansUpStream(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return "5555\n", nil
	}
	s := newFakeLogcatStream()
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		return s, nil
	}

	start := app.StartAppLogcat("USB123", "com.example.shutdown")
	if !start.Running {
		t.Fatalf("StartAppLogcat failed: %+v", start)
	}

	app.logcatMu.Lock()
	done := app.logcatSession.done
	app.logcatMu.Unlock()

	app.shutdown(context.Background())

	if !s.closed.Load() || !s.waited.Load() {
		t.Fatalf("expected stream closed and waited during shutdown")
	}
	select {
	case <-done:
	default:
		t.Fatal("expected reader goroutine exited on shutdown")
	}
}

func TestAppLogcatQuittingRaceGuard(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return "7777\n", nil
	}
	s := newFakeLogcatStream()
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		// Simulate shutdown setting quitting after StartAppLogcat passed its initial guard.
		app.quitting.Store(true)
		return s, nil
	}

	snap := app.StartAppLogcat("USB123", "com.example.race")
	if snap.Running || snap.Error == "" {
		t.Fatalf("expected stopped error snapshot when quitting flipped mid-start, got %+v", snap)
	}
	if !s.closed.Load() || !s.waited.Load() {
		t.Fatalf("expected stream closed & waited immediately on quitting race")
	}
	app.logcatMu.Lock()
	active := app.logcatSession
	app.logcatMu.Unlock()
	if active != nil {
		t.Fatalf("expected nil active session, got %+v", active)
	}
}

func TestAppLogcatLongLineTruncatedAndDrained(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return "3333\n", nil
	}
	s := newFakeLogcatStream()
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		return s, nil
	}

	start := app.StartAppLogcat("USB123", "com.example.huge")
	if !start.Running {
		t.Fatalf("StartAppLogcat failed: %+v", start)
	}
	defer app.StopAppLogcat()

	huge := "12-20 08:54:18.100  3333  3333 I Huge: " + strings.Repeat("A", 80*1024) + "\n"
	next := "12-20 08:54:18.200  3333  3333 I App: after huge line\n"
	go func() {
		_, _ = io.WriteString(s.pw, huge+next)
	}()

	waitForCondition(t, 2*time.Second, func() bool {
		return app.GetAppLogcatSnapshot("all").TotalBuffered == 2
	}, "huge line truncated and subsequent line buffered")

	snap := app.GetAppLogcatSnapshot("all")
	if !snap.Running || snap.Error != "" {
		t.Fatalf("stream should remain healthy after >64KB line, got %+v", snap)
	}
	if !utf8.ValidString(snap.Entries[0].Message) || !strings.HasSuffix(snap.Entries[0].Message, "...") {
		t.Fatalf("expected truncated valid UTF-8 message with ellipsis, got len=%d", len(snap.Entries[0].Message))
	}
	if snap.Entries[1].Tag != "App" || snap.Entries[1].Message != "after huge line" {
		t.Fatalf("subsequent line corrupted: %+v", snap.Entries[1])
	}
}

func TestAppLogcatStopWhileResolvingPIDCancelsStart(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	resolving := make(chan struct{})
	var resolveCanceled atomic.Bool
	var streamStarted atomic.Bool

	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		close(resolving)
		<-ctx.Done()
		resolveCanceled.Store(true)
		return "", ctx.Err()
	}
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		streamStarted.Store(true)
		return newFakeLogcatStream(), nil
	}

	done := make(chan AppLogcatSnapshot, 1)
	go func() {
		done <- app.StartAppLogcat("USB123", "com.example.slow")
	}()

	<-resolving
	res := app.StopAppLogcat()
	if !res.Success {
		t.Fatalf("StopAppLogcat failed: %+v", res)
	}

	select {
	case snap := <-done:
		if snap.Running {
			t.Fatalf("expected canceled start snapshot, got %+v", snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StartAppLogcat did not return after StopAppLogcat canceled ResolveAppPID")
	}

	if !resolveCanceled.Load() {
		t.Fatal("expected ResolveAppPID context canceled")
	}
	if streamStarted.Load() {
		t.Fatal("startStreamFn must not be called after cancellation")
	}
	app.logcatMu.Lock()
	active := app.logcatSession
	startCancel := app.logcatStartCancel
	app.logcatMu.Unlock()
	if active != nil || startCancel != nil {
		t.Fatalf("expected nil session and startCancel, got session=%v cancelNil=%v", active, startCancel == nil)
	}
}

func TestAppLogcatFailedRestartClearsPriorSnapshot(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	exit1 := logcatExitErrorWithCode(t, 1)
	var failNext atomic.Bool
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		if failNext.Load() {
			return "", exit1
		}
		return "4444\n", nil
	}

	s := newFakeLogcatStream()
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		return s, nil
	}

	first := app.StartAppLogcat("USB123", "com.example.old")
	if !first.Running {
		t.Fatalf("first start failed: %+v", first)
	}
	_, _ = io.WriteString(s.pw, "12-20 08:54:18.100  4444  4444 I Old: secret old line\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return app.GetAppLogcatSnapshot("all").TotalBuffered == 1
	}, "old app entry buffered")

	failNext.Store(true)
	second := app.StartAppLogcat("USB123", "com.example.missing")
	if second.Running || !second.AppNotRunning {
		t.Fatalf("expected AppNotRunning for second app, got %+v", second)
	}
	if !s.closed.Load() || !s.waited.Load() {
		t.Fatal("expected prior stream stopped")
	}
	snap := app.GetAppLogcatSnapshot("all")
	if snap.TotalBuffered != 0 || len(snap.Entries) != 0 || snap.ApplicationID != "" || snap.Running {
		t.Fatalf("stale entries leaked after failed restart: %+v", snap)
	}
}

func TestAppLogcatSupersededStartDoesNotOverwriteNewerSession(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		appID := args[len(args)-1]
		if appID == "com.example.one" {
			return "1111\n", nil
		}
		return "2222\n", nil
	}

	firstEnteredStream := make(chan struct{})
	releaseFirst := make(chan struct{})
	streamOne := newFakeLogcatStream()
	streamTwo := newFakeLogcatStream()

	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		if pid == 1111 {
			close(firstEnteredStream)
			<-releaseFirst
			return streamOne, nil
		}
		return streamTwo, nil
	}

	firstDone := make(chan AppLogcatSnapshot, 1)
	go func() {
		firstDone <- app.StartAppLogcat("USB123", "com.example.one")
	}()

	<-firstEnteredStream
	second := app.StartAppLogcat("USB123", "com.example.two")
	if !second.Running || second.PID != 2222 || second.ApplicationID != "com.example.two" {
		t.Fatalf("second start failed: %+v", second)
	}

	close(releaseFirst)
	select {
	case first := <-firstDone:
		if first.Running {
			t.Fatalf("superseded start should return stopped snapshot, got %+v", first)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("superseded StartAppLogcat did not exit")
	}

	if !streamOne.closed.Load() || !streamOne.waited.Load() {
		t.Fatalf("expected superseded stream closed & waited, closed=%v waited=%v", streamOne.closed.Load(), streamOne.waited.Load())
	}
	if streamTwo.closed.Load() {
		t.Fatal("newer active stream must remain open")
	}

	snap := app.GetAppLogcatSnapshot("all")
	if !snap.Running || snap.PID != 2222 || snap.ApplicationID != "com.example.two" {
		t.Fatalf("newer session overwritten: %+v", snap)
	}

	if res := app.StopAppLogcat(); !res.Success {
		t.Fatalf("StopAppLogcat failed: %+v", res)
	}
	if !streamTwo.closed.Load() || !streamTwo.waited.Load() {
		t.Fatal("expected newer stream closed on stop")
	}
}

func TestLogcatReaderClampsOverlongLineBeforeStringAlloc(t *testing.T) {
	hugeLine := "12-20 08:54:18.100  3333  3333 I Huge: " + strings.Repeat("Z", 128*1024) + "\n"
	nextLine := "12-20 08:54:18.200  3333  3333 I Next: clean tail\n"

	var received []string
	if err := readClampedLogcatStream(strings.NewReader(hugeLine+nextLine), func(line string) {
		received = append(received, line)
	}); err != nil {
		t.Fatalf("readClampedLogcatStream failed: %v", err)
	}
	if len(received) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(received))
	}
	if len(received[0]) > logcatMaxRawCopyBytes {
		t.Fatalf("overlong line was not clamped before string alloc: len=%d max=%d", len(received[0]), logcatMaxRawCopyBytes)
	}
	if received[1] != nextLine {
		t.Fatalf("subsequent line after huge drain mismatch: got %q want %q", received[1], nextLine)
	}
}

type hangingWaitLogcatStream struct {
	*fakeLogcatStream
	releaseWait chan struct{}
}

func (h *hangingWaitLogcatStream) Wait() error {
	h.waited.Store(true)
	<-h.releaseWait
	return nil
}

func TestLogcatCancelDoesNotHang(t *testing.T) {
	origTimeout := logcatCancelWaitTimeout
	logcatCancelWaitTimeout = 80 * time.Millisecond
	defer func() { logcatCancelWaitTimeout = origTimeout }()

	app, runner, _ := newTestMobileApp(t)
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return "7777\n", nil
	}

	releaseWait := make(chan struct{})
	defer close(releaseWait)
	hungStream := &hangingWaitLogcatStream{
		fakeLogcatStream: newFakeLogcatStream(),
		releaseWait:      releaseWait,
	}

	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		// Trigger quitting right before attaching session so cancel path invokes waitLogcatStreamWithTimeout.
		app.quitting.Store(true)
		return hungStream, nil
	}

	start := time.Now()
	snap := app.StartAppLogcat("USB123", "com.example.hang")
	elapsed := time.Since(start)
	if snap.Running {
		t.Fatalf("expected stopped snapshot on cancel, got %+v", snap)
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("StartAppLogcat cancel path hung waiting on stream.Wait(): %v", elapsed)
	}
	if !hungStream.closed.Load() || !hungStream.waited.Load() {
		t.Fatalf("expected stream closed and Wait invoked: closed=%v waited=%v", hungStream.closed.Load(), hungStream.waited.Load())
	}
}

func TestAppLogcatDetectsPIDRestartOnEOF(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)
	var currentPID atomic.Int32
	currentPID.Store(4100)

	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		return strconv.Itoa(int(currentPID.Load())) + "\n", nil
	}

	s := newFakeLogcatStream()
	app.startLogcatStreamFn = func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error) {
		return s, nil
	}

	startSnap := app.StartAppLogcat("USB123", "com.example.restarted")
	if !startSnap.Running || startSnap.PID != 4100 {
		t.Fatalf("unexpected start snapshot: %+v", startSnap)
	}

	// Simulate app restart to a new PID followed by normal logcat EOF.
	currentPID.Store(5200)
	_ = s.pw.Close()

	waitForCondition(t, 2*time.Second, func() bool {
		snap := app.GetAppLogcatSnapshot("all")
		return !snap.Running && strings.Contains(snap.Error, "5200")
	}, "PID restart message in AppLogcatSnapshot.Error")

	snap := app.GetAppLogcatSnapshot("all")
	if !strings.Contains(snap.Error, "4100") || !strings.Contains(snap.Error, "5200") {
		t.Fatalf("expected PID change details in Error, got %q", snap.Error)
	}
}
