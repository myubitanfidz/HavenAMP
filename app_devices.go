//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/config"
	"havenamp/internal/drivers"
	"havenamp/internal/vhost"
)

type MobileToolStatus = drivers.MobileToolStatus
type MobileDevice = drivers.MobileDevice
type MobileDevicesState = drivers.MobileDevicesState
type ProjectMobileInfo = drivers.ProjectMobileInfo
type MobileRunResult = drivers.MobileRunResult
type MobileBuildStatus = drivers.MobileBuildStatus

func androidManagerFromSnapshot(s appSnapshot) *drivers.AndroidManager {
	if s.androidMgr != nil {
		return s.androidMgr
	}
	return drivers.NewAndroidManager()
}

func snapshotContext(s appSnapshot) context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

// GetMobileDevicesState returns detected Android tools and merged physical/AVD devices.
func (a *App) GetMobileDevicesState() MobileDevicesState {
	s, err := a.snapshot()
	if err != nil {
		return MobileDevicesState{
			Devices:   []MobileDevice{},
			ScannedAt: time.Now().UTC().Format(time.RFC3339),
			ScanError: err.Error(),
		}
	}
	return androidManagerFromSnapshot(s).ScanState(
		snapshotContext(s),
		s.cfg.AndroidSDKPath,
		s.cfg.ScrcpyPath,
		s.cfg.ActiveMobileTarget,
	)
}

// SetActiveMobileTarget persists the selected mobile target ID (or clears it when empty).
func (a *App) SetActiveMobileTarget(targetID string) ActionResult {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	validTarget, err := drivers.ValidateActiveMobileTarget(targetID)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	nextCfg := s.cfg
	nextCfg.ActiveMobileTarget = validTarget
	cfgPath := filepath.Join(s.paths.Root, "config", "app.json")
	if err := config.Save(cfgPath, nextCfg); err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("save config: %v", err)}
	}

	a.stateMu.Lock()
	a.cfg.ActiveMobileTarget = validTarget
	a.stateMu.Unlock()

	if validTarget == "" {
		return ActionResult{Success: true, Message: "Active mobile target cleared"}
	}
	return ActionResult{Success: true, Message: fmt.Sprintf("Active mobile target set to %s", validTarget)}
}

// StartAndroidAVD launches an Android Virtual Device as a detached process.
func (a *App) StartAndroidAVD(avdName string, coldBoot bool) ActionResult {
	a.mobileOpMu.Lock()
	defer a.mobileOpMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if err := mgr.StartAVD(snapshotContext(s), tools, avdName, coldBoot); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{Success: true, Message: fmt.Sprintf("Started AVD %s", avdName)}
}

// MirrorAndroidDevice launches scrcpy for the specified ADB device serial.
func (a *App) MirrorAndroidDevice(serial string, screenOff bool) ActionResult {
	a.mobileOpMu.Lock()
	defer a.mobileOpMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if err := mgr.LaunchScrcpy(snapshotContext(s), tools, serial, screenOff); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{Success: true, Message: fmt.Sprintf("Mirroring started for %s", serial)}
}

// SwitchAndroidDeviceToWiFi switches a USB-connected Android device to wireless ADB on port 5555.
func (a *App) SwitchAndroidDeviceToWiFi(serial string) ActionResult {
	a.mobileOpMu.Lock()
	defer a.mobileOpMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	addr, err := mgr.SwitchDeviceToWiFi(snapshotContext(s), tools, serial)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{Success: true, Message: fmt.Sprintf("Connected wirelessly to %s", addr)}
}

// ConnectWirelessAndroidDevice connects ADB to a wireless host:port endpoint.
func (a *App) ConnectWirelessAndroidDevice(address string) ActionResult {
	a.mobileOpMu.Lock()
	defer a.mobileOpMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	out, err := mgr.ConnectWirelessADB(snapshotContext(s), tools, address)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if out == "" {
		out = fmt.Sprintf("Connected to %s", address)
	}
	return ActionResult{Success: true, Message: out}
}

// PairWirelessAndroidDevice pairs ADB with a wireless debugging endpoint using a 6-digit code.
func (a *App) PairWirelessAndroidDevice(address string, code string) ActionResult {
	a.mobileOpMu.Lock()
	defer a.mobileOpMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	out, err := mgr.PairWirelessADB(snapshotContext(s), tools, address, code)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if out == "" {
		out = fmt.Sprintf("Paired with %s", address)
	}
	return ActionResult{Success: true, Message: out}
}

