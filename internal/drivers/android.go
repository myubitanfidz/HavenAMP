//go:build windows

package drivers

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/windows"

	"havenamp/internal/core"
)

const (
	androidCmdTimeout                = 8 * time.Second
	androidToolsCacheTTL             = 30 * time.Second
	androidScanBudget                = 10 * time.Second
	androidEmuAVDQueryTimeout        = 2500 * time.Millisecond
	androidEmuQueryMaxParallel       = 4
	wifiConnectMaxAttempts           = 3
	wifiConnectDefaultRetryDelay     = 600 * time.Millisecond
	detachedEarlyExitProbeTimeout    = 250 * time.Millisecond
	detachedMaxStderrBytes           = 4096
	androidLaunchCooldownDefault     = 2 * time.Second
	createNewProcessGroupFlag uint32 = 0x00000200
	maxMobileIdentifierLen           = 128
	maxWirelessAddrLen               = 259
	adbWiFiPort                      = "5555"
	adbTLSConnectSuffix              = "_adb-tls-connect._tcp"
	wingetScrcpyInstallHint          = "winget install Genymobile.scrcpy"
	AndroidRootCADevicePath          = "/sdcard/Download/havenamp-rootCA.crt"
)

var (
	reAVDName     = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	reADBSerial   = regexp.MustCompile(`^[a-zA-Z0-9._:-]+$`)
	reHostname    = regexp.MustCompile(`^[a-zA-Z0-9.-]+$`)
	rePairingCode = regexp.MustCompile(`^[0-9]{6}$`)

	adbConnectFailureSubstrings = []string{
		"unable to connect",
		"cannot connect",
		"failed to connect",
		"refused",
		"error:",
	}
	adbPairFailureSubstrings = []string{
		"failed",
		"unable",
		"error",
		"refused",
		"invalid",
	}
)

// MobileToolStatus reports detection status and resolved paths for Android tooling.
type MobileToolStatus struct {
	ADBFound         bool   `json:"adbFound"`
	ADBPath          string `json:"adbPath"`
	EmulatorFound    bool   `json:"emulatorFound"`
	EmulatorPath     string `json:"emulatorPath"`
	ScrcpyFound      bool   `json:"scrcpyFound"`
	ScrcpyPath       string `json:"scrcpyPath"`
	SDKPath          string `json:"sdkPath"`
	CustomSDKPath    string `json:"customSdkPath,omitempty"`
	CustomScrcpyPath string `json:"customScrcpyPath,omitempty"`
}

// MobileDevice represents a physical Android device or AVD emulator.
type MobileDevice struct {
	ID         string `json:"id"`
	Serial     string `json:"serial"`
	Name       string `json:"name"`
	Model      string `json:"model,omitempty"`
	AVDName    string `json:"avdName,omitempty"`
	Connection string `json:"connection"` // "usb" | "wifi" | "avd"
	State      string `json:"state"`      // "device" | "offline" | "unauthorized" | "stopped"
	Running    bool   `json:"running"`
	IsActive   bool   `json:"isActive"`
}

// MobileDevicesState summarizes detected Android tooling and merged device/AVD state.
type MobileDevicesState struct {
	Tools          MobileToolStatus `json:"tools"`
	ActiveTargetID string           `json:"activeTargetId"`
	Devices        []MobileDevice   `json:"devices"`
	ScannedAt      string           `json:"scannedAt"`
	ScanError      string           `json:"scanError,omitempty"`
}

// AndroidRunner abstracts command execution and detached process launching for testability.
type AndroidRunner interface {
	Run(ctx context.Context, binary string, args ...string) (string, error)
	StartDetached(binary string, args ...string) error
}

type defaultAndroidRunner struct{}

func (defaultAndroidRunner) Run(ctx context.Context, binary string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, androidCmdTimeout)
		defer cancel()
	}
	return runHiddenCommand(runCtx, "", binary, args...)
}

var detachedTempLogSeq atomic.Uint64

func openDeleteOnCloseTempLog(prefix string) (*os.File, error) {
	seq := detachedTempLogSeq.Add(1)
	name := fmt.Sprintf("%s-%d-%d-%d.log", prefix, os.Getpid(), time.Now().UnixNano(), seq)
	fullPath := filepath.Join(os.TempDir(), name)
	ptr, err := windows.UTF16PtrFromString(fullPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.CREATE_ALWAYS,
		windows.FILE_ATTRIBUTE_TEMPORARY|windows.FILE_FLAG_DELETE_ON_CLOSE,
		0,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), fullPath), nil
}

