//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/diagnostics"
	"havenamp/internal/drivers"
	"havenamp/internal/installer"
)

type slowAndroidRunner struct {
	started chan struct{}
	release chan struct{}
}

func (r *slowAndroidRunner) Run(ctx context.Context, _ string, _ ...string) (string, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	select {
	case <-r.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return "connected to 192.168.1.99:5555", nil
}

func (r *slowAndroidRunner) StartDetached(_ string, _ ...string) error {
	return nil
}

func TestOpMuNonBlockingDuringMailpitDialogAndSlowADB(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	if app.initErr != nil {
		t.Fatalf("newAppWithRuntimeRoot: %v", app.initErr)
	}

	t.Run("open ImportMailpitBinary dialog does not block StartService/StopService and guards double-open", func(t *testing.T) {
		dialogOpened := make(chan struct{})
		releaseDialog := make(chan struct{})

		app.stateMu.Lock()
		app.selectMailpitFileFn = func(string) (string, error) {
			close(dialogOpened)
			<-releaseDialog
			return "", nil
		}
		app.stateMu.Unlock()

		importDone := make(chan ActionResult, 1)
		go func() {
			importDone <- app.ImportMailpitBinary()
		}()

		select {
		case <-dialogOpened:
		case <-time.After(2 * time.Second):
			t.Fatal("ImportMailpitBinary dialog did not open")
		}

		// Double-open must be rejected immediately while first dialog is open.
		dup := app.ImportMailpitBinary()
		if dup.Success || !strings.Contains(strings.ToLower(dup.Message), "terbuka") {
			close(releaseDialog)
			t.Fatalf("expected double-open rejection, got %+v", dup)
		}

		// StopService/StartService must acquire opMu immediately without waiting for dialog.
		start := time.Now()
		if err := app.StopService("nginx"); err != nil {
			close(releaseDialog)
			t.Fatalf("StopService(nginx) while Mailpit dialog open failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
			close(releaseDialog)
			t.Fatalf("StopService(nginx) was blocked by Mailpit dialog for %v", elapsed)
		}

		close(releaseDialog)
		res := <-importDone
		if res.Success {
			t.Fatalf("cancelled ImportMailpitBinary should return Success=false, got %+v", res)
		}
	})

	t.Run("slow InstallMailpit staging does not block StopService", func(t *testing.T) {
		stageStarted := make(chan struct{})
		releaseStage := make(chan struct{})

		app.stateMu.Lock()
		app.installMailpitFn = nil
		app.stageMailpitFn = func(ctx context.Context, _ string, _ installer.MailpitInstallOptions) (installer.StagedMailpitBinary, error) {
			close(stageStarted)
			<-releaseStage
			return installer.StagedMailpitBinary{}, context.Canceled
		}
		app.stateMu.Unlock()

		done := make(chan error, 1)
		go func() {
			_, err := app.InstallMailpit()
			done <- err
		}()

		<-stageStarted
		start := time.Now()
		if err := app.StopService("nginx"); err != nil {
			close(releaseStage)
			t.Fatalf("StopService(nginx) during Mailpit staging failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
			close(releaseStage)
			t.Fatalf("StopService(nginx) was blocked by Mailpit staging for %v", elapsed)
		}

		close(releaseStage)
		<-done
	})

	t.Run("slow ADB operation does not block StartService/StopService", func(t *testing.T) {
		adbPath := filepath.Join(t.TempDir(), "adb.exe")
		if err := os.WriteFile(adbPath, []byte("MZ"), 0o644); err != nil {
			t.Fatalf("write stub adb.exe: %v", err)
		}
		runner := &slowAndroidRunner{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		mgr := &drivers.AndroidManager{
			Runner: runner,
			Getenv: func(string) string { return "" },
			LookPath: func(file string) (string, error) {
				if strings.EqualFold(file, "adb.exe") {
					return adbPath, nil
				}
				return "", os.ErrNotExist
			},
			Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			Glob: func(string) ([]string, error) { return nil, nil },
		}
		app.stateMu.Lock()
		app.androidMgr = mgr
		app.stateMu.Unlock()

		adbDone := make(chan ActionResult, 1)
		go func() {
			adbDone <- app.ConnectWirelessAndroidDevice("192.168.1.99:5555")
		}()

		select {
		case <-runner.started:
		case <-time.After(2 * time.Second):
			t.Fatal("slow ADB operation did not start")
		}

		start := time.Now()
		if err := app.StopService("nginx"); err != nil {
			close(runner.release)
			t.Fatalf("StopService(nginx) during slow ADB failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
			close(runner.release)
			t.Fatalf("StopService(nginx) was blocked by slow ADB op for %v", elapsed)
		}

		close(runner.release)
		res := <-adbDone
		if !res.Success {
			t.Fatalf("ConnectWirelessAndroidDevice failed: %+v", res)
		}
	})

	t.Run("active DB clone blocks StopService(mysql) without blocking StopService(nginx)", func(t *testing.T) {
		app.dbCloneActive.Add(1)
		defer app.dbCloneActive.Add(-1)

		if err := app.StopService("mysql"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "duplikasi") {
			t.Fatalf("StopService(mysql) should be blocked during active DB clone, got: %v", err)
		}
		if err := app.StopService("nginx"); err != nil {
			t.Fatalf("StopService(nginx) should NOT be blocked during active DB clone, got: %v", err)
		}
	})
}

func TestAppSnapshotConfigCloneIsolatesMaps(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
	app.stateMu.Lock()
	app.cfg.PHPVersionPorts = map[string]int{"php-8.3": 9083}
	app.cfg.PHPVersionDirs = map[string]string{"php-8.3": `C:\php-8.3`}
	app.stateMu.Unlock()

	s, err := app.snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	s.cfg.PHPVersionPorts["php-8.3"] = 1234
	s.cfg.PHPVersionDirs["php-8.3"] = `D:\hacked`

	cur := app.currentConfig()
	if cur.PHPVersionPorts["php-8.3"] != 9083 {
		t.Fatalf("snapshot map mutation leaked to a.cfg: %+v", cur.PHPVersionPorts)
	}
	if cur.PHPVersionDirs["php-8.3"] != `C:\php-8.3` {
		t.Fatalf("snapshot dir map mutation leaked to a.cfg: %+v", cur.PHPVersionDirs)
	}
	cur.PHPVersionPorts["php-8.3"] = 4321
	if app.currentConfig().PHPVersionPorts["php-8.3"] != 9083 {
		t.Fatalf("currentConfig map mutation leaked to a.cfg")
	}
}

func TestRunDiagnosticsSingleFlightTTLAndInvalidation(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))

	var probeRuns atomic.Int32
	gate := make(chan struct{})
	firstEntered := make(chan struct{})
	var enterOnce sync.Once

	app.diagEngineFn = func(s appSnapshot) *diagnostics.Engine {
		return diagnostics.NewEngine(diagnostics.Deps{
			Probes: map[diagnostics.CheckID]diagnostics.ProbeFunc{
				diagnostics.CheckIDNTFSACL: func(ctx context.Context) (diagnostics.CheckItem, error) {
					probeRuns.Add(1)
					enterOnce.Do(func() { close(firstEntered) })
					<-gate
					return diagnostics.CheckItem{Status: diagnostics.StatusHealthy}, nil
				},
			},
			Healers: map[diagnostics.CheckID]diagnostics.HealFunc{
				diagnostics.CheckIDNTFSACL: func(ctx context.Context) (string, error) {
					return "healed", nil
				},
			},
		})
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = app.RunDiagnostics()
	}()
	<-firstEntered
	go func() {
		defer wg.Done()
		_, _ = app.RunDiagnostics()
	}()
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()

	if got := probeRuns.Load(); got != 1 {
		t.Fatalf("concurrent RunDiagnostics should single-flight to 1 probe run, got %d", got)
	}

	// Second call within TTL must hit cache.
	if _, err := app.RunDiagnostics(); err != nil {
		t.Fatalf("cached RunDiagnostics: %v", err)
	}
	if got := probeRuns.Load(); got != 1 {
		t.Fatalf("TTL-cached RunDiagnostics should keep probe count at 1, got %d", got)
	}

	// Self-heal must invalidate cache so next RunDiagnostics re-runs probes.
	if _, err := app.RunDiagnosticSelfHeal(string(diagnostics.CheckIDNTFSACL)); err != nil {
		t.Fatalf("RunDiagnosticSelfHeal: %v", err)
	}
	afterHealRuns := probeRuns.Load()
	if _, err := app.RunDiagnostics(); err != nil {
		t.Fatalf("post-heal RunDiagnostics: %v", err)
	}
	if probeRuns.Load() <= afterHealRuns {
		t.Fatalf("expected RunDiagnostics after self-heal to bypass stale cache (before=%d after=%d)", afterHealRuns, probeRuns.Load())
	}
}

func TestLANFirewallCacheTTLAndInvalidation(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.42", []core.LANIPCandidate{
			{IP: "192.168.1.42", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170},
		}, nil
	}

	var inspectCalls atomic.Int32
	fwEnabled := false
	app.inspectLANFirewallFn = func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) (core.LANFirewallStatus, error) {
		inspectCalls.Add(1)
		return core.LANFirewallStatus{Enabled: fwEnabled, Message: "ok"}, nil
	}
	app.enableLANFirewallFn = func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error {
		fwEnabled = true
		return nil
	}

	st1 := app.GetLANNetworkState()
	st2 := app.GetLANNetworkState()
	if st1.FirewallEnabled || st2.FirewallEnabled {
		t.Fatalf("expected FirewallEnabled=false initially: st1=%+v st2=%+v", st1, st2)
	}
	if got := inspectCalls.Load(); got != 1 {
		t.Fatalf("expected cached InspectLANFirewallStatus to run once, got %d", got)
	}

	if res := app.SetLANFirewallAccess(true); !res.Success {
		t.Fatalf("SetLANFirewallAccess(true) failed: %+v", res)
	}
	st3 := app.GetLANNetworkState()
	if !st3.FirewallEnabled || inspectCalls.Load() != 2 {
		t.Fatalf("SetLANFirewallAccess must invalidate firewall cache: enabled=%v calls=%d", st3.FirewallEnabled, inspectCalls.Load())
	}
}