// DisconnectWirelessAndroidDevice disconnects a wireless ADB endpoint.
func (a *App) DisconnectWirelessAndroidDevice(address string) ActionResult {
	a.mobileOpMu.Lock()
	defer a.mobileOpMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	out, err := mgr.DisconnectWirelessADB(snapshotContext(s), tools, address)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if out == "" {
		out = fmt.Sprintf("Disconnected from %s", address)
	}
	return ActionResult{Success: true, Message: out}
}

// UpdateMobileToolPaths validates and persists custom Android SDK and scrcpy paths.
func (a *App) UpdateMobileToolPaths(sdkPath string, scrcpyPath string) ActionResult {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	validSDK, err := drivers.ValidateCustomSDKPath(sdkPath)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	validScrcpy, err := drivers.ValidateCustomScrcpyPath(scrcpyPath)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	nextCfg := s.cfg
	nextCfg.AndroidSDKPath = validSDK
	nextCfg.ScrcpyPath = validScrcpy
	cfgPath := filepath.Join(s.paths.Root, "config", "app.json")
	if err := config.Save(cfgPath, nextCfg); err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("save config: %v", err)}
	}

	a.stateMu.Lock()
	a.cfg.AndroidSDKPath = validSDK
	a.cfg.ScrcpyPath = validScrcpy
	a.stateMu.Unlock()

	return ActionResult{Success: true, Message: "Mobile tool paths saved"}
}

func isOnlineMobileDevice(d MobileDevice) bool {
	return d.State == "device" && d.Serial != ""
}

func mobileDeviceMatchesTarget(d MobileDevice, target string) bool {
	return d.ID == target || d.Serial == target || (d.AVDName != "" && "avd:"+d.AVDName == target)
}

func findOnlineTarget(devices []MobileDevice, target, label string) (MobileDevice, error) {
	for _, d := range devices {
		if !mobileDeviceMatchesTarget(d, target) {
			continue
		}
		if !isOnlineMobileDevice(d) {
			return MobileDevice{}, fmt.Errorf("%s %s is %s (not online)", label, d.Name, d.State)
		}
		return d, nil
	}
	return MobileDevice{}, fmt.Errorf("%s %s is not connected", label, target)
}

func resolveOnlineTargetDevice(ctx context.Context, mgr *drivers.AndroidManager, cfg config.AppConfig, explicitSerial string) (MobileDevice, error) {
	var validExplicit string
	if trimmed := strings.TrimSpace(explicitSerial); trimmed != "" {
		var err error
		validExplicit, err = drivers.ValidateActiveMobileTarget(trimmed)
		if err != nil {
			return MobileDevice{}, err
		}
	}

	state := mgr.ScanState(ctx, cfg.AndroidSDKPath, cfg.ScrcpyPath, cfg.ActiveMobileTarget)
	if validExplicit != "" {
		return findOnlineTarget(state.Devices, validExplicit, "device")
	}
	if activeTarget := strings.TrimSpace(cfg.ActiveMobileTarget); activeTarget != "" {
		return findOnlineTarget(state.Devices, activeTarget, "active target")
	}

	var online []MobileDevice
	for _, d := range state.Devices {
		if isOnlineMobileDevice(d) {
			online = append(online, d)
		}
	}
	if len(online) == 1 {
		return online[0], nil
	}
	if len(online) == 0 {
		return MobileDevice{}, errors.New("no online Android device found; connect a device or start an AVD in Devices")
	}
	return MobileDevice{}, errors.New("multiple Android devices online; select an active target in Devices")
}

func resolveMobileProject(s appSnapshot, projectID string) (vhost.Project, ProjectMobileInfo, error) {
	id := strings.TrimSpace(projectID)
	if id == "" {
		return vhost.Project{}, ProjectMobileInfo{}, errors.New("project ID cannot be empty")
	}
	if s.registry == nil {
		return vhost.Project{}, ProjectMobileInfo{}, errors.New("project registry is not initialized")
	}
	proj, ok := s.registry.Get(id)
	if !ok {
		return vhost.Project{}, ProjectMobileInfo{}, fmt.Errorf("project %q not found", id)
	}
	info := drivers.DetectMobileProject(proj.RootPath)
	if !info.IsMobile {
		return vhost.Project{}, ProjectMobileInfo{}, fmt.Errorf("project %q is not a mobile project", proj.Name)
	}
	return proj, info, nil
}

func formatBridgePorts(ports []int) string {
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ", ")
}