func readBoundedTempLog(f *os.File, maxBytes int64) string {
	if f == nil || maxBytes <= 0 {
		return ""
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func startDetachedWithProbe(binary string, args []string, probeTimeout time.Duration) error {
	stderrFile, _ := openDeleteOnCloseTempLog("havenamp-detached")
	closeStderr := func() {
		if stderrFile != nil {
			_ = stderrFile.Close()
			stderrFile = nil
		}
	}

	cmd := exec.Command(binary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindowFlag | createNewProcessGroupFlag,
	}
	cmd.Dir = filepath.Dir(binary)
	if stderrFile != nil {
		cmd.Stderr = stderrFile
	}
	if err := cmd.Start(); err != nil {
		closeStderr()
		return fmt.Errorf("start %s: %w", filepath.Base(binary), err)
	}

	if cmd.Process != nil && probeTimeout > 0 {
		if procHandle, openErr := windows.OpenProcess(
			windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
			false,
			uint32(cmd.Process.Pid),
		); openErr == nil {
			waitMs := uint32(probeTimeout.Milliseconds())
			if waitMs == 0 {
				waitMs = 1
			}
			waitRes, waitErr := windows.WaitForSingleObject(procHandle, waitMs)
			if waitErr == nil && waitRes == windows.WAIT_OBJECT_0 {
				var exitCode uint32
				_ = windows.GetExitCodeProcess(procHandle, &exitCode)
				_ = windows.CloseHandle(procHandle)
				_ = cmd.Wait()
				stderrMsg := readBoundedTempLog(stderrFile, detachedMaxStderrBytes)
				closeStderr()
				if exitCode != 0 {
					if stderrMsg != "" {
						return fmt.Errorf("%s exited immediately (exit code %d): %s", filepath.Base(binary), exitCode, stderrMsg)
					}
					return fmt.Errorf("%s exited immediately (exit code %d)", filepath.Base(binary), exitCode)
				}
				return nil
			}
			_ = windows.CloseHandle(procHandle)
		}
	}

	closeStderr()
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

func (defaultAndroidRunner) StartDetached(binary string, args ...string) error {
	return startDetachedWithProbe(binary, args, detachedEarlyExitProbeTimeout)
}

type toolsCacheKey struct {
	customSDK    string
	customScrcpy string
}

// AndroidManager coordinates Android SDK tool discovery, ADB commands, AVDs, and scrcpy.
type AndroidManager struct {
	Runner         AndroidRunner
	BuildCommandFn func(ctx context.Context, workDir, binary string, args ...string) (string, error)
	Getenv         func(string) string
	LookPath       func(string) (string, error)
	Stat           func(string) (os.FileInfo, error)
	Glob           func(string) ([]string, error)
	Now            func() time.Time

	toolsMu         sync.Mutex
	toolsCacheValid bool
	toolsCacheKey   toolsCacheKey
	toolsCacheVal   MobileToolStatus
	toolsCacheAt    time.Time

	reverseMu           sync.Mutex
	managedReversePorts map[string]map[int]struct{}

	launchCooldownMu sync.Mutex
	lastLaunchAt     map[string]time.Time
	launchCooldown   time.Duration

	scanBudget            time.Duration
	emuAVDTimeout         time.Duration
	wifiConnectRetryDelay time.Duration
}

func (m *AndroidManager) effectiveLaunchCooldown() time.Duration {
	if m.launchCooldown > 0 {
		return m.launchCooldown
	}
	return androidLaunchCooldownDefault
}

func (m *AndroidManager) reserveLaunchCooldown(key, label string) (func(), error) {
	now := m.now()
	cooldown := m.effectiveLaunchCooldown()

	m.launchCooldownMu.Lock()
	if m.lastLaunchAt == nil {
		m.lastLaunchAt = make(map[string]time.Time)
	}
	if prev, ok := m.lastLaunchAt[key]; ok {
		if elapsed := now.Sub(prev); elapsed >= 0 && elapsed < cooldown {
			m.launchCooldownMu.Unlock()
			return nil, fmt.Errorf("%s was just launched; wait a moment before launching again", label)
		}
	}
	m.lastLaunchAt[key] = now
	m.launchCooldownMu.Unlock()

	return func() {
		m.launchCooldownMu.Lock()
		if cur, ok := m.lastLaunchAt[key]; ok && cur.Equal(now) {
			delete(m.lastLaunchAt, key)
		}
		m.launchCooldownMu.Unlock()
	}, nil
}

// InvalidateToolsCache clears cached DetectTools results so the next call re-probes SDK/PATH/WinGet.
func (m *AndroidManager) InvalidateToolsCache() {
	if m == nil {
		return
	}
	m.toolsMu.Lock()
	m.toolsCacheValid = false
	m.toolsCacheKey = toolsCacheKey{}
	m.toolsCacheVal = MobileToolStatus{}
	m.toolsCacheAt = time.Time{}
	m.toolsMu.Unlock()
}

func (m *AndroidManager) effectiveScanBudget() time.Duration {
	if m.scanBudget > 0 {
		return m.scanBudget
	}
	return androidScanBudget
}

func (m *AndroidManager) effectiveEmuAVDTimeout() time.Duration {
	if m.emuAVDTimeout > 0 {
		return m.emuAVDTimeout
	}
	return androidEmuAVDQueryTimeout
}

func (m *AndroidManager) effectiveWiFiConnectRetryDelay() time.Duration {
	if m.wifiConnectRetryDelay > 0 {
		return m.wifiConnectRetryDelay
	}
	return wifiConnectDefaultRetryDelay
}

func withContextBudget(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if budget <= 0 {
		return context.WithCancel(parent)
	}
	if deadline, ok := parent.Deadline(); ok && time.Until(deadline) <= budget {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, budget)
}

// NewAndroidManager creates an AndroidManager configured with Windows defaults.
func NewAndroidManager() *AndroidManager {
	return &AndroidManager{
		Runner:   defaultAndroidRunner{},
		Getenv:   os.Getenv,
		LookPath: exec.LookPath,
		Stat:     os.Stat,
		Glob:     filepath.Glob,
		Now:      time.Now,
	}
}

func (m *AndroidManager) runner() AndroidRunner {
	if m.Runner != nil {
		return m.Runner
	}
	return defaultAndroidRunner{}
}

func (m *AndroidManager) getenv(key string) string {
	if m.Getenv != nil {
		return m.Getenv(key)
	}
	return os.Getenv(key)
}

func (m *AndroidManager) lookPath(file string) (string, error) {
	if m.LookPath != nil {
		return m.LookPath(file)
	}
	return exec.LookPath(file)
}

func (m *AndroidManager) stat(path string) (os.FileInfo, error) {
	if m.Stat != nil {
		return m.Stat(path)
	}
	return os.Stat(path)
}

func (m *AndroidManager) glob(pattern string) ([]string, error) {
	if m.Glob != nil {
		return m.Glob(pattern)
	}
	return filepath.Glob(pattern)
}

func (m *AndroidManager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *AndroidManager) isFile(path string) bool {
	info, err := m.stat(path)
	return err == nil && !info.IsDir()
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func hasControlOrWhitespace(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func isSafePathInput(s string) bool {
	return s != "" && !hasControlChar(s) && !strings.HasPrefix(s, "-")
}

func validateRegularFilePath(raw, label, requiredExt string, statFn func(string) (os.FileInfo, error)) (string, error) {
	if hasControlChar(raw) {
		return "", fmt.Errorf("%s contains invalid control characters", label)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%s cannot be empty", label)
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("%s cannot start with '-'", label)
	}
	cleaned := filepath.Clean(s)
	if strings.HasPrefix(cleaned, "-") {
		return "", fmt.Errorf("%s cannot start with '-'", label)
	}
	if requiredExt != "" && !strings.EqualFold(filepath.Ext(cleaned), requiredExt) {
		return "", fmt.Errorf("%s %q must end with %s", label, cleaned, requiredExt)
	}
	if statFn == nil {
		statFn = os.Stat
	}
	info, err := statFn(cleaned)
	if err != nil {
		return "", fmt.Errorf("stat %s %q: %w", label, cleaned, err)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s %q is not a regular file", label, cleaned)
	}
	return cleaned, nil
}

// ValidateAVDName validates an Android Virtual Device name against injection and invalid chars.
func ValidateAVDName(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("AVD name contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("AVD name cannot be empty")
	}
	if len(s) > maxMobileIdentifierLen {
		return "", fmt.Errorf("AVD name exceeds %d characters", maxMobileIdentifierLen)
	}
	if strings.HasPrefix(s, "-") {
		return "", errors.New("AVD name cannot start with '-'")
	}
	if hasControlOrWhitespace(s) || !reAVDName.MatchString(s) {
		return "", fmt.Errorf("invalid AVD name %q", s)
	}
	return s, nil
}

// ValidateADBSerial validates an ADB device serial against flag injection and invalid chars.
func ValidateADBSerial(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("ADB serial contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("ADB serial cannot be empty")
	}
	if len(s) > maxMobileIdentifierLen {
		return "", fmt.Errorf("ADB serial exceeds %d characters", maxMobileIdentifierLen)
	}
	if strings.HasPrefix(s, "-") {
		return "", errors.New("ADB serial cannot start with '-'")
	}
	if hasControlOrWhitespace(s) || !reADBSerial.MatchString(s) {
		return "", fmt.Errorf("invalid ADB serial %q", s)
	}
	return s, nil
}

// ValidateWirelessAddress validates a host:port endpoint for adb connect/pair/disconnect.
func ValidateWirelessAddress(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("wireless address contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("wireless address cannot be empty")
	}
	if len(s) > maxWirelessAddrLen {
		return "", fmt.Errorf("wireless address exceeds %d characters", maxWirelessAddrLen)
	}
	if strings.HasPrefix(s, "-") {
		return "", errors.New("wireless address cannot start with '-'")
	}
	if hasControlOrWhitespace(s) {
		return "", errors.New("wireless address cannot contain whitespace")
	}

	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", fmt.Errorf("invalid wireless address %q: %w", s, err)
	}
	if portStr == "" {
		return "", fmt.Errorf("missing port in wireless address %q", s)
	}
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return "", fmt.Errorf("invalid port %q in wireless address", portStr)
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("port %q must be between 1 and 65535", portStr)
	}
	if host == "" {
		return "", fmt.Errorf("missing host in wireless address %q", s)
	}
	if net.ParseIP(host) == nil {
		if !reHostname.MatchString(host) ||
			strings.Contains(host, "..") ||
			strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") ||
			strings.HasPrefix(host, "-") || strings.HasSuffix(host, "-") {
			return "", fmt.Errorf("invalid host %q in wireless address", host)
		}
	}
	return s, nil
}

// ValidatePairingCode validates a 6-digit numeric wireless debugging pairing code.
func ValidatePairingCode(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("pairing code contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if !rePairingCode.MatchString(s) {
		return "", errors.New("pairing code must be exactly 6 digits")
	}
	return s, nil
}

// ValidateActiveMobileTarget validates an active target ID (empty, "avd:<name>", or ADB serial).
func ValidateActiveMobileTarget(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("active mobile target contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if hasControlOrWhitespace(s) {
		return "", errors.New("active mobile target cannot contain whitespace")
	}
	if strings.HasPrefix(s, "avd:") {
		name, err := ValidateAVDName(strings.TrimPrefix(s, "avd:"))
		if err != nil {
			return "", fmt.Errorf("invalid active AVD target: %w", err)
		}
		return "avd:" + name, nil
	}
	return ValidateADBSerial(s)
}

// ValidateCustomSDKPath validates an optional Android SDK directory override.
func ValidateCustomSDKPath(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("Android SDK path contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "-") {
		return "", errors.New("Android SDK path cannot start with '-'")
	}
	cleaned := filepath.Clean(s)
	if strings.HasPrefix(cleaned, "-") {
		return "", errors.New("Android SDK path cannot start with '-'")
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("Android SDK path %q: %w", cleaned, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("Android SDK path %q is not a directory", cleaned)
	}
	return cleaned, nil
}

// ValidateCustomScrcpyPath validates an optional scrcpy executable or directory override.
func ValidateCustomScrcpyPath(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("scrcpy path contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "-") {
		return "", errors.New("scrcpy path cannot start with '-'")
	}
	cleaned := filepath.Clean(s)
	if strings.HasPrefix(cleaned, "-") {
		return "", errors.New("scrcpy path cannot start with '-'")
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("scrcpy path %q: %w", cleaned, err)
	}
	if !info.IsDir() && !strings.EqualFold(filepath.Ext(cleaned), ".exe") {
		return "", fmt.Errorf("scrcpy path %q must be a .exe file or directory", cleaned)
	}
	return cleaned, nil
}

// DetectTools discovers adb.exe, emulator.exe, and scrcpy.exe using configured overrides and fallbacks.
// Results are cached for 30 seconds keyed by (customSDKPath, customScrcpyPath) until InvalidateToolsCache is called.
func (m *AndroidManager) DetectTools(customSDKPath, customScrcpyPath string) MobileToolStatus {
	customSDK := strings.TrimSpace(customSDKPath)
	customScrcpy := strings.TrimSpace(customScrcpyPath)
	cacheKey := toolsCacheKey{
		customSDK:    customSDK,
		customScrcpy: customScrcpy,
	}
	now := m.now()

	m.toolsMu.Lock()
	if m.toolsCacheValid && m.toolsCacheKey == cacheKey && now.Sub(m.toolsCacheAt) < androidToolsCacheTTL {
		cached := m.toolsCacheVal
		m.toolsMu.Unlock()
		return cached
	}
	m.toolsMu.Unlock()

	status := MobileToolStatus{
		CustomSDKPath:    customSDK,
		CustomScrcpyPath: customScrcpy,
	}

	type sdkCandidate struct {
		path     string
		isCustom bool
	}
	var sdkCandidates []sdkCandidate
	addSDK := func(raw string, isCustom bool) {
		p := strings.TrimSpace(raw)
		if !isSafePathInput(p) {
			return
		}
		sdkCandidates = append(sdkCandidates, sdkCandidate{path: filepath.Clean(p), isCustom: isCustom})
	}

	localAppData := strings.TrimSpace(m.getenv("LOCALAPPDATA"))
	userProfile := strings.TrimSpace(m.getenv("USERPROFILE"))

	addSDK(customSDK, true)
	addSDK(m.getenv("ANDROID_HOME"), false)
	addSDK(m.getenv("ANDROID_SDK_ROOT"), false)
	if localAppData != "" {
		addSDK(filepath.Join(localAppData, "Android", "Sdk"), false)
	} else if userProfile != "" {
		addSDK(filepath.Join(userProfile, "AppData", "Local", "Android", "Sdk"), false)
	}

	var adbSDKRoot, emuSDKRoot string
	for _, cand := range sdkCandidates {
		if !status.ADBFound {
			ptADB := filepath.Join(cand.path, "platform-tools", "adb.exe")
			if m.isFile(ptADB) {
				status.ADBFound = true
				status.ADBPath = ptADB
				adbSDKRoot = cand.path
			} else if cand.isCustom {
				directADB := filepath.Join(cand.path, "adb.exe")
				if m.isFile(directADB) {
					status.ADBFound = true
					status.ADBPath = directADB
					if strings.EqualFold(filepath.Base(cand.path), "platform-tools") {
						adbSDKRoot = filepath.Dir(cand.path)
					} else {
						adbSDKRoot = cand.path
					}
				}
			}
		}
		if !status.EmulatorFound {
			emu := filepath.Join(cand.path, "emulator", "emulator.exe")
			if m.isFile(emu) {
				status.EmulatorFound = true
				status.EmulatorPath = emu
				emuSDKRoot = cand.path
			} else if cand.isCustom && strings.EqualFold(filepath.Base(cand.path), "platform-tools") {
				siblingEmu := filepath.Join(filepath.Dir(cand.path), "emulator", "emulator.exe")
				if m.isFile(siblingEmu) {
					status.EmulatorFound = true
					status.EmulatorPath = siblingEmu
					emuSDKRoot = filepath.Dir(cand.path)
				}
			}
		}
	}

	if !status.ADBFound {
		if p, err := m.lookPath("adb.exe"); err == nil && strings.TrimSpace(p) != "" {
			status.ADBFound = true
			status.ADBPath = p
			adbSDKRoot = sdkRootFromToolPath(p, "platform-tools")
		}
	}
	if !status.EmulatorFound {
		if p, err := m.lookPath("emulator.exe"); err == nil && strings.TrimSpace(p) != "" {
			status.EmulatorFound = true
			status.EmulatorPath = p
			emuSDKRoot = sdkRootFromToolPath(p, "emulator")
		}
	}

	if adbSDKRoot != "" {
		status.SDKPath = adbSDKRoot
	} else if emuSDKRoot != "" {
		status.SDKPath = emuSDKRoot
	}

	if isSafePathInput(customScrcpy) {
		cleaned := filepath.Clean(customScrcpy)
		if info, err := m.stat(cleaned); err == nil {
			if !info.IsDir() && strings.EqualFold(filepath.Ext(cleaned), ".exe") {
				status.ScrcpyFound = true
				status.ScrcpyPath = cleaned
			} else if info.IsDir() {
				candidate := filepath.Join(cleaned, "scrcpy.exe")
				if m.isFile(candidate) {
					status.ScrcpyFound = true
					status.ScrcpyPath = candidate
				}
			}
		}
	}

	if !status.ScrcpyFound {
		if p, err := m.lookPath("scrcpy.exe"); err == nil && strings.TrimSpace(p) != "" {
			status.ScrcpyFound = true
			status.ScrcpyPath = p
		}
	}

	if !status.ScrcpyFound {
		if p := m.findKnownScrcpy(localAppData, userProfile); p != "" {
			status.ScrcpyFound = true
			status.ScrcpyPath = p
		}
	}

	m.toolsMu.Lock()
	m.toolsCacheValid = true
	m.toolsCacheKey = cacheKey
	m.toolsCacheVal = status
	m.toolsCacheAt = now
	m.toolsMu.Unlock()

	return status
}

func sdkRootFromToolPath(toolPath, expectedSubdir string) string {
	dir := filepath.Dir(filepath.Clean(toolPath))
	if strings.EqualFold(filepath.Base(dir), expectedSubdir) {
		return filepath.Dir(dir)
	}
	return dir
}

func (m *AndroidManager) findKnownScrcpy(localAppData, userProfile string) string {
	if localAppData != "" {
		direct := filepath.Join(localAppData, "Microsoft", "WinGet", "Links", "scrcpy.exe")
		if m.isFile(direct) {
			return direct
		}
		patterns := []string{
			filepath.Join(localAppData, "Microsoft", "WinGet", "Packages", "Genymobile.scrcpy*", "*", "scrcpy.exe"),
			filepath.Join(localAppData, "Microsoft", "WinGet", "Packages", "Genymobile.scrcpy*", "scrcpy.exe"),
		}
		for _, pattern := range patterns {
			matches, err := m.glob(pattern)
			if err != nil || len(matches) == 0 {
				continue
			}
			sort.Strings(matches)
			for _, match := range matches {
				if m.isFile(match) {
					return match
				}
			}
		}
	}

	var fallbacks []string
	if userProfile != "" {
		fallbacks = append(fallbacks,
			filepath.Join(userProfile, "scoop", "shims", "scrcpy.exe"),
			filepath.Join(userProfile, "scoop", "apps", "scrcpy", "current", "scrcpy.exe"),
		)
	}
	fallbacks = append(fallbacks, `C:\ProgramData\scoop\shims\scrcpy.exe`)
	for _, candidate := range fallbacks {
		if m.isFile(candidate) {
			return candidate
		}
	}
	return ""
}

func isWiFiSerial(serial string) bool {
	if strings.Contains(strings.ToLower(serial), adbTLSConnectSuffix) {
		return true
	}
	_, _, err := net.SplitHostPort(serial)
	return err == nil
}

func classifyADBConnection(serial string) string {
	if strings.HasPrefix(serial, "emulator-") {
		return "avd"
	}
	if isWiFiSerial(serial) {
		return "wifi"
	}
	return "usb"
}

// ParseADBDevicesOutput parses the output of `adb devices -l`.
func ParseADBDevicesOutput(output string) []MobileDevice {
	devices := []MobileDevice{}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "List of devices attached") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		serial, err := ValidateADBSerial(fields[0])
		if err != nil {
			continue
		}
		state := strings.ToLower(fields[1])
		model := ""
		for _, field := range fields[2:] {
			if strings.HasPrefix(field, "model:") {
				model = strings.ReplaceAll(strings.TrimPrefix(field, "model:"), "_", " ")
				break
			}
		}
		name := model
		if name == "" {
			name = serial
		}
		devices = append(devices, MobileDevice{
			ID:         serial,
			Serial:     serial,
			Name:       name,
			Model:      model,
			Connection: classifyADBConnection(serial),
			State:      state,
			Running:    state == "device",
		})
	}
	return devices
}

// ParseAVDListOutput parses `emulator -list-avds`, skipping log noise and deduplicating names.
func ParseAVDListOutput(output string) []string {
	seen := make(map[string]struct{})
	avds := []string{}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" ||
			strings.HasPrefix(line, "INFO |") ||
			strings.HasPrefix(line, "WARNING |") ||
			strings.HasPrefix(line, "ERROR |") {
			continue
		}
		name, err := ValidateAVDName(line)
		if err != nil {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		avds = append(avds, name)
	}
	return avds
}

func parseValidIPv4(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return ""
	}
	v4 := ip.To4()
	if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() {
		return ""
	}
	return v4.String()
}

// ParseDeviceWiFiIP extracts a non-loopback IPv4 address from `ip route` or `ip -f inet addr show wlan0`.
func ParseDeviceWiFiIP(routeOutput, wlanOutput string) string {
	fallbackIP := ""
	for _, rawLine := range strings.Split(routeOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] != "src" {
				continue
			}
			ip := parseValidIPv4(fields[i+1])
			if ip == "" {
				continue
			}
			if strings.Contains(strings.ToLower(line), "wlan") {
				return ip
			}
			if fallbackIP == "" {
				fallbackIP = ip
			}
		}
	}
	if fallbackIP != "" {
		return fallbackIP
	}

	for _, rawLine := range strings.Split(wlanOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] != "inet" {
				continue
			}
			addr := fields[i+1]
			if slash := strings.IndexByte(addr, '/'); slash >= 0 {
				addr = addr[:slash]
			}
			if ip := parseValidIPv4(addr); ip != "" {
				return ip
			}
		}
	}
	return ""
}

