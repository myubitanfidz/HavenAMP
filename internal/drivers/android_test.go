//go:build windows

package drivers

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type recordedCall struct {
	binary string
	args   []string
}

type fakeAndroidRunner struct {
	runCalls      []recordedCall
	detachedCalls []recordedCall
	runFn         func(ctx context.Context, binary string, args ...string) (string, error)
	detachedFn    func(binary string, args ...string) error
}

func (f *fakeAndroidRunner) Run(ctx context.Context, binary string, args ...string) (string, error) {
	cp := append([]string(nil), args...)
	f.runCalls = append(f.runCalls, recordedCall{binary: binary, args: cp})
	if f.runFn != nil {
		return f.runFn(ctx, binary, args...)
	}
	return "", nil
}

func (f *fakeAndroidRunner) StartDetached(binary string, args ...string) error {
	cp := append([]string(nil), args...)
	f.detachedCalls = append(f.detachedCalls, recordedCall{binary: binary, args: cp})
	if f.detachedFn != nil {
		return f.detachedFn(binary, args...)
	}
	return nil
}

type fakeFileInfo struct {
	name  string
	isDir bool
}

func (fi fakeFileInfo) Name() string       { return fi.name }
func (fi fakeFileInfo) Size() int64        { return 0 }
func (fi fakeFileInfo) Mode() fs.FileMode  { return 0o644 }
func (fi fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (fi fakeFileInfo) IsDir() bool        { return fi.isDir }
func (fi fakeFileInfo) Sys() any           { return nil }

func newFakeFSManager(runner AndroidRunner, env map[string]string, files map[string]bool, dirs map[string]bool, pathMap map[string]string, globs map[string][]string) *AndroidManager {
	norm := func(p string) string { return strings.ToLower(filepath.Clean(p)) }
	normFiles := make(map[string]bool, len(files))
	for k, v := range files {
		normFiles[norm(k)] = v
	}
	normDirs := make(map[string]bool, len(dirs))
	for k, v := range dirs {
		normDirs[norm(k)] = v
	}
	normGlobs := make(map[string][]string, len(globs))
	for k, v := range globs {
		normGlobs[norm(k)] = v
	}

	return &AndroidManager{
		Runner: runner,
		Getenv: func(key string) string {
			return env[key]
		},
		LookPath: func(file string) (string, error) {
			if p, ok := pathMap[file]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Stat: func(path string) (os.FileInfo, error) {
			key := norm(path)
			if normDirs[key] {
				return fakeFileInfo{name: filepath.Base(path), isDir: true}, nil
			}
			if normFiles[key] {
				return fakeFileInfo{name: filepath.Base(path), isDir: false}, nil
			}
			return nil, os.ErrNotExist
		},
		Glob: func(pattern string) ([]string, error) {
			if m, ok := normGlobs[norm(pattern)]; ok {
				return m, nil
			}
			return nil, nil
		},
		Now: func() time.Time {
			return time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
		},
	}
}

func TestParseADBDevicesOutput(t *testing.T) {
	raw := strings.Join([]string{
		"* daemon not running; starting now at tcp:5037",
		"* daemon started successfully",
		"List of devices attached",
		"R58M123456A            device product:a52q model:SM_A525F device:a52q",
		"192.168.1.42:5555      device product:panther model:Pixel_7 transport_id:4",
		"adb-R58M123456A-xy._adb-tls-connect._tcp device model:Galaxy_S24 transport_id:7",
		"emulator-5554          device product:sdk_gphone64_x86_64 model:sdk_gphone64_x86_64",
		"UNAUTH123              unauthorized usb:1-2",
		"OFFLINE456             offline",
		"",
	}, "\r\n")

	got := ParseADBDevicesOutput(raw)
	if len(got) != 6 {
		t.Fatalf("expected 6 devices, got %d: %+v", len(got), got)
	}

	checks := []struct {
		serial     string
		connection string
		state      string
		name       string
		running    bool
	}{
		{"R58M123456A", "usb", "device", "SM A525F", true},
		{"192.168.1.42:5555", "wifi", "device", "Pixel 7", true},
		{"adb-R58M123456A-xy._adb-tls-connect._tcp", "wifi", "device", "Galaxy S24", true},
		{"emulator-5554", "avd", "device", "sdk gphone64 x86 64", true},
		{"UNAUTH123", "usb", "unauthorized", "UNAUTH123", false},
		{"OFFLINE456", "usb", "offline", "OFFLINE456", false},
	}
	for i, c := range checks {
		d := got[i]
		if d.ID != c.serial || d.Serial != c.serial || d.Connection != c.connection || d.State != c.state || d.Name != c.name || d.Running != c.running {
			t.Errorf("device[%d] mismatch: got %+v, want serial=%s conn=%s state=%s name=%s running=%v", i, d, c.serial, c.connection, c.state, c.name, c.running)
		}
	}
}

func TestParseAVDListOutput(t *testing.T) {
	raw := strings.Join([]string{
		"INFO | Storing crashdata in: C:\\Temp\\emu",
		"WARNING | unexpected option",
		"ERROR | ignore me",
		"",
		"Pixel_8_API_35",
		"Medium_Phone",
		"pixel_8_api_35",
		"   ",
		"bad name with spaces",
		"-flag-name",
	}, "\n")

	want := []string{"Pixel_8_API_35", "Medium_Phone"}
	got := ParseAVDListOutput(raw)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseDeviceWiFiIP(t *testing.T) {
	routePrefWLAN := strings.Join([]string{
		"default via 192.168.1.1 dev eth0 src 10.0.2.15 metric 10",
		"192.168.1.0/24 dev wlan0 proto kernel scope link src 192.168.1.55",
	}, "\n")
	if got := ParseDeviceWiFiIP(routePrefWLAN, ""); got != "192.168.1.55" {
		t.Fatalf("expected wlan IP 192.168.1.55, got %q", got)
	}

	routeLoopback := "127.0.0.0/8 dev lo src 127.0.0.1\n0.0.0.0/0 dev wlan0 src 0.0.0.0"
	wlanFallback := strings.Join([]string{
		"25: wlan0: <BROADCAST,MULTICAST,UP,LOWER_UP>",
		"    inet 127.0.0.1/8 scope host wlan0",
		"    inet 0.0.0.0/24 scope global wlan0",
		"    inet 192.168.43.120/24 brd 192.168.43.255 scope global wlan0",
	}, "\n")
	if got := ParseDeviceWiFiIP(routeLoopback, wlanFallback); got != "192.168.43.120" {
		t.Fatalf("expected wlan0 fallback 192.168.43.120, got %q", got)
	}

	if got := ParseDeviceWiFiIP(routeLoopback, "inet 127.0.0.1/8\ninet 0.0.0.0/0"); got != "" {
		t.Fatalf("expected empty IP for loopback/unspecified, got %q", got)
	}
}

func TestMergeMobileDevices(t *testing.T) {
	adb := []MobileDevice{
		{ID: "emulator-5554", Serial: "emulator-5554", Name: "sdk gphone64 x86 64", Model: "sdk gphone64 x86 64", Connection: "avd", State: "device", Running: true},
		{ID: "OFFLINE1", Serial: "OFFLINE1", Name: "Alpha Offline", Connection: "usb", State: "offline", Running: false},
		{ID: "192.168.1.9:5555", Serial: "192.168.1.9:5555", Name: "WiFi Phone", Connection: "wifi", State: "device", Running: true},
		{ID: "USB001", Serial: "USB001", Name: "USB Phone", Connection: "usb", State: "device", Running: true},
	}
	avds := []string{"Pixel_8_API_35", "pixel_8_api_35", "Tablet_10", "Nexus_5"}
	running := map[string]string{"emulator-5554": "Pixel_8_API_35"}

	merged := MergeMobileDevices(adb, avds, running, "avd:Pixel_8_API_35")
	wantIDs := []string{"USB001", "192.168.1.9:5555", "emulator-5554", "OFFLINE1", "avd:Nexus_5", "avd:Tablet_10"}
	gotIDs := make([]string, len(merged))
	for i, d := range merged {
		gotIDs[i] = d.ID
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("order mismatch:\ngot:  %v\nwant: %v", gotIDs, wantIDs)
	}
	if merged[2].Name != "Pixel 8 API 35" || merged[2].AVDName != "Pixel_8_API_35" || !merged[2].IsActive {
		t.Fatalf("expected running emulator renamed & marked active via avd:<name>, got %+v", merged[2])
	}

	mergedBySerial := MergeMobileDevices(adb, avds, running, "192.168.1.9:5555")
	if !mergedBySerial[1].IsActive || mergedBySerial[2].IsActive {
		t.Fatalf("expected active target matching serial only, got %+v", mergedBySerial)
	}
}

func TestValidationRejections(t *testing.T) {
	tooLong := strings.Repeat("a", 129)

	for _, bad := range []string{"", "-s", "a; rm -rf /", "has space", "Pixel\n8", "Pixel\r8", tooLong} {
		if _, err := ValidateAVDName(bad); err == nil {
			t.Errorf("ValidateAVDName(%q) expected error", bad)
		}
		if _, err := ValidateADBSerial(bad); err == nil {
			t.Errorf("ValidateADBSerial(%q) expected error", bad)
		}
	}
	if got, err := ValidateAVDName("Pixel_8.API-35"); err != nil || got != "Pixel_8.API-35" {
		t.Fatalf("unexpected ValidateAVDName result: %q, %v", got, err)
	}
	if got, err := ValidateADBSerial("192.168.1.10:5555"); err != nil || got != "192.168.1.10:5555" {
		t.Fatalf("unexpected ValidateADBSerial result: %q, %v", got, err)
	}

	for _, bad := range []string{"", "-192.168.1.1:5555", "192.168.1.1:0", "192.168.1.1:65536", "192.168.1.1:abc", "192.168.1.1:+5555", "bad..host:5555", "-host:5555", "host-:5555", "192.168.1.1:5555\n", "192.168.1.1:5555 extra"} {
		if _, err := ValidateWirelessAddress(bad); err == nil {
			t.Errorf("ValidateWirelessAddress(%q) expected error", bad)
		}
	}
	for _, good := range []string{"192.168.1.25:5555", "phone.local:37123", "[::1]:5555"} {
		if _, err := ValidateWirelessAddress(good); err != nil {
			t.Errorf("ValidateWirelessAddress(%q) unexpected error: %v", good, err)
		}
	}

	for _, bad := range []string{"", "12345", "1234567", "12a456", "123456\n"} {
		if _, err := ValidatePairingCode(bad); err == nil {
			t.Errorf("ValidatePairingCode(%q) expected error", bad)
		}
	}
	if got, err := ValidatePairingCode("012345"); err != nil || got != "012345" {
		t.Fatalf("unexpected ValidatePairingCode result: %q, %v", got, err)
	}

	if got, err := ValidateActiveMobileTarget(""); err != nil || got != "" {
		t.Fatalf("expected empty target allowed, got %q, %v", got, err)
	}
	if got, err := ValidateActiveMobileTarget("avd:Pixel_8"); err != nil || got != "avd:Pixel_8" {
		t.Fatalf("expected avd target allowed, got %q, %v", got, err)
	}
	for _, bad := range []string{"avd:-bad", "avd: bad", "avd:a;b", "-flag"} {
		if _, err := ValidateActiveMobileTarget(bad); err == nil {
			t.Errorf("ValidateActiveMobileTarget(%q) expected error", bad)
		}
	}

	tmp := t.TempDir()
	txtFile := filepath.Join(tmp, "notexe.txt")
	if err := os.WriteFile(txtFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	exeFile := filepath.Join(tmp, "scrcpy.exe")
	if err := os.WriteFile(exeFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := ValidateCustomSDKPath(txtFile); err == nil {
		t.Errorf("expected file rejected as SDK dir")
	}
	if _, err := ValidateCustomSDKPath("-bad"); err == nil {
		t.Errorf("expected leading dash rejected as SDK dir")
	}
	if _, err := ValidateCustomSDKPath(filepath.Join(tmp, "missing")); err == nil {
		t.Errorf("expected missing SDK dir rejected")
	}
	if got, err := ValidateCustomSDKPath(tmp); err != nil || got != filepath.Clean(tmp) {
		t.Fatalf("expected valid SDK dir, got %q, %v", got, err)
	}

	if _, err := ValidateCustomScrcpyPath(txtFile); err == nil {
		t.Errorf("expected non-.exe file rejected for scrcpy")
	}
	if got, err := ValidateCustomScrcpyPath(exeFile); err != nil || got != filepath.Clean(exeFile) {
		t.Fatalf("expected valid scrcpy .exe, got %q, %v", got, err)
	}
	if got, err := ValidateCustomScrcpyPath(tmp); err != nil || got != filepath.Clean(tmp) {
		t.Fatalf("expected valid scrcpy dir, got %q, %v", got, err)
	}
}

func TestDetectToolsPriority(t *testing.T) {
	customSDK := `C:\Custom\Sdk`
	homeSDK := `C:\Home\Sdk`
	rootSDK := `C:\Root\Sdk`
	localApp := `C:\Users\Dev\AppData\Local`
	userProf := `C:\Users\Dev`

	files := map[string]bool{
		filepath.Join(customSDK, "platform-tools", "adb.exe"):      true,
		filepath.Join(homeSDK, "platform-tools", "adb.exe"):        true,
		filepath.Join(homeSDK, "emulator", "emulator.exe"):         true,
		filepath.Join(rootSDK, "emulator", "emulator.exe"):         true,
		filepath.Join(localApp, "Android", "Sdk", "platform-tools", "adb.exe"): true,
		filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "Genymobile.scrcpy_1", "scrcpy-win64", "scrcpy.exe"): true,
		filepath.Join(userProf, "scoop", "shims", "scrcpy.exe"):    true,
	}
	dirs := map[string]bool{
		`C:\CustomScrcpyDir`: true,
	}
	files[filepath.Join(`C:\CustomScrcpyDir`, "scrcpy.exe")] = true

	env := map[string]string{
		"ANDROID_HOME":     homeSDK,
		"ANDROID_SDK_ROOT": rootSDK,
		"LOCALAPPDATA":     localApp,
		"USERPROFILE":      userProf,
	}
	globs := map[string][]string{
		filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "Genymobile.scrcpy*", "*", "scrcpy.exe"): {
			filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "Genymobile.scrcpy_1", "scrcpy-win64", "scrcpy.exe"),
		},
	}

	mgr := newFakeFSManager(&fakeAndroidRunner{}, env, files, dirs, map[string]string{
		"adb.exe":      `C:\Path\platform-tools\adb.exe`,
		"emulator.exe": `C:\Path\emulator\emulator.exe`,
		"scrcpy.exe":   `C:\Path\scrcpy.exe`,
	}, globs)

	// Custom SDK wins for ADB, ANDROID_HOME wins over ANDROID_SDK_ROOT for emulator, custom scrcpy dir wins.
	st := mgr.DetectTools(customSDK, `C:\CustomScrcpyDir`)
	if st.ADBPath != filepath.Join(customSDK, "platform-tools", "adb.exe") {
		t.Fatalf("expected custom ADB, got %+v", st)
	}
	if st.EmulatorPath != filepath.Join(homeSDK, "emulator", "emulator.exe") {
		t.Fatalf("expected ANDROID_HOME emulator, got %+v", st)
	}
	if st.SDKPath != customSDK {
		t.Fatalf("expected SDKPath=%s, got %s", customSDK, st.SDKPath)
	}
	if st.ScrcpyPath != filepath.Join(`C:\CustomScrcpyDir`, "scrcpy.exe") {
		t.Fatalf("expected custom scrcpy, got %+v", st)
	}

	// Custom platform-tools path resolves sibling emulator and parent SDKPath.
	ptMgr := newFakeFSManager(&fakeAndroidRunner{}, map[string]string{}, map[string]bool{
		filepath.Join(customSDK, "platform-tools", "adb.exe"): true,
		filepath.Join(customSDK, "emulator", "emulator.exe"):  true,
	}, nil, nil, nil)
	ptSt := ptMgr.DetectTools(filepath.Join(customSDK, "platform-tools"), "")
	if !ptSt.ADBFound || !ptSt.EmulatorFound || ptSt.SDKPath != customSDK {
		t.Fatalf("expected platform-tools custom override to resolve SDK root, got %+v", ptSt)
	}

	// WinGet Packages glob fallback when LookPath fails.
	wgMgr := newFakeFSManager(&fakeAndroidRunner{}, env, files, nil, nil, globs)
	wgSt := wgMgr.DetectTools("", "")
	wantWG := filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "Genymobile.scrcpy_1", "scrcpy-win64", "scrcpy.exe")
	if wgSt.ScrcpyPath != wantWG {
		t.Fatalf("expected WinGet package scrcpy %s, got %s", wantWG, wgSt.ScrcpyPath)
	}

	// Scoop fallback when WinGet absent.
	scoopMgr := newFakeFSManager(&fakeAndroidRunner{}, map[string]string{"USERPROFILE": userProf}, map[string]bool{
		filepath.Join(userProf, "scoop", "shims", "scrcpy.exe"): true,
	}, nil, nil, nil)
	scoopSt := scoopMgr.DetectTools("", "")
	if scoopSt.ScrcpyPath != filepath.Join(userProf, "scoop", "shims", "scrcpy.exe") {
		t.Fatalf("expected scoop scrcpy, got %+v", scoopSt)
	}

	// LookPath fallback when env SDK dirs absent.
	lpMgr := newFakeFSManager(&fakeAndroidRunner{}, map[string]string{}, nil, nil, map[string]string{
		"adb.exe": `C:\Global\platform-tools\adb.exe`,
	}, nil)
	lpSt := lpMgr.DetectTools("", "")
	if !lpSt.ADBFound || lpSt.SDKPath != `C:\Global` {
		t.Fatalf("expected LookPath ADB and derived SDKPath, got %+v", lpSt)
	}
}

func TestScanStatePartialErrorAndAVDMerge(t *testing.T) {
	runner := &fakeAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			if strings.HasSuffix(binary, "adb.exe") && len(args) == 2 && args[0] == "devices" {
				return "List of devices attached\nemulator-5554 device model:sdk_gphone64_x86_64\n", nil
			}
			if strings.HasSuffix(binary, "adb.exe") && len(args) == 5 && args[2] == "emu" {
				return "Pixel_8\nOK\n", nil
			}
			if strings.HasSuffix(binary, "emulator.exe") {
				return "", errors.New("emulator crash")
			}
			return "", nil
		},
	}
	mgr := newFakeFSManager(runner, map[string]string{}, nil, nil, map[string]string{
		"adb.exe":      `C:\Sdk\platform-tools\adb.exe`,
		"emulator.exe": `C:\Sdk\emulator\emulator.exe`,
	}, nil)

	st := mgr.ScanState(context.Background(), "", "", "avd:Pixel_8")
	if len(st.Devices) != 1 || st.Devices[0].AVDName != "Pixel_8" || !st.Devices[0].IsActive {
		t.Fatalf("unexpected devices: %+v", st.Devices)
	}
	if !strings.Contains(st.ScanError, "emulator -list-avds") {
		t.Fatalf("expected emulator error recorded in ScanError, got %q", st.ScanError)
	}
	if st.ScannedAt != "2026-12-19T08:00:00Z" {
		t.Fatalf("unexpected ScannedAt: %q", st.ScannedAt)
	}
}

