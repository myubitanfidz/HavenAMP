//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/vhost"
)

const (
	createNoWindowFlag        uint32 = 0x08000000
	queueWorkerMaxOutputBytes        = 4096
	queueWorkerMaxOutputLines        = 20
	queueWorkerStopTimeout           = 5 * time.Second
	queueWorkerEarlyExitGrace        = 60 * time.Millisecond
)

// ProjectQueueStatus merangkum status runtime Queue Worker on-demand milik satu proyek Laravel.
type ProjectQueueStatus struct {
	Running    bool   `json:"running"`
	PID        int    `json:"pid,omitempty"`
	PHPVersion string `json:"phpVersion,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	LastOutput string `json:"lastOutput,omitempty"`
}

type queueWorkerSpec struct {
	ProjectID  string
	ProjectDir string
	PHPExePath string
	PHPVersion string
	Args       []string
}

type queueWorkerProcess interface {
	PID() int
	Wait() error
	Stop() error
	TailOutput() string
}

type boundedTailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newBoundedTailBuffer(maxBytes int) *boundedTailBuffer {
	if maxBytes <= 0 {
		maxBytes = queueWorkerMaxOutputBytes
	}
	return &boundedTailBuffer{max: maxBytes}
}

func (b *boundedTailBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}

	overflow := len(b.buf) + len(p) - b.max
	if overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *boundedTailBuffer) TailSummary(maxLines int) string {
	b.mu.Lock()
	raw := string(b.buf)
	b.mu.Unlock()

	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return ""
	}
	if maxLines > 0 && len(filtered) > maxLines {
		filtered = filtered[len(filtered)-maxLines:]
	}
	return strings.Join(filtered, "\n")
}

type winQueueWorkerProcess struct {
	cmd  *exec.Cmd
	job  *core.KillOnCloseJob
	pid  int
	tail *boundedTailBuffer
}

func (p *winQueueWorkerProcess) PID() int {
	return p.pid
}

func (p *winQueueWorkerProcess) Wait() error {
	return p.cmd.Wait()
}

func (p *winQueueWorkerProcess) Stop() error {
	return p.job.Close()
}

func (p *winQueueWorkerProcess) TailOutput() string {
	if p.tail == nil {
		return ""
	}
	return p.tail.TailSummary(queueWorkerMaxOutputLines)
}

func defaultStartQueueWorker(spec queueWorkerSpec) (queueWorkerProcess, error) {
	job, err := core.NewKillOnCloseJob()
	if err != nil {
		return nil, fmt.Errorf("siapkan Windows Job Object gagal: %w", err)
	}

	tail := newBoundedTailBuffer(queueWorkerMaxOutputBytes)
	cmd := exec.Command(spec.PHPExePath, spec.Args...)
	cmd.Dir = spec.ProjectDir
	cmd.Stdout = tail
	cmd.Stderr = tail
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindowFlag,
	}

	if err := cmd.Start(); err != nil {
		_ = job.Close()
		return nil, fmt.Errorf("mulai queue worker %s gagal: %w", spec.ProjectID, err)
	}

	pid := cmd.Process.Pid
	if err := job.AssignPID(pid); err != nil {
		_ = cmd.Process.Kill()
		_ = job.Close()
		_ = cmd.Wait()
		return nil, fmt.Errorf("ikat worker PID %d ke Windows Job Object gagal: %w", pid, err)
	}

	return &winQueueWorkerProcess{
		cmd:  cmd,
		job:  job,
		pid:  pid,
		tail: tail,
	}, nil
}

type managedQueueWorker struct {
	projectID  string
	proc       queueWorkerProcess
	pid        int
	phpVersion string
	startedAt  string
	done       chan struct{}
	stopping   atomic.Bool
}

type queueWorkerManager struct {
	mu          sync.Mutex
	closed      bool
	active      map[string]*managedQueueWorker
	lastErrors  map[string]string
	lastOutputs map[string]string
}

func newQueueWorkerManager() *queueWorkerManager {
	return &queueWorkerManager{}
}

func (m *queueWorkerManager) Statuses() map[string]ProjectQueueStatus {
	if m == nil {
		return map[string]ProjectQueueStatus{}
	}
	type activeSnapshot struct {
		id   string
		proc queueWorkerProcess
		st   ProjectQueueStatus
	}

	m.mu.Lock()
	out := make(map[string]ProjectQueueStatus, len(m.active)+len(m.lastErrors)+len(m.lastOutputs))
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
		active = append(active, activeSnapshot{
			id:   id,
			proc: w.proc,
			st: ProjectQueueStatus{
				Running:    true,
				PID:        w.pid,
				PHPVersion: w.phpVersion,
				StartedAt:  w.startedAt,
			},
		})
	}
	m.mu.Unlock()

	// Snapshot live 4 KB tail output outside m.mu to avoid lock-ordering inversion.
	for _, entry := range active {
		if entry.proc != nil {
			entry.st.LastOutput = strings.TrimSpace(entry.proc.TailOutput())
		}
		out[entry.id] = entry.st
	}
	return out
}

func (m *queueWorkerManager) Start(
	spec queueWorkerSpec,
	startFn func(queueWorkerSpec) (queueWorkerProcess, error),
	earlyExitGrace time.Duration,
) (ProjectQueueStatus, bool, error) {
	if m == nil {
		return ProjectQueueStatus{}, false, errors.New("manajer queue worker belum siap")
	}
	if startFn == nil {
		startFn = defaultStartQueueWorker
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ProjectQueueStatus{}, false, errors.New("aplikasi sedang ditutup")
	}
	if existing, ok := m.active[spec.ProjectID]; ok {
		st := ProjectQueueStatus{
			Running:    true,
			PID:        existing.pid,
			PHPVersion: existing.phpVersion,
			StartedAt:  existing.startedAt,
		}
		m.mu.Unlock()
		return st, true, nil
	}
	m.mu.Unlock()

	proc, err := startFn(spec)
	if err != nil {
		return ProjectQueueStatus{}, false, fmt.Errorf("start queue worker %s: %w", spec.ProjectID, err)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	worker := &managedQueueWorker{
		projectID:  spec.ProjectID,
		proc:       proc,
		pid:        proc.PID(),
		phpVersion: spec.PHPVersion,
		startedAt:  nowStr,
		done:       make(chan struct{}),
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = proc.Stop()
		_ = proc.Wait()
		return ProjectQueueStatus{}, false, errors.New("aplikasi sedang ditutup")
	}
	if existing, ok := m.active[spec.ProjectID]; ok {
		st := ProjectQueueStatus{
			Running:    true,
			PID:        existing.pid,
			PHPVersion: existing.phpVersion,
			StartedAt:  existing.startedAt,
		}
		m.mu.Unlock()
		_ = proc.Stop()
		_ = proc.Wait()
		return st, true, nil
	}
	if m.active == nil {
		m.active = make(map[string]*managedQueueWorker, 1)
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
				return ProjectQueueStatus{}, false, errors.New("aplikasi sedang ditutup")
			}
			if worker.stopping.Load() {
				return ProjectQueueStatus{}, false, errors.New("queue worker dihentikan saat mulai")
			}
			if errMsg == "" {
				errMsg = "proses queue:work langsung berhenti"
			}
			return ProjectQueueStatus{Running: false, LastError: errMsg, LastOutput: tail}, false, errors.New(errMsg)
		case <-timer.C:
		}
	}

	return ProjectQueueStatus{
		Running:    true,
		PID:        worker.pid,
		PHPVersion: worker.phpVersion,
		StartedAt:  worker.startedAt,
	}, false, nil
}

func (m *queueWorkerManager) monitor(w *managedQueueWorker) {
	waitErr := w.proc.Wait()
	tail := strings.TrimSpace(w.proc.TailOutput())
	_ = w.proc.Stop()

	m.mu.Lock()
	if current, ok := m.active[w.projectID]; ok && current == w {
		delete(m.active, w.projectID)
	}
	if !m.closed && !w.stopping.Load() && waitErr != nil {
		if tail != "" {
			if m.lastOutputs == nil {
				m.lastOutputs = make(map[string]string, 1)
			}
			m.lastOutputs[w.projectID] = tail
		}
		errMsg := tail
		if errMsg == "" {
			errMsg = waitErr.Error()
		} else if !strings.Contains(errMsg, waitErr.Error()) {
			errMsg = fmt.Sprintf("%v: %s", waitErr, errMsg)
		}
		if m.lastErrors == nil {
			m.lastErrors = make(map[string]string, 1)
		}
		m.lastErrors[w.projectID] = errMsg
	}
	m.mu.Unlock()

	close(w.done)
}

func (m *queueWorkerManager) Stop(projectID string, timeout time.Duration) (bool, error) {
	if m == nil {
		return false, nil
	}
	if timeout <= 0 {
		timeout = queueWorkerStopTimeout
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
			stopErr = fmt.Errorf("timeout %s menunggu queue worker berhenti", timeout)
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

func (m *queueWorkerManager) StopAll(timeout time.Duration) error {
	if m == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = queueWorkerStopTimeout
	}

	m.mu.Lock()
	m.closed = true
	workers := make([]*managedQueueWorker, 0, len(m.active))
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
		go func(idx int, worker *managedQueueWorker) {
			defer wg.Done()
			stopErr := worker.proc.Stop()
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-worker.done:
			case <-timer.C:
				if stopErr == nil {
					stopErr = fmt.Errorf("timeout %s menunggu queue worker %s berhenti", timeout, worker.projectID)
				}
			}
			errs[idx] = stopErr
		}(i, w)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// GetProjectQueueStatuses mengembalikan status Queue Worker on-demand untuk seluruh proyek.
func (a *App) GetProjectQueueStatuses() map[string]ProjectQueueStatus {
	a.stateMu.RLock()
	mgr := a.queueMgr
	a.stateMu.RUnlock()
	return mgr.Statuses()
}

// ToggleProjectQueueWorker menyalakan atau menghentikan worker `php artisan queue:work`
// milik satu proyek Laravel di bawah Windows Job Object (kill-on-close).
func (a *App) ToggleProjectQueueWorker(projectID string, enabled bool) ActionResult {
	trimmedID := strings.TrimSpace(projectID)
	if trimmedID == "" {
		return ActionResult{Success: false, Message: "ID proyek tidak boleh kosong"}
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	if !enabled {
		stopped, err := a.stopProjectQueueWorker(trimmedID)
		if err != nil {
			return ActionResult{
				Success: false,
				Message: fmt.Sprintf("Gagal menghentikan Queue Worker: %v", err),
			}
		}
		if !stopped {
			return ActionResult{
				Success: true,
				Message: "Queue Worker sudah dalam kondisi berhenti",
			}
		}
		return ActionResult{
			Success: true,
			Message: "Queue Worker dihentikan",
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
	if proj.IsProxy() {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Proyek reverse proxy %s tidak mendukung Laravel Queue Worker", proj.Domain),
		}
	}

	absRoot, err := validateProjectRootDir(proj.RootPath, proj.Name)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	artisanPath := filepath.Join(absRoot, "artisan")
	artisanInfo, statErr := os.Stat(artisanPath)
	if statErr != nil || artisanInfo.IsDir() {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Proyek %s bukan proyek Laravel (berkas artisan tidak ditemukan)", proj.Name),
		}
	}

	phpBinDir, err := resolveProjectPHPBinDir(&s, proj.ID)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	a.stateMu.RLock()
	mgr := a.queueMgr
	a.stateMu.RUnlock()

	spec := queueWorkerSpec{
		ProjectID:  proj.ID,
		ProjectDir: absRoot,
		PHPExePath: filepath.Join(phpBinDir, "php.exe"),
		PHPVersion: filepath.Base(phpBinDir),
		Args: []string{
			"artisan",
			"queue:work",
			"--sleep=3",
			"--tries=3",
			"--max-time=3600",
			"--no-interaction",
		},
	}

	status, alreadyRunning, startErr := mgr.Start(spec, s.startQueueWorkerFn, queueWorkerEarlyExitGrace)
	if startErr != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Queue Worker %s gagal dijalankan: %v", proj.Domain, startErr),
		}
	}
	if alreadyRunning {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Queue Worker %s sudah berjalan (PID %d)", proj.Domain, status.PID),
		}
	}

	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Queue Worker %s aktif (PID %d, %s)", proj.Domain, status.PID, status.PHPVersion),
	}
}

func (a *App) stopProjectQueueWorker(projectID string) (bool, error) {
	a.stateMu.RLock()
	mgr := a.queueMgr
	a.stateMu.RUnlock()
	if mgr == nil {
		return false, nil
	}
	return mgr.Stop(projectID, queueWorkerStopTimeout)
}

func (a *App) stopAllProjectQueueWorkers() {
	a.stateMu.RLock()
	mgr := a.queueMgr
	a.stateMu.RUnlock()
	if mgr != nil {
		_ = mgr.StopAll(queueWorkerStopTimeout)
	}
}

func (a *App) stopGlobalInheritedQueueWorkers(projects []vhost.Project) {
	for _, p := range projects {
		if p.IsProxy() {
			continue
		}
		if vhost.NormalizeProjectPHPVersion(p.PHPVersion) == vhost.PHPVersionGlobal {
			_, _ = a.stopProjectQueueWorker(p.ID)
		}
	}
}
