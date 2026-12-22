//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupAppWithPHPVersions(t *testing.T) (*App, string) {
	t.Helper()
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	php83Dir := filepath.Join(runtimeRoot, "bin", "php", "php-8.3")
	extDir := filepath.Join(php83Dir, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"php.exe", "php-cgi.exe"} {
		if err := os.WriteFile(filepath.Join(php83Dir, bin), []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(extDir, "php_gd.dll"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(php83Dir, "php.ini"), []byte("[PHP]\n;extension=gd\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newAppWithRuntimeRoot(runtimeRoot)
	return app, php83Dir
}

func TestAppPHPExtensionsLifecycleAndGuards(t *testing.T) {
	app, php83Dir := setupAppWithPHPVersions(t)

	// Valid inspection returns non-nil slices and available versions.
	report := app.GetPHPExtensions("php-8.3")
	if report.Error != "" {
		t.Fatalf("GetPHPExtensions failed: %+v", report)
	}
	if report.PHPVersion != "php-8.3" || len(report.AvailableVersions) != 1 || report.AvailableVersions[0] != "php-8.3" {
		t.Fatalf("unexpected report header: %+v", report)
	}
	if len(report.Extensions) < 16 {
		t.Fatalf("expected at least 16 curated extensions, got %d", len(report.Extensions))
	}

	// Traversal and unknown version rejected cleanly.
	for _, bad := range []string{"../php", "php-9.9", `..\evil`} {
		badReport := app.GetPHPExtensions(bad)
		if badReport.Error == "" || badReport.AvailableVersions == nil || badReport.Extensions == nil {
			t.Fatalf("expected error with non-nil slices for %q, got %+v", bad, badReport)
		}
	}

	// Missing DLL rejected without mutating php.ini.
	if res := app.TogglePHPVersionExtension("php-8.3", "soap", true); res.Success {
		t.Fatalf("expected missing DLL rejection, got %+v", res)
	}

	// Toggle with stopped pool (restartFn returns false, nil).
	var restartCalls []string
	app.stateMu.Lock()
	app.restartPHPVersionFn = func(versionID string) (bool, error) {
		restartCalls = append(restartCalls, versionID)
		return false, nil
	}
	app.stateMu.Unlock()

	resStopped := app.TogglePHPVersionExtension("php-8.3", "gd", true)
	if !resStopped.Success || !strings.Contains(resStopped.Message, "dijalankan berikutnya") {
		t.Fatalf("unexpected stopped-pool toggle result: %+v", resStopped)
	}
	if len(restartCalls) != 1 || restartCalls[0] != "php-8.3" {
		t.Fatalf("unexpected restart calls: %v", restartCalls)
	}

	// Verify php.ini updated.
	raw, err := os.ReadFile(filepath.Join(php83Dir, "php.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\nextension=gd\n") {
		t.Fatalf("expected gd enabled in php.ini, got %q", string(raw))
	}

	// Toggle with running pool (restartFn returns true, nil).
	app.stateMu.Lock()
	app.restartPHPVersionFn = func(versionID string) (bool, error) {
		restartCalls = append(restartCalls, versionID)
		return true, nil
	}
	app.stateMu.Unlock()

	resRunning := app.TogglePHPVersionExtension("php-8.3", "gd", false)
	if !resRunning.Success || !strings.Contains(resRunning.Message, "di-restart") {
		t.Fatalf("unexpected running-pool toggle result: %+v", resRunning)
	}

	// Quitting guard blocks mutation.
	app.quitting.Store(true)
	if resQuit := app.TogglePHPVersionExtension("php-8.3", "gd", true); resQuit.Success {
		t.Fatalf("expected quitting guard rejection, got %+v", resQuit)
	}
	if _, err := app.ResetPHPExtensionsToDefaultForVersion("php-8.3"); err == nil {
		t.Fatalf("expected quitting guard rejection for ResetPHPExtensionsToDefaultForVersion")
	}
}

func TestAppResetPHPExtensionsAndTryLock(t *testing.T) {
	app, php83Dir := setupAppWithPHPVersions(t)
	if err := os.WriteFile(filepath.Join(php83Dir, "ext", "php_curl.dll"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(php83Dir, "ext", "php_redis.dll"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(php83Dir, "php.ini"), []byte("[PHP]\nextension=redis\n;extension=gd\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app.phpExtRunner = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "[PHP Modules]\ncurl\ngd\n", nil
	}

	// Verify TryLock blocks both ResetPHPExtensionsToDefaultForVersion and TogglePHPExtension.
	app.phpExtMu.Lock()
	if _, err := app.ResetPHPExtensionsToDefaultForVersion("php-8.3"); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		app.phpExtMu.Unlock()
		t.Fatalf("expected TryLock error on ResetPHPExtensionsToDefaultForVersion, got %v", err)
	}
	if err := app.TogglePHPExtension("gd", true); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		app.phpExtMu.Unlock()
		t.Fatalf("expected TryLock error on TogglePHPExtension, got %v", err)
	}
	app.phpExtMu.Unlock()

	res, err := app.ResetPHPExtensionsToDefaultForVersion("php-8.3")
	if err != nil || !res.Verified {
		t.Fatalf("ResetPHPExtensionsToDefaultForVersion failed: res=%+v err=%v", res, err)
	}
	if strings.Join(res.EnabledExtensions, ",") != "curl,gd" || strings.Join(res.DisabledExtensions, ",") != "redis" {
		t.Fatalf("unexpected reset result: %+v", res)
	}
}
