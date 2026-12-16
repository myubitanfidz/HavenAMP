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

func setupMultiPHPRuntime(t *testing.T, runtimeRoot string, v82Ini string, v83IniDev string) {
	t.Helper()
	phpBase := filepath.Join(runtimeRoot, "bin", "php")
	for _, spec := range []struct {
		id   string
		dlls []string
	}{
		{id: "php-8.2", dlls: []string{"php_curl.dll", "php_intl.dll", "php_opcache.dll", "php_imagick.dll"}},
		{id: "php-8.3", dlls: []string{"php_curl.dll", "php_intl.dll", "php_opcache.dll"}},
	} {
		dir := filepath.Join(phpBase, spec.id)
		extDir := filepath.Join(dir, "ext")
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", extDir, err)
		}
		for _, bin := range []string{"php.exe", "php-cgi.exe"} {
			if err := os.WriteFile(filepath.Join(dir, bin), []byte("stub"), 0o644); err != nil {
				t.Fatalf("WriteFile(%s): %v", bin, err)
			}
		}
		for _, dll := range spec.dlls {
			if err := os.WriteFile(filepath.Join(extDir, dll), []byte("dll"), 0o644); err != nil {
				t.Fatalf("WriteFile(%s): %v", dll, err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(phpBase, "php-8.2", "php.ini"), []byte(v82Ini), 0o644); err != nil {
		t.Fatalf("WriteFile php-8.2 ini: %v", err)
	}
	if err := os.WriteFile(filepath.Join(phpBase, "php-8.3", "php.ini-development"), []byte(v83IniDev), 0o644); err != nil {
		t.Fatalf("WriteFile php-8.3 ini-dev: %v", err)
	}
}

func TestAppCopyPHPExtensionsValidationConcurrencyAndCopy(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	setupMultiPHPRuntime(
		t,
		runtimeRoot,
		"extension=curl\nextension=intl\nextension=imagick\nzend_extension=opcache\n",
		";extension_dir = \"ext\"\nextension=curl\n;extension=intl\n;extension=opcache\n",
	)
	app.stateMu.Lock()
	app.cfg.ActivePHPVersion = "php-8.2"
	app.stateMu.Unlock()

	for _, tc := range []struct {
		src string
		dst string
	}{
		{"", "php-8.3"},
		{"php-8.2", ""},
		{"../evil", "php-8.3"},
		{"php-8.2", "../evil"},
		{"php-8.2", "php-8.2"},
		{"global", "php-8.2"},
	} {
		if _, err := app.CopyPHPExtensions(tc.src, tc.dst); err == nil {
			t.Fatalf("CopyPHPExtensions(%q, %q) seharusnya ditolak", tc.src, tc.dst)
		}
	}

	app.phpExtRunner = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "[PHP Modules]\ncurl\nintl\n[Zend Modules]\nZend OPcache\n", nil
	}

	// Verify TryLock blocks both CopyPHPExtensions and legacy TogglePHPExtension while phpExtMu is held.
	app.phpExtMu.Lock()
	if _, err := app.CopyPHPExtensions("global", "php-8.3"); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		app.phpExtMu.Unlock()
		t.Fatalf("CopyPHPExtensions serentak seharusnya ditolak TryLock, dapat: %v", err)
	}
	if err := app.TogglePHPExtension("curl", true); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		app.phpExtMu.Unlock()
		t.Fatalf("TogglePHPExtension serentak seharusnya ditolak TryLock, dapat: %v", err)
	}
	app.phpExtMu.Unlock()

	// Copy from global (php-8.2) to php-8.3, initializing php.ini from php.ini-development.
	res, err := app.CopyPHPExtensions("global", "php-8.3")
	if err != nil {
		t.Fatalf("CopyPHPExtensions failed: %v", err)
	}
	if !res.Verified || res.SourceVersionID != "php-8.2" || res.TargetVersionID != "php-8.3" {
		t.Fatalf("unexpected CopyPHPExtensions result: %+v", res)
	}
	if strings.Join(res.CopiedExtensions, ",") != "intl,opcache" {
		t.Fatalf("CopiedExtensions = %v, want [intl opcache]", res.CopiedExtensions)
	}
	if strings.Join(res.SkippedExtensions, ",") != "imagick" {
		t.Fatalf("SkippedExtensions = %v, want [imagick]", res.SkippedExtensions)
	}
	if strings.Join(res.AlreadyEnabled, ",") != "curl" {
		t.Fatalf("AlreadyEnabled = %v, want [curl]", res.AlreadyEnabled)
	}

	targetIni, err := os.ReadFile(filepath.Join(runtimeRoot, "bin", "php", "php-8.3", "php.ini"))
	if err != nil {
		t.Fatalf("ReadFile target php.ini: %v", err)
	}
	for _, want := range []string{"extension=curl", "extension=intl", "zend_extension=opcache"} {
		if !strings.Contains(string(targetIni), want) {
			t.Fatalf("target php.ini missing %q:\n%s", want, string(targetIni))
		}
	}
}
