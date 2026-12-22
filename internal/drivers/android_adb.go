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
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"havenamp/internal/core"
)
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
