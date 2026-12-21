//go:build windows

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/drivers"
)

type testAndroidRunner struct {
	runFn      func(ctx context.Context, binary string, args ...string) (string, error)
	detachedFn func(binary string, args ...string) error
	detached   [][]string
}

func (r *testAndroidRunner) Run(ctx context.Context, binary string, args ...string) (string, error) {
	if r.runFn != nil {
		return r.runFn(ctx, binary, args...)
	}
	return "", nil
}

func (r *testAndroidRunner) StartDetached(binary string, args ...string) error {
	r.detached = append(r.detached, append([]string{binary}, args...))
	if r.detachedFn != nil {
		return r.detachedFn(binary, args...)
	}
	return nil
}

type stubFileInfo struct {
	name  string
	isDir bool
}

func (s stubFileInfo) Name() string       { return s.name }
func (s stubFileInfo) Size() int64        { return 0 }
func (s stubFileInfo) Mode() fs.FileMode  { return 0o644 }
func (s stubFileInfo) ModTime() time.Time { return time.Time{} }
func (s stubFileInfo) IsDir() bool        { return s.isDir }
func (s stubFileInfo) Sys() any           { return nil }

func newTestMobileApp(t *testing.T) (*App, *testAndroidRunner, string) {
	t.Helper()
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	runner := &testAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.HasSuffix(binary, "adb.exe") && joined == "devices -l":
				return "List of devices attached\nUSB123 device model:Pixel_7\n", nil
			case strings.HasSuffix(binary, "emulator.exe") && joined == "-list-avds":
				return "Pixel_8\n", nil
			case strings.HasSuffix(binary, "adb.exe") && joined == "-s USB123 tcpip 5555":
				return "restarting in TCP mode port: 5555", nil
			case strings.HasSuffix(binary, "adb.exe") && joined == "-s USB123 shell ip route":
				return "192.168.1.0/24 dev wlan0 src 192.168.1.40", nil
			case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "connect "):
				return "connected to " + args[1], nil
			case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "pair "):
				return "Successfully paired to " + args[1], nil
			case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "disconnect "):
				return "disconnected " + args[1], nil
			}
			return "", errors.New("unexpected call: " + binary + " " + joined)
		},
	}

	app.androidMgr = &drivers.AndroidManager{
		Runner: runner,
		Getenv: func(string) string { return "" },
		LookPath: func(file string) (string, error) {
			switch file {
			case "adb.exe":
				return `C:\Sdk\platform-tools\adb.exe`, nil
			case "emulator.exe":
				return `C:\Sdk\emulator\emulator.exe`, nil
			case "scrcpy.exe":
				return `C:\Tools\scrcpy.exe`, nil
			}
			return "", os.ErrNotExist
		},
		Stat: func(path string) (os.FileInfo, error) {
			return nil, os.ErrNotExist
		},
		Glob: func(string) ([]string, error) { return nil, nil },
		Now: func() time.Time {
			return time.Date(2026, 12, 19, 8, 30, 0, 0, time.UTC)
		},
	}
	return app, runner, filepath.Join(runtimeRoot, "config", "app.json")
}