func TestStartAVDAndLaunchScrcpy(t *testing.T) {
	runner := &fakeAndroidRunner{}
	mgr := NewAndroidManager()
	mgr.Runner = runner

	tools := MobileToolStatus{
		EmulatorFound: true,
		EmulatorPath:  `C:\Sdk\emulator\emulator.exe`,
		ScrcpyFound:   true,
		ScrcpyPath:    `C:\Tools\scrcpy.exe`,
	}

	if err := mgr.StartAVD(context.Background(), tools, "Pixel_8", false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.StartAVD(context.Background(), tools, "Pixel_8", true); err != nil {
		t.Fatal(err)
	}
	wantWarm := []string{"-avd", "Pixel_8", "-gpu", "host", "-no-boot-anim"}
	wantCold := []string{"-avd", "Pixel_8", "-gpu", "host", "-no-boot-anim", "-no-snapshot-load"}
	if !reflect.DeepEqual(runner.detachedCalls[0].args, wantWarm) {
		t.Fatalf("warm AVD args=%v, want %v", runner.detachedCalls[0].args, wantWarm)
	}
	if !reflect.DeepEqual(runner.detachedCalls[1].args, wantCold) {
		t.Fatalf("cold AVD args=%v, want %v", runner.detachedCalls[1].args, wantCold)
	}

	if err := mgr.LaunchScrcpy(context.Background(), tools, "USB123", false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.LaunchScrcpy(context.Background(), tools, "USB123", true); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(runner.detachedCalls[2].args, []string{"-s", "USB123"}) {
		t.Fatalf("scrcpy args=%v", runner.detachedCalls[2].args)
	}
	if !reflect.DeepEqual(runner.detachedCalls[3].args, []string{"-s", "USB123", "--turn-screen-off", "--stay-awake"}) {
		t.Fatalf("scrcpy screenOff args=%v", runner.detachedCalls[3].args)
	}

	err := mgr.LaunchScrcpy(context.Background(), MobileToolStatus{}, "USB123", false)
	if err == nil || !strings.Contains(err.Error(), "winget install Genymobile.scrcpy") {
		t.Fatalf("expected winget install hint error, got %v", err)
	}
}

func TestSwitchDeviceToWiFi(t *testing.T) {
	tools := MobileToolStatus{ADBFound: true, ADBPath: `C:\Sdk\platform-tools\adb.exe`}

	// Reject emulator and wifi serials.
	mgr := &AndroidManager{Runner: &fakeAndroidRunner{}}
	if _, err := mgr.SwitchDeviceToWiFi(context.Background(), tools, "emulator-5554"); err == nil {
		t.Fatal("expected emulator rejected")
	}
	if _, err := mgr.SwitchDeviceToWiFi(context.Background(), tools, "192.168.1.5:5555"); err == nil {
		t.Fatal("expected wifi serial rejected")
	}
	if _, err := mgr.SwitchDeviceToWiFi(context.Background(), tools, "dev._adb-tls-connect._tcp"); err == nil {
		t.Fatal("expected tls wifi serial rejected")
	}

	// Happy path via ip route.
	routeRunner := &fakeAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			switch joined {
			case "-s USB123 tcpip 5555":
				return "restarting in TCP mode port: 5555", nil
			case "-s USB123 shell ip route":
				return "192.168.1.0/24 dev wlan0 src 192.168.1.44", nil
			case "connect 192.168.1.44:5555":
				return "connected to 192.168.1.44:5555", nil
			}
			return "", errors.New("unexpected args: " + joined)
		},
	}
	mgr.Runner = routeRunner
	addr, err := mgr.SwitchDeviceToWiFi(context.Background(), tools, "USB123")
	if err != nil || addr != "192.168.1.44:5555" {
		t.Fatalf("expected 192.168.1.44:5555, got %q, %v", addr, err)
	}

	// Fallback via wlan0 + connect failure detection.
	wlanRunner := &fakeAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			switch joined {
			case "-s USB123 tcpip 5555":
				return "ok", nil
			case "-s USB123 shell ip route":
				return "", nil
			case "-s USB123 shell ip -f inet addr show wlan0":
				return "inet 192.168.0.77/24 scope global wlan0", nil
			case "connect 192.168.0.77:5555":
				return "unable to connect to 192.168.0.77:5555", nil
			}
			return "", nil
		},
	}
	mgr.Runner = wlanRunner
	if _, err := mgr.SwitchDeviceToWiFi(context.Background(), tools, "USB123"); err == nil || !strings.Contains(err.Error(), "unable to connect") {
		t.Fatalf("expected connect failure error, got %v", err)
	}
}

