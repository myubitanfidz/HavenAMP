//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/composer"
	"havenamp/internal/config"
	"havenamp/internal/drivers"
	"havenamp/internal/project"
	"havenamp/internal/setup"
	"havenamp/internal/sys"
	"havenamp/internal/updater"
	"havenamp/internal/vhost"
)

// GetAppVersion mengembalikan versi aplikasi HavenAMP yang tersemat saat build.
func (a *App) GetAppVersion() string {
	return config.AppVersion
}

// CheckForUpdates memeriksa ketersediaan rilis terbaru HavenAMP dari GitHub Releases.
func (a *App) CheckForUpdates() (updater.UpdateCheckResult, error) {
	a.stateMu.RLock()
	baseCtx := a.ctx
	a.stateMu.RUnlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
	defer cancel()

	return updater.NewClient(config.AppVersion).CheckLatest(ctx)
}

// ApplyUpdateAsset mengunduh paket rilis dari URL tepercaya lalu menerapkan pembaruan
// komponen runtime secara in-place atau mendelegasikan penggantian biner inti ke helper.
func (a *App) ApplyUpdateAsset(assetName string, downloadURL string) (updater.ApplyResult, error) {
	client := a.newUpdaterClient()
	allowedHosts := client.AllowedHosts
	if len(allowedHosts) == 0 {
		allowedHosts = updater.DefaultAllowedHosts()
	}
	if err := updater.ValidateDownloadURL(downloadURL, allowedHosts, client.AllowHTTP); err != nil {
		return updater.ApplyResult{}, err
	}

	if !a.updateMu.TryLock() {
		return updater.ApplyResult{}, errors.New("proses pembaruan lain masih berjalan")
	}
	defer a.updateMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return updater.ApplyResult{}, err
	}
	ctx := s.ctx

	emitProgress := func(ev updater.ProgressEvent) {
		if ctx != nil {
			wailsRuntime.EventsEmit(ctx, "updater:progress", ev)
		}
	}
	emitStage := func(stage, message string, percent int) {
		emitProgress(updater.ProgressEvent{
			Stage:   stage,
			Message: message,
			Percent: percent,
		})
	}

	var workDir string
	var backupDir string
	keepWorkDir := false
	defer func() {
		if !keepWorkDir {
			if workDir != "" {
				_ = os.RemoveAll(workDir)
			}
			if backupDir != "" {
				_ = os.RemoveAll(backupDir)
			}
		}
	}()
	fail := func(err error) (updater.ApplyResult, error) {
		emitStage("error", err.Error(), 0)
		return updater.ApplyResult{}, err
	}

	dlBaseCtx := ctx
	if dlBaseCtx == nil {
		dlBaseCtx = context.Background()
	}
	dlCtx, dlCancel := context.WithTimeout(dlBaseCtx, 15*time.Minute)
	defer dlCancel()

	emitStage("validating", "Memverifikasi manifest checksums.sha256...", 2)
	latest, err := client.CheckLatest(dlCtx)
	if err != nil {
		return fail(fmt.Errorf("gagal memeriksa rilis terbaru untuk verifikasi SHA256: %w", err))
	}
	canonicalAsset, err := resolveCanonicalReleaseAsset(latest.Assets, assetName, downloadURL)
	if err != nil {
		return fail(err)
	}
	if strings.TrimSpace(latest.ChecksumsURL) == "" {
		return fail(errors.New("rilis tidak menyertakan manifest checksums.sha256"))
	}

	workDir, backupDir, err = updater.CreateIsolatedWorkDirs(os.TempDir(), latest.LatestVersion)
	if err != nil {
		return fail(fmt.Errorf("gagal menyiapkan direktori staging pembaruan: %w", err))
	}

	checksums, err := client.FetchChecksumsToFile(dlCtx, latest.ChecksumsURL, filepath.Join(workDir, updater.ChecksumsAssetName))
	if err != nil {
		return fail(fmt.Errorf("gagal mengunduh manifest checksums.sha256: %w", err))
	}
	expectedSHA256, err := updater.LookupChecksum(checksums, canonicalAsset.Name)
	if err != nil {
		return fail(err)
	}

	safeName := sanitizeUpdateAssetName(canonicalAsset.Name)
	zipPath := filepath.Join(workDir, safeName)
	if err := client.DownloadAsset(dlCtx, canonicalAsset.DownloadURL, zipPath, expectedSHA256, emitProgress); err != nil {
		return fail(err)
	}

	staged, err := updater.StageAndValidateZip(zipPath, workDir, emitProgress)
	if err != nil {
		return fail(err)
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err = a.snapshot()
	if err != nil {
		return fail(err)
	}
	paths, cfg, nginx, php, mysql, shareMgr, pm, versionCache := s.paths, s.cfg, s.nginx, s.php, s.mysql, s.shareMgr, s.pm, s.versionCache

	hasComp := func(target updater.ComponentKind) bool {
		for _, c := range staged.Components {
			if c == target {
				return true
			}
		}
		return false
	}

	if !staged.HasCoreExe {
		var stoppedDrivers []drivers.ServiceDriver
		restartStopped := func() ([]string, error) {
			var restarted []string
			var errs []string
			for _, drv := range stoppedDrivers {
				if err := drv.Start(); err != nil {
					errs = append(errs, fmt.Sprintf("%s: %v", drv.DisplayName(), err))
					continue
				}
				restarted = append(restarted, drv.ID())
			}
			if len(errs) > 0 {
				return restarted, errors.New(strings.Join(errs, "; "))
			}
			return restarted, nil
		}

		componentDrivers := []struct {
			comp   updater.ComponentKind
			driver drivers.ServiceDriver
		}{
			{updater.ComponentNginx, nginx},
			{updater.ComponentPHP, php},
			{updater.ComponentMySQL, mysql},
		}
		for _, item := range componentDrivers {
			if !hasComp(item.comp) || item.driver == nil || !item.driver.Status().Running {
				continue
			}
			if err := item.driver.Stop(); err != nil {
				_, _ = restartStopped()
				a.refreshTrayTooltip()
				return fail(fmt.Errorf("gagal menghentikan %s sebelum pembaruan: %w", item.driver.DisplayName(), err))
			}
			stoppedDrivers = append(stoppedDrivers, item.driver)
		}

		emitStage("applying", "Menerapkan pembaruan komponen runtime...", 85)
		applied, err := updater.ApplyRuntimeComponents(staged, filepath.Dir(paths.Root), paths.Root, vhost.EnsureAdminerAssets)
		if err != nil {
			_, _ = restartStopped()
			a.refreshTrayTooltip()
			return fail(err)
		}
		setup.InvalidateRuntimeSizeCache()

		if versionCache != nil {
			invNginx := hasComp(updater.ComponentNginx)
			invMySQL := hasComp(updater.ComponentMySQL)
			if invNginx {
				versionCache.Invalidate(paths.NginxBinary())
			}
			if invMySQL {
				versionCache.Invalidate(paths.MySQLBinary())
			}
			if hasComp(updater.ComponentPHP) {
				versionCache.Invalidate(filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe"))
			}
			if invNginx || invMySQL {
				a.warmBinaryVersionsAsync(paths, invNginx, invMySQL)
			}
		}

		if err := a.syncUpdatedPHP(staged, paths, &cfg, php); err != nil {
			_, _ = restartStopped()
			a.refreshTrayTooltip()
			return fail(err)
		}

		restartedNames, restartErr := restartStopped()
		a.refreshTrayTooltip()
		if restartErr != nil {
			emitStage("error", restartErr.Error(), 0)
			return updater.ApplyResult{
				Success:           false,
				RequiresRestart:   false,
				Kind:              staged.Kind,
				Component:         staged.Component,
				AppliedFiles:      applied,
				RestartedServices: restartedNames,
				Message:           restartErr.Error(),
			}, restartErr
		}

		emitStage("done", "Pembaruan komponen berhasil diterapkan", 100)
		return updater.ApplyResult{
			Success:           true,
			RequiresRestart:   false,
			Kind:              staged.Kind,
			Component:         staged.Component,
			AppliedFiles:      applied,
			RestartedServices: restartedNames,
			Message:           "Pembaruan komponen berhasil diterapkan.",
		}, nil
	}

	emitStage("applying", "Menghentikan layanan dan menyiapkan pembaruan inti...", 85)
	if shareMgr != nil {
		_ = shareMgr.StopAll()
	}
	for _, drv := range []drivers.ServiceDriver{nginx, php, mysql} {
		if drv != nil {
			_ = drv.Stop()
		}
	}
	if pm != nil {
		_ = pm.StopAll(serviceStopTimeout)
	}
	a.refreshTrayTooltip()

	var applied []string
	if len(staged.Components) > 0 {
		applied, err = updater.ApplyRuntimeComponents(staged, filepath.Dir(paths.Root), paths.Root, vhost.EnsureAdminerAssets)
		if err != nil {
			return fail(err)
		}
		setup.InvalidateRuntimeSizeCache()
		if err := a.syncUpdatedPHP(staged, paths, &cfg, php); err != nil {
			return fail(err)
		}
	}

	exePath, err := os.Executable()
	if err != nil {
		return fail(fmt.Errorf("gagal menentukan path executable: %w", err))
	}
	appDir := filepath.Dir(exePath)

	updaterLogPath := filepath.Join(paths.LogsDir, updater.UpdaterLogFileName)
	plan, err := updater.BuildSwapPlan(appDir, exePath, staged.CoreStageDir, backupDir, updaterLogPath, updater.DefaultCoreBinaries())
	if err != nil {
		return fail(err)
	}
	backupPaths, err := updater.BackupCoreBinaries(plan)
	if err != nil {
		_ = updater.AppendTransactionLog(updaterLogPath, "error", "backup", err.Error())
		return fail(err)
	}
	_ = updater.AppendTransactionLog(updaterLogPath, "info", "backup", fmt.Sprintf("mencadangkan %d biner inti sebelum swap", len(backupPaths)))

	pid := os.Getpid()
	scriptPath, manifestPath, err := updater.WriteUpdateHelperWithPlan(workDir, plan, pid)
	if err != nil {
		return fail(err)
	}

	if err := updater.LaunchUpdateHelper(scriptPath, manifestPath, pid); err != nil {
		return fail(err)
	}
	keepWorkDir = true

	emitStage("restarting", "Pembaruan siap diterapkan. Aplikasi akan dimulai ulang...", 100)
	go func() {
		time.Sleep(250 * time.Millisecond)
		a.QuitApp()
	}()

	return updater.ApplyResult{
		Success:          true,
		RequiresRestart:  true,
		Kind:             staged.Kind,
		Component:        staged.Component,
		AppliedFiles:     applied,
		BackupPaths:      backupPaths,
		HelperScriptPath: scriptPath,
		Message:          "Pembaruan siap diterapkan. Aplikasi akan dimulai ulang...",
	}, nil
}

func (a *App) syncUpdatedPHP(staged *updater.StagedPackage, paths drivers.RuntimePaths, cfg *config.AppConfig, php *drivers.PHPDriver) error {
	hasPHP := staged.Component == updater.ComponentPHP
	for _, c := range staged.Components {
		if c == updater.ComponentPHP {
			hasPHP = true
			break
		}
	}
	if !hasPHP || staged.PHPVersion == "" {
		return nil
	}

	desiredVer := staged.PHPVersion
	if cfg.ActivePHPVersion != "" && !strings.EqualFold(cfg.ActivePHPVersion, staged.PHPVersion) {
		if pathExists(filepath.Join(paths.PHPCurrentDir(), "php-cgi.exe")) {
			return nil
		}
		if pathExists(filepath.Join(paths.PHPDir(), cfg.ActivePHPVersion, "php-cgi.exe")) {
			desiredVer = cfg.ActivePHPVersion
		}
	}

	targetDir, err := sys.SwitchPHPVersion(paths.PHPDir(), desiredVer)
	if err != nil {
		return fmt.Errorf("komponen PHP diperbarui, tetapi gagal menyelaraskan junction aktif: %w", err)
	}
	if php != nil {
		if err := php.InitIfNeeded(); err != nil {
			return fmt.Errorf("komponen PHP diperbarui, tetapi inisialisasi php.ini gagal: %w", err)
		}
		iniPath := filepath.Join(targetDir, "php.ini")
		if pathExists(iniPath) {
			_, _ = sys.EnableAvailableExtensions(iniPath, targetDir, setup.DefaultPHPExtensions)
		}
	}
	if !strings.EqualFold(cfg.ActivePHPVersion, desiredVer) {
		cfg.ActivePHPVersion = desiredVer
		_ = config.Save(filepath.Join(paths.Root, "config", "app.json"), *cfg)
		a.stateMu.Lock()
		a.cfg.ActivePHPVersion = desiredVer
		a.stateMu.Unlock()
	}
	return nil
}

func (a *App) newUpdaterClient() *updater.Client {
	a.stateMu.RLock()
	fn := a.updateClientFn
	a.stateMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return updater.NewClient(config.AppVersion)
}

func resolveCanonicalReleaseAsset(assets []updater.ReleaseAsset, assetName string, downloadURL string) (updater.ReleaseAsset, error) {
	trimmedName := strings.TrimSpace(assetName)
	if trimmedName == "" {
		return updater.ReleaseAsset{}, errors.New("nama aset pembaruan tidak boleh kosong")
	}
	trimmedURL := strings.TrimSpace(downloadURL)
	for _, asset := range assets {
		if strings.EqualFold(strings.TrimSpace(asset.Name), trimmedName) {
			if trimmedURL != "" && trimmedURL != asset.DownloadURL {
				return updater.ReleaseAsset{}, errors.New("URL unduhan tidak cocok dengan URL aset resmi pada rilis terbaru")
			}
			return asset, nil
		}
	}
	return updater.ReleaseAsset{}, fmt.Errorf("aset %q tidak ditemukan pada rilis terbaru", trimmedName)
}

func sanitizeUpdateAssetName(assetName string) string {
	base := filepath.Base(strings.TrimSpace(assetName))
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) || !strings.HasSuffix(strings.ToLower(base), ".zip") {
		return "update-package.zip"
	}
	return base
}

