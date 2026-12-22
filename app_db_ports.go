//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/db"
	"havenamp/internal/diagnostics"
	"havenamp/internal/vhost"
)
const (
	externalProcessStopTimeout     = 5 * time.Second
	externalPortReleaseWaitTimeout = 1500 * time.Millisecond
)


// ListDatabases mengembalikan daftar seluruh database pengguna dari MySQL lokal.
func (a *App) ListDatabases() ([]db.DatabaseInfo, error) {
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	if !s.mysql.Status().Running {
		return []db.DatabaseInfo{}, nil
	}
	return s.dbMgr.ListDatabases(context.Background())
}

// CreateDatabase membuat database baru pada MySQL lokal.
func (a *App) CreateDatabase(name string) error {
	mgr, err := a.requireRunningDBManager()
	if err != nil {
		return err
	}
	return mgr.CreateDatabase(context.Background(), name)
}

// DropDatabase menghapus satu database pengguna pada MySQL lokal.
func (a *App) DropDatabase(name string) error {
	mgr, err := a.requireRunningDBManager()
	if err != nil {
		return err
	}
	return mgr.DropDatabase(context.Background(), name)
}

// ExportDatabaseSQL mengekspor satu database ke file .sql secara atomik.
func (a *App) ExportDatabaseSQL(dbName string, outFilePath string) error {
	mgr, err := a.requireRunningDBManager()
	if err != nil {
		return err
	}
	return mgr.ExportSQL(context.Background(), dbName, outFilePath)
}

// DuplicateDatabase menggandakan database MySQL secara streaming (stdout mysqldump -> stdin mysql)
// tanpa menulis file .sql sementara ke disk.
func (a *App) DuplicateDatabase(sourceName string, targetName string) ActionResult {
	source := strings.TrimSpace(sourceName)
	target := strings.TrimSpace(targetName)
	if err := db.ValidateDatabaseName(source); err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("Database sumber tidak valid: %v", err)}
	}
	if err := db.ValidateDatabaseName(target); err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("Database target tidak valid: %v", err)}
	}
	if strings.EqualFold(source, target) {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Database target %q tidak boleh sama dengan database sumber %q", target, source),
		}
	}

	a.dbOpMu.Lock()
	defer a.dbOpMu.Unlock()

	// Kunci opMu hanya sejenak untuk memeriksa status MySQL/quitting dan mendaftarkan kloning aktif
	// sehingga StopService("mysql") ditolak selama kloning berjalan tanpa memblokir layanan non-MySQL.
	a.opMu.Lock()
	if a.quitting.Load() {
		a.opMu.Unlock()
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}
	s, err := a.snapshot()
	if err != nil {
		a.opMu.Unlock()
		return ActionResult{Success: false, Message: err.Error()}
	}
	if s.mysql == nil || !s.mysql.Status().Running {
		a.opMu.Unlock()
		return ActionResult{
			Success: false,
			Message: "MySQL sedang berhenti; nyalakan layanan MySQL terlebih dahulu",
		}
	}
	if s.dbMgr == nil {
		a.opMu.Unlock()
		return ActionResult{
			Success: false,
			Message: "Manajer database MySQL belum siap",
		}
	}
	a.dbCloneActive.Add(1)
	a.opMu.Unlock()
	defer a.dbCloneActive.Add(-1)

	baseCtx := a.lifecycleContext()
	if err := s.dbMgr.CloneDatabaseStreaming(baseCtx, source, target); err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal menggandakan database %s ke %s: %v", source, target, err),
		}
	}

	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Database %s berhasil diduplikasi ke %s secara streaming", source, target),
	}
}

func (a *App) requireRunningDBManager() (*db.MySQLManager, error) {
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	if !s.mysql.Status().Running {
		return nil, errors.New("MySQL sedang berhenti; nyalakan MySQL terlebih dahulu")
	}
	return s.dbMgr, nil
}


