//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/drivers"
	"havenamp/internal/installer"
	"havenamp/internal/setup"
	"havenamp/internal/share"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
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
				_, _ = drivers.EnableAvailablePHPExtensions(targetDir, setup.DefaultPHPExtensions)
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

	_, phpDir, _, verErr := resolveInstalledPHPVersion(s, "")
	if verErr != nil {
		phpDir = paths.PHPCurrentDir()
	}
	iniPath := filepath.Join(phpDir, "php.ini")
	extensions := make([]sys.PHPExtension, 0)
	if rep, inspErr := drivers.InspectPHPExtensions(phpDir); inspErr == nil {
		iniPath = rep.IniPath
		for _, item := range rep.Extensions {
			if !item.DLLFound && !item.Enabled {
				continue
			}
			extensions = append(extensions, sys.PHPExtension{
				Name:      item.Name,
				Enabled:   item.Enabled,
				Zend:      item.Zend,
				Available: item.DLLFound,
			})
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
	res := a.TogglePHPVersionExtension("", extName, enabled)
	if !res.Success {
		return errors.New(res.Message)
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