func (a *App) registeredProjectRoots() ([]string, error) {
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}

	projects := s.registry.List()
	roots := make([]string, 0, len(projects))
	for _, p := range projects {
		roots = append(roots, p.RootPath)
	}
	return roots, nil
}

// OpenProjectTerminal membuka terminal siap pakai (PHP, MySQL, Composer di PATH) di folder proyek terdaftar.
func (a *App) OpenProjectTerminal(projectPath string) error {
	roots, err := a.registeredProjectRoots()
	if err != nil {
		return err
	}
	validPath, err := sys.ValidateRegisteredProjectPath(projectPath, roots)
	if err != nil {
		return err
	}

	a.stateMu.RLock()
	phpDir := a.paths.PHPCurrentDir()
	mysqlBinDir := filepath.Join(a.paths.MySQLDir(), "bin")
	composerDir := filepath.Join(a.paths.BinDir, "composer")
	a.stateMu.RUnlock()

	return sys.OpenProjectTerminal(validPath, phpDir, mysqlBinDir, composerDir)
}

// OpenProjectInVSCode membuka folder proyek terdaftar di VS Code dengan PATH HavenAMP disuntikkan.
func (a *App) OpenProjectInVSCode(projectPath string) error {
	roots, err := a.registeredProjectRoots()
	if err != nil {
		return err
	}
	validPath, err := sys.ValidateRegisteredProjectPath(projectPath, roots)
	if err != nil {
		return err
	}

	a.stateMu.RLock()
	phpDir := a.paths.PHPCurrentDir()
	mysqlBinDir := filepath.Join(a.paths.MySQLDir(), "bin")
	composerDir := filepath.Join(a.paths.BinDir, "composer")
	a.stateMu.RUnlock()

	return sys.OpenProjectInVSCode(validPath, phpDir, mysqlBinDir, composerDir)
}