// GetDatabaseInfo mengembalikan ringkasan layanan MySQL dan ketersediaan Adminer.
func (a *App) GetDatabaseInfo() (DatabaseOverview, error) {
	s, err := a.snapshot()
	if err != nil {
		return DatabaseOverview{}, err
	}
	mysql, cfg, paths := s.mysql, s.cfg, s.paths

	adminerDir := adminerDirForPaths(paths)
	adminerPath := filepath.Join(adminerDir, "adminer.php")
	available := vhost.HasAdminerBinary(adminerDir)

	return DatabaseOverview{
		MySQL:            mysql.Status(),
		Host:             "127.0.0.1",
		Port:             cfg.Ports.MySQL,
		DefaultUser:      "root",
		DataDir:          paths.MySQLDataDir(),
		AdminerAvailable: available,
		AdminerPath:      adminerPath,
		AdminerDomain:    vhost.DefaultAdminerDomain,
		AdminerURL:       formatHTTPURL(vhost.DefaultAdminerDomain, cfg.Ports.HTTP),
	}, nil
}


// InspectCorePorts memeriksa status port TCP inti (HTTP, HTTPS, MySQL, dan pool PHP).
func (a *App) InspectCorePorts() ([]core.PortStatus, error) {
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	ports := []int{s.cfg.Ports.HTTP, s.cfg.Ports.HTTPS, s.cfg.Ports.MySQL}
	ports = append(ports, activePHPWorkerPortsForSnapshot(s)...)

	return core.InspectPorts(ports)
}


// multi-lapis (anti-arbitrary PID kill, proteksi proses sistem, layanan internal, dan PID reuse).
func (a *App) StopExternalPortProcess(pid int, port int) ActionResult {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	if port < config.MinValidPort || port > config.MaxValidPort {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Nomor port tidak valid (%d).", port),
		}
	}
	if pid <= 4 {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Menolak menghentikan PID sistem atau reservasi port (PID %d).", pid),
		}
	}

	selfPID := os.Getpid()
	if pid == selfPID {
		return ActionResult{
			Success: false,
			Message: "Menolak menghentikan proses HavenAMP sendiri.",
		}
	}

	var ownPIDs map[int]bool
	if s.ownServicePIDsFn != nil {
		ownPIDs = s.ownServicePIDsFn(s)
	} else {
		ownPIDs = a.ownServicePIDs(s.nginx, s.php, s.mysql)
	}
	if s.inspectPortsFn == nil && len(ownPIDs) > 0 {
		ownPIDs = core.ExpandOwnPIDsWithChildren(ownPIDs)
	}
	if ownPIDs[pid] {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("PID %d sedang dikelola sebagai layanan aktif HavenAMP; hentikan lewat tombol Stop layanan.", pid),
		}
	}

	inspectFn := s.inspectPortsFn
	if inspectFn == nil {
		inspectFn = core.InspectPorts
	}
	lookupExeFn := s.lookupProcessExeFn
	if lookupExeFn == nil {
		lookupExeFn = core.LookupProcessExecutablePath
	}

	conflicts, err := collectManagedPortConflictsReadOnly(s, ownPIDs, inspectFn, lookupExeFn, selfPID)
	if err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal memverifikasi konflik port aktif: %v", err),
		}
	}

	var matched *core.PortConflictInfo
	for i := range conflicts {
		if conflicts[i].Port == port && conflicts[i].PID == pid {
			matched = &conflicts[i]
			break
		}
	}
	if matched == nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("PID %d tidak tercatat sebagai konflik aktif pada port terkelola %d.", pid, port),
		}
	}

	if diagnostics.IsProtectedSystemProcess(matched.PID, matched.ProcessName, selfPID) ||
		core.IsProtectedSystemProcess(matched.PID, matched.ProcessName, matched.ExecutablePath) ||
		!matched.CanTerminate {
		reason := matched.BlockedReason
		if reason == "" {
			reason = "Proses sistem terlindungi"
		}
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("%s (%s, PID %d) tidak boleh dihentikan paksa.", reason, matched.ProcessName, matched.PID),
		}
	}

	// Re-probe soket tepat sebelum terminasi untuk mencegah race condition PID reuse.
	liveStatuses, err := inspectFn([]int{port})
	if err != nil || len(liveStatuses) == 0 || !liveStatuses[0].InUse || liveStatuses[0].PID != pid {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Status port %d berubah sebelum proses dihentikan; silakan pindai ulang.", port),
		}
	}
	if !sameProcessIdentity(matched.ProcessName, liveStatuses[0].ProcessName) {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Identitas proses pada port %d berubah (%s -> %s); aksi dibatalkan.", port, matched.ProcessName, liveStatuses[0].ProcessName),
		}
	}
	if matched.ExecutablePath != "" {
		if liveExe, exeErr := lookupExeFn(pid); exeErr == nil && strings.TrimSpace(liveExe) != "" {
			if !strings.EqualFold(filepath.Clean(liveExe), filepath.Clean(matched.ExecutablePath)) {
				return ActionResult{
					Success: false,
					Message: fmt.Sprintf("Path executable PID %d berubah; aksi dibatalkan.", pid),
				}
			}
		}
	}

	termFn := s.terminateProcessFn
	if termFn == nil {
		termFn = defaultTerminateExternalProcess
	}
	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	termCtx, cancel := context.WithTimeout(baseCtx, externalProcessStopTimeout)
	defer cancel()

	if err := termFn(termCtx, pid); err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal menghentikan %s (PID %d) pada port %d: %v", matched.ProcessName, pid, port, err),
		}
	}

	released := waitExternalPortReleased(port, inspectFn, externalPortReleaseWaitTimeout)
	var warnings []string
	if !released {
		warnings = append(warnings, fmt.Sprintf("Port %d masih dalam masa pelepasan soket oleh Windows; pindai ulang sebentar lagi.", port))
	}

	return ActionResult{
		Success:  true,
		Message:  fmt.Sprintf("Proses %s (PID %d) pada port %d berhasil dihentikan.", matched.ProcessName, pid, port),
		Warnings: warnings,
	}
}