func TestWirelessADBOperations(t *testing.T) {
	tools := MobileToolStatus{ADBFound: true, ADBPath: `C:\Sdk\platform-tools\adb.exe`}
	runner := &fakeAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			switch args[0] {
			case "connect":
				if args[1] == "192.168.1.99:5555" {
					return "failed to connect to 192.168.1.99:5555", nil
				}
				return "connected to " + args[1], nil
			case "pair":
				if args[2] == "000000" {
					return "Failed: Unable to start pairing client.", nil
				}
				return "Successfully paired to " + args[1], nil
			case "disconnect":
				return "disconnected " + args[1], nil
			}
			return "", nil
		},
	}
	mgr := &AndroidManager{Runner: runner}

	if out, err := mgr.ConnectWirelessADB(context.Background(), tools, "192.168.1.10:5555"); err != nil || !strings.Contains(out, "connected") {
		t.Fatalf("ConnectWirelessADB failed: %q, %v", out, err)
	}
	if _, err := mgr.ConnectWirelessADB(context.Background(), tools, "192.168.1.99:5555"); err == nil {
		t.Fatal("expected ConnectWirelessADB failure on failure text")
	}

	if out, err := mgr.PairWirelessADB(context.Background(), tools, "192.168.1.10:37123", "123456"); err != nil || !strings.Contains(out, "Successfully paired") {
		t.Fatalf("PairWirelessADB failed: %q, %v", out, err)
	}
	if _, err := mgr.PairWirelessADB(context.Background(), tools, "192.168.1.10:37123", "000000"); err == nil {
		t.Fatal("expected PairWirelessADB failure on failure text")
	}
	if _, err := mgr.PairWirelessADB(context.Background(), tools, "192.168.1.10:37123", "12ab"); err == nil {
		t.Fatal("expected PairWirelessADB validation failure")
	}

	if out, err := mgr.DisconnectWirelessADB(context.Background(), tools, "192.168.1.10:5555"); err != nil || !strings.Contains(out, "disconnected") {
		t.Fatalf("DisconnectWirelessADB failed: %q, %v", out, err)
	}
}

