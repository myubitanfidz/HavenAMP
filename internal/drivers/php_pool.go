//go:build windows

package drivers

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"havenamp/internal/core"
	"havenamp/internal/runtimecontrol"
)

type phpPoolDef struct {
	id          string
	dir         string
	poolKey     string
	basePort    int
	workerCount int
}

// PHPPoolManager manages isolated php-cgi.exe worker pools across one or more PHP versions.
type PHPPoolManager struct {
	pm          *core.ProcessManager
	paths       RuntimePaths
	mu          sync.Mutex
	pools       map[string]*PHPDriver
	poolIDs     map[string]string
	newDriverFn func(cfg PHPConfig) *PHPDriver
}

// NewPHPPoolManager constructs a manager tracking per-version PHP FastCGI pools.
func NewPHPPoolManager(pm *core.ProcessManager, paths RuntimePaths) *PHPPoolManager {
	return &PHPPoolManager{
		pm:      pm,
		paths:   paths,
		pools:   make(map[string]*PHPDriver),
		poolIDs: make(map[string]string),
	}
}

// SyncDefinitions updates pool definitions for discovered PHP versions, preserving running
// drivers whose directory, port range, and pool key did not change.
func (m *PHPPoolManager) SyncDefinitions(
	versions []runtimecontrol.PHPVersionInfo,
	globalID string,
	primaryBasePort int,
	primaryWorkers int,
	reservedPorts map[int]bool,
) {
	if primaryWorkers <= 0 {
		primaryWorkers = defaultPHPWorkerCount
	}

	versionPorts := make(map[int]string, len(versions))
	for _, v := range versions {
		if v.Port > 0 {
			versionPorts[v.Port] = strings.ToLower(v.ID)
		}
	}

	defs := make(map[string]phpPoolDef, len(versions))
	for _, v := range versions {
		key := strings.ToLower(strings.TrimSpace(v.ID))
		if key == "" {
			continue
		}

		workerCount := 1
		poolKey := key

		if len(versions) == 1 {
			poolKey = ""
			workerCount = countSafeConsecutiveWorkers(v.Port, primaryWorkers, key, versionPorts, reservedPorts)
		} else if strings.EqualFold(v.ID, globalID) && primaryBasePort > 0 && v.Port == primaryBasePort {
			workerCount = countSafeConsecutiveWorkers(v.Port, primaryWorkers, key, versionPorts, reservedPorts)
		}

		defs[key] = phpPoolDef{
			id:          v.ID,
			dir:         filepath.Clean(v.Dir),
			poolKey:     poolKey,
			basePort:    v.Port,
			workerCount: workerCount,
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var removedDrivers []*PHPDriver
	for key, drv := range m.pools {
		def, exists := defs[key]
		if !exists || !driverMatchesDef(drv, def) {
			if drv != nil && drv.Status().Running {
				removedDrivers = append(removedDrivers, drv)
			}
			delete(m.pools, key)
			delete(m.poolIDs, key)
		}
	}

	for key, def := range defs {
		if _, exists := m.pools[key]; exists {
			continue
		}
		cfg := PHPConfig{
			Paths:       m.paths,
			VersionDir:  def.dir,
			PoolKey:     def.poolKey,
			BasePort:    def.basePort,
			WorkerCount: def.workerCount,
		}
		m.pools[key] = m.createDriver(cfg)
		m.poolIDs[key] = def.id
	}

	// Stop superseded running pools outside the map lock.
	if len(removedDrivers) > 0 {
		m.mu.Unlock()
		for _, drv := range removedDrivers {
			_ = drv.Stop()
		}
		m.mu.Lock()
	}
}

// StartVersions starts all requested PHP version pools that are not already running.
func (m *PHPPoolManager) StartVersions(versionIDs []string) error {
	targets := m.lookupDrivers(versionIDs)
	if len(targets) == 0 {
		return errors.New("tidak ada pool PHP yang cocok untuk dinyalakan")
	}

	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	wg.Add(len(targets))
	for i, drv := range targets {
		go func(idx int, d *PHPDriver) {
			defer wg.Done()
			if d.Status().Running {
				return
			}
			if err := d.Start(); err != nil {
				errs[idx] = fmt.Errorf("PHP (%s): %w", filepath.Base(d.ActiveDir()), err)
			}
		}(i, drv)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// EnsureVersionRunning ensures one PHP version pool is running, reporting whether this call started it.
func (m *PHPPoolManager) EnsureVersionRunning(versionID string) (bool, error) {
	drv := m.lookupDriver(versionID)
	if drv == nil {
		return false, fmt.Errorf("pool PHP untuk versi %q tidak ditemukan", versionID)
	}
	if drv.Status().Running {
		return false, nil
	}
	if err := drv.Start(); err != nil {
		return false, err
	}
	return true, nil
}

// StopVersion stops one PHP version pool if registered.
func (m *PHPPoolManager) StopVersion(versionID string) error {
	drv := m.lookupDriver(versionID)
	if drv == nil {
		return nil
	}
	return drv.Stop()
}

// StopUnused stops any running pools whose IDs are not in keepIDs.
func (m *PHPPoolManager) StopUnused(keepIDs map[string]bool) error {
	keepLower := make(map[string]bool, len(keepIDs))
	for k, keep := range keepIDs {
		if keep {
			keepLower[strings.ToLower(strings.TrimSpace(k))] = true
		}
	}

	m.mu.Lock()
	var toStop []*PHPDriver
	for key, drv := range m.pools {
		if !keepLower[key] && drv != nil && drv.Status().Running {
			toStop = append(toStop, drv)
		}
	}
	m.mu.Unlock()

	if len(toStop) == 0 {
		return nil
	}
	errs := make([]error, len(toStop))
	var wg sync.WaitGroup
	wg.Add(len(toStop))
	for i, drv := range toStop {
		go func(idx int, d *PHPDriver) {
			defer wg.Done()
			errs[idx] = d.Stop()
		}(i, drv)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// StopAll stops every registered PHP pool in parallel so no orphan workers remain.
func (m *PHPPoolManager) StopAll() error {
	m.mu.Lock()
	all := make([]*PHPDriver, 0, len(m.pools))
	for _, drv := range m.pools {
		if drv != nil {
			all = append(all, drv)
		}
	}
	m.mu.Unlock()

	if len(all) == 0 {
		return nil
	}
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	wg.Add(len(all))
	for i, drv := range all {
		go func(idx int, d *PHPDriver) {
			defer wg.Done()
			errs[idx] = d.Stop()
		}(i, drv)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// ReloadVersions stops all running pools and restarts the requested active versions.
func (m *PHPPoolManager) ReloadVersions(versionIDs []string) error {
	if err := m.StopAll(); err != nil {
		return err
	}
	if len(versionIDs) == 0 {
		return nil
	}
	return m.StartVersions(versionIDs)
}

// RunningVersions returns a set of running PHP version IDs.
func (m *PHPPoolManager) RunningVersions() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	running := make(map[string]bool, len(m.pools))
	for key, drv := range m.pools {
		if drv != nil && drv.Status().Running {
			id := m.poolIDs[key]
			if id == "" {
				id = key
			}
			running[id] = true
		}
	}
	return running
}

// AnyRunning reports whether at least one managed PHP version pool is running.
func (m *PHPPoolManager) AnyRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, drv := range m.pools {
		if drv != nil && drv.Status().Running {
			return true
		}
	}
	return false
}

// StatusSummary returns whether any managed pool is running and all active worker PIDs in one pass
// without calling os.Stat / IsInstalled on each pool.
func (m *PHPPoolManager) StatusSummary() (anyRunning bool, pids []int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.collectRunningSummaryLocked(nil)
}

// CombinedStatus aggregates global PHP metadata (Installed, Port, LastError) together with running state
// and worker PIDs across all managed pools in a single pass without duplicate status or os.Stat calls.
func (m *PHPPoolManager) CombinedStatus(global *PHPDriver) ServiceStatus {
	if global == nil {
		return ServiceStatus{
			ID:   phpDriverID,
			Name: "PHP FastCGI Pool",
			PIDs: emptyPIDs,
		}
	}

	m.mu.Lock()
	anyRunning, pids := m.collectRunningSummaryLocked(global)
	m.mu.Unlock()

	if len(pids) == 0 {
		pids = emptyPIDs
	}

	return ServiceStatus{
		ID:        global.ID(),
		Name:      global.DisplayName(),
		Installed: global.IsInstalled(),
		Running:   anyRunning,
		Port:      global.cfg.BasePort,
		PIDs:      pids,
		LastError: global.lastErrorValue(),
	}
}

func (m *PHPPoolManager) collectRunningSummaryLocked(extra *PHPDriver) (anyRunning bool, pids []int) {
	var seen map[int]bool
	var scratch []int
	extraSeen := false

	collect := func(drv *PHPDriver) {
		if drv == nil {
			return
		}
		scratch = scratch[:0]
		var running bool
		scratch, running = drv.appendRunningPIDs(scratch)
		if running {
			anyRunning = true
		}
		if len(scratch) == 0 {
			return
		}
		if seen == nil {
			seen = make(map[int]bool, len(scratch))
		}
		for _, pid := range scratch {
			if pid > 0 && !seen[pid] {
				seen[pid] = true
				pids = append(pids, pid)
			}
		}
	}

	for _, drv := range m.pools {
		if drv == extra {
			extraSeen = true
		}
		collect(drv)
	}
	if extra != nil && !extraSeen {
		collect(extra)
	}
	if len(pids) > 1 {
		sort.Ints(pids)
	}
	return anyRunning, pids
}

// AllPIDs returns all running PIDs across every managed PHP version pool.
func (m *PHPPoolManager) AllPIDs() []int {
	_, pids := m.StatusSummary()
	if pids == nil {
		return emptyPIDs
	}
	return pids
}

// ActivePorts returns sorted unique FastCGI ports across the given version IDs.
func (m *PHPPoolManager) ActivePorts(versionIDs []string) []int {
	seen := make(map[int]bool)
	ports := make([]int, 0)
	for _, drv := range m.lookupDrivers(versionIDs) {
		for _, port := range drv.WorkerPorts() {
			if port > 0 && !seen[port] {
				seen[port] = true
				ports = append(ports, port)
			}
		}
	}
	sort.Ints(ports)
	return ports
}

// GlobalDriver returns the PHPDriver matching globalID, or nil if unavailable.
func (m *PHPPoolManager) GlobalDriver(globalID string) *PHPDriver {
	return m.lookupDriver(globalID)
}

func (m *PHPPoolManager) lookupDriver(versionID string) *PHPDriver {
	key := strings.ToLower(strings.TrimSpace(versionID))
	if key == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pools[key]
}

func (m *PHPPoolManager) lookupDrivers(versionIDs []string) []*PHPDriver {
	m.mu.Lock()
	defer m.mu.Unlock()

	seen := make(map[string]bool, len(versionIDs))
	out := make([]*PHPDriver, 0, len(versionIDs))
	for _, id := range versionIDs {
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" || seen[key] {
			continue
		}
		if drv := m.pools[key]; drv != nil {
			seen[key] = true
			out = append(out, drv)
		}
	}
	return out
}

func (m *PHPPoolManager) createDriver(cfg PHPConfig) *PHPDriver {
	if m.newDriverFn != nil {
		return m.newDriverFn(cfg)
	}
	return NewPHPDriver(m.pm, cfg)
}

func driverMatchesDef(drv *PHPDriver, def phpPoolDef) bool {
	if drv == nil {
		return false
	}
	if !strings.EqualFold(filepath.Clean(drv.ActiveDir()), filepath.Clean(def.dir)) {
		return false
	}
	ports := drv.WorkerPorts()
	if len(ports) != def.workerCount {
		return false
	}
	if len(ports) > 0 && ports[0] != def.basePort {
		return false
	}
	return drv.cfg.PoolKey == def.poolKey
}

func countSafeConsecutiveWorkers(
	basePort int,
	desired int,
	ownerKey string,
	versionPorts map[int]string,
	reservedPorts map[int]bool,
) int {
	if basePort <= 0 || desired <= 1 {
		return 1
	}
	count := 1
	for i := 1; i < desired; i++ {
		p := basePort + i
		if p > 65535 || reservedPorts[p] {
			break
		}
		if otherOwner, taken := versionPorts[p]; taken && otherOwner != ownerKey {
			break
		}
		count++
	}
	return count
}