func collectManagedPortConflictsReadOnly(
	s appSnapshot,
	ownPIDs map[int]bool,
	inspectFn func([]int) ([]core.PortStatus, error),
	lookupExeFn func(int) (string, error),
	selfPID int,
) ([]core.PortConflictInfo, error) {
	type managedPortTarget struct {
		serviceID   string
		serviceName string
		port        int
	}

	cfg := s.cfg
	targets := make([]managedPortTarget, 0, 8)
	if cfg.Ports.HTTP > 0 {
		targets = append(targets, managedPortTarget{serviceID: "nginx", serviceName: "Nginx", port: cfg.Ports.HTTP})
	}
	if cfg.Ports.HTTPS > 0 {
		targets = append(targets, managedPortTarget{serviceID: "nginx-https", serviceName: "Nginx HTTPS", port: cfg.Ports.HTTPS})
	}
	if cfg.Ports.MySQL > 0 {
		targets = append(targets, managedPortTarget{serviceID: "mysql", serviceName: "MySQL", port: cfg.Ports.MySQL})
	}
	for _, phpPort := range activePHPWorkerPortsForSnapshot(s) {
		if phpPort > 0 {
			targets = append(targets, managedPortTarget{serviceID: "php", serviceName: "PHP-CGI", port: phpPort})
		}
	}
	if s.mailpit != nil && s.mailpit.IsInstalled() {
		smtpPort := cfg.MailpitSMTPPort
		if smtpPort <= 0 {
			smtpPort = config.DefaultMailpitSMTPPort
		}
		httpPort := cfg.MailpitHTTPPort
		if httpPort <= 0 {
			httpPort = config.DefaultMailpitHTTPPort
		}
		targets = append(targets,
			managedPortTarget{serviceID: "mailpit-smtp", serviceName: "Mailpit SMTP", port: smtpPort},
			managedPortTarget{serviceID: "mailpit-http", serviceName: "Mailpit HTTP", port: httpPort},
		)
	}

	ports := make([]int, 0, len(targets))
	seenPort := make(map[int]struct{}, len(targets))
	for _, target := range targets {
		if target.port < config.MinValidPort || target.port > config.MaxValidPort {
			continue
		}
		if _, exists := seenPort[target.port]; exists {
			continue
		}
		seenPort[target.port] = struct{}{}
		ports = append(ports, target.port)
	}
	if len(ports) == 0 {
		return nil, nil
	}

	statuses, err := inspectFn(ports)
	if err != nil {
		return nil, err
	}
	statusByPort := make(map[int]core.PortStatus, len(statuses))
	for _, st := range statuses {
		statusByPort[st.Port] = st
	}

	exeByPID := make(map[int]string)
	conflicts := make([]core.PortConflictInfo, 0)
	for _, target := range targets {
		st, ok := statusByPort[target.port]
		if !ok || !st.InUse || (ownPIDs != nil && ownPIDs[st.PID]) {
			continue
		}

		procName := strings.TrimSpace(st.ProcessName)
		if procName == "" {
			procName = "proses lain"
		}
		var exePath string
		if st.PID > 4 && lookupExeFn != nil {
			if cached, ok := exeByPID[st.PID]; ok {
				exePath = cached
			} else {
				exePath, _ = lookupExeFn(st.PID)
				exePath = strings.TrimSpace(exePath)
				exeByPID[st.PID] = exePath
			}
		}

		canTerm, blockedReason := core.EvaluatePortConflictPolicy(st.PID, procName, exePath, selfPID)
		if canTerm && diagnostics.IsProtectedSystemProcess(st.PID, procName, selfPID) {
			canTerm = false
			blockedReason = "Proses sistem terlindungi"
		}

		conflicts = append(conflicts, core.PortConflictInfo{
			ServiceID:      target.serviceID,
			ServiceName:    target.serviceName,
			Port:           target.port,
			PID:            st.PID,
			ProcessName:    procName,
			ExecutablePath: exePath,
			CanTerminate:   canTerm,
			BlockedReason:  blockedReason,
			Message:        core.FormatPortConflictMessage(target.serviceName, target.port, st.PID, procName, 0),
		})
	}
	return conflicts, nil
}

