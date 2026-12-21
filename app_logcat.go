//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"havenamp/internal/drivers"
)

const (
	logcatPIDResolveTimeout = 8 * time.Second
	logcatPIDRecheckTimeout = 2 * time.Second
	logcatStopWaitTimeout   = 3 * time.Second
	logcatMaxRawCopyBytes   = drivers.LogcatMaxLineBytes + 256
	logcatAppNotRunningMsg  = "Aplikasi belum berjalan di perangkat. Buka aplikasi terlebih dahulu lalu coba lagi."
	logcatQuittingMsg       = "Aplikasi sedang ditutup."
	logcatStartCanceledMsg  = "Operasi mulai logcat dibatalkan."
)

var logcatCancelWaitTimeout = logcatStopWaitTimeout

// AppLogcatSnapshot represents the on-demand logcat stream state and filtered ring buffer entries.
type AppLogcatSnapshot struct {
	Running       bool                  `json:"running"`
	Serial        string                `json:"serial,omitempty"`
	ApplicationID string                `json:"applicationId,omitempty"`
	PID           int                   `json:"pid,omitempty"`
	LevelFilter   string                `json:"levelFilter"`
	Entries       []drivers.LogcatEntry `json:"entries"`
	TotalBuffered int                   `json:"totalBuffered"`
	DroppedCount  uint64                `json:"droppedCount"`
	AppNotRunning bool                  `json:"appNotRunning,omitempty"`
	Error         string                `json:"error,omitempty"`
	StartedAt     string                `json:"startedAt,omitempty"`
}

type appLogcatSession struct {
	serial    string
	appID     string
	pid       int
	startedAt string
	buf       *drivers.BoundedLogcatBuffer
	cancel    context.CancelFunc
	stream    drivers.LogcatStream
	done      chan struct{}
	running   bool
	stopping  bool
	lastErr   string
}

func emptyLogcatSnapshot(filter, errMsg string) AppLogcatSnapshot {
	if filter == "" {
		filter = drivers.LogcatFilterAll
	}
	return AppLogcatSnapshot{
		LevelFilter: filter,
		Entries:     []drivers.LogcatEntry{},
		Error:       errMsg,
	}
}

func waitLogcatStreamWithTimeout(stream drivers.LogcatStream, timeout time.Duration) error {
	if stream == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() {
		done <- stream.Wait()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return context.DeadlineExceeded
	}
}