func mobileSortRank(d MobileDevice) int {
	switch d.State {
	case "device":
		switch d.Connection {
		case "usb":
			return 0
		case "wifi":
			return 1
		case "avd":
			return 2
		default:
			return 3
		}
	case "stopped":
		return 5
	default:
		return 4
	}
}

// MergeMobileDevices merges live ADB devices with configured AVDs and sorts deterministically.
func MergeMobileDevices(adbDevices []MobileDevice, avdNames []string, runningAVDBySerial map[string]string, activeTargetID string) []MobileDevice {
	activeTarget := strings.TrimSpace(activeTargetID)
	runningAVDs := make(map[string]struct{})
	merged := make([]MobileDevice, 0, len(adbDevices)+len(avdNames))

	for _, d := range adbDevices {
		item := d
		if item.Connection == "avd" || strings.HasPrefix(item.Serial, "emulator-") {
			if avdName := strings.TrimSpace(runningAVDBySerial[item.Serial]); avdName != "" {
				item.AVDName = avdName
				runningAVDs[strings.ToLower(avdName)] = struct{}{}
				lowerModel := strings.ToLower(strings.TrimSpace(item.Model))
				if lowerModel == "" || strings.HasPrefix(lowerModel, "sdk gphone") {
					item.Name = strings.ReplaceAll(avdName, "_", " ")
				}
			}
		}
		if activeTarget != "" && (item.ID == activeTarget || (item.AVDName != "" && "avd:"+item.AVDName == activeTarget)) {
			item.IsActive = true
		}
		merged = append(merged, item)
	}

	seenStopped := make(map[string]struct{})
	for _, rawName := range avdNames {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, isRunning := runningAVDs[key]; isRunning {
			continue
		}
		if _, dup := seenStopped[key]; dup {
			continue
		}
		seenStopped[key] = struct{}{}

		id := "avd:" + name
		merged = append(merged, MobileDevice{
			ID:         id,
			Serial:     "",
			Name:       strings.ReplaceAll(name, "_", " "),
			AVDName:    name,
			Connection: "avd",
			State:      "stopped",
			Running:    false,
			IsActive:   activeTarget != "" && activeTarget == id,
		})
	}

	sort.SliceStable(merged, func(i, j int) bool {
		ri, rj := mobileSortRank(merged[i]), mobileSortRank(merged[j])
		if ri != rj {
			return ri < rj
		}
		ni, nj := strings.ToLower(merged[i].Name), strings.ToLower(merged[j].Name)
		if ni != nj {
			return ni < nj
		}
		return merged[i].ID < merged[j].ID
	})

	return merged
}