func generateTestRootCAPEM(t *testing.T, isCA bool) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "HavenAMP Test Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		IsCA:                  isCA,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

func TestReversePortsAndPushRootCA(t *testing.T) {
	tools := MobileToolStatus{ADBFound: true, ADBPath: `C:\Sdk\platform-tools\adb.exe`}
	tmp := t.TempDir()
	caPEM, _ := generateTestRootCAPEM(t, true)
	caFile := filepath.Join(tmp, "rootCA.crt")
	if err := os.WriteFile(caFile, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &fakeAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			if len(args) >= 4 && args[2] == "reverse" && args[3] == "tcp:443" {
				return "", errors.New("port busy")
			}
			return "ok", nil
		},
	}
	mgr := &AndroidManager{Runner: runner}

	if err := mgr.SetupReversePorts(context.Background(), tools, "USB1", []int{80, 3306}); err != nil {
		t.Fatalf("SetupReversePorts failed: %v", err)
	}
	if len(runner.runCalls) != 2 ||
		!reflect.DeepEqual(runner.runCalls[0].args, []string{"-s", "USB1", "reverse", "tcp:80", "tcp:80"}) ||
		!reflect.DeepEqual(runner.runCalls[1].args, []string{"-s", "USB1", "reverse", "tcp:3306", "tcp:3306"}) {
		t.Fatalf("unexpected reverse calls: %+v", runner.runCalls)
	}
	runner.runCalls = nil
	if err := mgr.SetupReversePorts(context.Background(), tools, "USB1", []int{80, 443}); err == nil || !strings.Contains(err.Error(), "tcp:443") {
		t.Fatalf("expected port context in error, got %v", err)
	}
	if len(runner.runCalls) != 3 ||
		!reflect.DeepEqual(runner.runCalls[0].args, []string{"-s", "USB1", "reverse", "tcp:80", "tcp:80"}) ||
		!reflect.DeepEqual(runner.runCalls[1].args, []string{"-s", "USB1", "reverse", "tcp:443", "tcp:443"}) ||
		!reflect.DeepEqual(runner.runCalls[2].args, []string{"-s", "USB1", "reverse", "--remove", "tcp:80"}) {
		t.Fatalf("expected rollback of tcp:80 on partial failure, got %+v", runner.runCalls)
	}

	origPortErr := errors.New("port busy")
	rbMgr := &AndroidManager{
		Runner: &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				if len(args) >= 4 && args[2] == "reverse" && args[3] == "tcp:443" {
					return "", origPortErr
				}
				if len(args) >= 5 && args[2] == "reverse" && args[3] == "--remove" && args[4] == "tcp:80" {
					return "", errors.New("remove failed")
				}
				return "ok", nil
			},
		},
	}
	if err := rbMgr.SetupReversePorts(context.Background(), tools, "USB1", []int{80, 443}); err == nil || !errors.Is(err, origPortErr) || !strings.Contains(err.Error(), "rollback failed") || !strings.Contains(err.Error(), "tcp:80") {
		t.Fatalf("expected wrapped original error with rollback failure details, got %v", err)
	}

	runner.runCalls = nil
	if err := mgr.ClearReversePorts(context.Background(), tools, "USB1"); err != nil {
		t.Fatalf("ClearReversePorts failed: %v", err)
	}
	if len(runner.runCalls) != 1 || !reflect.DeepEqual(runner.runCalls[0].args, []string{"-s", "USB1", "reverse", "--remove-all"}) {
		t.Fatalf("unexpected clear reverse calls: %+v", runner.runCalls)
	}

	runner.runCalls = nil
	fp, err := mgr.PushRootCA(context.Background(), tools, "USB1", caFile)
	if err != nil {
		t.Fatalf("PushRootCA failed: %v", err)
	}
	if len(strings.Split(fp, ":")) != 32 {
		t.Fatalf("expected 32-byte colon-separated SHA-256 fingerprint, got %q", fp)
	}
	if len(runner.runCalls) != 1 || !reflect.DeepEqual(runner.runCalls[0].args, []string{"-s", "USB1", "push", filepath.Clean(caFile), AndroidRootCADevicePath}) {
		t.Fatalf("unexpected PushRootCA calls: %+v", runner.runCalls)
	}
	if _, err := mgr.PushRootCA(context.Background(), tools, "USB1", filepath.Join(tmp, "missing.crt")); err == nil {
		t.Fatal("expected missing CA error")
	}
	if _, err := mgr.PushRootCA(context.Background(), tools, "USB1", "-bad.crt"); err == nil {
		t.Fatal("expected leading dash CA rejected")
	}
	if _, err := mgr.PushRootCA(context.Background(), tools, "USB1", tmp); err == nil {
		t.Fatal("expected directory CA rejected")
	}
}

