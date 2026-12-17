//go:build windows

package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"havenamp/internal/installer"
	"havenamp/internal/setup"
)

const mailpitInstallTimeout = 5 * time.Minute

// GetMailpitReleaseURL mengembalikan tautan halaman rilis resmi Mailpit di GitHub.
func (a *App) GetMailpitReleaseURL() string {
	return installer.MailpitReleasesPageURL
}

// InstallMailpit mengunduh dan memasang rilis terbaru Mailpit secara on-demand ke runtime/bin/mailpit/mailpit.exe.
// Jika Mailpit sedang berjalan, layanan dihentikan sementara agar Windows melepas kunci berkas lalu dinyalakan ulang.
func (a *App) InstallMailpit() (ActionResult, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}

	wasRunning := s.mailpit != nil && s.mailpit.Status().Running
	if wasRunning {
		if err := s.mailpit.Stop(); err != nil {
			return ActionResult{}, fmt.Errorf("gagal menghentikan Mailpit sebelum instalasi: %w", err)
		}
	}

	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, mailpitInstallTimeout)
	defer cancel()

	installFn := s.installMailpitFn
	if installFn == nil {
		installFn = installer.InstallLatestMailpit
	}

	res, installErr := installFn(ctx, s.paths.MailpitBinary(), installer.MailpitInstallOptions{})
	if installErr != nil {
		if wasRunning {
			_ = s.mailpit.Start()
		}
		a.refreshTrayTooltip()
		return ActionResult{}, installErr
	}

	setup.InvalidateRuntimeSizeCache()
	if s.versionCache != nil {
		s.versionCache.Invalidate(s.paths.MailpitBinary())
	}

	if wasRunning {
		if startErr := s.mailpit.Start(); startErr != nil {
			a.emitPortConflictIfAny(startErr)
			a.refreshTrayTooltip()
			warn := fmt.Sprintf("Mailpit terpasang, tetapi gagal menyalakan kembali: %v", startErr)
			return ActionResult{
				Success:  false,
				Message:  warn,
				Warnings: []string{warn},
			}, fmt.Errorf("Mailpit terpasang, tetapi gagal menyalakan kembali: %w", startErr)
		}
	}

	a.refreshTrayTooltip()

	ver := strings.TrimSpace(res.Version)
	msg := "Mailpit berhasil dipasang"
	if ver != "" {
		msg = fmt.Sprintf("Mailpit %s berhasil dipasang", ver)
	}
	if wasRunning {
		msg += " dan dinyalakan kembali"
	}

	return ActionResult{
		Success: true,
		Message: msg,
	}, nil
}