func firstAVDNameLine(output string) string {
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.EqualFold(line, "OK") {
			continue
		}
		valid, err := ValidateAVDName(line)
		if err != nil {
			continue
		}
		return valid
	}
	return ""
}

// ScanState detects tools, queries ADB devices and AVDs in parallel within a bounded deadline budget,
// and returns the merged snapshot.
func (m *AndroidManager) ScanState(ctx context.Context, customSDKPath, customScrcpyPath, activeTargetID string) MobileDevicesState {
	tools := m.DetectTools(customSDKPath, customScrcpyPath)
	scanCtx, cancelScan := withContextBudget(ctx, m.effectiveScanBudget())
	defer cancelScan()

	var (
		adbDevices         []MobileDevice
		adbErrMsg          string
		runningAVDBySerial = make(map[string]string)
		avdNames           []string
		emuErrMsg          string
		wg                 sync.WaitGroup
	)

	if tools.ADBFound && tools.ADBPath != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := m.runner().Run(scanCtx, tools.ADBPath, "devices", "-l")
			if err != nil {
				adbErrMsg = fmt.Sprintf("adb devices: %v", err)
				return
			}
			parsed := ParseADBDevicesOutput(out)
			adbDevices = parsed

			var runningEmulators []string
			for _, d := range parsed {
				if strings.HasPrefix(d.Serial, "emulator-") && d.Running {
					runningEmulators = append(runningEmulators, d.Serial)
				}
			}
			if len(runningEmulators) == 0 {
				return
			}

			var (
				avdMu   sync.Mutex
				emuWg   sync.WaitGroup
				sem     = make(chan struct{}, androidEmuQueryMaxParallel)
				timeout = m.effectiveEmuAVDTimeout()
			)
			for _, serial := range runningEmulators {
				emuWg.Add(1)
				go func(ser string) {
					defer emuWg.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-scanCtx.Done():
						return
					}
					emuCtx, emuCancel := withContextBudget(scanCtx, timeout)
					avdOut, avdErr := m.runner().Run(emuCtx, tools.ADBPath, "-s", ser, "emu", "avd", "name")
					emuCancel()
					if avdErr != nil {
						return
					}
					if avdName := firstAVDNameLine(avdOut); avdName != "" {
						avdMu.Lock()
						runningAVDBySerial[ser] = avdName
						avdMu.Unlock()
					}
				}(serial)
			}
			emuWg.Wait()
		}()
	}

	if tools.EmulatorFound && tools.EmulatorPath != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := m.runner().Run(scanCtx, tools.EmulatorPath, "-list-avds")
			if err != nil {
				emuErrMsg = fmt.Sprintf("emulator -list-avds: %v", err)
				return
			}
			avdNames = ParseAVDListOutput(out)
		}()
	}

	wg.Wait()

	var scanErrors []string
	if adbErrMsg != "" {
		scanErrors = append(scanErrors, adbErrMsg)
	}
	if emuErrMsg != "" {
		scanErrors = append(scanErrors, emuErrMsg)
	}

	activeTarget := strings.TrimSpace(activeTargetID)
	return MobileDevicesState{
		Tools:          tools,
		ActiveTargetID: activeTarget,
		Devices:        MergeMobileDevices(adbDevices, avdNames, runningAVDBySerial, activeTarget),
		ScannedAt:      m.now().UTC().Format(time.RFC3339),
		ScanError:      strings.Join(scanErrors, "; "),
	}
}