func sameProcessIdentity(expectedName, liveName string) bool {
	exp := strings.TrimSpace(expectedName)
	live := strings.TrimSpace(liveName)
	if exp == "" || strings.EqualFold(exp, "proses lain") || live == "" || strings.EqualFold(live, "proses lain") {
		return true
	}
	return strings.EqualFold(exp, live)
}

func defaultTerminateExternalProcess(ctx context.Context, pid int) error {
	cmd := exec.CommandContext(ctx, core.System32Exe("taskkill.exe"), "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: core.CreateNoWindowFlag,
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	detail := strings.TrimSpace(string(out))
	if detail != "" {
		return fmt.Errorf("%s: %w", detail, err)
	}
	return err
}

func waitExternalPortReleased(port int, inspectFn func([]int) ([]core.PortStatus, error), timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		statuses, err := inspectFn([]int{port})
		if err == nil && len(statuses) > 0 && !statuses[0].InUse {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(75 * time.Millisecond)
	}
}

// GetPortConflicts mendeteksi konflik port aktif layanan inti terhadap proses Windows lain.
func (a *App) GetPortConflicts() ([]core.PortConflictInfo, error) {
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	cfg, paths, php, nginx, mysql, registry := s.cfg, s.paths, s.php, s.nginx, s.mysql, s.registry

	checkHTTPS := isMailpitSSLActive(s.mailpit, s.sslMgr)
	if !checkHTTPS && registry != nil {
		for _, p := range registry.List() {
			if p.SSLEnabled {
				checkHTTPS = true
				break
			}
		}
	}
	ownPIDs := a.ownServicePIDs(nginx, php, mysql)
	runtimeBinDirs := core.DefaultRuntimeBinDirs(paths.BinDir)
	phpPorts := activePHPWorkerPortsForSnapshot(s)
	conflicts, err := core.DetectPortConflictsWithRuntime(
		cfg.Ports.HTTP,
		cfg.Ports.HTTPS,
		cfg.Ports.MySQL,
		checkHTTPS,
		phpPorts,
		ownPIDs,
		runtimeBinDirs,
		nil,
	)
	if err != nil {
		return nil, err
	}

	if s.mailpit != nil && s.mailpit.IsInstalled() {
		mailpitConflicts, mpErr := detectMailpitPortConflicts(cfg, ownPIDs, runtimeBinDirs, nil)
		if mpErr != nil {
			return nil, mpErr
		}
		conflicts = append(conflicts, mailpitConflicts...)
	}

	return conflicts, nil
}

func detectMailpitPortConflicts(
	cfg config.AppConfig,
	ownPIDs map[int]bool,
	runtimeBinDirs []string,
	inspect func([]int) ([]core.PortStatus, error),
) ([]core.PortConflictInfo, error) {
	return detectMailpitPortConflictsWithLookup(cfg, ownPIDs, runtimeBinDirs, inspect, nil)
}

func detectMailpitPortConflictsWithLookup(
	cfg config.AppConfig,
	ownPIDs map[int]bool,
	runtimeBinDirs []string,
	inspect func([]int) ([]core.PortStatus, error),
	lookupExe func(int) (string, error),
) ([]core.PortConflictInfo, error) {
	smtpPort := cfg.MailpitSMTPPort
	if smtpPort <= 0 {
		smtpPort = config.DefaultMailpitSMTPPort
	}
	httpPort := cfg.MailpitHTTPPort
	if httpPort <= 0 {
		httpPort = config.DefaultMailpitHTTPPort
	}

	if inspect == nil {
		inspect = core.InspectPorts
		if lookupExe == nil {
			lookupExe = core.LookupProcessExecutablePath
		}
		if len(ownPIDs) > 0 {
			ownPIDs = core.ExpandOwnPIDsWithChildren(ownPIDs)
		}
	}

	statuses, err := inspect([]int{smtpPort, httpPort})
	if err != nil {
		return nil, err
	}
	statusByPort := make(map[int]core.PortStatus, len(statuses))
	for _, st := range statuses {
		statusByPort[st.Port] = st
	}

	reserved := reservedCorePortsMap(cfg)
	reserved[smtpPort] = true
	reserved[httpPort] = true

	targets := []struct {
		serviceID   string
		serviceName string
		port        int
	}{
		{serviceID: "mailpit-smtp", serviceName: "Mailpit SMTP", port: smtpPort},
		{serviceID: "mailpit-http", serviceName: "Mailpit HTTP", port: httpPort},
	}

	selfPID := os.Getpid()
	exeByPID := make(map[int]string)
	var conflicts []core.PortConflictInfo
	for _, target := range targets {
		st, ok := statusByPort[target.port]
		if !ok || !st.InUse || (ownPIDs != nil && ownPIDs[st.PID]) {
			continue
		}
		if reclaimed, recErr := core.ReclaimOrphanPort(st, runtimeBinDirs); recErr == nil && reclaimed {
			continue
		}

		suggested := core.SuggestSafePortForService(target.serviceID, target.port, reserved, inspect)
		if suggested > 0 {
			reserved[suggested] = true
		}
		procName := strings.TrimSpace(st.ProcessName)
		if procName == "" {
			procName = "proses lain"
		}
		var exePath string
		if st.PID > 4 && lookupExe != nil {
			if cached, exists := exeByPID[st.PID]; exists {
				exePath = cached
			} else {
				exePath, _ = lookupExe(st.PID)
				exePath = strings.TrimSpace(exePath)
				exeByPID[st.PID] = exePath
			}
		}
		canTerm, blockedReason := core.EvaluatePortConflictPolicy(st.PID, procName, exePath, selfPID)
		conflicts = append(conflicts, core.PortConflictInfo{
			ServiceID:      target.serviceID,
			ServiceName:    target.serviceName,
			Port:           target.port,
			PID:            st.PID,
			ProcessName:    procName,
			ExecutablePath: exePath,
			CanTerminate:   canTerm,
			BlockedReason:  blockedReason,
			SuggestedPort:  suggested,
			Message:        core.FormatPortConflictMessage(target.serviceName, target.port, st.PID, procName, suggested),
		})
	}
	return conflicts, nil
}

// SwitchToSafePorts memindahkan port layanan yang bentrok ke port aman yang tersedia,
// menyimpan konfigurasi, menyinkronkan vhost Nginx, dan menyalakan ulang layanan terdampak.
func (a *App) SwitchToSafePorts() (SettingsResult, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return SettingsResult{}, err
	}
	prevCfg, paths, prevNginx, prevPHP, prevMySQL := s.cfg, s.paths, s.nginx, s.php, s.mysql

	phpPorts := activePHPWorkerPortsForSnapshot(s)
	plan, err := core.ResolveSafePortsWithRuntime(
		prevCfg.Ports.HTTP,
		prevCfg.Ports.HTTPS,
		prevCfg.Ports.MySQL,
		phpPorts,
		a.ownServicePIDs(prevNginx, prevPHP, prevMySQL),
		core.DefaultRuntimeBinDirs(paths.BinDir),
		nil,
	)
	if err != nil {
		return SettingsResult{}, err
	}
	if !plan.Changed {
		return SettingsResult{Config: prevCfg}, nil
	}

	nextCfg := prevCfg
	nextCfg.Version = config.CurrentSchemaVersion
	nextCfg.Ports.HTTP = plan.HTTP
	nextCfg.Ports.HTTPS = plan.HTTPS
	nextCfg.Ports.MySQL = plan.MySQL

	return a.applyConfigUpdateLocked(nextCfg, true)
}
