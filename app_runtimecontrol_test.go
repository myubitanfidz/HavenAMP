//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"havenamp/internal/runtimecontrol"
)

func setupAppPHPEnv(t *testing.T, app *App) (string, string, string) {
	t.Helper()
	phpDir := filepath.Join(t.TempDir(), "php")
	extDir := filepath.Join(phpDir, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("MkdirAll extDir: %v", err)
	}
	for _, dll := range []string{"php_curl.dll", "php_intl.dll", "php_mbstring.dll"} {
		if err := os.WriteFile(filepath.Join(extDir, dll), []byte("dll"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", dll, err)
		}
	}
	iniPath := filepath.Join(phpDir, "php.ini")
	if err := os.WriteFile(iniPath, []byte("extension=curl\n;extension=intl\n"), 0o644); err != nil {
		t.Fatalf("WriteFile php.ini: %v", err)
	}
	exePath := filepath.Join(phpDir, "php.exe")
	if err := os.WriteFile(exePath, []byte("exe"), 0o644); err != nil {
		t.Fatalf("WriteFile php.exe: %v", err)
	}
	_ = app
	return exePath, iniPath, extDir
}

func TestAppValidateNginxConfigNonBlocking(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{
			Valid:  true,
			Output: "nginx: configuration file ok",
		}, nil
	}

	app.opMu.Lock()
	released := make(chan struct{})
	go func() {
		time.Sleep(120 * time.Millisecond)
		app.opMu.Unlock()
		close(released)
	}()

	start := time.Now()
	res, err := app.ValidateNginxConfig()
	elapsed := time.Since(start)
	<-released

	if err != nil {
		t.Fatalf("ValidateNginxConfig gagal: %v", err)
	}
	if !res.Valid || elapsed >= 50*time.Millisecond {
		t.Fatalf("ValidateNginxConfig tidak sesuai atau terblokir opMu: res=%+v elapsed=%v", res, elapsed)
	}
}

func TestAppPHPExtensionsTryLockAndBoundaryValidation(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))

	if _, err := app.SetPHPExtensionEnabled("../evil", true); err == nil {
		t.Fatalf("SetPHPExtensionEnabled seharusnya menolak nama ilegal")
	}

	exePath, iniPath, extDir := setupAppPHPEnv(t, app)
	started := make(chan struct{})
	release := make(chan struct{})

	app.phpExtMgrFn = func(s appSnapshot) *runtimecontrol.PHPExtensionManager {
		return &runtimecontrol.PHPExtensionManager{
			PHPExePath: exePath,
			PHPIniPath: iniPath,
			ExtDir:     extDir,
			Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
				select {
				case <-started:
				default:
					close(started)
				}
				<-release
				return "[PHP Modules]\ncurl\nintl\nmbstring\n", nil
			},
		}
	}

	firstDone := make(chan struct {
		res runtimecontrol.PHPExtensionToggleResult
		err error
	}, 1)
	go func() {
		res, err := app.SetPHPExtensionEnabled("intl", true)
		firstDone <- struct {
			res runtimecontrol.PHPExtensionToggleResult
			err error
		}{res: res, err: err}
	}()

	<-started

	if _, err := app.SetPHPExtensionEnabled("curl", false); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		close(release)
		t.Fatalf("panggilan SetPHPExtensionEnabled serentak seharusnya ditolak TryLock, dapat: %v", err)
	}
	if _, err := app.ResetPHPExtensionsToDefault(); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		close(release)
		t.Fatalf("panggilan ResetPHPExtensionsToDefault serentak seharusnya ditolak TryLock, dapat: %v", err)
	}

	close(release)
	first := <-firstDone
	if first.err != nil || !first.res.Verified || !first.res.Enabled {
		t.Fatalf("SetPHPExtensionEnabled pertama gagal: %+v (%v)", first.res, first.err)
	}
}