// StartAVD launches an Android Virtual Device as a detached process with a per-AVD anti-duplicate cooldown.
func (m *AndroidManager) StartAVD(ctx context.Context, tools MobileToolStatus, avdName string, coldBoot bool) error {
	_ = ctx
	validName, err := ValidateAVDName(avdName)
	if err != nil {
		return err
	}
	if !tools.EmulatorFound || tools.EmulatorPath == "" {
		return errors.New("emulator.exe not found; configure Android SDK path")
	}
	rollbackCooldown, err := m.reserveLaunchCooldown("avd:"+strings.ToLower(validName), "AVD "+validName)
	if err != nil {
		return err
	}
	args := []string{"-avd", validName, "-gpu", "host", "-no-boot-anim"}
	if coldBoot {
		args = append(args, "-no-snapshot-load")
	}
	if err := m.runner().StartDetached(tools.EmulatorPath, args...); err != nil {
		rollbackCooldown()
		return fmt.Errorf("launch AVD %s: %w", validName, err)
	}
	return nil
}

// LaunchScrcpy opens scrcpy for the given ADB serial as a detached process with a per-serial anti-duplicate cooldown.
func (m *AndroidManager) LaunchScrcpy(ctx context.Context, tools MobileToolStatus, serial string, screenOff bool) error {
	_ = ctx
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return err
	}
	if !tools.ScrcpyFound || tools.ScrcpyPath == "" {
		return fmt.Errorf("scrcpy.exe not found; install it with: %s", wingetScrcpyInstallHint)
	}
	rollbackCooldown, err := m.reserveLaunchCooldown("scrcpy:"+strings.ToLower(validSerial), "scrcpy for "+validSerial)
	if err != nil {
		return err
	}
	args := []string{"-s", validSerial, "--window-title", "HavenAMP - " + validSerial}
	if screenOff {
		args = append(args, "--turn-screen-off", "--stay-awake")
	}
	if err := m.runner().StartDetached(tools.ScrcpyPath, args...); err != nil {
		rollbackCooldown()
		return fmt.Errorf("launch scrcpy for %s: %w", validSerial, err)
	}
	return nil
}