func readClampedLogcatStream(r io.Reader, onLine func(string)) error {
	reader := bufio.NewReaderSize(r, drivers.LogcatScannerMaxTokenBytes)
	for {
		frag, err := reader.ReadSlice('\n')
		if len(frag) > 0 {
			copySlice := frag
			if len(copySlice) > logcatMaxRawCopyBytes {
				copySlice = copySlice[:logcatMaxRawCopyBytes]
			}
			line := string(copySlice)
			if err == bufio.ErrBufferFull {
				for err == bufio.ErrBufferFull {
					_, err = reader.ReadSlice('\n')
				}
			}
			if onLine != nil {
				onLine(line)
			}
		}
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
}

func stopLogcatHandle(cancel context.CancelFunc, stream drivers.LogcatStream, done <-chan struct{}) {
	if cancel != nil {
		cancel()
	}
	if stream != nil {
		_ = stream.Close()
	}
	if done != nil {
		timer := time.NewTimer(logcatStopWaitTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

func (a *App) stopLogcatSession() bool {
	a.logcatMu.Lock()
	a.logcatStartGen++
	startCancel := a.logcatStartCancel
	a.logcatStartCancel = nil

	s := a.logcatSession
	if s == nil {
		a.logcatMu.Unlock()
		if startCancel != nil {
			startCancel()
			return true
		}
		return false
	}

	wasRunning := s.running
	s.stopping = true
	s.running = false
	cancel := s.cancel
	stream := s.stream
	done := s.done
	a.logcatMu.Unlock()

	if startCancel != nil {
		startCancel()
	}
	if wasRunning {
		stopLogcatHandle(cancel, stream, done)
		return true
	}
	stopLogcatHandle(nil, nil, done)
	return startCancel != nil
}

func (a *App) stopAppLogcatSession() {
	a.stopLogcatSession()
}

// StartAppLogcat resolves the running PID for appID on serial and starts a single bounded logcat stream.
func (a *App) StartAppLogcat(serial string, appID string) AppLogcatSnapshot {
	if a.quitting.Load() {
		return emptyLogcatSnapshot(drivers.LogcatFilterAll, logcatQuittingMsg)
	}

	validSerial, err := drivers.ValidateADBSerial(serial)
	if err != nil {
		return emptyLogcatSnapshot(drivers.LogcatFilterAll, err.Error())
	}
	validAppID, err := drivers.ValidateApplicationID(appID)
	if err != nil {
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, err.Error())
		snap.Serial = validSerial
		return snap
	}

	s, err := a.snapshot()
	if err != nil {
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, err.Error())
		snap.Serial = validSerial
		snap.ApplicationID = validAppID
		return snap
	}

	baseCtx := snapshotContext(s)

	a.logcatMu.Lock()
	if a.quitting.Load() {
		a.logcatMu.Unlock()
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, logcatQuittingMsg)
		snap.Serial = validSerial
		snap.ApplicationID = validAppID
		return snap
	}
	a.logcatStartGen++
	myGen := a.logcatStartGen
	prevStartCancel := a.logcatStartCancel
	startCtx, startCancel := context.WithCancel(baseCtx)
	a.logcatStartCancel = startCancel

	prev := a.logcatSession
	a.logcatSession = nil
	var prevCancel context.CancelFunc
	var prevStream drivers.LogcatStream
	var prevDone chan struct{}
	if prev != nil {
		prevWasRunning := prev.running
		prev.stopping = true
		prev.running = false
		if prevWasRunning {
			prevCancel = prev.cancel
			prevStream = prev.stream
		}
		prevDone = prev.done
	}
	a.logcatMu.Unlock()

	if prevStartCancel != nil {
		prevStartCancel()
	}
	if prev != nil {
		stopLogcatHandle(prevCancel, prevStream, prevDone)
	}

	clearStartCancel := func() {
		a.logcatMu.Lock()
		if a.logcatStartGen == myGen {
			a.logcatStartCancel = nil
		}
		a.logcatMu.Unlock()
		startCancel()
	}
	isSuperseded := func() bool {
		if a.quitting.Load() || startCtx.Err() != nil {
			return true
		}
		a.logcatMu.Lock()
		stale := a.logcatStartGen != myGen
		a.logcatMu.Unlock()
		return stale
	}
	canceledSnapshot := func() AppLogcatSnapshot {
		msg := logcatStartCanceledMsg
		if a.quitting.Load() {
			msg = logcatQuittingMsg
		}
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, msg)
		snap.Serial = validSerial
		snap.ApplicationID = validAppID
		return snap
	}

	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if !tools.ADBFound || tools.ADBPath == "" {
		clearStartCancel()
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, "adb.exe not found; configure Android SDK path")
		snap.Serial = validSerial
		snap.ApplicationID = validAppID
		return snap
	}

	if isSuperseded() {
		clearStartCancel()
		return canceledSnapshot()
	}

	resolveCtx, resolveCancel := context.WithTimeout(startCtx, logcatPIDResolveTimeout)
	pid, err := mgr.ResolveAppPID(resolveCtx, tools, validSerial, validAppID)
	resolveCancel()

	if isSuperseded() {
		clearStartCancel()
		return canceledSnapshot()
	}
	if err != nil {
		clearStartCancel()
		if errors.Is(err, drivers.ErrAppNotRunning) {
			snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, logcatAppNotRunningMsg)
			snap.Serial = validSerial
			snap.ApplicationID = validAppID
			snap.AppNotRunning = true
			return snap
		}
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, err.Error())
		snap.Serial = validSerial
		snap.ApplicationID = validAppID
		return snap
	}

	startStreamFn := s.startLogcatStreamFn
	if startStreamFn == nil {
		startStreamFn = drivers.StartADBLogcatStream
	}
	stream, err := startStreamFn(startCtx, tools.ADBPath, validSerial, pid)
	if err != nil {
		clearStartCancel()
		snap := emptyLogcatSnapshot(drivers.LogcatFilterAll, err.Error())
		snap.Serial = validSerial
		snap.ApplicationID = validAppID
		snap.PID = pid
		return snap
	}

	startedAt := time.Now().UTC().Format(time.RFC3339)
	session := &appLogcatSession{
		serial:    validSerial,
		appID:     validAppID,
		pid:       pid,
		startedAt: startedAt,
		buf:       drivers.NewBoundedLogcatBuffer(drivers.LogcatMaxEntries, drivers.LogcatMaxBytes),
		cancel:    startCancel,
		stream:    stream,
		done:      make(chan struct{}),
		running:   true,
	}

	a.logcatMu.Lock()
	if a.quitting.Load() || myGen != a.logcatStartGen || startCtx.Err() != nil {
		if myGen == a.logcatStartGen {
			a.logcatStartCancel = nil
		}
		a.logcatMu.Unlock()
		startCancel()
		_ = stream.Close()
		_ = waitLogcatStreamWithTimeout(stream, logcatCancelWaitTimeout)
		return canceledSnapshot()
	}
	a.logcatStartCancel = nil
	a.logcatSession = session
	a.logcatMu.Unlock()

	go func() {
		defer close(session.done)
		defer startCancel()
		readErr := readClampedLogcatStream(stream.ReadCloser(), func(line string) {
			session.buf.AppendLine(line)
		})
		_ = stream.Close()
		waitErr := waitLogcatStreamWithTimeout(stream, logcatCancelWaitTimeout)

		a.logcatMu.Lock()
		wasStopping := session.stopping
		a.logcatMu.Unlock()

		var finalErr string
		if !wasStopping {
			if readErr != nil {
				finalErr = readErr.Error()
			} else if waitErr != nil {
				finalErr = waitErr.Error()
			} else if !a.quitting.Load() {
				recheckCtx, recheckCancel := context.WithTimeout(a.lifecycleContext(), logcatPIDRecheckTimeout)
				newPID, recheckErr := mgr.ResolveAppPID(recheckCtx, tools, validSerial, validAppID)
				recheckCancel()
				if recheckErr == nil && newPID > 0 && newPID != pid {
					finalErr = fmt.Sprintf("Aplikasi dimulai ulang dengan PID baru (%d -> %d). Klik Start untuk menyambung ulang.", pid, newPID)
				}
			}
		}

		a.logcatMu.Lock()
		session.running = false
		if !session.stopping && finalErr != "" {
			session.lastErr = finalErr
		}
		a.logcatMu.Unlock()
	}()

	return AppLogcatSnapshot{
		Running:       true,
		Serial:        validSerial,
		ApplicationID: validAppID,
		PID:           pid,
		LevelFilter:   drivers.LogcatFilterAll,
		Entries:       []drivers.LogcatEntry{},
		StartedAt:     startedAt,
	}
}