func (a *App) setMobileBuildStage(projectID, stage, apkPath string) {
	a.mobileBuildMu.Lock()
	if a.mobileBuildStatus == nil {
		a.mobileBuildStatus = make(map[string]drivers.MobileBuildStatus)
	}
	a.mobileBuildStatus[projectID] = drivers.MobileBuildStatus{
		Running: true,
		Stage:   stage,
		APKPath: apkPath,
	}
	a.mobileBuildMu.Unlock()
}

func (a *App) cancelAllMobileBuilds() {
	a.mobileBuildMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.mobileBuildCancels))
	for _, cancel := range a.mobileBuildCancels {
		cancels = append(cancels, cancel)
	}
	a.mobileBuildMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// GetProjectMobileInfos detects Android/Flutter metadata for registered projects on-demand and merges live build state.
func (a *App) GetProjectMobileInfos() map[string]ProjectMobileInfo {
	result := make(map[string]ProjectMobileInfo)
	s, err := a.snapshot()
	if err != nil || s.registry == nil {
		return result
	}
	projects := s.registry.List()

	a.mobileBuildMu.Lock()
	statusCopy := make(map[string]MobileBuildStatus, len(a.mobileBuildStatus))
	for k, v := range a.mobileBuildStatus {
		statusCopy[k] = v
	}
	a.mobileBuildMu.Unlock()

	for _, p := range projects {
		info := drivers.DetectMobileProject(p.RootPath)
		if st, ok := statusCopy[p.ID]; ok {
			info.BuildStatus = st
		}
		result[p.ID] = info
	}
	return result
}

// RunProjectOnDevice checks whether the project's applicationId is installed on the target device and launches it.
func (a *App) RunProjectOnDevice(projectID string, serial string) MobileRunResult {
	var (
		resProjectID       = projectID
		resSerial          string
		resDeviceName      string
		resAppID           string
		resProjectType     string
		resDetectedAPKPath string
	)
	makeResult := func(status, msg string) MobileRunResult {
		return MobileRunResult{
			Status:          status,
			Message:         msg,
			ProjectID:       resProjectID,
			Serial:          resSerial,
			DeviceName:      resDeviceName,
			ApplicationID:   resAppID,
			ProjectType:     resProjectType,
			DetectedAPKPath: resDetectedAPKPath,
		}
	}

	s, err := a.snapshot()
	if err != nil {
		return makeResult("error", err.Error())
	}
	proj, info, err := resolveMobileProject(s, projectID)
	if err != nil {
		return makeResult("error", err.Error())
	}
	resProjectID = proj.ID
	resProjectType = info.ProjectType
	resDetectedAPKPath = info.DetectedAPKPath

	appID, err := drivers.ValidateApplicationID(info.ApplicationID)
	if err != nil {
		return makeResult("error", fmt.Sprintf("applicationId not found or invalid: %v", err))
	}
	resAppID = appID

	targetSerial := ""
	if strings.TrimSpace(serial) != "" {
		targetSerial, err = drivers.ValidateActiveMobileTarget(serial)
		if err != nil {
			return makeResult("error", err.Error())
		}
	}

	mgr := androidManagerFromSnapshot(s)
	ctx := snapshotContext(s)
	device, err := resolveOnlineTargetDevice(ctx, mgr, s.cfg, targetSerial)
	if err != nil {
		return makeResult("device_offline", err.Error())
	}
	resSerial = device.Serial
	resDeviceName = device.Name

	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	installed, err := mgr.IsPackageInstalled(ctx, tools, device.Serial, appID)
	if err != nil {
		return makeResult("error", err.Error())
	}
	if !installed {
		return makeResult("apk_missing", fmt.Sprintf("%s is not installed on %s", appID, device.Name))
	}

	if err := mgr.LaunchApp(ctx, tools, device.Serial, appID); err != nil {
		return makeResult("error", err.Error())
	}

	return makeResult("launched", fmt.Sprintf("Launched %s on %s", appID, device.Name))
}