func containsAnySubstr(s string, subs []string) bool {
	lower := strings.ToLower(s)
	for _, sub := range subs {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func wrapADBErr(op string, out string, err error) error {
	if out != "" {
		return fmt.Errorf("%s: %s: %w", op, out, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func requireADB(tools MobileToolStatus) error {
	if !tools.ADBFound || tools.ADBPath == "" {
		return errors.New("adb.exe not found; configure Android SDK path")
	}
	return nil
}

// SwitchDeviceToWiFi detects a USB device's Wi-Fi IPv4 while USB is stable, enables TCP/IP ADB,
// and retries `adb connect` briefly while `adbd` restarts on port 5555.
func (m *AndroidManager) SwitchDeviceToWiFi(ctx context.Context, tools MobileToolStatus, serial string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(validSerial, "emulator-") {
		return "", errors.New("cannot switch an emulator to Wi-Fi ADB")
	}
	if isWiFiSerial(validSerial) {
		return "", errors.New("device is already connected over Wi-Fi ADB")
	}
	if err := requireADB(tools); err != nil {
		return "", err
	}

	// Query Wi-Fi IPv4 BEFORE `adb tcpip 5555`, because tcpip restarts adbd and drops USB briefly.
	routeOut, _ := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "shell", "ip", "route")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ip := ParseDeviceWiFiIP(routeOut, "")
	if ip == "" {
		wlanOut, _ := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "shell", "ip", "-f", "inet", "addr", "show", "wlan0")
		if err := ctx.Err(); err != nil {
			return "", err
		}
		ip = ParseDeviceWiFiIP("", wlanOut)
	}
	if ip == "" {
		return "", errors.New("could not determine device Wi-Fi IPv4 address")
	}

	if out, err := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "tcpip", adbWiFiPort); err != nil {
		return "", wrapADBErr("adb tcpip", out, err)
	}

	addr := net.JoinHostPort(ip, adbWiFiPort)
	retryDelay := m.effectiveWiFiConnectRetryDelay()
	var lastErr error
	for attempt := 0; attempt < wifiConnectMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		connOut, err := m.runner().Run(ctx, tools.ADBPath, "connect", addr)
		if err == nil && !containsAnySubstr(connOut, adbConnectFailureSubstrings) {
			return addr, nil
		}
		if err != nil {
			lastErr = wrapADBErr("adb connect "+addr, connOut, err)
		} else {
			lastErr = fmt.Errorf("adb connect %s failed: %s", addr, connOut)
		}
		if attempt < wifiConnectMaxAttempts-1 {
			timer := time.NewTimer(retryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}
	}
	return "", lastErr
}

// ConnectWirelessADB connects ADB to a wireless host:port endpoint.
func (m *AndroidManager) ConnectWirelessADB(ctx context.Context, tools MobileToolStatus, address string) (string, error) {
	validAddr, err := ValidateWirelessAddress(address)
	if err != nil {
		return "", err
	}
	if err := requireADB(tools); err != nil {
		return "", err
	}
	out, err := m.runner().Run(ctx, tools.ADBPath, "connect", validAddr)
	if err != nil {
		return "", wrapADBErr("adb connect "+validAddr, out, err)
	}
	if containsAnySubstr(out, adbConnectFailureSubstrings) {
		return "", fmt.Errorf("adb connect %s failed: %s", validAddr, out)
	}
	return out, nil
}

// PairWirelessADB pairs ADB with an Android 11+ wireless debugging endpoint using a 6-digit code.
func (m *AndroidManager) PairWirelessADB(ctx context.Context, tools MobileToolStatus, address, code string) (string, error) {
	validAddr, err := ValidateWirelessAddress(address)
	if err != nil {
		return "", err
	}
	validCode, err := ValidatePairingCode(code)
	if err != nil {
		return "", err
	}
	if err := requireADB(tools); err != nil {
		return "", err
	}
	out, err := m.runner().Run(ctx, tools.ADBPath, "pair", validAddr, validCode)
	if err != nil {
		return "", wrapADBErr("adb pair "+validAddr, out, err)
	}
	if containsAnySubstr(out, adbPairFailureSubstrings) {
		return "", fmt.Errorf("adb pair %s failed: %s", validAddr, out)
	}
	return out, nil
}

// DisconnectWirelessADB disconnects a wireless ADB endpoint.
func (m *AndroidManager) DisconnectWirelessADB(ctx context.Context, tools MobileToolStatus, address string) (string, error) {
	validAddr, err := ValidateWirelessAddress(address)
	if err != nil {
		return "", err
	}
	if err := requireADB(tools); err != nil {
		return "", err
	}
	out, err := m.runner().Run(ctx, tools.ADBPath, "disconnect", validAddr)
	if err != nil {
		return "", wrapADBErr("adb disconnect "+validAddr, out, err)
	}
	return out, nil
}

// SetupReversePorts forwards each local TCP port from the Android device back to the host via adb reverse.
func (m *AndroidManager) SetupReversePorts(ctx context.Context, tools MobileToolStatus, serial string, ports []int) error {
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return err
	}
	validPorts, err := ValidateBridgePorts(ports)
	if err != nil {
		return err
	}
	if err := requireADB(tools); err != nil {
		return err
	}
	applied := make([]int, 0, len(validPorts))
	for _, port := range validPorts {
		spec := fmt.Sprintf("tcp:%d", port)
		out, err := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "reverse", spec, spec)
		if err != nil {
			origErr := wrapADBErr(fmt.Sprintf("adb reverse tcp:%d on %s", port, validSerial), out, err)
			rbCtx := ctx
			if ctx != nil && ctx.Err() != nil {
				var rbCancel context.CancelFunc
				rbCtx, rbCancel = context.WithTimeout(context.WithoutCancel(ctx), androidCmdTimeout)
				defer rbCancel()
			}
			var rollbackErrs []string
			for i := len(applied) - 1; i >= 0; i-- {
				prevSpec := fmt.Sprintf("tcp:%d", applied[i])
				if _, rbErr := m.runner().Run(rbCtx, tools.ADBPath, "-s", validSerial, "reverse", "--remove", prevSpec); rbErr != nil {
					rollbackErrs = append(rollbackErrs, fmt.Sprintf("%s: %v", prevSpec, rbErr))
				}
			}
			if len(rollbackErrs) > 0 {
				return fmt.Errorf("%w (rollback failed for %s)", origErr, strings.Join(rollbackErrs, ", "))
			}
			return origErr
		}
		applied = append(applied, port)
	}

	m.reverseMu.Lock()
	if m.managedReversePorts == nil {
		m.managedReversePorts = make(map[string]map[int]struct{})
	}
	portSet := m.managedReversePorts[validSerial]
	if portSet == nil {
		portSet = make(map[int]struct{}, len(applied))
		m.managedReversePorts[validSerial] = portSet
	}
	for _, port := range applied {
		portSet[port] = struct{}{}
	}
	m.reverseMu.Unlock()
	return nil
}