func TestPushRootCARejectsPrivateKeyAndSymlink(t *testing.T) {
	tools := MobileToolStatus{ADBFound: true, ADBPath: `C:\Sdk\platform-tools\adb.exe`}
	runner := &fakeAndroidRunner{}
	mgr := &AndroidManager{Runner: runner}
	tmp := t.TempDir()

	caPEM, keyPEM := generateTestRootCAPEM(t, true)
	leafPEM, _ := generateTestRootCAPEM(t, false)

	validPath := filepath.Join(tmp, "valid-ca.crt")
	if err := os.WriteFile(validPath, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	keyOnlyPath := filepath.Join(tmp, "key-only.crt")
	if err := os.WriteFile(keyOnlyPath, keyPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	bundledPath := filepath.Join(tmp, "bundled.crt")
	if err := os.WriteFile(bundledPath, append(append([]byte(nil), caPEM...), keyPEM...), 0o644); err != nil {
		t.Fatal(err)
	}
	leafPath := filepath.Join(tmp, "leaf.crt")
	if err := os.WriteFile(leafPath, leafPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	badPEMPath := filepath.Join(tmp, "bad.crt")
	if err := os.WriteFile(badPEMPath, []byte("not-a-pem"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"private key only", keyOnlyPath},
		{"cert plus private key", bundledPath},
		{"non-CA leaf cert", leafPath},
		{"invalid PEM", badPEMPath},
		{"unc path", `\\127.0.0.1\c$\root.crt`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := mgr.PushRootCA(context.Background(), tools, "USB1", tc.path); err == nil {
				t.Fatalf("expected PushRootCA to reject %s (%q)", tc.name, tc.path)
			}
			if len(runner.runCalls) != 0 {
				t.Fatalf("adb push must not execute on invalid CA (%s)", tc.name)
			}
		})
	}

	t.Run("reparse junction", func(t *testing.T) {
		targetDir := filepath.Join(tmp, "realdir")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		juncPath := filepath.Join(tmp, "junc-ca.crt")
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", juncPath, targetDir).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
		if _, err := mgr.PushRootCA(context.Background(), tools, "USB1", juncPath); err == nil {
			t.Fatal("expected PushRootCA to reject reparse junction")
		}
		if len(runner.runCalls) != 0 {
			t.Fatal("adb push must not execute on reparse junction")
		}
	})

	t.Run("symlink", func(t *testing.T) {
		symPath := filepath.Join(tmp, "sym-ca.crt")
		if err := os.Symlink(validPath, symPath); err != nil {
			t.Skipf("file symlink privilege unavailable: %v", err)
		}
		if _, err := mgr.PushRootCA(context.Background(), tools, "USB1", symPath); err == nil {
			t.Fatal("expected PushRootCA to reject symlink")
		}
		if len(runner.runCalls) != 0 {
			t.Fatal("adb push must not execute on symlink")
		}
	})
}
