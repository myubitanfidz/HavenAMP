//go:build windows

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
