//go:build windows

package drivers

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/runtimecontrol"
)

func createPoolStubPHP(t *testing.T, dir string) {
	t.Helper()
	if err := ensureDirs(dir); err != nil {
		t.Fatalf("ensureDirs %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
		t.Fatalf("write php-cgi.exe: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "php.ini-development"), []byte("[PHP]\n"), 0o644); err != nil {
		t.Fatalf("write php.ini-development: %v", err)
	}
}

func TestPHPPoolManagerMultiVersionStartStopUnusedAndStopAll(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	paths := NewRuntimePaths(runtimeRoot)

	dir81 := filepath.Join(runtimeRoot, "php-8.1.29")
	dir82 := filepath.Join(runtimeRoot, "php-8.2.20")
	dir83 := filepath.Join(runtimeRoot, "php-8.3.11")
	createPoolStubPHP(t, dir81)
	createPoolStubPHP(t, dir82)
	createPoolStubPHP(t, dir83)

	versions, _ := runtimecontrol.DiscoverPHPVersions(runtimecontrol.PHPDiscoveryOptions{
		RuntimeRoot:     runtimeRoot,
		GlobalVersionID: "php-8.2.20",
		SavedPorts: map[string]int{
			"php-8.1.29": 19181,
			"php-8.2.20": 19182,
			"php-8.3.11": 19183,
		},
	})

	pm, err := core.NewProcessManager(filepath.Join(paths.TmpDir, "pids.json"))
	if err != nil {
		t.Fatalf("NewProcessManager: %v", err)
	}

	mgr := NewPHPPoolManager(pm, paths)
	mgr.newDriverFn = func(cfg PHPConfig) *PHPDriver {
		cfg.CheckInterval = 200 * time.Millisecond
		drv := NewPHPDriver(pm, cfg)
		drv.buildWorkerSpec = func(index int, port int) core.ProcessSpec {
			return core.ProcessSpec{
				ID:         drv.workerID(index),
				BinaryPath: "ping.exe",
				Args:       []string{"-n", "25", "127.0.0.1"},
				LogPath:    filepath.Join(paths.LogsDir, "php-cgi.log"),
			}
		}
		return drv
	}

	mgr.SyncDefinitions(versions, "php-8.2.20", 19182, 2, map[int]bool{80: true, 443: true, 3306: true})

	// Global php-8.2.20 and override php-8.1.29 start cleanly with isolated process IDs.
	if err := mgr.StartVersions([]string{"php-8.2.20", "php-8.1.29"}); err != nil {
		t.Fatalf("StartVersions failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mgr.StopAll()
	})

	running := mgr.RunningVersions()
	if !running["php-8.2.20"] || !running["php-8.1.29"] || running["php-8.3.11"] {
		t.Fatalf("unexpected running versions: %+v", running)
	}
	if pids := mgr.AllPIDs(); len(pids) < 2 {
		t.Fatalf("expected running PIDs across both pools, got %+v", pids)
	}

	// Ensure php-8.3.11 starts on demand and reports startedNow=true.
	startedNow, err := mgr.EnsureVersionRunning("php-8.3.11")
	if err != nil || !startedNow {
		t.Fatalf("EnsureVersionRunning(php-8.3.11) = (%v, %v)", startedNow, err)
	}
	if startedAgain, err := mgr.EnsureVersionRunning("php-8.3.11"); err != nil || startedAgain {
		t.Fatalf("second EnsureVersionRunning should return (false, nil), got (%v, %v)", startedAgain, err)
	}

	// StopUnused should stop php-8.1.29 while keeping php-8.2.20 and php-8.3.11 alive.
	if err := mgr.StopUnused(map[string]bool{"php-8.2.20": true, "php-8.3.11": true}); err != nil {
		t.Fatalf("StopUnused failed: %v", err)
	}
	running = mgr.RunningVersions()
	if running["php-8.1.29"] || !running["php-8.2.20"] || !running["php-8.3.11"] {
		t.Fatalf("unexpected running versions after StopUnused: %+v", running)
	}

	// StopAll must leave zero running pools or PIDs.
	if err := mgr.StopAll(); err != nil {
		t.Fatalf("StopAll failed: %v", err)
	}
	if mgr.AnyRunning() || len(mgr.AllPIDs()) != 0 {
		t.Fatalf("StopAll left running processes: any=%v pids=%+v", mgr.AnyRunning(), mgr.AllPIDs())
	}
}
