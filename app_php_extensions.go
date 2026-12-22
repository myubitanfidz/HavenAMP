//go:build windows

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"havenamp/internal/drivers"
	"havenamp/internal/runtimecontrol"
)

func resolveInstalledPHPVersion(s appSnapshot, phpVersion string) (versionID string, phpDir string, available []string, err error) {
	versions, _ := discoverPHPVersionsForSnapshot(s)
	available = make([]string, 0, len(versions))
	for _, v := range versions {
		available = append(available, v.ID)
	}

	trimmed := strings.TrimSpace(phpVersion)
	isGlobalSelector := trimmed == "" || strings.EqualFold(trimmed, runtimecontrol.PHPVersionGlobal)
	if !isGlobalSelector {
		if strings.ContainsAny(trimmed, "/\\\x00") || strings.Contains(trimmed, "..") || !runtimecontrol.IsSafePHPVersionID(trimmed) {
			return "", "", available, fmt.Errorf("versi PHP %q tidak valid", phpVersion)
		}
		matched := false
		for _, v := range versions {
			if strings.EqualFold(v.ID, trimmed) {
				matched = true
				break
			}
		}
		if !matched {
			return "", "", available, fmt.Errorf("versi PHP %q tidak ditemukan di runtime terpasang", phpVersion)
		}
	}

	if len(versions) == 0 {
		if !isGlobalSelector {
			return "", "", available, fmt.Errorf("tidak ada runtime PHP yang terdeteksi")
		}
		cleanDir, valErr := drivers.ValidatePHPDir(s.paths.PHPCurrentDir())
		if valErr != nil {
			return "", "", available, fmt.Errorf("direktori PHP default tidak valid: %w", valErr)
		}
		return runtimecontrol.PHPVersionGlobal, cleanDir, available, nil
	}

	target, err := runtimecontrol.ResolvePHPVersion(versions, trimmed)
	if err != nil {
		return "", "", available, fmt.Errorf("gagal menentukan versi PHP %q: %w", phpVersion, err)
	}
	cleanDir, err := drivers.ValidatePHPDir(target.Dir)
	if err != nil {
		return "", "", available, fmt.Errorf("direktori PHP %s tidak valid: %w", target.ID, err)
	}
	return target.ID, cleanDir, available, nil
}

// GetPHPExtensions returns curated and ext/-detected extensions for the requested PHP version on demand.
func (a *App) GetPHPExtensions(phpVersion string) drivers.PHPExtensionsReport {
	report := drivers.PHPExtensionsReport{
		PHPVersion:        strings.TrimSpace(phpVersion),
		AvailableVersions: []string{},
		Extensions:        []drivers.PHPExtensionItem{},
	}

	s, err := a.snapshot()
	if err != nil {
		report.Error = err.Error()
		return report
	}

	resolvedID, phpDir, available, err := resolveInstalledPHPVersion(s, phpVersion)
	report.AvailableVersions = available
	if err != nil {
		report.Error = err.Error()
		return report
	}

	inspected, err := drivers.InspectPHPExtensions(phpDir)
	inspected.PHPVersion = resolvedID
	inspected.PHPDir = phpDir
	inspected.AvailableVersions = available
	if inspected.Extensions == nil {
		inspected.Extensions = []drivers.PHPExtensionItem{}
	}
	if err != nil {
		inspected.Error = err.Error()
	}
	return inspected
}