// GetDefaultProjectsDir mengembalikan direktori default untuk proyek baru di sebelah runtime/.
func (a *App) GetDefaultProjectsDir() string {
	a.stateMu.RLock()
	root := a.paths.Root
	a.stateMu.RUnlock()
	return filepath.Join(filepath.Dir(root), "www")
}

// CreateProject membuat proyek baru (starter, empty, atau laravel) beserta auto-DB dan sinkronisasi vhost.
func (a *App) CreateProject(req project.CreateRequest) (project.CreateResult, error) {
	s, err := a.snapshot()
	if err != nil {
		return project.CreateResult{}, err
	}
	baseCtx, paths, cfg, registry, php := s.ctx, s.paths, s.cfg, s.registry, s.php

	emitCtx := baseCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}

	a.createMu.Lock()
	if a.createCancel != nil {
		a.createMu.Unlock()
		return project.CreateResult{}, errors.New("proses pembuatan proyek lain masih berjalan")
	}
	createCtx, cancel := context.WithCancel(baseCtx)
	a.createCancel = cancel
	a.createMu.Unlock()

	defer func() {
		cancel()
		a.createMu.Lock()
		a.createCancel = nil
		a.createMu.Unlock()
	}()

	if strings.EqualFold(strings.TrimSpace(req.Template), "laravel") && php != nil && php.IsInstalled() {
		a.opMu.Lock()
		initErr := php.InitIfNeeded()
		a.opMu.Unlock()
		if initErr != nil {
			return project.CreateResult{}, initErr
		}
	}

	phpDir := paths.PHPCurrentDir()
	phpExe := filepath.Join(phpDir, "php.exe")
	composerDir := filepath.Join(paths.BinDir, "composer")

	deps := project.Dependencies{
		DefaultParentDir: filepath.Join(filepath.Dir(paths.Root), "www"),
		PHPDir:           phpDir,
		PHPExePath:       phpExe,
		PHPIniPath:       filepath.Join(phpDir, "php.ini"),
		MySQLBinDir:      filepath.Join(paths.MySQLDir(), "bin"),
		ComposerDir:      composerDir,
		HTTPPort:         cfg.Ports.HTTP,
		MySQLPort:        cfg.Ports.MySQL,
		Registry:         registry,
		Composer:         composer.NewManager(composerDir, phpExe),
		EnsureMySQLRunning: func() error {
			a.opMu.Lock()
			defer a.opMu.Unlock()
			a.stateMu.RLock()
			curMySQL := a.mysql
			a.stateMu.RUnlock()
			if curMySQL == nil || !curMySQL.IsInstalled() {
				return errors.New("MySQL belum terpasang")
			}
			if curMySQL.Status().Running {
				return nil
			}
			return curMySQL.Start()
		},
		CreateDatabase: func(ctx context.Context, dbName string) error {
			a.stateMu.RLock()
			curDBMgr := a.dbMgr
			a.stateMu.RUnlock()
			if curDBMgr == nil {
				return errors.New("pengelola MySQL belum siap")
			}
			return curDBMgr.CreateDatabaseIfNotExists(ctx, dbName)
		},
		ReloadPHPIfNeeded: func() error {
			a.opMu.Lock()
			defer a.opMu.Unlock()
			a.stateMu.RLock()
			curPHP := a.php
			a.stateMu.RUnlock()
			if curPHP != nil && curPHP.Status().Running {
				return curPHP.Reload()
			}
			return nil
		},
		SyncProject: func(_ vhost.Project) (bool, bool, string) {
			a.opMu.Lock()
			defer a.opMu.Unlock()
			a.stateMu.RLock()
			curReg := a.registry
			curVHostGen := a.vhostGen
			curNginx := a.nginx
			curPaths := a.paths
			curRunHosts := a.runHostsHelper
			curMailpit := a.mailpit
			a.stateMu.RUnlock()
			syncRes := a.syncVHostsAndHosts(curReg, curVHostGen, curNginx, curPaths, curRunHosts, curMailpit)
			return syncRes.HostsSynced, syncRes.NginxReload, syncRes.Warning
		},
		OnProgress: func(ev project.CreateProgressEvent) {
			if emitCtx != nil {
				wailsRuntime.EventsEmit(emitCtx, "project:create-progress", ev)
			}
		},
	}

	return project.Create(createCtx, req, deps)
}

// CancelProjectCreate membatalkan proses scaffolding proyek yang sedang berjalan.
func (a *App) CancelProjectCreate() error {
	a.createMu.Lock()
	cancel := a.createCancel
	a.createMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}
