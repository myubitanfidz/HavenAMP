//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"havenamp/internal/drivers"
	"havenamp/internal/runtimecontrol"
)

// ValidateNginxConfig menjalankan pra-validasi `nginx -t` secara read-only tanpa mengganggu Nginx aktif.
func (a *App) ValidateNginxConfig() (runtimecontrol.NginxValidationResult, error) {
	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.NginxValidationResult{}, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	if a.nginxValidateFn != nil {
		return a.nginxValidateFn(ctx, s)
	}
	if s.nginx != nil {
		return s.nginx.ValidateConfig(ctx)
	}
	return runtimecontrol.ValidateNginxConfig(ctx, s.paths.NginxBinary(), s.paths.Root, s.paths.NginxConfFile())
}

// ListPHPExtensions memindai folder ext/ PHP aktif, status php.ini, dan modul yang termuat (`php -m`).
func (a *App) ListPHPExtensions() ([]runtimecontrol.PHPExtensionInfo, error) {
	return a.ListPHPExtensionsForVersion("")
}

// ListPHPExtensionsForVersion memindai folder ext/, php.ini, dan `php -m` untuk versi PHP target ("global" atau ID spesifik).
func (a *App) ListPHPExtensionsForVersion(versionID string) ([]runtimecontrol.PHPExtensionInfo, error) {
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}

	mgr, _, err := a.phpExtensionManagerForVersion(s, versionID)
	if err != nil {
		return nil, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	return mgr.List(ctx)
}

// SetPHPExtensionEnabled mengaktifkan atau menonaktifkan satu ekstensi PHP secara atomik dengan auto-rollback.
func (a *App) SetPHPExtensionEnabled(name string, enabled bool) (runtimecontrol.PHPExtensionToggleResult, error) {
	return a.SetPHPExtensionEnabledForVersion("", name, enabled)
}