// PickAPKFile opens a single-instance native file dialog filtered to *.apk and returns the validated path in Data.
func (a *App) PickAPKFile(projectID string) ActionResult {
	if !a.apkDialogOpen.CompareAndSwap(false, true) {
		return ActionResult{Success: false, Message: "APK file dialog is already open"}
	}
	defer a.apkDialogOpen.Store(false)

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	defaultDir := ""
	if trimmedID := strings.TrimSpace(projectID); trimmedID != "" && s.registry != nil {
		if proj, ok := s.registry.Get(trimmedID); ok {
			if info, statErr := os.Stat(proj.RootPath); statErr == nil && info.IsDir() {
				defaultDir = proj.RootPath
			}
		}
	}

	a.stateMu.RLock()
	pickFn := a.pickAPKFileFn
	a.stateMu.RUnlock()

	var selected string
	if pickFn != nil {
		selected, err = pickFn(snapshotContext(s), defaultDir)
	} else {
		if s.ctx == nil {
			return ActionResult{Success: false, Message: "Window context is not ready"}
		}
		selected, err = wailsRuntime.OpenFileDialog(s.ctx, wailsRuntime.OpenDialogOptions{
			Title:            "Pilih File APK Android",
			DefaultDirectory: defaultDir,
			Filters: []wailsRuntime.FileFilter{
				{
					DisplayName: "Android Package (*.apk)",
					Pattern:     "*.apk",
				},
			},
		})
	}
	if err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("open APK dialog: %v", err)}
	}
	if strings.TrimSpace(selected) == "" {
		return ActionResult{Success: false, Message: ""}
	}

	validPath, err := drivers.ValidateAPKPath(selected)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("APK dipilih: %s", filepath.Base(validPath)),
		Data:    validPath,
	}
}

// InstallProjectAPK installs an APK onto the target device and launches the project's applicationId.
func (a *App) InstallProjectAPK(projectID string, serial string, apkPath string) ActionResult {
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	_, info, err := resolveMobileProject(s, projectID)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	appID, err := drivers.ValidateApplicationID(info.ApplicationID)
	if err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("applicationId not found or invalid: %v", err)}
	}
	validAPK, err := drivers.ValidateAPKPath(apkPath)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	mgr := androidManagerFromSnapshot(s)
	ctx := snapshotContext(s)
	device, err := resolveOnlineTargetDevice(ctx, mgr, s.cfg, serial)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if err := mgr.InstallAPK(ctx, tools, device.Serial, validAPK); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if err := mgr.LaunchApp(ctx, tools, device.Serial, appID); err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("APK installed on %s, but launch failed: %v", device.Name, err)}
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Installed and launched %s on %s", appID, device.Name),
		Data:    validAPK,
	}
}

// BuildAndInstallProjectAPK builds the project's debug APK inside a Job Object, installs it, and launches the app.
func (a *App) BuildAndInstallProjectAPK(projectID string, serial string) ActionResult {
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Application is shutting down"}
	}
	proj, info, err := resolveMobileProject(s, projectID)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if !info.CanBuild {
		return ActionResult{Success: false, Message: fmt.Sprintf("Project %q cannot be built automatically", proj.Name)}
	}
	appID, err := drivers.ValidateApplicationID(info.ApplicationID)
	if err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("applicationId not found or invalid: %v", err)}
	}

	mgr := androidManagerFromSnapshot(s)
	baseCtx := snapshotContext(s)
	device, err := resolveOnlineTargetDevice(baseCtx, mgr, s.cfg, serial)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	buildCtx, cancel := context.WithCancel(baseCtx)
	a.mobileBuildMu.Lock()
	if a.quitting.Load() {
		a.mobileBuildMu.Unlock()
		cancel()
		return ActionResult{Success: false, Message: "Application is shutting down"}
	}
	if a.mobileBuildCancels == nil {
		a.mobileBuildCancels = make(map[string]context.CancelFunc)
	}
	if a.mobileBuildStatus == nil {
		a.mobileBuildStatus = make(map[string]drivers.MobileBuildStatus)
	}
	if _, running := a.mobileBuildCancels[proj.ID]; running {
		a.mobileBuildMu.Unlock()
		cancel()
		return ActionResult{Success: false, Message: fmt.Sprintf("Build already running for %s", proj.Name)}
	}
	a.mobileBuildCancels[proj.ID] = cancel
	a.mobileBuildStatus[proj.ID] = drivers.MobileBuildStatus{Running: true, Stage: "building"}
	a.mobileBuildMu.Unlock()

	finalStatus := drivers.MobileBuildStatus{Running: false, Stage: "failed"}
	defer func() {
		cancel()
		a.mobileBuildMu.Lock()
		delete(a.mobileBuildCancels, proj.ID)
		a.mobileBuildStatus[proj.ID] = finalStatus
		a.mobileBuildMu.Unlock()
	}()

	apkPath, err := mgr.BuildProjectDebugAPK(buildCtx, proj.RootPath, info.ProjectType)
	if buildCtx.Err() != nil {
		finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "canceled"}
		return ActionResult{Success: false, Message: "Mobile build canceled"}
	}
	if err != nil {
		finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "failed", LastError: err.Error()}
		return ActionResult{Success: false, Message: err.Error()}
	}

	a.setMobileBuildStage(proj.ID, "installing", apkPath)
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if err := mgr.InstallAPK(buildCtx, tools, device.Serial, apkPath); err != nil {
		if buildCtx.Err() != nil {
			finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "canceled", APKPath: apkPath}
			return ActionResult{Success: false, Message: "Mobile build canceled"}
		}
		finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "failed", LastError: err.Error(), APKPath: apkPath}
		return ActionResult{Success: false, Message: err.Error(), Data: apkPath}
	}
	if buildCtx.Err() != nil {
		finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "canceled", APKPath: apkPath}
		return ActionResult{Success: false, Message: "Mobile build canceled"}
	}

	a.setMobileBuildStage(proj.ID, "launching", apkPath)
	if err := mgr.LaunchApp(buildCtx, tools, device.Serial, appID); err != nil {
		if buildCtx.Err() != nil {
			finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "canceled", APKPath: apkPath}
			return ActionResult{Success: false, Message: "Mobile build canceled"}
		}
		finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "failed", LastError: err.Error(), APKPath: apkPath}
		return ActionResult{Success: false, Message: fmt.Sprintf("APK installed on %s, but launch failed: %v", device.Name, err), Data: apkPath}
	}

	finalStatus = drivers.MobileBuildStatus{Running: false, Stage: "idle", APKPath: apkPath}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Built, installed, and launched %s on %s", appID, device.Name),
		Data:    apkPath,
	}
}

