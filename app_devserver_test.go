//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/vhost"
)

type fakeDevServerProcess struct {
	pid        int
	waitErr    error
	tail       string
	done       chan struct{}
	stopOnce   sync.Once
	stopCalled atomic.Bool
	waitDone   atomic.Bool
}

func newFakeDevServerProcess(pid int, tail string, waitErr error, exitImmediately bool) *fakeDevServerProcess {
	p := &fakeDevServerProcess{
		pid:     pid,
		tail:    tail,
		waitErr: waitErr,
		done:    make(chan struct{}),
	}
	if exitImmediately {
		close(p.done)
	}
	return p
}

func (p *fakeDevServerProcess) PID() int { return p.pid }

func (p *fakeDevServerProcess) Wait() error {
	<-p.done
	p.waitDone.Store(true)
	return p.waitErr
}

func (p *fakeDevServerProcess) Stop() error {
	p.stopCalled.Store(true)
	p.stopOnce.Do(func() {
		select {
		case <-p.done:
		default:
			close(p.done)
		}
	})
	return nil
}

func (p *fakeDevServerProcess) TailOutput() string { return p.tail }

func makeDevServerApp(t *testing.T) (*App, string) {
	t.Helper()
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	app.runHostsHelper = func(context.Context, string, string, []string) error {
		return vhost.ErrUACCancelled
	}
	fakeBinDir := filepath.Join(baseDir, "bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	npmCmd := filepath.Join(fakeBinDir, "npm.cmd")
	if err := os.WriteFile(npmCmd, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.lookPathDevServerFn = func(name string) (string, error) {
		if name == "npm.cmd" {
			return npmCmd, nil
		}
		return "", errors.New("not found")
	}
	return app, baseDir
}

func makeNodeProxyDir(t *testing.T, baseDir, name string) string {
	t.Helper()
	dir := filepath.Join(baseDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"dev":"vite"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDevServerStatusesAndToggleLifecycle(t *testing.T) {
	app, baseDir := makeDevServerApp(t)

	// PHP project should never appear in dev server statuses or be allowed to toggle.
	phpDir := filepath.Join(baseDir, "php-app")
	if err := os.MkdirAll(filepath.Join(phpDir, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(phpDir, "public", "index.php"), []byte("<?php echo 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	phpProj, err := app.registry.Add(phpDir, "")
	if err != nil {
		t.Fatal(err)
	}

	proxyDir := makeNodeProxyDir(t, baseDir, "web-app")
	proxyProj, err := app.registry.AddProxy(proxyDir, "", 5173, app.cfg.Ports.HTTP, app.cfg.Ports.HTTPS)
	if err != nil {
		t.Fatal(err)
	}

	unsupportedDir := filepath.Join(baseDir, "empty-proxy")
	if err := os.MkdirAll(unsupportedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unsupportedProj, err := app.registry.AddProxy(unsupportedDir, "", 5174, app.cfg.Ports.HTTP, app.cfg.Ports.HTTPS)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var starts int
	var lastSpec devServerSpec
	var proc *fakeDevServerProcess
	app.startDevServerFn = func(spec devServerSpec) (devServerProcess, error) {
		mu.Lock()
		defer mu.Unlock()
		starts++
		lastSpec = spec
		proc = newFakeDevServerProcess(4242, "", nil, false)
		return proc, nil
	}

	// Status map contains proxy projects only.
	statuses := app.GetProjectDevServerStatuses()
	if _, exists := statuses[phpProj.ID]; exists {
		t.Fatalf("PHP project must not appear in GetProjectDevServerStatuses: %+v", statuses)
	}
	if st := statuses[proxyProj.ID]; !st.Supported || st.Runtime != "node" || st.CommandLabel != "npm run dev" || st.Running {
		t.Fatalf("unexpected proxy preset status: %+v", st)
	}
	if st := statuses[unsupportedProj.ID]; st.Supported || st.Reason == "" {
		t.Fatalf("expected unsupported status with reason: %+v", st)
	}

	// Reject PHP project and unsupported preset.
	if res := app.ToggleProjectDevServer(phpProj.ID, true); res.Success {
		t.Fatalf("expected PHP project rejection, got %+v", res)
	}
	if res := app.ToggleProjectDevServer(unsupportedProj.ID, true); res.Success {
		t.Fatalf("expected unsupported preset rejection, got %+v", res)
	}

	// Toggle ON starts process with PORT and BROWSER=none.
	onRes := app.ToggleProjectDevServer(proxyProj.ID, true)
	if !onRes.Success {
		t.Fatalf("ToggleProjectDevServer ON failed: %+v", onRes)
	}
	hasBrowser, hasPort := false, false
	for _, kv := range lastSpec.Env {
		if kv == "BROWSER=none" {
			hasBrowser = true
		}
		if kv == "PORT=5173" {
			hasPort = true
		}
	}
	if !hasBrowser || !hasPort {
		t.Fatalf("expected BROWSER=none and PORT=5173 in env, got %v", lastSpec.Env)
	}
	st := app.GetProjectDevServerStatuses()[proxyProj.ID]
	if !st.Running || st.PID != 4242 || st.StartedAt == "" || st.Runtime != "node" || st.CommandLabel != "npm run dev" {
		t.Fatalf("unexpected running status: %+v", st)
	}

	// Verify live LastOutput is exposed while running.
	mu.Lock()
	proc.tail = "VITE v6.0 ready on http://localhost:5173\n"
	mu.Unlock()
	liveSt := app.GetProjectDevServerStatuses()[proxyProj.ID]
	if !liveSt.Running || liveSt.LastOutput != "VITE v6.0 ready on http://localhost:5173" {
		t.Fatalf("expected live lastOutput while running, got %+v", liveSt)
	}

	// Idempotent ON does not spawn a second process.
	again := app.ToggleProjectDevServer(proxyProj.ID, true)
	if !again.Success || starts != 1 || !strings.Contains(again.Message, "4242") {
		t.Fatalf("expected idempotent ON, starts=%d res=%+v", starts, again)
	}

	// Toggle OFF stops process and clears runtime status.
	offRes := app.ToggleProjectDevServer(proxyProj.ID, false)
	if !offRes.Success || !proc.stopCalled.Load() {
		t.Fatalf("ToggleProjectDevServer OFF failed: %+v stopped=%v", offRes, proc.stopCalled.Load())
	}
	st = app.GetProjectDevServerStatuses()[proxyProj.ID]
	if st.Running || st.PID != 0 || st.LastError != "" || st.LastOutput != "" {
		t.Fatalf("expected clean stopped status, got %+v", st)
	}
}

func TestDevServerEarlyCrashAndBoundedRingBuffer(t *testing.T) {
	app, baseDir := makeDevServerApp(t)
	proxyDir := makeNodeProxyDir(t, baseDir, "crash-app")
	proj, err := app.registry.AddProxy(proxyDir, "", 5175, app.cfg.Ports.HTTP, app.cfg.Ports.HTTPS)
	if err != nil {
		t.Fatal(err)
	}

	// Verify bounded 4 KB ring buffer drops oldest bytes.
	tailBuf := core.NewRingBuffer(devServerMaxOutputBytes)
	big := strings.Repeat("x", devServerMaxOutputBytes+500) + "\nCRASH_TAIL_MARKER"
	if _, err := tailBuf.Write([]byte(big)); err != nil {
		t.Fatal(err)
	}
	summary := tailBuf.TailSummary(devServerMaxOutputLines)
	if len(summary) > devServerMaxOutputBytes || !strings.Contains(summary, "CRASH_TAIL_MARKER") {
		t.Fatalf("core.RingBuffer violated 4KB cap or lost tail: len=%d", len(summary))
	}

	app.startDevServerFn = func(spec devServerSpec) (devServerProcess, error) {
		return newFakeDevServerProcess(9001, summary, errors.New("exit status 1"), true), nil
	}

	res := app.ToggleProjectDevServer(proj.ID, true)
	if res.Success {
		t.Fatalf("expected early crash failure, got %+v", res)
	}
	st := app.GetProjectDevServerStatuses()[proj.ID]
	if st.Running {
		t.Fatalf("crashed server must not be running: %+v", st)
	}
	if !strings.Contains(st.LastError, "exit status 1") || !strings.Contains(st.LastOutput, "CRASH_TAIL_MARKER") {
		t.Fatalf("expected lastError and lastOutput captured, got %+v", st)
	}

	// Clean exit status 0 with stdout must NOT record lastError.
	app.startDevServerFn = func(spec devServerSpec) (devServerProcess, error) {
		return newFakeDevServerProcess(9002, "normal startup log", nil, true), nil
	}
	_ = app.ToggleProjectDevServer(proj.ID, true)
	cleanSt := app.GetProjectDevServerStatuses()[proj.ID]
	if cleanSt.LastError != "" || cleanSt.LastOutput != "" {
		t.Fatalf("exit-0 with stdout must not populate error banner fields, got %+v", cleanSt)
	}
}

func TestDevServerAutoStopsOnPortRelocateRemove(t *testing.T) {
	app, baseDir := makeDevServerApp(t)
	proxyDir := makeNodeProxyDir(t, baseDir, "hooks-app")
	proj, err := app.registry.AddProxy(proxyDir, "", 5176, app.cfg.Ports.HTTP, app.cfg.Ports.HTTPS)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var procs []*fakeDevServerProcess
	app.startDevServerFn = func(spec devServerSpec) (devServerProcess, error) {
		mu.Lock()
		defer mu.Unlock()
		p := newFakeDevServerProcess(5000+len(procs), "", nil, false)
		procs = append(procs, p)
		return p, nil
	}

	// 1. UpdateProjectProxyPort stops running dev server and appends note.
	if res := app.ToggleProjectDevServer(proj.ID, true); !res.Success {
		t.Fatalf("start 1 failed: %+v", res)
	}
	upd := app.UpdateProjectProxyPort(proj.ID, 5177)
	if !upd.Success || !strings.Contains(upd.Message, "(Dev Server dihentikan agar menyesuaikan port baru)") {
		t.Fatalf("UpdateProjectProxyPort unexpected result: %+v", upd)
	}
	if !procs[0].stopCalled.Load() || app.GetProjectDevServerStatuses()[proj.ID].Running {
		t.Fatalf("expected dev server stopped after UpdateProjectProxyPort")
	}

	// 2. RelocateProject stops running dev server.
	if res := app.ToggleProjectDevServer(proj.ID, true); !res.Success {
		t.Fatalf("start 2 failed: %+v", res)
	}
	movedDir := makeNodeProxyDir(t, baseDir, "hooks-app-moved")
	if _, err := app.RelocateProject(proj.ID, movedDir); err != nil {
		t.Fatalf("RelocateProject failed: %v", err)
	}
	if !procs[1].stopCalled.Load() || app.GetProjectDevServerStatuses()[proj.ID].Running {
		t.Fatalf("expected dev server stopped after RelocateProject")
	}

	// 3. RemoveProject stops running dev server.
	if res := app.ToggleProjectDevServer(proj.ID, true); !res.Success {
		t.Fatalf("start 3 failed: %+v", res)
	}
	if _, err := app.RemoveProject(proj.ID); err != nil {
		t.Fatalf("RemoveProject failed: %v", err)
	}
	if !procs[2].stopCalled.Load() {
		t.Fatalf("expected dev server stopped after RemoveProject")
	}
}

func TestDevServerShutdownStopsActiveAndGuardsRace(t *testing.T) {
	app, baseDir := makeDevServerApp(t)
	proxyDir := makeNodeProxyDir(t, baseDir, "shutdown-active")
	activeProj, err := app.registry.AddProxy(proxyDir, "", 5179, app.cfg.Ports.HTTP, app.cfg.Ports.HTTPS)
	if err != nil {
		t.Fatal(err)
	}
	raceDir := makeNodeProxyDir(t, baseDir, "race-app")
	raceProj, err := app.registry.AddProxy(raceDir, "", 5180, app.cfg.Ports.HTTP, app.cfg.Ports.HTTPS)
	if err != nil {
		t.Fatal(err)
	}

	activeProc := newFakeDevServerProcess(6666, "", nil, false)
	inStart := make(chan struct{})
	releaseStart := make(chan struct{})
	lateProc := newFakeDevServerProcess(7777, "", nil, false)
	app.startDevServerFn = func(spec devServerSpec) (devServerProcess, error) {
		if spec.ProjectID == activeProj.ID {
			return activeProc, nil
		}
		close(inStart)
		<-releaseStart
		return lateProc, nil
	}

	if res := app.ToggleProjectDevServer(activeProj.ID, true); !res.Success {
		t.Fatalf("start active dev server failed: %+v", res)
	}

	toggleDone := make(chan ActionResult, 1)
	go func() {
		toggleDone <- app.ToggleProjectDevServer(raceProj.ID, true)
	}()

	<-inStart
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		app.shutdown(context.Background())
	}()
	// Wait until shutdown has closed devServerMgr (with bounded deadline) before releasing startFn.
	deadline := time.Now().Add(2 * time.Second)
	for {
		app.devServerMgr.mu.Lock()
		closed := app.devServerMgr.closed
		app.devServerMgr.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			close(releaseStart)
			t.Fatal("timed out waiting for shutdown to close devServerMgr")
		}
		runtime.Gosched()
	}
	close(releaseStart)

	res := <-toggleDone
	<-shutdownDone
	if res.Success {
		t.Fatalf("expected ToggleProjectDevServer to fail during shutdown, got %+v", res)
	}
	if !activeProc.stopCalled.Load() || !activeProc.waitDone.Load() {
		t.Fatalf("expected active dev server stopped and waited on shutdown: stop=%v wait=%v", activeProc.stopCalled.Load(), activeProc.waitDone.Load())
	}
	if !lateProc.stopCalled.Load() || !lateProc.waitDone.Load() {
		t.Fatalf("expected late-started process stopped and waited on shutdown race: stop=%v wait=%v", lateProc.stopCalled.Load(), lateProc.waitDone.Load())
	}
	statuses := app.GetProjectDevServerStatuses()
	if statuses[activeProj.ID].Running || statuses[raceProj.ID].Running {
		t.Fatalf("no dev server should remain running after shutdown: %+v", statuses)
	}

	// Subsequent ToggleProjectDevServer ON after shutdown must be rejected.
	if after := app.ToggleProjectDevServer(activeProj.ID, true); after.Success {
		t.Fatalf("expected rejection after shutdown, got %+v", after)
	}
}
