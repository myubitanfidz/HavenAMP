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
	"havenamp/internal/drivers"
	"havenamp/internal/installer"
	"havenamp/internal/setup"
	"havenamp/internal/share"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
)

const (
	externalProcessStopTimeout     = 5 * time.Second
	externalPortReleaseWaitTimeout = 1500 * time.Millisecond
)

// InspectBinaryZip menganalisis isi file ZIP tanpa mengekstrak untuk pratinjau di UI.
func (a *App) InspectBinaryZip(zipPath string) (installer.PackageInfo, error) {
	return installer.InspectZip(zipPath)
}

// InstallBinaryZip mengekstrak dan memangkas arsip ZIP PHP NTS, Nginx, atau MySQL ke runtime/bin,
// menghentikan sementara layanan terkait bila sedang aktif, dan menyalakannya kembali sesudah swap.
func (a *App) InstallBinaryZip(zipPath string, activateAfterInstall bool) (installer.InstallResult, error) {
	info, err := installer.InspectZip(zipPath)
	if err != nil {
		return installer.InstallResult{}, err
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return installer.InstallResult{}, err
	}
	cfg, paths, nginx, mysql, php := s.cfg, s.paths, s.nginx, s.mysql, s.php

	var restartDriver drivers.ServiceDriver
	shouldActivatePHP := info.Kind == installer.KindPHP && (activateAfterInstall || cfg.ActivePHPVersion == "")
	switch info.Kind {
	case installer.KindNginx:
		if nginx.Status().Running {
			if err := nginx.Stop(); err != nil {
				return installer.InstallResult{}, fmt.Errorf("gagal menghentikan Nginx sebelum pembaruan: %w", err)
			}
			restartDriver = nginx
		}
	case installer.KindMySQL:
		if mysql.Status().Running {
			if err := mysql.Stop(); err != nil {
				return installer.InstallResult{}, fmt.Errorf("gagal menghentikan MySQL sebelum pembaruan: %w", err)
			}
			restartDriver = mysql
		}
	case installer.KindPHP:
		sameActive := strings.EqualFold(cfg.ActivePHPVersion, info.VersionName)
		if (sameActive || shouldActivatePHP) && php.Status().Running {
			if err := php.Stop(); err != nil {
				return installer.InstallResult{}, fmt.Errorf("gagal menghentikan worker PHP sebelum pembaruan: %w", err)
			}
			restartDriver = php
		}
	}

	res, installErr := installer.InstallZip(installer.InstallOptions{
		ZipPath: zipPath,
		BinDir:  paths.BinDir,
		TmpDir:  paths.TmpDir,
	})
	if installErr != nil {
		if restartDriver != nil {
			_ = restartDriver.Start()
		}
		a.refreshTrayTooltip()
		return installer.InstallResult{}, installErr
	}

	setup.InvalidateRuntimeSizeCache()
	a.invalidateDiscoveryCaches()
	a.invalidateDiagnosticsCache()

	if a.versionCache != nil {
		switch info.Kind {
		case installer.KindNginx:
			a.versionCache.Invalidate(paths.NginxBinary())
			a.warmBinaryVersionsAsync(paths, true, false)
		case installer.KindMySQL:
			a.versionCache.Invalidate(paths.MySQLBinary())
			a.warmBinaryVersionsAsync(paths, false, true)
		case installer.KindPHP:
			a.versionCache.Invalidate(filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe"))
		}
	}

	if info.Kind == installer.KindPHP {
		nextCfg := cfg.Clone()
		if shouldActivatePHP {
			targetDir, err := sys.SwitchPHPVersion(paths.PHPDir(), res.VersionName)
			if err != nil {
				return res, fmt.Errorf("paket PHP terpasang, tetapi gagal memindahkan junction aktif: %w", err)
			}
			if err := php.InitIfNeeded(); err != nil {
				return res, fmt.Errorf("paket PHP terpasang, tetapi inisialisasi php.ini gagal: %w", err)
			}
			iniPath := filepath.Join(targetDir, "php.ini")
			if _, statErr := os.Stat(iniPath); statErr == nil {
				_, _ = sys.EnableAvailableExtensions(iniPath, targetDir, setup.DefaultPHPExtensions)
			}
			nextCfg.ActivePHPVersion = res.VersionName
		}

		prepared, prepErr := a.preparePHPState(nextCfg, nil)
		if prepErr != nil {
			return res, fmt.Errorf("paket PHP terpasang, tetapi gagal menyegarkan state PHP: %w", prepErr)
		}
		cfgPath := filepath.Join(paths.Root, "config", "app.json")
		if err := config.Save(cfgPath, prepared.cfg); err != nil {
			return res, fmt.Errorf("paket PHP terpasang, tetapi gagal menyimpan app.json: %w", err)
		}

		a.stateMu.Lock()
		a.applyPreparedPHPStateLocked(prepared)
		a.stateMu.Unlock()
		if a.versionCache != nil {
			a.versionCache.Reset()
		}
		if shouldActivatePHP {
			res.Activated = true
		}
		if restartDriver != nil && prepared.php != nil {
			restartDriver = prepared.php
		}
	}

	if info.Kind == installer.KindAdminer {
		_, _ = vhost.EnsureAdminerAssets(adminerDirForPaths(paths))
	}

	if restartDriver != nil {
		if err := restartDriver.Start(); err != nil {
			a.refreshTrayTooltip()
			return res, fmt.Errorf("paket berhasil dipasang, tetapi gagal menyalakan kembali %s: %w", restartDriver.DisplayName(), err)
		}
		res.Restarted = true
	}

	a.refreshTrayTooltip()
	return res, nil
}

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

// OpenFolderInExplorer membuka folder lokal tertentu di Windows Explorer (menolak path jaringan/UNC).
func (a *App) OpenFolderInExplorer(targetPath string) error {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return errors.New("path folder tidak boleh kosong")
	}
	if isUNCPath(trimmed) {
		return errors.New("path jaringan UNC tidak diizinkan")
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return err
	}
	if isUNCPath(absPath) {
		return errors.New("path jaringan UNC tidak diizinkan")
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("folder %s tidak ditemukan: %w", absPath, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("path %s bukan direktori", absPath)
	}

	cmd := exec.Command(core.WindowsExe("explorer.exe"), absPath)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

// OpenRuntimeFolder membuka direktori runtime/ utama di Windows Explorer.
func (a *App) OpenRuntimeFolder() error {
	a.stateMu.RLock()
	root := a.paths.Root
	a.stateMu.RUnlock()
	return a.OpenFolderInExplorer(root)
}

// OpenTerminal meluncurkan Windows Terminal (atau PowerShell) di direktori runtime dengan
// PHP, MySQL, dan Composer aktif di PATH sesi terminal tersebut.
func (a *App) OpenTerminal() error {
	a.stateMu.RLock()
	phpDir := a.paths.PHPCurrentDir()
	mysqlBinDir := filepath.Join(a.paths.MySQLDir(), "bin")
	composerDir := filepath.Join(a.paths.BinDir, "composer")
	workDir := a.paths.Root
	a.stateMu.RUnlock()

	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("gagal menyiapkan direktori kerja terminal: %w", err)
	}
	return sys.OpenProjectTerminal(workDir, phpDir, mysqlBinDir, composerDir)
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

// GetModulesState membaca versi PHP, daftar ekstensi php.ini, serta kartu modul server.
func (a *App) GetModulesState() (ModulesState, error) {
	s, err := a.snapshot()
	if err != nil {
		return ModulesState{}, err
	}
	paths, activeVersion, nginx, php, mysql, shareMgr := s.paths, s.cfg.ActivePHPVersion, s.nginx, s.php, s.mysql, s.shareMgr

	versions, err := sys.ListPHPVersions(paths.PHPDir())
	if err != nil {
		return ModulesState{}, err
	}

	for _, v := range versions {
		if v.Active {
			activeVersion = v.Name
			break
		}
	}

	iniPath := filepath.Join(paths.PHPCurrentDir(), "php.ini")
	extensions := make([]sys.PHPExtension, 0)
	if _, statErr := os.Stat(iniPath); statErr == nil {
		if parsed, parseErr := sys.ParsePHPExtensions(iniPath, paths.PHPCurrentDir()); parseErr == nil {
			extensions = parsed
		}
	}

	nginxSt := nginx.Status()
	phpSt := php.Status()
	mysqlSt := mysql.Status()
	shareSt := shareMgr.Status()

	cloudflaredPath := shareSt.CloudflareBinaryPath
	if cloudflaredPath == "" {
		cloudflaredPath = shareMgr.ManagedBinaryPath()
	}
	ngrokPath := shareSt.NgrokBinaryPath
	if ngrokPath == "" {
		ngrokPath = shareMgr.ManagedNgrokBinaryPath()
	}
	cfActive, ngrokActive := false, false
	for _, t := range shareSt.Tunnels {
		if t.Provider == share.ProviderNgrok {
			ngrokActive = true
		} else {
			cfActive = true
		}
	}

	modules := []ModuleCard{
		{
			ID:          "nginx",
			Name:        "Nginx",
			Category:    "Web Server",
			Installed:   nginxSt.Installed,
			Active:      nginxSt.Running,
			Description: "Web server utama berkinerja ringan dengan auto virtual host .test.",
			BinaryPath:  paths.NginxBinary(),
		},
		{
			ID:          "php",
			Name:        "PHP FastCGI Pool",
			Category:    "Runtime",
			Installed:   phpSt.Installed,
			Active:      phpSt.Running,
			Description: "Pool 4 worker php-cgi.exe anti macet dengan Directory Junction switcher.",
			BinaryPath:  paths.PHPCurrentDir(),
		},
		{
			ID:          "mysql",
			Name:        "MySQL Server",
			Category:    "Database",
			Installed:   mysqlSt.Installed,
			Active:      mysqlSt.Running,
			Description: "Database relasional utama dengan inisialisasi otomatis dan graceful stop.",
			BinaryPath:  paths.MySQLBinary(),
		},
		{
			ID:          "cloudflared",
			Name:        "Cloudflare Tunnel",
			Category:    "Share Publik",
			Installed:   shareSt.CloudflareInstalled,
			Active:      cfActive,
			Description: "Berbagi proyek lokal ke URL publik HTTPS sementara (trycloudflare.com) tanpa akun.",
			BinaryPath:  cloudflaredPath,
		},
		{
			ID:          "ngrok",
			Name:        "ngrok Tunnel",
			Category:    "Share Publik",
			Installed:   shareSt.NgrokInstalled,
			Active:      ngrokActive,
			Description: "Penyedia tunnel HTTPS alternatif portabel dengan konfigurasi terisolasi di runtime/etc/ngrok.",
			BinaryPath:  ngrokPath,
		},
		{
			ID:          "postgresql",
			Name:        "PostgreSQL",
			Category:    "Database",
			Installed:   false,
			Active:      false,
			ComingSoon:  true,
			Description: "Modul opsional yang siap diaktifkan nanti tanpa merombak arsitektur inti.",
			BinaryPath:  filepath.Join(paths.BinDir, "postgresql"),
		},
		{
			ID:          "apache",
			Name:        "Apache HTTP Server",
			Category:    "Web Server",
			Installed:   false,
			Active:      false,
			ComingSoon:  true,
			Description: "Modul web server cadangan khusus proyek yang bergantung pada file .htaccess.",
			BinaryPath:  filepath.Join(paths.BinDir, "apache"),
		},
	}

	return ModulesState{
		ActivePHPVersion: activeVersion,
		PHPIniPath:       iniPath,
		PHPVersions:      versions,
		PHPExtensions:    extensions,
		Modules:          modules,
	}, nil
}

// SwitchPHPVersion memindahkan versi PHP global dan merestart worker PHP bila sedang aktif.
func (a *App) SwitchPHPVersion(versionName string) error {
	_, err := a.SetGlobalPHPVersion(versionName)
	return err
}

// TogglePHPExtension mengaktifkan atau menonaktifkan ekstensi pada php.ini versi aktif.
func (a *App) TogglePHPExtension(extName string, enabled bool) error {
	unlock, ok := a.acquirePHPExtMutationLocks()
	if !ok {
		return errors.New("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer unlock()

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	php, paths := s.php, s.paths

	if err := php.InitIfNeeded(); err != nil {
		return err
	}

	iniPath := filepath.Join(paths.PHPCurrentDir(), "php.ini")
	if err := sys.SetPHPExtension(iniPath, extName, enabled); err != nil {
		return err
	}

	if php.Status().Running {
		return php.Reload()
	}
	return nil
}

// GetPHPQuickConfig membaca preset cepat php.ini (upload_max_filesize, post_max_size, memory_limit, display_errors).
func (a *App) GetPHPQuickConfig() (sys.PHPQuickConfig, error) {
	s, err := a.snapshot()
	if err != nil {
		return sys.PHPQuickConfig{}, err
	}

	iniPath := filepath.Join(s.paths.PHPCurrentDir(), "php.ini")
	cfg, err := sys.ReadPHPQuickConfig(iniPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sys.DefaultPHPQuickConfig(), nil
		}
		return sys.PHPQuickConfig{}, err
	}
	return cfg, nil
}

// UpdatePHPQuickConfig memperbarui preset cepat php.ini lalu mereload PHP-CGI bila sedang aktif.
func (a *App) UpdatePHPQuickConfig(input sys.PHPQuickConfig) (sys.PHPQuickConfig, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.phpExtMu.Lock()
	defer a.phpExtMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return sys.PHPQuickConfig{}, err
	}
	php, paths := s.php, s.paths

	if err := php.InitIfNeeded(); err != nil {
		return sys.PHPQuickConfig{}, err
	}
	iniPath := filepath.Join(paths.PHPCurrentDir(), "php.ini")
	updated, err := sys.UpdatePHPQuickConfig(iniPath, input)
	if err != nil {
		return sys.PHPQuickConfig{}, err
	}

	if php.Status().Running {
		if err := php.Reload(); err != nil {
			return updated, fmt.Errorf("php.ini tersimpan, namun reload PHP-CGI gagal: %w", err)
		}
	}
	return updated, nil
}

// GetLogSources mengembalikan daftar file log utama yang dapat dipantau di UI.
func (a *App) GetLogSources() []LogSource {
	a.stateMu.RLock()
	logsDir := a.paths.LogsDir
	a.stateMu.RUnlock()

	return []LogSource{
		{ID: "nginx-error", Label: "Nginx Error", Path: filepath.Join(logsDir, "nginx-error.log")},
		{ID: "nginx-access", Label: "Nginx Access", Path: filepath.Join(logsDir, "nginx-access.log")},
		{ID: "php-cgi", Label: "PHP-CGI", Path: filepath.Join(logsDir, "php-cgi.log")},
		{ID: "mysql-error", Label: "MySQL Error", Path: filepath.Join(logsDir, "mysql-error.log")},
		{ID: "cloudflared", Label: "Cloudflare Tunnel", Path: filepath.Join(logsDir, "cloudflared.log")},
		{ID: "ngrok", Label: "ngrok Tunnel", Path: filepath.Join(logsDir, "ngrok.log")},
	}
}

// ReadLog membaca ekor log terbaru untuk sourceID tertentu.
func (a *App) ReadLog(sourceID string, maxLines int) (LogContent, error) {
	source, ok := a.findLogSource(sourceID)
	if !ok {
		return LogContent{}, fmt.Errorf("sumber log %q tidak ditemukan", sourceID)
	}

	lines, err := core.ReadLogTail(source.Path, maxLines)
	if err != nil {
		return LogContent{}, err
	}

	return LogContent{
		SourceID: source.ID,
		Path:     source.Path,
		Lines:    lines,
	}, nil
}

// ClearLog mengosongkan isi file log untuk sourceID tertentu.
func (a *App) ClearLog(sourceID string) error {
	source, ok := a.findLogSource(sourceID)
	if !ok {
		return fmt.Errorf("sumber log %q tidak ditemukan", sourceID)
	}
	return core.ClearLogFile(source.Path)
}

func (a *App) findLogSource(sourceID string) (LogSource, bool) {
	a.stateMu.RLock()
	logsDir := a.paths.LogsDir
	a.stateMu.RUnlock()

	switch sourceID {
	case "nginx-error":
		return LogSource{ID: sourceID, Label: "Nginx Error", Path: filepath.Join(logsDir, "nginx-error.log")}, true
	case "nginx-access":
		return LogSource{ID: sourceID, Label: "Nginx Access", Path: filepath.Join(logsDir, "nginx-access.log")}, true
	case "php-cgi":
		return LogSource{ID: sourceID, Label: "PHP-CGI", Path: filepath.Join(logsDir, "php-cgi.log")}, true
	case "mysql-error":
		return LogSource{ID: sourceID, Label: "MySQL Error", Path: filepath.Join(logsDir, "mysql-error.log")}, true
	case "cloudflared":
		return LogSource{ID: sourceID, Label: "Cloudflare Tunnel", Path: filepath.Join(logsDir, "cloudflared.log")}, true
	case "ngrok":
		return LogSource{ID: sourceID, Label: "ngrok Tunnel", Path: filepath.Join(logsDir, "ngrok.log")}, true
	default:
		return LogSource{}, false
	}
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

// FreeConflictingPort menghentikan proses non-sistem di luar HavenAMP yang menduduki port target.
func (a *App) FreeConflictingPort(port int) error {
	s, err := a.snapshot()
	if err != nil {
		return err
	}
	return core.FreePortExcluding(port, a.ownServicePIDs(s.nginx, s.php, s.mysql))
}

// StopExternalPortProcess menghentikan proses eksternal pemegang port terkelola setelah validasi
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
	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	taskkillExe := filepath.Join(sysRoot, "System32", "taskkill.exe")
	if _, err := os.Stat(taskkillExe); err != nil {
		taskkillExe = "taskkill"
	}

	cmd := exec.CommandContext(ctx, taskkillExe, "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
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