func TestAppMobileBindingsLifecycle(t *testing.T) {
	app, runner, cfgPath := newTestMobileApp(t)

	// SetActiveMobileTarget validation + persistence.
	if res := app.SetActiveMobileTarget("-bad-flag"); res.Success {
		t.Fatalf("expected invalid target rejected: %+v", res)
	}
	if res := app.SetActiveMobileTarget("avd:Pixel_8"); !res.Success {
		t.Fatalf("SetActiveMobileTarget failed: %+v", res)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.ActiveMobileTarget != "avd:Pixel_8" {
		t.Fatalf("expected persisted target avd:Pixel_8, got %q", loaded.ActiveMobileTarget)
	}

	// GetMobileDevicesState reflects active target and merged devices.
	state := app.GetMobileDevicesState()
	if state.ScanError != "" {
		t.Fatalf("unexpected ScanError: %s", state.ScanError)
	}
	if state.ActiveTargetID != "avd:Pixel_8" || len(state.Devices) != 2 {
		t.Fatalf("unexpected state: %+v", state)
	}
	if state.Devices[0].ID != "USB123" || state.Devices[1].ID != "avd:Pixel_8" || !state.Devices[1].IsActive {
		t.Fatalf("unexpected devices: %+v", state.Devices)
	}

	// Clear active target.
	if res := app.SetActiveMobileTarget(""); !res.Success {
		t.Fatalf("clear SetActiveMobileTarget failed: %+v", res)
	}

	// UpdateMobileToolPaths validation + persistence.
	tmpSDK := t.TempDir()
	tmpScrcpy := filepath.Join(t.TempDir(), "scrcpy.exe")
	if err := os.WriteFile(tmpScrcpy, []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := app.UpdateMobileToolPaths(filepath.Join(tmpSDK, "missing"), ""); res.Success {
		t.Fatalf("expected invalid SDK path rejected: %+v", res)
	}
	if res := app.UpdateMobileToolPaths(tmpSDK, tmpScrcpy); !res.Success {
		t.Fatalf("UpdateMobileToolPaths failed: %+v", res)
	}
	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.AndroidSDKPath != filepath.Clean(tmpSDK) || loaded.ScrcpyPath != filepath.Clean(tmpScrcpy) {
		t.Fatalf("unexpected persisted tool paths: %+v", loaded)
	}

	// Reset tool paths back to auto-detect so fake LookPath provides adb/emulator/scrcpy.
	if res := app.UpdateMobileToolPaths("", ""); !res.Success {
		t.Fatalf("reset UpdateMobileToolPaths failed: %+v", res)
	}

	// Action bindings.
	if res := app.StartAndroidAVD("Pixel_8", true); !res.Success {
		t.Fatalf("StartAndroidAVD failed: %+v", res)
	}
	if res := app.MirrorAndroidDevice("USB123", true); !res.Success {
		t.Fatalf("MirrorAndroidDevice failed: %+v", res)
	}
	if len(runner.detached) != 2 {
		t.Fatalf("expected 2 detached launches, got %d", len(runner.detached))
	}
	if res := app.SwitchAndroidDeviceToWiFi("USB123"); !res.Success || !strings.Contains(res.Message, "192.168.1.40:5555") {
		t.Fatalf("SwitchAndroidDeviceToWiFi failed: %+v", res)
	}
	if res := app.ConnectWirelessAndroidDevice("192.168.1.40:5555"); !res.Success {
		t.Fatalf("ConnectWirelessAndroidDevice failed: %+v", res)
	}
	if res := app.PairWirelessAndroidDevice("192.168.1.40:37123", "123456"); !res.Success {
		t.Fatalf("PairWirelessAndroidDevice failed: %+v", res)
	}
	if res := app.PairWirelessAndroidDevice("192.168.1.40:37123", "bad"); res.Success {
		t.Fatalf("expected invalid pairing code rejected: %+v", res)
	}
	if res := app.DisconnectWirelessAndroidDevice("192.168.1.40:5555"); !res.Success {
		t.Fatalf("DisconnectWirelessAndroidDevice failed: %+v", res)
	}

	// Ensure custom scrcpy file via Stat also works if saved.
	app.androidMgr.Stat = func(path string) (os.FileInfo, error) {
		if filepath.Clean(path) == filepath.Clean(tmpScrcpy) {
			return stubFileInfo{name: "scrcpy.exe", isDir: false}, nil
		}
		return nil, os.ErrNotExist
	}
	if res := app.UpdateMobileToolPaths("", tmpScrcpy); !res.Success {
		t.Fatalf("UpdateMobileToolPaths scrcpy failed: %+v", res)
	}
	if st := app.GetMobileDevicesState(); !st.Tools.ScrcpyFound || st.Tools.ScrcpyPath != filepath.Clean(tmpScrcpy) {
		t.Fatalf("expected custom scrcpy detected, got %+v", st.Tools)
	}
}

func TestAppMobileProjectBindingsAndLifecycle(t *testing.T) {
	app, runner, _ := newTestMobileApp(t)

	// Create an android-gradle project with a detected debug APK.
	projDir := filepath.Join(t.TempDir(), "MyAndroidApp")
	if err := os.MkdirAll(filepath.Join(projDir, "app", "build", "outputs", "apk", "debug"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "gradlew.bat"), []byte("@echo off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "app", "build.gradle.kts"), []byte(`android { defaultConfig { applicationId = "com.haven.demo" } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	apkPath := filepath.Join(projDir, "app", "build", "outputs", "apk", "debug", "app-debug.apk")
	if err := os.WriteFile(apkPath, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}

	proj, err := app.registry.Add(projDir, "demo-mobile.test")
	if err != nil {
		t.Fatalf("registry.Add: %v", err)
	}

	// GetProjectMobileInfos detects mobile project metadata.
	infos := app.GetProjectMobileInfos()
	info, ok := infos[proj.ID]
	if !ok || !info.IsMobile || info.ProjectType != "android-gradle" || info.ApplicationID != "com.haven.demo" || info.DetectedAPKPath != filepath.Clean(apkPath) {
		t.Fatalf("unexpected mobile info: %+v", infos)
	}

	var mu sync.Mutex
	deviceOnline := true
	pkgInstalled := false
	var reverseCalls []string
	var pushCall string
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		mu.Lock()
		online := deviceOnline
		installed := pkgInstalled
		mu.Unlock()
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(binary, "adb.exe") && joined == "devices -l":
			if !online {
				return "List of devices attached\nUSB123 offline\n", nil
			}
			return "List of devices attached\nUSB123 device model:Pixel_7\n", nil
		case strings.HasSuffix(binary, "emulator.exe") && joined == "-list-avds":
			return "", nil
		case strings.HasSuffix(binary, "adb.exe") && joined == "-s USB123 shell pm list packages com.haven.demo":
			if installed {
				return "package:com.haven.demo\n", nil
			}
			return "package:com.haven.demo.other\n", nil
		case strings.HasSuffix(binary, "adb.exe") && joined == "-s USB123 shell monkey -p com.haven.demo -c android.intent.category.LAUNCHER 1":
			return "Events injected: 1", nil
		case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "-s USB123 install -r "):
			return "Success", nil
		case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "-s USB123 reverse "):
			mu.Lock()
			reverseCalls = append(reverseCalls, joined)
			mu.Unlock()
			return "ok", nil
		case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "-s USB123 push "):
			mu.Lock()
			pushCall = joined
			mu.Unlock()
			return "1 file pushed", nil
		}
		return "", errors.New("unexpected call: " + binary + " " + joined)
	}

	// Invalid project ID.
	if r := app.RunProjectOnDevice("missing", ""); r.Status != "error" {
		t.Fatalf("expected error for missing project, got %+v", r)
	}

	// apk_missing with detectedApkPath.
	runRes := app.RunProjectOnDevice(proj.ID, "")
	if runRes.Status != "apk_missing" || runRes.DetectedAPKPath != filepath.Clean(apkPath) || runRes.Serial != "USB123" {
		t.Fatalf("expected apk_missing, got %+v", runRes)
	}

	// launched when installed.
	mu.Lock()
	pkgInstalled = true
	mu.Unlock()
	runRes = app.RunProjectOnDevice(proj.ID, "USB123")
	if runRes.Status != "launched" || runRes.ApplicationID != "com.haven.demo" {
		t.Fatalf("expected launched, got %+v", runRes)
	}

	// Invalid serial syntax returns "error", not "device_offline".
	if r := app.RunProjectOnDevice(proj.ID, "-bad"); r.Status != "error" {
		t.Fatalf("expected status=error for invalid serial syntax, got %+v", r)
	}

	// device_offline when target offline.
	mu.Lock()
	deviceOnline = false
	mu.Unlock()
	runRes = app.RunProjectOnDevice(proj.ID, "USB123")
	if runRes.Status != "device_offline" {
		t.Fatalf("expected device_offline, got %+v", runRes)
	}
	mu.Lock()
	deviceOnline = true
	mu.Unlock()

	// PickAPKFile: valid, cancel, invalid.
	app.pickAPKFileFn = func(ctx context.Context, defaultDir string) (string, error) {
		if filepath.Clean(defaultDir) != filepath.Clean(projDir) {
			return "", errors.New("unexpected defaultDir: " + defaultDir)
		}
		return apkPath, nil
	}
	if res := app.PickAPKFile(proj.ID); !res.Success || res.Data != filepath.Clean(apkPath) {
		t.Fatalf("PickAPKFile valid failed: %+v", res)
	}
	app.pickAPKFileFn = func(ctx context.Context, defaultDir string) (string, error) { return "", nil }
	if res := app.PickAPKFile(proj.ID); res.Success || res.Message != "" {
		t.Fatalf("PickAPKFile cancel unexpected: %+v", res)
	}
	app.pickAPKFileFn = func(ctx context.Context, defaultDir string) (string, error) { return "-bad.apk", nil }
	if res := app.PickAPKFile(proj.ID); res.Success {
		t.Fatalf("PickAPKFile invalid expected failure: %+v", res)
	}

	// InstallProjectAPK.
	if res := app.InstallProjectAPK(proj.ID, "USB123", apkPath); !res.Success || res.Data != filepath.Clean(apkPath) {
		t.Fatalf("InstallProjectAPK failed: %+v", res)
	}

	// BuildAndInstallProjectAPK success.
	app.androidMgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "BUILD SUCCESSFUL", nil
	}
	if res := app.BuildAndInstallProjectAPK(proj.ID, "USB123"); !res.Success || res.Data != filepath.Clean(apkPath) {
		t.Fatalf("BuildAndInstallProjectAPK failed: %+v", res)
	}
	if st := app.GetProjectMobileInfos()[proj.ID].BuildStatus; st.Running || st.Stage != "idle" || st.APKPath != filepath.Clean(apkPath) {
		t.Fatalf("unexpected post-build status: %+v", st)
	}

	// Concurrent build lock rejection + CancelProjectMobileBuild.
	started := make(chan struct{})
	app.androidMgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		close(started)
		<-ctx.Done()
		return "canceled", ctx.Err()
	}
	done := make(chan ActionResult, 1)
	go func() {
		done <- app.BuildAndInstallProjectAPK(proj.ID, "USB123")
	}()
	<-started
	if dup := app.BuildAndInstallProjectAPK(proj.ID, "USB123"); dup.Success || !strings.Contains(dup.Message, "already running") {
		t.Fatalf("expected concurrent build rejected, got %+v", dup)
	}
	if cRes := app.CancelProjectMobileBuild(proj.ID); !cRes.Success {
		t.Fatalf("CancelProjectMobileBuild failed: %+v", cRes)
	}
	canceledRes := <-done
	if canceledRes.Success || !strings.Contains(strings.ToLower(canceledRes.Message), "cancel") {
		t.Fatalf("expected canceled build result, got %+v", canceledRes)
	}
	if st := app.GetProjectMobileInfos()[proj.ID].BuildStatus; st.Running || st.Stage != "canceled" {
		t.Fatalf("unexpected canceled status: %+v", st)
	}

	// cancelAllMobileBuilds (called from App.shutdown) cancels active builds.
	started2 := make(chan struct{})
	app.androidMgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		close(started2)
		<-ctx.Done()
		return "canceled", ctx.Err()
	}
	done2 := make(chan ActionResult, 1)
	go func() {
		done2 <- app.BuildAndInstallProjectAPK(proj.ID, "USB123")
	}()
	<-started2
	app.cancelAllMobileBuilds()
	if res := <-done2; res.Success {
		t.Fatalf("expected shutdown cancel failure, got %+v", res)
	}

	// BuildAndInstallProjectAPK preserves Data=apkPath on post-build install failure.
	app.androidMgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "BUILD SUCCESSFUL", nil
	}
	origRunFn := runner.runFn
	runner.runFn = func(ctx context.Context, binary string, args ...string) (string, error) {
		if strings.HasSuffix(binary, "adb.exe") && len(args) >= 3 && args[2] == "install" {
			return "Failure [INSTALL_FAILED_ABORTED]", nil
		}
		return origRunFn(ctx, binary, args...)
	}
	if res := app.BuildAndInstallProjectAPK(proj.ID, "USB123"); res.Success || res.Data != filepath.Clean(apkPath) {
		t.Fatalf("expected failed post-build install to return Data=%q, got %+v", filepath.Clean(apkPath), res)
	}
	runner.runFn = origRunFn

	// BuildAndInstallProjectAPK rejects new builds while shutting down.
	app.quitting.Store(true)
	if res := app.BuildAndInstallProjectAPK(proj.ID, "USB123"); res.Success || !strings.Contains(strings.ToLower(res.Message), "shutting down") {
		t.Fatalf("expected shutting down rejection, got %+v", res)
	}
	app.quitting.Store(false)

	// SetupDevicePortBridge & ClearDevicePortBridge (non-privileged ports >= 1024 only, scoped clear).
	if res := app.SetupDevicePortBridge("USB123", []int{80, 443}); res.Success {
		t.Fatalf("expected privileged ports 80/443 rejected on non-root Android: %+v", res)
	}
	if res := app.SetupDevicePortBridge("USB123", []int{8000, 5173}); !res.Success {
		t.Fatalf("SetupDevicePortBridge failed: %+v", res)
	}
	if res := app.SetupDevicePortBridge("USB123", []int{8000, 8000}); res.Success {
		t.Fatalf("expected duplicate bridge ports rejected: %+v", res)
	}
	if res := app.ClearDevicePortBridge("USB123"); !res.Success {
		t.Fatalf("ClearDevicePortBridge failed: %+v", res)
	}

	// PushRootCAToDevice: missing CA then existing CA.
	if res := app.PushRootCAToDevice("USB123"); res.Success || !strings.Contains(res.Message, "HavenAMP Root CA not found") {
		t.Fatalf("expected missing CA guidance error, got %+v", res)
	}
	if _, err := app.sslMgr.EnsureRootCA(); err != nil {
		t.Fatalf("EnsureRootCA failed: %v", err)
	}
	app.androidMgr.Stat = os.Stat
	if res := app.PushRootCAToDevice("USB123"); !res.Success || !strings.Contains(res.Message, drivers.AndroidRootCADevicePath) || !strings.Contains(res.Message, "SHA-256:") || len(strings.Split(res.Data, ":")) != 32 {
		t.Fatalf("PushRootCAToDevice failed: %+v", res)
	}

	mu.Lock()
	gotReverse := append([]string(nil), reverseCalls...)
	gotPush := pushCall
	mu.Unlock()
	if len(gotReverse) != 4 ||
		gotReverse[0] != "-s USB123 reverse tcp:8000 tcp:8000" ||
		gotReverse[1] != "-s USB123 reverse tcp:5173 tcp:5173" ||
		gotReverse[2] != "-s USB123 reverse --remove tcp:5173" ||
		gotReverse[3] != "-s USB123 reverse --remove tcp:8000" {
		t.Fatalf("unexpected reverse calls: %+v", gotReverse)
	}
	if !strings.HasSuffix(gotPush, " "+drivers.AndroidRootCADevicePath) {
		t.Fatalf("unexpected push call: %q", gotPush)
	}
}

