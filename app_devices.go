//go:build windows

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/drivers"
)

type MobileToolStatus = drivers.MobileToolStatus
type MobileDevice = drivers.MobileDevice
type MobileDevicesState = drivers.MobileDevicesState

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
	a.opMu.Lock()
	defer a.opMu.Unlock()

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
	a.opMu.Lock()
	defer a.opMu.Unlock()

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
	a.opMu.Lock()
	defer a.opMu.Unlock()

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
	a.opMu.Lock()
	defer a.opMu.Unlock()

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
	a.opMu.Lock()
	defer a.opMu.Unlock()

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
	a.opMu.Lock()
	defer a.opMu.Unlock()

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
