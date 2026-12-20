//go:build windows

package main

import (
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

	if !a.phpExtMu.TryLock() {
		return ActionResult{Success: false, Message: "Operasi ekstensi PHP sedang berjalan; tunggu hingga selesai"}
	}
	defer a.phpExtMu.Unlock()

	a.opMu.Lock()
	defer a.opMu.Unlock()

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

	a.stateMu.RLock()
	restartFn := a.restartPHPVersionFn
	a.stateMu.RUnlock()

	var restarted bool
	var restartErr error
	switch {
	case restartFn != nil:
		restarted, restartErr = restartFn(resolvedID)
	case s.phpPools != nil && s.phpPools.RunningVersions()[resolvedID]:
		if err := s.phpPools.StopVersion(resolvedID); err != nil {
			restartErr = fmt.Errorf("hentikan pool PHP %s: %w", resolvedID, err)
		} else if _, err := s.phpPools.EnsureVersionRunning(resolvedID); err != nil {
			restartErr = fmt.Errorf("nyalakan ulang pool PHP %s: %w", resolvedID, err)
		} else {
			restarted = true
		}
	case s.php != nil && s.php.Status().Running && strings.EqualFold(filepath.Clean(s.php.ActiveDir()), filepath.Clean(phpDir)):
		if err := s.php.Reload(); err != nil {
			restartErr = fmt.Errorf("reload PHP %s: %w", resolvedID, err)
		} else {
			restarted = true
		}
	}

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
