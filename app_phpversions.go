//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/db"
	"havenamp/internal/dbbackup"
	"havenamp/internal/drivers"
	"havenamp/internal/runtimecontrol"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
)

// PHPVersionsOverview summarizes all discovered PHP versions, their isolated FastCGI ports, and active global selection.
type PHPVersionsOverview struct {
	GlobalVersionID string                          `json:"globalVersionId"`
	GlobalPort      int                             `json:"globalPort"`
	PHPRunning      bool                            `json:"phpRunning"`
	Versions        []runtimecontrol.PHPVersionInfo `json:"versions"`
}

// PHPVersionSwitchResult reports the outcome of switching HavenAMP's global PHP version.
type PHPVersionSwitchResult struct {
	Overview       PHPVersionsOverview `json:"overview"`
	NginxValidated bool                `json:"nginxValidated"`
	NginxReloaded  bool                `json:"nginxReloaded"`
	Message        string              `json:"message"`
}

// DomainPHPVersionResult reports the outcome of switching a .test domain's PHP version.
type DomainPHPVersionResult struct {
	Project        vhost.Project       `json:"project"`
	Projects       []vhost.Project     `json:"projects"`
	Overview       PHPVersionsOverview `json:"overview"`
	NginxValidated bool                `json:"nginxValidated"`
	NginxReloaded  bool                `json:"nginxReloaded"`
	Message        string              `json:"message"`
}

// GetPHPVersions returns discovered PHP runtimes, isolated FastCGI ports, and global status.
func (a *App) GetPHPVersions() (PHPVersionsOverview, error) {
	s, err := a.snapshot()
	if err != nil {
		return PHPVersionsOverview{}, err
	}
	overview := buildPHPVersionsOverview(s)
	if globalVer, verErr := runtimecontrol.ResolvePHPVersion(overview.Versions, ""); verErr == nil {
		a.stateMu.Lock()
		a.globalPHPVersion = globalVer.Version
		a.globalPHPPort = globalVer.Port
		a.stateMu.Unlock()
	}
	return overview, nil
}