// TogglePHPVersionExtension atomically updates one PHP extension in the target version's php.ini
// and restarts only that version's PHP worker pool when it is currently running.
func (a *App) TogglePHPVersionExtension(phpVersion string, name string, enabled bool) ActionResult {
	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	unlock, ok := a.acquirePHPExtMutationLocks()
	if !ok {
		return ActionResult{Success: false, Message: "Operasi ekstensi PHP sedang berjalan; tunggu hingga selesai"}
	}
	defer unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	resolvedID, phpDir, _, err := resolveInstalledPHPVersion(s, phpVersion)
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	if err := drivers.ValidatePHPIniChildren(phpDir); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	if err := ensureTargetPHPIniReady(s, phpDir); err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal menyiapkan php.ini untuk %s: %v", resolvedID, err),
		}
	}

	if err := drivers.SetPHPExtensionEnabled(phpDir, name, enabled); err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal memperbarui ekstensi PHP %s (%s): %v", name, resolvedID, err),
		}
	}

	extLabel := strings.ToLower(strings.TrimSpace(name))
	stateWord := "dinonaktifkan"
	if enabled {
		stateWord = "diaktifkan"
	}

	restarted, restartErr := a.restartPHPVersionIfRunning(s, resolvedID, phpDir)
	if restartErr != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Ekstensi %s %s di php.ini (%s), tetapi gagal me-restart PHP-CGI/FPM: %v", extLabel, stateWord, resolvedID, restartErr),
		}
	}

	if restarted {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Ekstensi %s %s dan PHP-CGI/FPM versi %s telah di-restart.", extLabel, stateWord, resolvedID),
		}
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Ekstensi %s %s untuk PHP %s. Perubahan akan berlaku saat layanan PHP dijalankan berikutnya.", extLabel, stateWord, resolvedID),
	}
}

// ResetPHPExtensionsToDefaultForVersion resets php.ini extensions for the target PHP version
// to HavenAMP's canonical preset using backup/verification rollback and reports restart status.
func (a *App) ResetPHPExtensionsToDefaultForVersion(versionID string) (drivers.PHPExtensionsResetResult, error) {
	if a.quitting.Load() {
		return drivers.PHPExtensionsResetResult{}, fmt.Errorf("aplikasi sedang ditutup")
	}

	unlock, ok := a.acquirePHPExtMutationLocks()
	if !ok {
		return drivers.PHPExtensionsResetResult{}, fmt.Errorf("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer unlock()

	if a.quitting.Load() {
		return drivers.PHPExtensionsResetResult{}, fmt.Errorf("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return drivers.PHPExtensionsResetResult{}, err
	}

	resolvedID, phpDir, _, err := resolveInstalledPHPVersion(s, versionID)
	if err != nil {
		return drivers.PHPExtensionsResetResult{}, err
	}
	if err := drivers.ValidatePHPIniChildren(phpDir); err != nil {
		return drivers.PHPExtensionsResetResult{}, err
	}
	if err := ensureTargetPHPIniReady(s, phpDir); err != nil {
		return drivers.PHPExtensionsResetResult{}, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	res, err := drivers.ResetPHPExtensionsToDefault(ctx, phpDir, a.phpExtRunner)
	if err != nil {
		return drivers.PHPExtensionsResetResult{}, err
	}
	if res.Verified {
		res.RestartRequired = isPHPVersionRunning(s, resolvedID, phpDir)
	}
	return res, nil
}

func isPHPVersionRunning(s appSnapshot, resolvedID, phpDir string) bool {
	if s.phpPools != nil && s.phpPools.RunningVersions()[resolvedID] {
		return true
	}
	return s.php != nil && s.php.Status().Running && strings.EqualFold(filepath.Clean(s.php.ActiveDir()), filepath.Clean(phpDir))
}

func (a *App) restartPHPVersionIfRunning(s appSnapshot, resolvedID, phpDir string) (bool, error) {
	a.stateMu.RLock()
	restartFn := a.restartPHPVersionFn
	a.stateMu.RUnlock()

	switch {
	case restartFn != nil:
		return restartFn(resolvedID)
	case s.phpPools != nil && s.phpPools.RunningVersions()[resolvedID]:
		if err := s.phpPools.StopVersion(resolvedID); err != nil {
			return false, fmt.Errorf("hentikan pool PHP %s: %w", resolvedID, err)
		}
		if _, err := s.phpPools.EnsureVersionRunning(resolvedID); err != nil {
			return false, fmt.Errorf("nyalakan ulang pool PHP %s: %w", resolvedID, err)
		}
		return true, nil
	case s.php != nil && s.php.Status().Running && strings.EqualFold(filepath.Clean(s.php.ActiveDir()), filepath.Clean(phpDir)):
		if err := s.php.Reload(); err != nil {
			return false, fmt.Errorf("reload PHP %s: %w", resolvedID, err)
		}
		return true, nil
	default:
		return false, nil
	}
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