// StopAppLogcat stops the active logcat stream while preserving buffered entries for inspection.
func (a *App) StopAppLogcat() ActionResult {
	if !a.stopLogcatSession() {
		return ActionResult{Success: true, Message: "Logcat sudah berhenti."}
	}
	return ActionResult{Success: true, Message: "Logcat dihentikan."}
}

// GetAppLogcatSnapshot returns a pure in-memory filtered view of the current logcat ring buffer.
func (a *App) GetAppLogcatSnapshot(levelFilter string) AppLogcatSnapshot {
	normFilter, err := drivers.NormalizeLogcatFilter(levelFilter)
	if err != nil {
		return emptyLogcatSnapshot(drivers.LogcatFilterAll, err.Error())
	}

	a.logcatMu.Lock()
	session := a.logcatSession
	if session == nil {
		a.logcatMu.Unlock()
		return emptyLogcatSnapshot(normFilter, "")
	}
	running := session.running
	serial := session.serial
	appID := session.appID
	pid := session.pid
	startedAt := session.startedAt
	lastErr := session.lastErr
	buf := session.buf
	a.logcatMu.Unlock()

	bufSnap, _ := buf.Snapshot(normFilter)
	return AppLogcatSnapshot{
		Running:       running,
		Serial:        serial,
		ApplicationID: appID,
		PID:           pid,
		LevelFilter:   bufSnap.LevelFilter,
		Entries:       bufSnap.Entries,
		TotalBuffered: bufSnap.TotalBuffered,
		DroppedCount:  bufSnap.DroppedCount,
		Error:         lastErr,
		StartedAt:     startedAt,
	}
}

// ClearAppLogcat clears the in-memory logcat ring buffer idempotently.
func (a *App) ClearAppLogcat() ActionResult {
	a.logcatMu.Lock()
	session := a.logcatSession
	var buf *drivers.BoundedLogcatBuffer
	if session != nil {
		buf = session.buf
	}
	a.logcatMu.Unlock()

	if buf != nil {
		buf.Clear()
	}
	return ActionResult{Success: true, Message: "Logcat dibersihkan."}
}