// SetGlobalPHPVersion switches HavenAMP's global PHP version, ensures its FastCGI pool is running
// if PHP is active, updates Nginx vhosts, runs `nginx -t`, and rolls back automatically on failure.
func (a *App) SetGlobalPHPVersion(versionID string) (PHPVersionSwitchResult, error) {
	trimmed := strings.TrimSpace(versionID)
	if trimmed == "" || strings.EqualFold(trimmed, runtimecontrol.PHPVersionGlobal) || !runtimecontrol.IsSafePHPVersionID(trimmed) {
		return PHPVersionSwitchResult{}, fmt.Errorf("versi PHP tujuan %q tidak valid", versionID)
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return PHPVersionSwitchResult{}, err
	}

	versions, portMap := discoverPHPVersionsForSnapshot(s)
	target, err := runtimecontrol.ResolvePHPVersion(versions, trimmed)
	if err != nil {
		return PHPVersionSwitchResult{}, err
	}

	prevCfg := s.cfg
	prevCfg.PHPVersionPorts = runtimecontrol.CopyPortMap(s.cfg.PHPVersionPorts)
	prevAutoConfigs, err := s.vhostGen.SnapshotAutoConfigs()
	if err != nil {
		return PHPVersionSwitchResult{}, err
	}
	prevNginxConf, prevNginxConfExists, err := readOptionalFile(s.paths.NginxConfFile())
	if err != nil {
		return PHPVersionSwitchResult{}, fmt.Errorf("gagal mengambil snapshot nginx.conf: %w", err)
	}
	prevRunning := isAnyPHPActive(s)

	nextCfg := prevCfg.Clone()
	nextCfg.ActivePHPVersion = target.ID
	nextCfg.PHPVersionPorts = portMap
	if err := config.Validate(nextCfg); err != nil {
		return PHPVersionSwitchResult{}, err
	}

	prepared, prepErr := a.preparePHPState(nextCfg, nil)
	if prepErr != nil {
		return PHPVersionSwitchResult{}, prepErr
	}

	cfgPath := filepath.Join(s.paths.Root, "config", "app.json")
	if err := config.Save(cfgPath, prepared.cfg); err != nil {
		return PHPVersionSwitchResult{}, err
	}

	a.stateMu.Lock()
	a.applyPreparedPHPStateLocked(prepared)
	a.stateMu.Unlock()
	if a.versionCache != nil {
		a.versionCache.Reset()
	}

	nextSnap, err := a.snapshot()
	if err != nil {
		return PHPVersionSwitchResult{}, err
	}

	startedNow := false
	rollback := func(cause error) (PHPVersionSwitchResult, error) {
		if startedNow && nextSnap.phpPools != nil {
			_ = nextSnap.phpPools.StopVersion(target.ID)
		}
		_ = nextSnap.vhostGen.RestoreAutoConfigs(prevAutoConfigs)
		var warnings []string
		if rbErr := restoreOptionalFile(s.paths.NginxConfFile(), prevNginxConf, prevNginxConfExists); rbErr != nil {
			warnings = append(warnings, fmt.Sprintf("rollback nginx.conf gagal: %v", rbErr))
		}
		_ = config.Save(cfgPath, prevCfg)

		prevPrepared, rbPrepErr := a.preparePHPState(prevCfg, nil)
		a.stateMu.Lock()
		if rbPrepErr == nil {
			a.applyPreparedPHPStateLocked(prevPrepared)
		} else {
			a.cfg = prevCfg.Clone()
		}
		a.stateMu.Unlock()
		if a.versionCache != nil {
			a.versionCache.Reset()
		}
		a.refreshTrayTooltip()
		if len(warnings) > 0 {
			return PHPVersionSwitchResult{}, fmt.Errorf("%w (%s)", cause, strings.Join(warnings, " | "))
		}
		return PHPVersionSwitchResult{}, cause
	}

	if prevRunning && nextSnap.phpPools != nil {
		started, startErr := nextSnap.phpPools.EnsureVersionRunning(target.ID)
		if startErr != nil {
			return rollback(fmt.Errorf("gagal menyalakan pool PHP %s: %w", target.Label, startErr))
		}
		startedNow = started
	}

	if nextSnap.nginx != nil && (nextSnap.nginx.IsInstalled() || pathExists(nextSnap.paths.NginxConfFile())) {
		if writeErr := nextSnap.nginx.WriteConfig(); writeErr != nil {
			return rollback(fmt.Errorf("gagal menulis konfigurasi Nginx: %w", writeErr))
		}
	}

	projects := nextSnap.registry.List()
	if _, syncErr := nextSnap.vhostGen.SyncAll(projects); syncErr != nil {
		return rollback(fmt.Errorf("gagal menyinkronkan vhost Nginx: %w", syncErr))
	}

	ctx := nextSnap.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	validated, valErr := a.validateNginxBeforeReload(ctx, nextSnap)
	if valErr != nil {
		return rollback(fmt.Errorf("pra-validasi nginx -t gagal (perubahan dibatalkan otomatis): %w", valErr))
	}

	nginxReloaded := false
	if nextSnap.nginx != nil && nextSnap.nginx.Status().Running {
		if reloadErr := nextSnap.nginx.Reload(); reloadErr != nil {
			return rollback(fmt.Errorf("reload Nginx gagal (perubahan dibatalkan otomatis): %w", reloadErr))
		}
		nginxReloaded = true
	}

	if strings.EqualFold(filepath.Clean(filepath.Dir(target.Dir)), filepath.Clean(nextSnap.paths.PHPDir())) {
		_, _ = sys.SwitchPHPVersion(nextSnap.paths.PHPDir(), target.ID)
	}

	if prevRunning && nextSnap.phpPools != nil {
		nextVersions, _ := discoverPHPVersionsForSnapshot(nextSnap)
		_ = nextSnap.phpPools.StopUnused(neededPHPVersionSet(nextVersions, target.ID, projects))
	}

	a.stopGlobalInheritedQueueWorkers(projects)

	if a.versionCache != nil {
		a.versionCache.Invalidate(filepath.Join(nextSnap.paths.PHPCurrentDir(), "php-cgi.exe"))
		a.versionCache.Invalidate(target.CGIExePath)
	}
	a.refreshTrayTooltip()

	finalSnap, err := a.snapshot()
	if err != nil {
		return PHPVersionSwitchResult{}, err
	}
	return PHPVersionSwitchResult{
		Overview:       buildPHPVersionsOverview(finalSnap),
		NginxValidated: validated,
		NginxReloaded:  nginxReloaded,
		Message:        fmt.Sprintf("Versi PHP global berpindah ke %s (127.0.0.1:%d).", target.Label, target.Port),
	}, nil
}