// CancelProjectMobileBuild cancels an active mobile build/install/launch operation for projectID.
func (a *App) CancelProjectMobileBuild(projectID string) ActionResult {
	id := strings.TrimSpace(projectID)
	if id == "" {
		return ActionResult{Success: false, Message: "Project ID cannot be empty"}
	}
	a.mobileBuildMu.Lock()
	cancel, ok := a.mobileBuildCancels[id]
	a.mobileBuildMu.Unlock()
	if !ok {
		return ActionResult{Success: false, Message: "No active build for this project"}
	}
	cancel()
	return ActionResult{Success: true, Message: "Build cancellation requested"}
}

// SetupDevicePortBridge forwards the requested local TCP ports from the target device back to the host.
func (a *App) SetupDevicePortBridge(serial string, ports []int) ActionResult {
	validPorts, err := drivers.ValidateBridgePorts(ports)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	ctx := snapshotContext(s)
	device, err := resolveOnlineTargetDevice(ctx, mgr, s.cfg, serial)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if err := mgr.SetupReversePorts(ctx, tools, device.Serial, validPorts); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Port bridge active on %s (%s)", device.Name, formatBridgePorts(validPorts)),
	}
}

// ClearDevicePortBridge removes all adb reverse port forwards on the target device.
func (a *App) ClearDevicePortBridge(serial string) ActionResult {
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	mgr := androidManagerFromSnapshot(s)
	ctx := snapshotContext(s)
	device, err := resolveOnlineTargetDevice(ctx, mgr, s.cfg, serial)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	if err := mgr.ClearReversePorts(ctx, tools, device.Serial); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Cleared port bridges on %s", device.Name),
	}
}

// PushRootCAToDevice pushes HavenAMP's Root CA certificate to /sdcard/Download/havenamp-rootCA.crt on the target device.
func (a *App) PushRootCAToDevice(serial string) ActionResult {
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if s.sslMgr == nil {
		return ActionResult{Success: false, Message: "SSL manager is not initialized"}
	}
	caPath := s.sslMgr.RootCertPath()

	mgr := androidManagerFromSnapshot(s)
	ctx := snapshotContext(s)
	device, err := resolveOnlineTargetDevice(ctx, mgr, s.cfg, serial)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	tools := mgr.DetectTools(s.cfg.AndroidSDKPath, s.cfg.ScrcpyPath)
	fingerprint, err := mgr.PushRootCA(ctx, tools, device.Serial, caPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ActionResult{
				Success: false,
				Message: "HavenAMP Root CA not found; generate or trust the Root CA in Projects/Settings first",
			}
		}
		return ActionResult{Success: false, Message: err.Error()}
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Pushed Root CA to %s (%s) — SHA-256: %s", device.Name, drivers.AndroidRootCADevicePath, fingerprint),
		Data:    fingerprint,
	}
}
