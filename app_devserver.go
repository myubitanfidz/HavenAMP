//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/drivers"
)

const (
	devServerMaxOutputBytes = 4096
	devServerMaxOutputLines = 20
	devServerStopTimeout    = 5 * time.Second
	devServerEarlyExitGrace = 80 * time.Millisecond
	devServerPresetCacheTTL = 12 * time.Second
)

type devServerPresetCacheKey struct {
	rootPath  string
	proxyPort int
}

type devServerPresetCacheEntry struct {
	preset    drivers.ProjectDevServerPreset
	pkgExists bool
	pkgModNs  int64
	pkgSize   int64
	checkedAt time.Time
}

// ProjectDevServerStatus merangkum deteksi preset dan status runtime Dev Server milik proyek reverse proxy.
type ProjectDevServerStatus struct {
	Supported    bool   `json:"supported"`
	Runtime      string `json:"runtime,omitempty"`
	CommandLabel string `json:"commandLabel,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Running      bool   `json:"running"`
	PID          int    `json:"pid,omitempty"`
	StartedAt    string `json:"startedAt,omitempty"`
	LastError    string `json:"lastError,omitempty"`
	LastOutput   string `json:"lastOutput,omitempty"`
}

type devServerSpec struct {
	ProjectID    string
	ProjectDir   string
	BinaryPath   string
	Args         []string
	Env          []string
	Runtime      string
	CommandLabel string
}

type devServerProcess interface {
	PID() int
	Wait() error
	Stop() error
	TailOutput() string
}

type winDevServerProcess struct {
	proc *core.JobProcess
	tail *boundedTailBuffer
}

func (p *winDevServerProcess) PID() int {
	return p.proc.PID()
}

func (p *winDevServerProcess) Wait() error {
	return p.proc.Wait()
}

func (p *winDevServerProcess) Stop() error {
	return p.proc.Close()
}

func (p *winDevServerProcess) TailOutput() string {
	if p.tail == nil {
		return ""
	}
	return p.tail.TailSummary(devServerMaxOutputLines)
}

func defaultStartDevServer(spec devServerSpec) (devServerProcess, error) {
	cmd, err := drivers.BuildDevServerCommand(
		context.Background(),
		spec.ProjectDir,
		spec.BinaryPath,
		spec.Args,
		spec.Env,
		os.Getenv,
	)
	if err != nil {
		return nil, fmt.Errorf("bangun perintah dev server gagal: %w", err)
	}

	var args []string
	if len(cmd.Args) > 1 {
		args = cmd.Args[1:]
	}
	var rawCmdLine string
	if cmd.SysProcAttr != nil {
		rawCmdLine = cmd.SysProcAttr.CmdLine
	}

	tail := newBoundedTailBuffer(devServerMaxOutputBytes)
	proc, err := core.StartCommandInJob(context.Background(), core.JobProcessSpec{
		Binary:     cmd.Path,
		Args:       args,
		RawCmdLine: rawCmdLine,
		WorkDir:    cmd.Dir,
		Env:        cmd.Env,
		Stdout:     tail,
		Stderr:     tail,
	})
	if err != nil {
		return nil, fmt.Errorf("jalankan dev server gagal: %w", err)
	}

	return &winDevServerProcess{
		proc: proc,
		tail: tail,
	}, nil
}

type managedDevServer struct {
	projectID    string
	proc         devServerProcess
	pid          int
	runtime      string
	commandLabel string
	startedAt    string
	done         chan struct{}
	stopping     atomic.Bool
}

func (w *managedDevServer) status() ProjectDevServerStatus {
	return ProjectDevServerStatus{
		Running:      true,
		PID:          w.pid,
		Runtime:      w.runtime,
		CommandLabel: w.commandLabel,
		StartedAt:    w.startedAt,
	}
}

type devServerManager struct {
	mu          sync.Mutex
	closed      bool
	active      map[string]*managedDevServer
	lastErrors  map[string]string
	lastOutputs map[string]string
	presetMu    sync.Mutex
	presetCache map[devServerPresetCacheKey]devServerPresetCacheEntry
}

func newDevServerManager() *devServerManager {
	return &devServerManager{
		presetCache: make(map[devServerPresetCacheKey]devServerPresetCacheEntry),
	}
}

func statPackageJSONMeta(rootPath string) (exists bool, modNs int64, size int64) {
	if rootPath == "" {
		return false, 0, 0
	}
	info, err := os.Stat(filepath.Join(rootPath, "package.json"))
	if err != nil || info.IsDir() {
		return false, 0, 0
	}
	return true, info.ModTime().UnixNano(), info.Size()
}

func (m *devServerManager) DetectPresetCached(rootPath string, proxyPort int) drivers.ProjectDevServerPreset {
	if m == nil {
		return drivers.DetectDevServerPreset(rootPath, proxyPort)
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(rootPath))
	key := devServerPresetCacheKey{
		rootPath:  strings.ToLower(cleanRoot),
		proxyPort: proxyPort,
	}
	pkgExists, pkgModNs, pkgSize := statPackageJSONMeta(cleanRoot)
	now := time.Now()

	m.presetMu.Lock()
	if entry, ok := m.presetCache[key]; ok &&
		now.Sub(entry.checkedAt) < devServerPresetCacheTTL &&
		entry.pkgExists == pkgExists &&
		entry.pkgModNs == pkgModNs &&
		entry.pkgSize == pkgSize {
		preset := entry.preset
		m.presetMu.Unlock()
		return preset
	}
	m.presetMu.Unlock()

	preset := drivers.DetectDevServerPreset(rootPath, proxyPort)

	m.presetMu.Lock()
	if m.presetCache == nil {
		m.presetCache = make(map[devServerPresetCacheKey]devServerPresetCacheEntry)
	}
	m.presetCache[key] = devServerPresetCacheEntry{
		preset:    preset,
		pkgExists: pkgExists,
		pkgModNs:  pkgModNs,
		pkgSize:   pkgSize,
		checkedAt: now,
	}
	m.presetMu.Unlock()
	return preset
}

func (m *devServerManager) InvalidatePresetCache(rootPath string) {
	if m == nil {
		return
	}
	m.presetMu.Lock()
	defer m.presetMu.Unlock()
	if len(m.presetCache) == 0 {
		return
	}
	trimmed := strings.TrimSpace(rootPath)
	if trimmed == "" {
		clear(m.presetCache)
		return
	}
	normRoot := strings.ToLower(filepath.Clean(trimmed))
	for key := range m.presetCache {
		if key.rootPath == normRoot {
			delete(m.presetCache, key)
		}
	}
}

func (m *devServerManager) Statuses() map[string]ProjectDevServerStatus {
	if m == nil {
		return map[string]ProjectDevServerStatus{}
	}
	type activeSnapshot struct {
		id   string
		proc devServerProcess
		st   ProjectDevServerStatus
	}

	m.mu.Lock()
	out := make(map[string]ProjectDevServerStatus, len(m.active)+len(m.lastErrors)+len(m.lastOutputs))
	for id, errMsg := range m.lastErrors {
		if strings.TrimSpace(errMsg) == "" {
			continue
		}
		st := out[id]
		st.LastError = errMsg
		out[id] = st
	}
	for id, tail := range m.lastOutputs {
		if strings.TrimSpace(tail) == "" {
			continue
		}
		st := out[id]
		st.LastOutput = tail
		out[id] = st
	}
	active := make([]activeSnapshot, 0, len(m.active))
	for id, w := range m.active {
		active = append(active, activeSnapshot{id: id, proc: w.proc, st: w.status()})
	}
	m.mu.Unlock()

	for _, entry := range active {
		if entry.proc != nil {
			entry.st.LastOutput = strings.TrimSpace(entry.proc.TailOutput())
		}
		out[entry.id] = entry.st
	}
	return out
}

func (m *devServerManager) activeStatus(projectID string) (ProjectDevServerStatus, bool) {
	if m == nil {
		return ProjectDevServerStatus{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.active[projectID]
	if !ok {
		return ProjectDevServerStatus{}, false
	}
	return w.status(), true
}

func (m *devServerManager) Start(
	spec devServerSpec,
	startFn func(devServerSpec) (devServerProcess, error),
	earlyExitGrace time.Duration,
) (ProjectDevServerStatus, bool, error) {
	if m == nil {
		return ProjectDevServerStatus{}, false, errors.New("manajer dev server belum siap")
	}
	if startFn == nil {
		startFn = defaultStartDevServer
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ProjectDevServerStatus{}, false, errors.New("aplikasi sedang ditutup")
	}
	if existing, ok := m.active[spec.ProjectID]; ok {
		st := existing.status()
		m.mu.Unlock()
		return st, true, nil
	}
	m.mu.Unlock()

	proc, err := startFn(spec)
	if err != nil {
		return ProjectDevServerStatus{}, false, fmt.Errorf("start %s (%s): %w", spec.ProjectID, spec.CommandLabel, err)
	}

	worker := &managedDevServer{
		projectID:    spec.ProjectID,
		proc:         proc,
		pid:          proc.PID(),
		runtime:      spec.Runtime,
		commandLabel: spec.CommandLabel,
		startedAt:    time.Now().UTC().Format(time.RFC3339),
		done:         make(chan struct{}),
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = proc.Stop()
		_ = proc.Wait()
		return ProjectDevServerStatus{}, false, errors.New("aplikasi sedang ditutup")
	}
	if existing, ok := m.active[spec.ProjectID]; ok {
		st := existing.status()
		m.mu.Unlock()
		_ = proc.Stop()
		_ = proc.Wait()
		return st, true, nil
	}
	if m.active == nil {
		m.active = make(map[string]*managedDevServer, 1)
	}
	m.active[spec.ProjectID] = worker
	if m.lastErrors != nil {
		delete(m.lastErrors, spec.ProjectID)
	}
	if m.lastOutputs != nil {
		delete(m.lastOutputs, spec.ProjectID)
	}
	m.mu.Unlock()

	go m.monitor(worker)

	if earlyExitGrace > 0 {
		timer := time.NewTimer(earlyExitGrace)
		select {
		case <-worker.done:
			timer.Stop()
			m.mu.Lock()
			closed := m.closed
			errMsg := m.lastErrors[spec.ProjectID]
			tail := m.lastOutputs[spec.ProjectID]
			m.mu.Unlock()
			if closed {
				return ProjectDevServerStatus{}, false, errors.New("aplikasi sedang ditutup")
			}
			if worker.stopping.Load() {
				return ProjectDevServerStatus{}, false, errors.New("dev server dihentikan saat mulai")
			}
			if errMsg == "" {
				errMsg = "proses Dev Server langsung berhenti"
			}
			msg := errMsg
			if tail != "" && !strings.Contains(msg, tail) {
				msg = fmt.Sprintf("%s: %s", errMsg, tail)
			}
			return ProjectDevServerStatus{
				Running:      false,
				Runtime:      spec.Runtime,
				CommandLabel: spec.CommandLabel,
				LastError:    errMsg,
				LastOutput:   tail,
			}, false, errors.New(msg)
		case <-timer.C:
		}
	}

	return worker.status(), false, nil
}

func (m *devServerManager) monitor(w *managedDevServer) {
	waitErr := w.proc.Wait()
	tail := strings.TrimSpace(w.proc.TailOutput())
	_ = w.proc.Stop()

	m.mu.Lock()
	if current, ok := m.active[w.projectID]; ok && current == w {
		delete(m.active, w.projectID)
	}
	if !m.closed && !w.stopping.Load() && waitErr != nil {
		if m.lastErrors == nil {
			m.lastErrors = make(map[string]string, 1)
		}
		m.lastErrors[w.projectID] = waitErr.Error()
		if tail != "" {
			if m.lastOutputs == nil {
				m.lastOutputs = make(map[string]string, 1)
			}
			m.lastOutputs[w.projectID] = tail
		}
	}
	m.mu.Unlock()

	close(w.done)
}

func (m *devServerManager) Stop(projectID string, timeout time.Duration) (bool, error) {
	if m == nil {
		return false, nil
	}
	if timeout <= 0 {
		timeout = devServerStopTimeout
	}

	m.mu.Lock()
	worker, ok := m.active[projectID]
	if m.lastErrors != nil {
		delete(m.lastErrors, projectID)
	}
	if m.lastOutputs != nil {
		delete(m.lastOutputs, projectID)
	}
	if !ok {
		m.mu.Unlock()
		return false, nil
	}
	worker.stopping.Store(true)
	m.mu.Unlock()

	stopErr := worker.proc.Stop()
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	timedOut := false
	select {
	case <-worker.done:
	case <-timer.C:
		timedOut = true
		if stopErr == nil {
			stopErr = fmt.Errorf("timeout %s menunggu dev server %s berhenti", timeout, projectID)
		}
	}

	if !timedOut {
		m.mu.Lock()
		if current, exists := m.active[projectID]; exists && current == worker {
			delete(m.active, projectID)
		}
		m.mu.Unlock()
	}

	return true, stopErr
}

func (m *devServerManager) StopAll(timeout time.Duration) error {
	if m == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = devServerStopTimeout
	}

	m.mu.Lock()
	m.closed = true
	workers := make([]*managedDevServer, 0, len(m.active))
	for _, w := range m.active {
		w.stopping.Store(true)
		workers = append(workers, w)
	}
	m.active = nil
	m.lastErrors = nil
	m.lastOutputs = nil
	m.mu.Unlock()

	if len(workers) == 0 {
		return nil
	}

	errs := make([]error, len(workers))
	var wg sync.WaitGroup
	wg.Add(len(workers))
	for i, w := range workers {
		go func(idx int, worker *managedDevServer) {
			defer wg.Done()
			stopErr := worker.proc.Stop()
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-worker.done:
			case <-timer.C:
				if stopErr == nil {
					stopErr = fmt.Errorf("timeout %s menunggu dev server %s berhenti", timeout, worker.projectID)
				}
			}
			errs[idx] = stopErr
		}(i, w)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// GetProjectDevServerStatuses mengembalikan status deteksi preset dan runtime Dev Server untuk seluruh proyek proxy.
func (a *App) GetProjectDevServerStatuses() map[string]ProjectDevServerStatus {
	s, err := a.snapshot()
	if err != nil || s.registry == nil {
		return map[string]ProjectDevServerStatus{}
	}

	a.stateMu.RLock()
	mgr := a.devServerMgr
	a.stateMu.RUnlock()

	runtimeStatuses := mgr.Statuses()
	projects := s.registry.List()
	out := make(map[string]ProjectDevServerStatus, len(projects))
	for _, p := range projects {
		if !p.IsProxy() {
			continue
		}
		preset := mgr.DetectPresetCached(p.RootPath, p.ProxyPort)
		rt := runtimeStatuses[p.ID]
		runtimeName := preset.Runtime
		if runtimeName == "" {
			runtimeName = rt.Runtime
		}
		cmdLabel := preset.CommandLabel
		if cmdLabel == "" {
			cmdLabel = rt.CommandLabel
		}
		out[p.ID] = ProjectDevServerStatus{
			Supported:    preset.Supported,
			Runtime:      runtimeName,
			CommandLabel: cmdLabel,
			Reason:       preset.Reason,
			Running:      rt.Running,
			PID:          rt.PID,
			StartedAt:    rt.StartedAt,
			LastError:    rt.LastError,
			LastOutput:   rt.LastOutput,
		}
	}
	return out
}

// ToggleProjectDevServer menyalakan atau menghentikan Dev Server proyek reverse proxy di bawah Windows Job Object.
func (a *App) ToggleProjectDevServer(projectID string, enabled bool) ActionResult {
	trimmedID := strings.TrimSpace(projectID)
	if trimmedID == "" {
		return ActionResult{Success: false, Message: "ID proyek tidak boleh kosong"}
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.invalidateDevServerPresetCache("")

	if !enabled {
		stopped, err := a.stopProjectDevServer(trimmedID)
		if err != nil {
			return ActionResult{
				Success: false,
				Message: fmt.Sprintf("Gagal menghentikan Dev Server: %v", err),
			}
		}
		if !stopped {
			return ActionResult{
				Success: true,
				Message: "Dev Server sudah dalam kondisi berhenti",
			}
		}
		return ActionResult{
			Success: true,
			Message: "Dev Server dihentikan",
		}
	}

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if s.registry == nil {
		return ActionResult{Success: false, Message: "Registry proyek belum siap"}
	}

	proj, ok := s.registry.Get(trimmedID)
	if !ok {
		return ActionResult{Success: false, Message: fmt.Sprintf("Proyek dengan ID %q tidak ditemukan", trimmedID)}
	}
	if !proj.IsProxy() {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Proyek %s bukan proyek reverse proxy", proj.Domain),
		}
	}

	absRoot, err := validateProjectRootDir(proj.RootPath, proj.Name)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	preset := drivers.DetectDevServerPreset(absRoot, proj.ProxyPort)
	if !preset.Supported {
		msg := preset.Reason
		if msg == "" {
			msg = fmt.Sprintf("Proyek %s belum memiliki preset Dev Server yang didukung", proj.Name)
		}
		return ActionResult{Success: false, Message: msg}
	}

	a.stateMu.RLock()
	mgr := a.devServerMgr
	a.stateMu.RUnlock()
	if mgr == nil {
		return ActionResult{Success: false, Message: "Manajer dev server belum siap"}
	}

	if existing, running := mgr.activeStatus(proj.ID); running {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Dev Server %s sudah berjalan (PID %d)", proj.Domain, existing.PID),
		}
	}

	binaryPath, err := drivers.ResolveDevServerBinary(preset, s.lookPathDevServerFn)
	if err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Runtime Dev Server %s tidak ditemukan: %v", preset.Runtime, err),
		}
	}

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	spec := devServerSpec{
		ProjectID:    proj.ID,
		ProjectDir:   absRoot,
		BinaryPath:   binaryPath,
		Args:         preset.Args,
		Env:          drivers.BuildDevServerEnv(nil, proj.ProxyPort),
		Runtime:      preset.Runtime,
		CommandLabel: preset.CommandLabel,
	}

	status, alreadyRunning, startErr := mgr.Start(spec, s.startDevServerFn, devServerEarlyExitGrace)
	if startErr != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Dev Server %s gagal dijalankan: %v", proj.Domain, startErr),
		}
	}
	if alreadyRunning {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Dev Server %s sudah berjalan (PID %d)", proj.Domain, status.PID),
		}
	}

	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Dev Server %s aktif (PID %d, %s)", proj.Domain, status.PID, status.CommandLabel),
	}
}

func (a *App) stopProjectDevServer(projectID string) (bool, error) {
	a.stateMu.RLock()
	mgr := a.devServerMgr
	a.stateMu.RUnlock()
	if mgr == nil {
		return false, nil
	}
	return mgr.Stop(projectID, devServerStopTimeout)
}

func (a *App) invalidateDevServerPresetCache(rootPath string) {
	a.stateMu.RLock()
	mgr := a.devServerMgr
	a.stateMu.RUnlock()
	if mgr != nil {
		mgr.InvalidatePresetCache(rootPath)
	}
}

func (a *App) stopAllProjectDevServers() {
	a.stateMu.RLock()
	mgr := a.devServerMgr
	a.stateMu.RUnlock()
	if mgr != nil {
		_ = mgr.StopAll(devServerStopTimeout)
	}
}