// SetDomainPHPVersion sets one .test domain's PHP version ("global" or a specific version ID),
// routes its Nginx `fastcgi_pass 127.0.0.1:<port>;`, runs `nginx -t`, and rolls back on failure.
func (a *App) SetDomainPHPVersion(projectID string, versionID string) (DomainPHPVersionResult, error) {
	normalized := vhost.NormalizeProjectPHPVersion(versionID)
	if normalized != vhost.PHPVersionGlobal && !runtimecontrol.IsSafePHPVersionID(normalized) {
		return DomainPHPVersionResult{}, fmt.Errorf("versi PHP domain %q tidak valid", versionID)
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return DomainPHPVersionResult{}, err
	}

	prevProject, ok := s.registry.Get(projectID)
	if !ok {
		return DomainPHPVersionResult{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", projectID)
	}
	if prevProject.IsProxy() {
		return DomainPHPVersionResult{}, fmt.Errorf("proyek reverse proxy %s tidak menggunakan PHP-FPM", prevProject.Domain)
	}

	versions, portMap := discoverPHPVersionsForSnapshot(s)
	targetVer, err := runtimecontrol.ResolvePHPVersion(versions, normalized)
	if err != nil {
		return DomainPHPVersionResult{}, err
	}

	storedChoice := vhost.PHPVersionGlobal
	if normalized != vhost.PHPVersionGlobal {
		storedChoice = targetVer.ID
	}

	prevProjectPHP := prevProject.PHPVersion
	prevCfg := s.cfg
	prevCfg.PHPVersionPorts = runtimecontrol.CopyPortMap(s.cfg.PHPVersionPorts)
	prevAutoConfigs, err := s.vhostGen.SnapshotAutoConfigs()
	if err != nil {
		return DomainPHPVersionResult{}, err
	}
	prevRunning := isAnyPHPActive(s)

	cfgPath := filepath.Join(s.paths.Root, "config", "app.json")
	cfgUpdated := false
	if len(portMap) > 0 && !intMapsEqual(prevCfg.PHPVersionPorts, portMap) {
		nextCfg := prevCfg.Clone()
		nextCfg.PHPVersionPorts = portMap
		if err := config.Validate(nextCfg); err != nil {
			return DomainPHPVersionResult{}, err
		}
		prepared, prepErr := a.preparePHPState(nextCfg, nil)
		if prepErr != nil {
			return DomainPHPVersionResult{}, prepErr
		}
		if err := config.Save(cfgPath, prepared.cfg); err != nil {
			return DomainPHPVersionResult{}, err
		}
		a.stateMu.Lock()
		a.applyPreparedPHPStateLocked(prepared)
		a.stateMu.Unlock()
		if a.versionCache != nil {
			a.versionCache.Reset()
		}
		cfgUpdated = true
	}

	nextSnap, err := a.snapshot()
	if err != nil {
		return DomainPHPVersionResult{}, err
	}

	startedNow := false
	registryUpdated := false
	rollback := func(cause error) (DomainPHPVersionResult, error) {
		if registryUpdated {
			_, _ = nextSnap.registry.SetPHPVersion(projectID, prevProjectPHP)
		}
		_ = nextSnap.vhostGen.RestoreAutoConfigs(prevAutoConfigs)
		if startedNow && nextSnap.phpPools != nil {
			_ = nextSnap.phpPools.StopVersion(targetVer.ID)
		}
		if cfgUpdated {
			_ = config.Save(cfgPath, prevCfg)
			prevPrepared, rbPrepErr := a.preparePHPState(prevCfg, nil)
			a.stateMu.Lock()
			if rbPrepErr == nil {
				a.applyPreparedPHPStateLocked(prevPrepared)
			} else {
				a.cfg = prevCfg.Clone()
			}
			a.stateMu.Unlock()
			if a.versionCache != nil {
				a.versionCache.Reset()
			}
		}
		a.refreshTrayTooltip()
		return DomainPHPVersionResult{}, cause
	}

	if prevRunning && nextSnap.phpPools != nil {
		started, startErr := nextSnap.phpPools.EnsureVersionRunning(targetVer.ID)
		if startErr != nil {
			return rollback(fmt.Errorf("gagal menyalakan pool PHP %s: %w", targetVer.Label, startErr))
		}
		startedNow = started
	}

	updatedProject, err := nextSnap.registry.SetPHPVersion(projectID, storedChoice)
	if err != nil {
		return rollback(err)
	}
	registryUpdated = true

	projects := nextSnap.registry.List()
	if _, syncErr := nextSnap.vhostGen.SyncAll(projects); syncErr != nil {
		return rollback(fmt.Errorf("gagal menyinkronkan vhost Nginx: %w", syncErr))
	}

	ctx := nextSnap.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	validated, valErr := a.validateNginxBeforeReload(ctx, nextSnap)
	if valErr != nil {
		return rollback(fmt.Errorf("pra-validasi nginx -t gagal (perubahan versi PHP domain dibatalkan otomatis): %w", valErr))
	}

	nginxReloaded := false
	if nextSnap.nginx != nil && nextSnap.nginx.Status().Running {
		if reloadErr := nextSnap.nginx.Reload(); reloadErr != nil {
			return rollback(fmt.Errorf("reload Nginx gagal (perubahan versi PHP domain dibatalkan otomatis): %w", reloadErr))
		}
		nginxReloaded = true
	}

	if prevRunning && nextSnap.phpPools != nil {
		nextVersions, _ := discoverPHPVersionsForSnapshot(nextSnap)
		globalID := effectiveGlobalPHPVersionID(nextVersions, nextSnap.cfg)
		_ = nextSnap.phpPools.StopUnused(neededPHPVersionSet(nextVersions, globalID, projects))
	}

	_, _ = a.stopProjectQueueWorker(projectID)

	a.refreshTrayTooltip()
	finalSnap, err := a.snapshot()
	if err != nil {
		return DomainPHPVersionResult{}, err
	}

	modeText := targetVer.Label
	if storedChoice == vhost.PHPVersionGlobal {
		modeText = fmt.Sprintf("Global (%s)", targetVer.Label)
	}
	return DomainPHPVersionResult{
		Project:        updatedProject,
		Projects:       projects,
		Overview:       buildPHPVersionsOverview(finalSnap),
		NginxValidated: validated,
		NginxReloaded:  nginxReloaded,
		Message:        fmt.Sprintf("Domain %s diarahkan ke %s (127.0.0.1:%d).", updatedProject.Domain, modeText, targetVer.Port),
	}, nil
}

type preparedPHPState struct {
	cfg           config.AppConfig
	globalVersion string
	globalPort    int
	vhostGen      *vhost.NginxGenerator
	php           *drivers.PHPDriver
	nginx         *drivers.NginxDriver
	mysql         *drivers.MySQLDriver
	dbMgr         *db.MySQLManager
	dbBackupMgr   *dbbackup.Manager
}

// preparePHPState computes PHP version discovery, vhost generator, and service drivers
// outside a.stateMu.Lock() so callers only hold stateMu for a nanosecond pointer swap.
func (a *App) preparePHPState(cfg config.AppConfig, mailpitOverride drivers.ServiceDriver) (preparedPHPState, error) {
	a.stateMu.RLock()
	paths := a.paths
	pm := a.pm
	prevPHP := a.php
	phpPools := a.phpPools
	mailpit := a.mailpit
	sslMgr := a.sslMgr
	versionCache := a.versionCache
	a.stateMu.RUnlock()

	if mailpitOverride != nil {
		mailpit = mailpitOverride
	}

	nextCfg := cfg.Clone()
	var running map[string]bool
	if phpPools != nil {
		running = phpPools.RunningVersions()
	}

	versions, portMap := discoverPHPVersions(paths.Root, nextCfg, running, versionCache)

	var globalID string
	var globalVersion string
	var globalPort int
	if len(versions) > 0 {
		if len(portMap) > 0 {
			nextCfg.PHPVersionPorts = portMap
		}
		globalVer, err := runtimecontrol.ResolvePHPVersion(versions, "")
		if err == nil {
			globalID = globalVer.ID
			globalVersion = globalVer.Version
			globalPort = globalVer.Port
			if nextCfg.ActivePHPVersion == "" {
				nextCfg.ActivePHPVersion = globalID
			}
		}
	}

	var versionPorts map[string]int
	if len(versions) > 0 {
		versionPorts = portMap
	}
	vhostGen, err := buildVHostGeneratorWithPorts(paths, nextCfg, mailpit, sslMgr, globalPort, versionPorts)
	if err != nil {
		return preparedPHPState{}, err
	}

	phpDrv, nginxDrv, mysqlDrv, dbMgr, dbBackupMgr := buildDriversForPHPState(
		pm,
		paths,
		nextCfg,
		prevPHP,
		phpPools,
		versions,
		globalID,
	)

	return preparedPHPState{
		cfg:           nextCfg,
		globalVersion: globalVersion,
		globalPort:    globalPort,
		vhostGen:      vhostGen,
		php:           phpDrv,
		nginx:         nginxDrv,
		mysql:         mysqlDrv,
		dbMgr:         dbMgr,
		dbBackupMgr:   dbBackupMgr,
	}, nil
}

// applyPreparedPHPStateLocked swaps precomputed PHP/driver state in-memory while holding a.stateMu.Lock().
func (a *App) applyPreparedPHPStateLocked(st preparedPHPState) {
	a.cfg = st.cfg.Clone()
	a.globalPHPVersion = st.globalVersion
	a.globalPHPPort = st.globalPort
	a.phpDiscoveryCheckedAt = time.Time{}
	a.vhostGen = st.vhostGen
	a.php = st.php
	a.nginx = st.nginx
	a.mysql = st.mysql
	a.dbMgr = st.dbMgr
	a.dbBackupMgr = st.dbBackupMgr
}

func (a *App) validateNginxBeforeReload(ctx context.Context, s appSnapshot) (bool, error) {
	if a.nginxValidateFn != nil {
		res, err := a.nginxValidateFn(ctx, s)
		if err != nil {
			return false, err
		}
		if !res.Valid {
			return false, &runtimecontrol.NginxConfigError{Result: res}
		}
		return true, nil
	}
	if s.nginx != nil && s.nginx.IsInstalled() {
		if err := s.nginx.TestConfig(); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func buildPHPVersionsOverview(s appSnapshot) PHPVersionsOverview {
	versions, _ := discoverPHPVersionsForSnapshot(s)
	globalID := ""
	globalPort := 0
	if globalVer, err := runtimecontrol.ResolvePHPVersion(versions, ""); err == nil {
		globalID = globalVer.ID
		globalPort = globalVer.Port
	}
	return PHPVersionsOverview{
		GlobalVersionID: globalID,
		GlobalPort:      globalPort,
		PHPRunning:      isAnyPHPActive(s),
		Versions:        versions,
	}
}

func discoverPHPVersionsForSnapshot(s appSnapshot) ([]runtimecontrol.PHPVersionInfo, map[string]int) {
	var running map[string]bool
	if s.phpPools != nil {
		running = s.phpPools.RunningVersions()
	}
	return discoverPHPVersions(s.paths.Root, s.cfg, running, s.versionCache)
}

func discoverPHPVersions(
	runtimeRoot string,
	cfg config.AppConfig,
	runningVersions map[string]bool,
	verCache *drivers.BinaryVersionCache,
) ([]runtimecontrol.PHPVersionInfo, map[string]int) {
	primaryPort := 0
	if cfg.Ports.PHPCGIBase > 0 && cfg.Ports.PHPCGIBase != config.DefaultPHPCGIBase {
		primaryPort = cfg.Ports.PHPCGIBase
	}
	runner := runHiddenPHPProbe
	if verCache != nil {
		runner = func(_ context.Context, _ string, binary string, args ...string) (string, error) {
			if ver := verCache.Resolve(binary, args...); ver != "" {
				return "PHP " + ver, nil
			}
			return "", nil
		}
	}
	return runtimecontrol.DiscoverPHPVersions(runtimecontrol.PHPDiscoveryOptions{
		RuntimeRoot:     runtimeRoot,
		ConfiguredDirs:  cfg.PHPVersionDirs,
		SavedPorts:      cfg.PHPVersionPorts,
		GlobalVersionID: cfg.ActivePHPVersion,
		PrimaryPort:     primaryPort,
		ReservedPorts:   reservedCorePortsMap(cfg),
		RunningVersions: runningVersions,
		Runner:          runner,
	})
}

func reservedCorePortsMap(cfg config.AppConfig) map[int]bool {
	reserved := make(map[int]bool, 3)
	for _, p := range []int{cfg.Ports.HTTP, cfg.Ports.HTTPS, cfg.Ports.MySQL} {
		if p > 0 {
			reserved[p] = true
		}
	}
	return reserved
}

func neededPHPVersionIDs(
	versions []runtimecontrol.PHPVersionInfo,
	globalID string,
	projects []vhost.Project,
) []string {
	if len(versions) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(versions))
	ids := make([]string, 0, len(versions))
	add := func(candidate string) {
		resolved, err := runtimecontrol.ResolvePHPVersion(versions, candidate)
		if err != nil {
			return
		}
		key := strings.ToLower(resolved.ID)
		if !seen[key] {
			seen[key] = true
			ids = append(ids, resolved.ID)
		}
	}

	if globalID != "" {
		add(globalID)
	} else {
		add(runtimecontrol.PHPVersionGlobal)
	}
	for _, p := range projects {
		if p.IsProxy() {
			continue
		}
		norm := vhost.NormalizeProjectPHPVersion(p.PHPVersion)
		if norm != vhost.PHPVersionGlobal {
			add(norm)
		}
	}
	return ids
}

func neededPHPVersionSet(
	versions []runtimecontrol.PHPVersionInfo,
	globalID string,
	projects []vhost.Project,
) map[string]bool {
	ids := neededPHPVersionIDs(versions, globalID, projects)
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func effectiveGlobalPHPVersionID(versions []runtimecontrol.PHPVersionInfo, cfg config.AppConfig) string {
	if globalVer, err := runtimecontrol.ResolvePHPVersion(versions, cfg.ActivePHPVersion); err == nil {
		return globalVer.ID
	}
	return ""
}

func startPHPPoolsForSnapshot(s appSnapshot) error {
	versions, _ := discoverPHPVersionsForSnapshot(s)
	if len(versions) > 0 && s.phpPools != nil {
		var projects []vhost.Project
		if s.registry != nil {
			projects = s.registry.List()
		}
		needed := neededPHPVersionIDs(versions, effectiveGlobalPHPVersionID(versions, s.cfg), projects)
		if len(needed) > 0 {
			return s.phpPools.StartVersions(needed)
		}
	}
	if s.php != nil {
		return s.php.Start()
	}
	return errors.New("driver PHP tidak tersedia")
}

func stopPHPPoolsForSnapshot(s appSnapshot) error {
	var errs []error
	if s.phpPools != nil {
		if err := s.phpPools.StopAll(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.php != nil {
		if err := s.php.Stop(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func reloadPHPPoolsForSnapshot(s appSnapshot) error {
	versions, _ := discoverPHPVersionsForSnapshot(s)
	if len(versions) > 0 && s.phpPools != nil {
		var projects []vhost.Project
		if s.registry != nil {
			projects = s.registry.List()
		}
		needed := neededPHPVersionIDs(versions, effectiveGlobalPHPVersionID(versions, s.cfg), projects)
		if len(needed) > 0 {
			return s.phpPools.ReloadVersions(needed)
		}
	}
	if s.php != nil {
		return s.php.Reload()
	}
	return errors.New("driver PHP tidak tersedia")
}

func isAnyPHPActive(s appSnapshot) bool {
	if s.phpPools != nil && s.phpPools.AnyRunning() {
		return true
	}
	return s.php != nil && s.php.Status().Running
}

func activePHPWorkerPortsForSnapshot(s appSnapshot) []int {
	versions, _ := discoverPHPVersionsForSnapshot(s)
	if len(versions) > 0 && s.phpPools != nil {
		var projects []vhost.Project
		if s.registry != nil {
			projects = s.registry.List()
		}
		needed := neededPHPVersionIDs(versions, effectiveGlobalPHPVersionID(versions, s.cfg), projects)
		if ports := s.phpPools.ActivePorts(needed); len(ports) > 0 {
			return ports
		}
	}
	if s.php != nil {
		return s.php.WorkerPorts()
	}
	return nil
}

func runHiddenPHPProbe(ctx context.Context, workDir, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: core.CreateNoWindowFlag,
	}
	if workDir != "" {
		cmd.Dir = workDir
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func readOptionalFile(path string) ([]byte, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("gagal membaca file %s: %w", path, err)
	}
	return raw, true, nil
}

func restoreOptionalFile(path string, data []byte, existed bool) error {
	if !existed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("gagal menghapus file rollback %s: %w", path, err)
		}
		return nil
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(path), ".restore-*.tmp")
	if err != nil {
		return fmt.Errorf("gagal membuat file sementara rollback %s: %w", path, err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("gagal menulis file sementara rollback %s: %w", path, err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("gagal menutup file sementara rollback %s: %w", path, err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("gagal mengatur izin file sementara rollback %s: %w", path, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("gagal memulihkan file %s: %w", path, err)
	}
	return nil
}

func intMapsEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
