//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/runtimecontrol"
)

func createStubPHPInstall(t *testing.T, dir string, iniContent string, dlls ...string) {
	t.Helper()
	extDir := filepath.Join(dir, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", extDir, err)
	}
	for _, bin := range []string{"php.exe", "php-cgi.exe"} {
		if err := os.WriteFile(filepath.Join(dir, bin), []byte("stub"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", bin, err)
		}
	}
	if iniContent != "" {
		if err := os.WriteFile(filepath.Join(dir, "php.ini"), []byte(iniContent), 0o644); err != nil {
			t.Fatalf("WriteFile php.ini: %v", err)
		}
	}
	for _, dll := range dlls {
		if err := os.WriteFile(filepath.Join(extDir, dll), []byte("dll"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", dll, err)
		}
	}
}

func TestAppGetPHPVersionsSingleLegacyVsMultiVersion(t *testing.T) {
	t.Run("single legacy runtime/php uses port 9000", func(t *testing.T) {
		runtimeRoot := filepath.Join(t.TempDir(), "runtime")
		createStubPHPInstall(t, filepath.Join(runtimeRoot, "php"), "[PHP]\n")

		app := newAppWithRuntimeRoot(runtimeRoot)
		overview, err := app.GetPHPVersions()
		if err != nil {
			t.Fatalf("GetPHPVersions: %v", err)
		}
		if len(overview.Versions) != 1 {
			t.Fatalf("expected 1 version, got %d: %+v", len(overview.Versions), overview.Versions)
		}
		if overview.GlobalPort != 9000 || overview.Versions[0].Port != 9000 || !overview.Versions[0].Legacy {
			t.Fatalf("expected legacy port 9000, got %+v", overview)
		}
	})

	t.Run("multi-version php-8.1, php-8.2, php-8.3 allocate isolated ports", func(t *testing.T) {
		runtimeRoot := filepath.Join(t.TempDir(), "runtime")
		createStubPHPInstall(t, filepath.Join(runtimeRoot, "php-8.1"), "[PHP]\n")
		createStubPHPInstall(t, filepath.Join(runtimeRoot, "php-8.2"), "[PHP]\n")
		createStubPHPInstall(t, filepath.Join(runtimeRoot, "php-8.3"), "[PHP]\n")

		app := newAppWithRuntimeRoot(runtimeRoot)
		overview, err := app.GetPHPVersions()
		if err != nil {
			t.Fatalf("GetPHPVersions: %v", err)
		}
		if len(overview.Versions) != 3 {
			t.Fatalf("expected 3 versions, got %d", len(overview.Versions))
		}
		gotPorts := make(map[string]int, len(overview.Versions))
		for _, v := range overview.Versions {
			gotPorts[v.ID] = v.Port
		}
		if gotPorts["php-8.1"] != 9081 || gotPorts["php-8.2"] != 9082 || gotPorts["php-8.3"] != 9083 {
			t.Fatalf("unexpected multi-PHP ports: %+v", gotPorts)
		}
	})
}

func TestAppGlobalAndDomainPHPVersionSwitchWithRollback(t *testing.T) {
	baseDir := t.TempDir()
	runtimeRoot := filepath.Join(baseDir, "runtime")
	createStubPHPInstall(t, filepath.Join(runtimeRoot, "php-8.1"), "[PHP]\n")
	createStubPHPInstall(t, filepath.Join(runtimeRoot, "php-8.2"), "[PHP]\n")
	createStubPHPInstall(t, filepath.Join(runtimeRoot, "php-8.3"), "[PHP]\n")

	app := newAppWithRuntimeRoot(runtimeRoot)
	app.runHostsHelper = func(context.Context, string, string, []string) error { return nil }

	nginxValid := true
	app.nginxValidateFn = func(_ context.Context, _ appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		if nginxValid {
			return runtimecontrol.NginxValidationResult{Valid: true, Output: "syntax is ok\ntest is successful"}, nil
		}
		return runtimecontrol.NginxValidationResult{
			Valid:        false,
			Output:       "nginx: [emerg] unknown directive in auto.portal.test.conf:12",
			ErrorFile:    "auto.portal.test.conf",
			ErrorLine:    12,
			ErrorMessage: "unknown directive",
		}, nil
	}

	projectDir := filepath.Join(baseDir, "portal")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("MkdirAll project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "index.php"), []byte("<?php echo 'ok';"), 0o644); err != nil {
		t.Fatalf("WriteFile index.php: %v", err)
	}

	addRes, err := app.AddProject(projectDir, "portal.test")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	vhostPath := filepath.Join(runtimeRoot, "etc", "nginx", "sites-enabled", "auto.portal.test.conf")

	// Initially global is highest semver (php-8.3 -> 9083).
	raw, err := os.ReadFile(vhostPath)
	if err != nil {
		t.Fatalf("ReadFile vhost: %v", err)
	}
	if !strings.Contains(string(raw), "fastcgi_pass 127.0.0.1:9083;") {
		t.Fatalf("expected initial global fastcgi_pass 9083, got:\n%s", string(raw))
	}

	// Switch global PHP to php-8.2 -> vhost should route to 9082.
	swRes, err := app.SetGlobalPHPVersion("php-8.2")
	if err != nil || !swRes.NginxValidated || swRes.Overview.GlobalVersionID != "php-8.2" {
		t.Fatalf("SetGlobalPHPVersion(php-8.2) = (%+v, %v)", swRes, err)
	}
	raw, _ = os.ReadFile(vhostPath)
	if !strings.Contains(string(raw), "fastcgi_pass 127.0.0.1:9082;") {
		t.Fatalf("expected global switch fastcgi_pass 9082, got:\n%s", string(raw))
	}

	// Override domain to php-8.1 -> vhost should route to 9081.
	domRes, err := app.SetDomainPHPVersion(addRes.Project.ID, "php-8.1")
	if err != nil || domRes.Project.PHPVersion != "php-8.1" || !domRes.NginxValidated {
		t.Fatalf("SetDomainPHPVersion(php-8.1) = (%+v, %v)", domRes, err)
	}
	raw, _ = os.ReadFile(vhostPath)
	if !strings.Contains(string(raw), "fastcgi_pass 127.0.0.1:9081;") {
		t.Fatalf("expected domain override fastcgi_pass 9081, got:\n%s", string(raw))
	}

	// Inject nginx -t failure on domain switch back to "global": must roll back completely!
	nginxValid = false
	if _, err := app.SetDomainPHPVersion(addRes.Project.ID, "global"); err == nil || !strings.Contains(err.Error(), "nginx -t") {
		t.Fatalf("expected nginx -t failure error, got: %v", err)
	}
	rawAfterDomFail, _ := os.ReadFile(vhostPath)
	if !strings.Contains(string(rawAfterDomFail), "fastcgi_pass 127.0.0.1:9081;") {
		t.Fatalf("vhost should have rolled back to 9081, got:\n%s", string(rawAfterDomFail))
	}
	projects, _ := app.ListProjects()
	if len(projects) != 1 || projects[0].PHPVersion != "php-8.1" {
		t.Fatalf("registry should have rolled back PHPVersion to php-8.1: %+v", projects)
	}

	// Inject nginx -t failure on global switch to php-8.3: must roll back app.json and in-memory state!
	if _, err := app.SetGlobalPHPVersion("php-8.3"); err == nil || !strings.Contains(err.Error(), "nginx -t") {
		t.Fatalf("expected nginx -t failure on SetGlobalPHPVersion, got: %v", err)
	}
	cfgLoaded, err := config.Load(filepath.Join(runtimeRoot, "config", "app.json"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfgLoaded.ActivePHPVersion != "php-8.2" {
		t.Fatalf("app.json should have rolled back ActivePHPVersion to php-8.2, got %q", cfgLoaded.ActivePHPVersion)
	}
	ovAfterFail, _ := app.GetPHPVersions()
	if ovAfterFail.GlobalVersionID != "php-8.2" {
		t.Fatalf("in-memory global version should have rolled back to php-8.2, got %q", ovAfterFail.GlobalVersionID)
	}
}

func TestAppPHPExtensionsTargetsSpecificVersionIniAndExt(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	dir81 := filepath.Join(runtimeRoot, "php-8.1")
	dir83 := filepath.Join(runtimeRoot, "php-8.3")

	createStubPHPInstall(t, dir81, "extension=curl\n;extension=intl\n", "php_curl.dll", "php_intl.dll")
	createStubPHPInstall(t, dir83, ";extension=curl\nextension=mbstring\n", "php_curl.dll", "php_mbstring.dll", "php_zip.dll")

	app := newAppWithRuntimeRoot(runtimeRoot)

	// Default ("") resolves global version (php-8.3).
	repDefault := app.GetPHPExtensions("")
	if repDefault.Error != "" {
		t.Fatalf("GetPHPExtensions(default): %+v", repDefault)
	}
	var foundDefaultDLLs int
	for _, ext := range repDefault.Extensions {
		if ext.DLLFound {
			foundDefaultDLLs++
		}
	}
	if foundDefaultDLLs != 3 {
		t.Fatalf("expected 3 DLLs in php-8.3 ext/, got %d (%+v)", foundDefaultDLLs, repDefault.Extensions)
	}

	// Explicit php-8.1 resolves php-8.1 ext/ and php.ini.
	rep81 := app.GetPHPExtensions("php-8.1")
	if rep81.Error != "" {
		t.Fatalf("GetPHPExtensions(php-8.1): %+v", rep81)
	}
	var found81DLLs int
	var curlEnabled, intlEnabled bool
	for _, ext := range rep81.Extensions {
		if ext.DLLFound {
			found81DLLs++
		}
		if ext.Name == "curl" {
			curlEnabled = ext.Enabled
		}
		if ext.Name == "intl" {
			intlEnabled = ext.Enabled
		}
	}
	if found81DLLs != 2 {
		t.Fatalf("expected 2 DLLs in php-8.1 ext/, got %d (%+v)", found81DLLs, rep81.Extensions)
	}
	if !curlEnabled || intlEnabled {
		t.Fatalf("unexpected php-8.1 php.ini extension states: %+v", rep81.Extensions)
	}
}

func createStubMultiPHPRuntime(tb testing.TB) string {
	tb.Helper()
	runtimeRoot := filepath.Join(tb.TempDir(), "runtime")
	for _, sub := range []string{"php-8.1", "php-8.2", "php-8.3", "php"} {
		dir := filepath.Join(runtimeRoot, sub)
		extDir := filepath.Join(dir, "ext")
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			tb.Fatalf("MkdirAll %s: %v", extDir, err)
		}
		for _, bin := range []string{"php.exe", "php-cgi.exe"} {
			if err := os.WriteFile(filepath.Join(dir, bin), []byte("stub"), 0o644); err != nil {
				tb.Fatalf("WriteFile %s: %v", bin, err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "php.ini"), []byte("[PHP]\n"), 0o644); err != nil {
			tb.Fatalf("WriteFile php.ini: %v", err)
		}
	}
	return runtimeRoot
}

func BenchmarkGetDashboardStateMultiPHP(b *testing.B) {
	runtimeRoot := createStubMultiPHPRuntime(b)
	app := newAppWithRuntimeRoot(runtimeRoot)

	// Warm negative/installed caches so steady-state polling hot-path is measured.
	if _, err := app.GetDashboardState(); err != nil {
		b.Fatalf("warmup GetDashboardState: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := app.GetDashboardState(); err != nil {
			b.Fatalf("GetDashboardState: %v", err)
		}
	}
}

func BenchmarkGetDashboardStateRunningAndJSON(b *testing.B) {
	runtimeRoot := createStubMultiPHPRuntime(b)
	for _, rel := range []string{
		filepath.Join("bin", "nginx", "nginx.exe"),
		filepath.Join("bin", "mysql", "bin", "mysqld.exe"),
	} {
		p := filepath.Join(runtimeRoot, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatalf("MkdirAll %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			b.Fatalf("WriteFile %s: %v", p, err)
		}
	}

	app := newAppWithRuntimeRoot(runtimeRoot)
	pingBin := core.System32Exe("ping.exe")
	logsDir := filepath.Join(runtimeRoot, "logs")
	_ = os.MkdirAll(logsDir, 0o755)
	for _, id := range []string{"nginx", "php-cgi-php-8.3-1", "mysql"} {
		if _, err := app.pm.Start(core.ProcessSpec{
			ID:         id,
			BinaryPath: pingBin,
			Args:       []string{"-n", "60", "127.0.0.1"},
			LogPath:    filepath.Join(logsDir, id+".log"),
		}); err != nil {
			b.Fatalf("start simulated %s: %v", id, err)
		}
	}
	b.Cleanup(func() {
		_ = app.pm.StopAll(3 * time.Second)
	})

	// Warm version & negative caches before measuring steady-state polling + JSON serialization.
	_ = app.versionCache.Resolve(app.paths.NginxBinary(), "-v")
	_ = app.versionCache.Resolve(app.paths.MySQLBinary(), "--version")
	if _, err := app.GetDashboardState(); err != nil {
		b.Fatalf("warmup GetDashboardState: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st, err := app.GetDashboardState()
		if err != nil {
			b.Fatalf("GetDashboardState: %v", err)
		}
		if _, err := json.Marshal(st); err != nil {
			b.Fatalf("json.Marshal(DashboardState): %v", err)
		}
	}
}

func BenchmarkGetPHPVersionsMultiPHP(b *testing.B) {
	runtimeRoot := createStubMultiPHPRuntime(b)
	app := newAppWithRuntimeRoot(runtimeRoot)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := app.GetPHPVersions(); err != nil {
			b.Fatalf("GetPHPVersions: %v", err)
		}
	}
}