// SetPHPExtensionEnabledForVersion mengubah ekstensi php.ini untuk versi PHP target dengan verifikasi `php -m` dan auto-rollback.
func (a *App) SetPHPExtensionEnabledForVersion(versionID string, name string, enabled bool) (runtimecontrol.PHPExtensionToggleResult, error) {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if !runtimecontrol.IsSafeExtensionName(trimmed) {
		return runtimecontrol.PHPExtensionToggleResult{}, fmt.Errorf("runtimecontrol: nama ekstensi %q tidak valid", name)
	}

	unlock, ok := a.acquirePHPExtMutationLocks()
	if !ok {
		return runtimecontrol.PHPExtensionToggleResult{}, errors.New("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer unlock()

	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.PHPExtensionToggleResult{}, err
	}

	mgr, targetDir, err := a.phpExtensionManagerForVersion(s, versionID)
	if err != nil {
		return runtimecontrol.PHPExtensionToggleResult{}, err
	}
	if err := ensureTargetPHPIniReady(s, targetDir); err != nil {
		return runtimecontrol.PHPExtensionToggleResult{}, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	return mgr.SetEnabled(ctx, trimmed, enabled)
}

// ResetPHPExtensionsToDefault mengembalikan daftar ekstensi php.ini ke preset standar HavenAMP dengan auto-rollback.
func (a *App) ResetPHPExtensionsToDefault() (runtimecontrol.PHPExtensionsResetResult, error) {
	return a.ResetPHPExtensionsToDefaultForVersion("")
}

// ResetPHPExtensionsToDefaultForVersion mereset ekstensi php.ini untuk versi PHP target ke preset standar dengan auto-rollback.
func (a *App) ResetPHPExtensionsToDefaultForVersion(versionID string) (runtimecontrol.PHPExtensionsResetResult, error) {
	unlock, ok := a.acquirePHPExtMutationLocks()
	if !ok {
		return runtimecontrol.PHPExtensionsResetResult{}, errors.New("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer unlock()

	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.PHPExtensionsResetResult{}, err
	}

	mgr, targetDir, err := a.phpExtensionManagerForVersion(s, versionID)
	if err != nil {
		return runtimecontrol.PHPExtensionsResetResult{}, err
	}
	if err := ensureTargetPHPIniReady(s, targetDir); err != nil {
		return runtimecontrol.PHPExtensionsResetResult{}, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	return mgr.ResetToDefault(ctx)
}

// CopyPHPExtensions menyalin ekstensi aktif dari versi PHP sumber ke versi PHP target secara aditif dan terverifikasi.
func (a *App) CopyPHPExtensions(sourceVersionID, targetVersionID string) (runtimecontrol.PHPExtensionsCopyResult, error) {
	srcID := strings.TrimSpace(sourceVersionID)
	tgtID := strings.TrimSpace(targetVersionID)
	if !isValidPHPVersionSelector(srcID) {
		return runtimecontrol.PHPExtensionsCopyResult{}, fmt.Errorf("runtimecontrol: ID versi PHP sumber %q tidak valid", sourceVersionID)
	}
	if !isValidPHPVersionSelector(tgtID) {
		return runtimecontrol.PHPExtensionsCopyResult{}, fmt.Errorf("runtimecontrol: ID versi PHP target %q tidak valid", targetVersionID)
	}
	if strings.EqualFold(srcID, tgtID) {
		return runtimecontrol.PHPExtensionsCopyResult{}, errors.New("versi PHP sumber dan target tidak boleh sama")
	}

	unlock, ok := a.acquirePHPExtMutationLocks()
	if !ok {
		return runtimecontrol.PHPExtensionsCopyResult{}, errors.New("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer unlock()

	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.PHPExtensionsCopyResult{}, err
	}

	versions, _ := discoverPHPVersionsForSnapshot(s)
	sourceVer, err := runtimecontrol.ResolvePHPVersion(versions, srcID)
	if err != nil {
		return runtimecontrol.PHPExtensionsCopyResult{}, fmt.Errorf("versi PHP sumber tidak valid: %w", err)
	}
	targetVer, err := runtimecontrol.ResolvePHPVersion(versions, tgtID)
	if err != nil {
		return runtimecontrol.PHPExtensionsCopyResult{}, fmt.Errorf("versi PHP target tidak valid: %w", err)
	}
	if strings.EqualFold(sourceVer.ID, targetVer.ID) ||
		strings.EqualFold(filepath.Clean(sourceVer.Dir), filepath.Clean(targetVer.Dir)) ||
		strings.EqualFold(filepath.Clean(sourceVer.IniPath), filepath.Clean(targetVer.IniPath)) {
		return runtimecontrol.PHPExtensionsCopyResult{}, errors.New("versi PHP sumber dan target merujuk ke direktori PHP yang sama")
	}

	if err := ensureTargetPHPIniReady(s, targetVer.Dir); err != nil {
		return runtimecontrol.PHPExtensionsCopyResult{}, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	targetMgr := buildPHPExtensionManager(s, targetVer, a.phpExtRunner)
	res, err := targetMgr.CopyExtensionsFrom(ctx, sourceVer.IniPath)
	if err != nil {
		return runtimecontrol.PHPExtensionsCopyResult{}, err
	}
	res.SourceVersionID = sourceVer.ID
	res.TargetVersionID = targetVer.ID
	return res, nil
}

func (a *App) acquirePHPExtMutationLocks() (func(), bool) {
	if !a.phpExtBusy.CompareAndSwap(false, true) {
		return nil, false
	}
	a.opMu.Lock()
	if !a.phpExtMu.TryLock() {
		a.opMu.Unlock()
		a.phpExtBusy.Store(false)
		return nil, false
	}
	return func() {
		a.phpExtMu.Unlock()
		a.opMu.Unlock()
		a.phpExtBusy.Store(false)
	}, true
}

func isValidPHPVersionSelector(id string) bool {
	if id == "" {
		return false
	}
	if strings.EqualFold(id, runtimecontrol.PHPVersionGlobal) {
		return true
	}
	return runtimecontrol.IsSafePHPVersionID(id)
}

func buildPHPExtensionManager(s appSnapshot, target runtimecontrol.PHPVersionInfo, runner runtimecontrol.CommandRunner) *runtimecontrol.PHPExtensionManager {
	return &runtimecontrol.PHPExtensionManager{
		PHPExePath: target.PHPExePath,
		PHPIniPath: target.IniPath,
		ExtDir:     target.ExtDir,
		Runner:     runner,
		IsPHPRunning: func() bool {
			if s.phpPools != nil {
				return s.phpPools.RunningVersions()[target.ID]
			}
			return s.php != nil && s.php.Status().Running
		},
	}
}

func (a *App) phpExtensionManagerForVersion(s appSnapshot, versionID string) (*runtimecontrol.PHPExtensionManager, string, error) {
	trimmed := strings.TrimSpace(versionID)
	if trimmed == "" && a.phpExtMgrFn != nil {
		return a.phpExtMgrFn(s), "", nil
	}

	versions, _ := discoverPHPVersionsForSnapshot(s)
	if len(versions) > 0 {
		target, err := runtimecontrol.ResolvePHPVersion(versions, trimmed)
		if err != nil {
			return nil, "", err
		}
		return buildPHPExtensionManager(s, target, a.phpExtRunner), target.Dir, nil
	}

	if trimmed != "" && !strings.EqualFold(trimmed, runtimecontrol.PHPVersionGlobal) {
		return nil, "", errors.New("tidak ada runtime PHP yang terdeteksi")
	}

	phpDir := s.paths.PHPCurrentDir()
	if s.php != nil {
		if active := s.php.ActiveDir(); active != "" {
			phpDir = active
		}
	}

	return &runtimecontrol.PHPExtensionManager{
		PHPExePath: filepath.Join(phpDir, "php.exe"),
		PHPIniPath: filepath.Join(phpDir, "php.ini"),
		ExtDir:     filepath.Join(phpDir, "ext"),
		Runner:     a.phpExtRunner,
		IsPHPRunning: func() bool {
			return s.php != nil && s.php.Status().Running
		},
	}, phpDir, nil
}

func ensureTargetPHPIniReady(s appSnapshot, targetDir string) error {
	if strings.TrimSpace(targetDir) == "" {
		if s.php != nil && s.php.IsInstalled() {
			return s.php.InitIfNeeded()
		}
		return nil
	}
	if s.php != nil && s.php.IsInstalled() && strings.EqualFold(filepath.Clean(targetDir), filepath.Clean(s.php.ActiveDir())) {
		return s.php.InitIfNeeded()
	}
	drv := drivers.NewPHPDriver(s.pm, drivers.PHPConfig{
		Paths:      s.paths,
		VersionDir: targetDir,
	})
	if drv.IsInstalled() {
		return drv.InitIfNeeded()
	}
	return nil
}