// ClearReversePorts removes only HavenAMP-managed adb reverse mappings on the target device
// so external bridges (Metro Bundler, Flutter DevTools, Android Studio) remain intact.
func (m *AndroidManager) ClearReversePorts(ctx context.Context, tools MobileToolStatus, serial string) error {
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return err
	}
	if err := requireADB(tools); err != nil {
		return err
	}

	m.reverseMu.Lock()
	portSet := m.managedReversePorts[validSerial]
	tracked := make([]int, 0, len(portSet))
	for port := range portSet {
		tracked = append(tracked, port)
	}
	m.reverseMu.Unlock()

	if len(tracked) == 0 {
		return nil
	}
	sort.Ints(tracked)

	var errs []error
	removed := make([]int, 0, len(tracked))
	for _, port := range tracked {
		spec := fmt.Sprintf("tcp:%d", port)
		out, runErr := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "reverse", "--remove", spec)
		if runErr != nil {
			errs = append(errs, wrapADBErr("adb reverse --remove "+spec, out, runErr))
			continue
		}
		removed = append(removed, port)
	}

	if len(removed) > 0 {
		m.reverseMu.Lock()
		if current := m.managedReversePorts[validSerial]; current != nil {
			for _, port := range removed {
				delete(current, port)
			}
			if len(current) == 0 {
				delete(m.managedReversePorts, validSerial)
			}
		}
		m.reverseMu.Unlock()
	}

	return errors.Join(errs...)
}