func TestAppInitializesAndroidMgrAndReusesToolsInActions(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
	if app.androidMgr == nil {
		t.Fatal("expected initializeLocked to initialize a.androidMgr")
	}

	var mu sync.Mutex
	lookPathCalls := 0
	app.androidMgr.Runner = &testAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.HasSuffix(binary, "adb.exe") && joined == "devices -l":
				return "List of devices attached\nUSB123 device model:Pixel_7\n", nil
			case strings.HasSuffix(binary, "emulator.exe") && joined == "-list-avds":
				return "", nil
			case strings.HasSuffix(binary, "adb.exe") && strings.HasPrefix(joined, "-s USB123 reverse "):
				return "ok", nil
			}
			return "", nil
		},
	}
	app.androidMgr.Getenv = func(string) string { return "" }
	app.androidMgr.Stat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	app.androidMgr.Glob = func(string) ([]string, error) { return nil, nil }
	app.androidMgr.LookPath = func(file string) (string, error) {
		mu.Lock()
		lookPathCalls++
		mu.Unlock()
		switch file {
		case "adb.exe":
			return `C:\Sdk\platform-tools\adb.exe`, nil
		case "emulator.exe":
			return `C:\Sdk\emulator\emulator.exe`, nil
		case "scrcpy.exe":
			return `C:\Tools\scrcpy.exe`, nil
		}
		return "", os.ErrNotExist
	}

	if res := app.SetupDevicePortBridge("USB123", []int{8000}); !res.Success {
		t.Fatalf("SetupDevicePortBridge failed: %+v", res)
	}
	mu.Lock()
	afterFirst := lookPathCalls
	mu.Unlock()
	if afterFirst != 3 {
		t.Fatalf("expected exactly 1 DetectTools pass (3 LookPath calls), got %d", afterFirst)
	}

	// Second action within TTL must hit tools cache (0 additional LookPath calls).
	if res := app.ClearDevicePortBridge("USB123"); !res.Success {
		t.Fatalf("ClearDevicePortBridge failed: %+v", res)
	}
	mu.Lock()
	afterSecond := lookPathCalls
	mu.Unlock()
	if afterSecond != afterFirst {
		t.Fatalf("expected cached tools reused across actions, LookPath grew from %d to %d", afterFirst, afterSecond)
	}

	// Explicit refresh (GetMobileDevicesState) invalidates cache and re-detects.
	_ = app.GetMobileDevicesState()
	mu.Lock()
	afterRefresh := lookPathCalls
	mu.Unlock()
	if afterRefresh <= afterSecond {
		t.Fatalf("expected GetMobileDevicesState explicit refresh to invalidate tools cache (before=%d after=%d)", afterSecond, afterRefresh)
	}
}