func TestResolveMySQLClientBinDirFallsBackToMariaDB(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	paths := drivers.NewRuntimePaths(runtimeRoot)

	mariaBinDir := filepath.Join(paths.MariaDBDir(), "bin")
	if err := os.MkdirAll(mariaBinDir, 0o755); err != nil {
		t.Fatalf("MkdirAll mariadb/bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mariaBinDir, "mariadb.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write mariadb.exe: %v", err)
	}

	if got := resolveMySQLClientBinDir(paths); !strings.EqualFold(filepath.Clean(got), filepath.Clean(mariaBinDir)) {
		t.Fatalf("resolveMySQLClientBinDir = %q, want %q", got, mariaBinDir)
	}

	// Once mysql/bin/mysql.exe exists, mysql/bin takes priority.
	mysqlBinDir := filepath.Join(paths.MySQLDir(), "bin")
	if err := os.MkdirAll(mysqlBinDir, 0o755); err != nil {
		t.Fatalf("MkdirAll mysql/bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mysqlBinDir, "mysql.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write mysql.exe: %v", err)
	}
	if got := resolveMySQLClientBinDir(paths); !strings.EqualFold(filepath.Clean(got), filepath.Clean(mysqlBinDir)) {
		t.Fatalf("resolveMySQLClientBinDir = %q, want %q", got, mysqlBinDir)
	}
}