const maxRootCACertBytes = 64 * 1024

func validateRootCACertFile(caPath string) (string, string, error) {
	if hasControlChar(caPath) {
		return "", "", errors.New("Root CA path contains invalid control characters")
	}
	s := strings.TrimSpace(caPath)
	if s == "" {
		return "", "", errors.New("Root CA path cannot be empty")
	}
	if strings.HasPrefix(s, "-") {
		return "", "", errors.New("Root CA path cannot start with '-'")
	}
	if strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `//`) {
		return "", "", fmt.Errorf("UNC path is not allowed for Root CA: %s", s)
	}
	cleaned := filepath.Clean(s)
	if strings.HasPrefix(cleaned, "-") {
		return "", "", errors.New("Root CA path cannot start with '-'")
	}

	lstatInfo, err := os.Lstat(cleaned)
	if err != nil {
		return "", "", fmt.Errorf("stat Root CA path %q: %w", cleaned, err)
	}
	if lstatInfo.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleaned, lstatInfo) {
		return "", "", fmt.Errorf("Root CA path %q must not be a symlink or reparse point", cleaned)
	}
	if !lstatInfo.Mode().IsRegular() {
		return "", "", fmt.Errorf("Root CA path %q is not a regular file", cleaned)
	}
	if lstatInfo.Size() > maxRootCACertBytes {
		return "", "", fmt.Errorf("Root CA file %q exceeds %d bytes", cleaned, maxRootCACertBytes)
	}

	f, err := os.Open(cleaned)
	if err != nil {
		return "", "", fmt.Errorf("open Root CA %q: %w", cleaned, err)
	}
	defer func() {
		_ = f.Close()
	}()

	fdInfo, err := f.Stat()
	if err != nil {
		return "", "", fmt.Errorf("stat open Root CA %q: %w", cleaned, err)
	}
	if !fdInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fdInfo) {
		return "", "", fmt.Errorf("Root CA file %q changed while opening", cleaned)
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxRootCACertBytes+1))
	if err != nil {
		return "", "", fmt.Errorf("read Root CA %q: %w", cleaned, err)
	}
	if len(raw) > maxRootCACertBytes {
		return "", "", fmt.Errorf("Root CA file %q exceeds %d bytes", cleaned, maxRootCACertBytes)
	}

	var certBlock *pem.Block
	rest := raw
	for len(strings.TrimSpace(string(rest))) > 0 {
		block, rem := pem.Decode(rest)
		if block == nil {
			return "", "", errors.New("Root CA file contains invalid non-PEM data")
		}
		if strings.Contains(strings.ToUpper(block.Type), "PRIVATE KEY") {
			return "", "", errors.New("refusing to push Root CA containing a PRIVATE KEY")
		}
		if block.Type != "CERTIFICATE" {
			return "", "", fmt.Errorf("unexpected PEM block type %q in Root CA file", block.Type)
		}
		if certBlock != nil {
			return "", "", errors.New("Root CA file must contain exactly one CERTIFICATE PEM block")
		}
		certBlock = block
		rest = rem
	}
	if certBlock == nil {
		return "", "", errors.New("Root CA file does not contain a valid CERTIFICATE PEM block")
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return "", "", fmt.Errorf("parse Root CA X.509 certificate: %w", err)
	}
	if !cert.IsCA {
		return "", "", errors.New("certificate is not a CA (IsCA=false)")
	}

	sum := sha256.Sum256(cert.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return cleaned, strings.Join(parts, ":"), nil
}

// PushRootCA pushes the HavenAMP Root CA certificate to /sdcard/Download/havenamp-rootCA.crt
// and returns the certificate's SHA-256 thumbprint.
func (m *AndroidManager) PushRootCA(ctx context.Context, tools MobileToolStatus, serial string, caPath string) (string, error) {
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return "", err
	}
	if err := requireADB(tools); err != nil {
		return "", err
	}
	cleaned, fingerprint, err := validateRootCACertFile(caPath)
	if err != nil {
		return "", err
	}
	out, err := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "push", cleaned, AndroidRootCADevicePath)
	if err != nil {
		return "", wrapADBErr("adb push Root CA", out, err)
	}
	return fingerprint, nil
}
