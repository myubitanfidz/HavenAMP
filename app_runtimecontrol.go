//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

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
	s, err := a.snapshot()
	if err != nil {
		return nil, err
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	return a.phpExtensionManager(s).List(ctx)
}

// SetPHPExtensionEnabled mengaktifkan atau menonaktifkan satu ekstensi PHP secara atomik dengan auto-rollback.
func (a *App) SetPHPExtensionEnabled(name string, enabled bool) (runtimecontrol.PHPExtensionToggleResult, error) {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if !runtimecontrol.IsSafeExtensionName(trimmed) {
		return runtimecontrol.PHPExtensionToggleResult{}, fmt.Errorf("runtimecontrol: nama ekstensi %q tidak valid", name)
	}

	if !a.phpExtMu.TryLock() {
		return runtimecontrol.PHPExtensionToggleResult{}, errors.New("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer a.phpExtMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.PHPExtensionToggleResult{}, err
	}
	if s.php != nil && s.php.IsInstalled() {
		if err := s.php.InitIfNeeded(); err != nil {
			return runtimecontrol.PHPExtensionToggleResult{}, err
		}
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	return a.phpExtensionManager(s).SetEnabled(ctx, trimmed, enabled)
}

// ResetPHPExtensionsToDefault mengembalikan daftar ekstensi php.ini ke preset standar HavenAMP dengan auto-rollback.
func (a *App) ResetPHPExtensionsToDefault() (runtimecontrol.PHPExtensionsResetResult, error) {
	if !a.phpExtMu.TryLock() {
		return runtimecontrol.PHPExtensionsResetResult{}, errors.New("operasi ekstensi PHP sedang berjalan; tunggu hingga selesai")
	}
	defer a.phpExtMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return runtimecontrol.PHPExtensionsResetResult{}, err
	}
	if s.php != nil && s.php.IsInstalled() {
		if err := s.php.InitIfNeeded(); err != nil {
			return runtimecontrol.PHPExtensionsResetResult{}, err
		}
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	return a.phpExtensionManager(s).ResetToDefault(ctx)
}

func (a *App) phpExtensionManager(s appSnapshot) *runtimecontrol.PHPExtensionManager {
	if a.phpExtMgrFn != nil {
		return a.phpExtMgrFn(s)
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
		IsPHPRunning: func() bool {
			return s.php != nil && s.php.Status().Running
		},
	}
}
