//go:build windows

package drivers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupFakePHPDir(t *testing.T, dlls []string, iniContent string) string {
	t.Helper()
	phpDir := filepath.Join(t.TempDir(), "php-8.3")
	extDir := filepath.Join(phpDir, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dll := range dlls {
		if err := os.WriteFile(filepath.Join(extDir, dll), []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(phpDir, "php.ini"), []byte(iniContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return phpDir
}

func findExtItem(t *testing.T, report PHPExtensionsReport, name string) PHPExtensionItem {
	t.Helper()
	for _, item := range report.Extensions {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("extension %q not found in report: %+v", name, report.Extensions)
	return PHPExtensionItem{}
}

func assertNoTmpFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.Name()), ".tmp") {
			t.Fatalf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestInspectAndTogglePHPExtensionsFormats(t *testing.T) {
	ini := strings.Join([]string{
		"[PHP]",
		"; Enable gd extension",
		"extension=gd",
		`extension="intl"`,
		"extension=php_curl.dll",
		";extension=php_mbstring.dll",
		";zend_extension=opcache",
		"extension=php_custom_mod.dll",
		"",
		"[Date]",
		"date.timezone=UTC",
		"",
	}, "\r\n")

	phpDir := setupFakePHPDir(t, []string{
		"php_gd.dll",
		"php_intl.dll",
		"php_curl.dll",
		"php_mbstring.dll",
		"php_opcache.dll",
		"php_redis.dll",
		"php_custom_mod.dll",
		"custom_mod.dll",
	}, ini)

	report, err := InspectPHPExtensions(phpDir)
	if err != nil {
		t.Fatalf("InspectPHPExtensions failed: %v", err)
	}
	if report.AvailableVersions == nil || report.Extensions == nil {
		t.Fatalf("slices must be non-nil: %+v", report)
	}

	if item := findExtItem(t, report, "gd"); !item.Enabled || !item.DLLFound || !item.Curated {
		t.Fatalf("unexpected gd item: %+v", item)
	}
	if item := findExtItem(t, report, "intl"); !item.Enabled || !item.DLLFound {
		t.Fatalf("unexpected intl item: %+v", item)
	}
	if item := findExtItem(t, report, "curl"); !item.Enabled || !item.DLLFound {
		t.Fatalf("unexpected curl item: %+v", item)
	}
	if item := findExtItem(t, report, "mbstring"); item.Enabled || !item.DLLFound {
		t.Fatalf("unexpected mbstring item: %+v", item)
	}
	if item := findExtItem(t, report, "opcache"); item.Enabled || !item.Zend || !item.DLLFound {
		t.Fatalf("unexpected opcache item: %+v", item)
	}
	if item := findExtItem(t, report, "custom_mod"); !item.Enabled || item.Curated || item.DLLName != "php_custom_mod.dll" {
		t.Fatalf("unexpected custom_mod item (should prefer php_ prefix): %+v", item)
	}
	if item := findExtItem(t, report, "soap"); item.Enabled || item.DLLFound || !item.Curated {
		t.Fatalf("unexpected missing soap item: %+v", item)
	}

	// Disable gd, enable mbstring, enable opcache (zend), enable redis (insert).
	if err := SetPHPExtensionEnabled(phpDir, "gd", false); err != nil {
		t.Fatalf("disable gd: %v", err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "mbstring", true); err != nil {
		t.Fatalf("enable mbstring: %v", err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "opcache", true); err != nil {
		t.Fatalf("enable opcache: %v", err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "redis", true); err != nil {
		t.Fatalf("enable redis: %v", err)
	}

	updatedRaw, err := os.ReadFile(filepath.Join(phpDir, "php.ini"))
	if err != nil {
		t.Fatal(err)
	}
	updated := string(updatedRaw)
	if !strings.Contains(updated, "\r\n") || strings.Contains(strings.ReplaceAll(updated, "\r\n", ""), "\n") {
		t.Fatalf("CRLF line endings were not preserved: %q", updated)
	}
	if !strings.Contains(updated, "; Enable gd extension\r\n") {
		t.Fatalf("prose comment was mutated: %q", updated)
	}
	if !strings.Contains(updated, "\r\n;extension=gd\r\n") {
		t.Fatalf("expected gd commented out: %q", updated)
	}
	if !strings.Contains(updated, "\r\nextension=php_mbstring.dll\r\n") {
		t.Fatalf("expected mbstring uncommented: %q", updated)
	}
	if !strings.Contains(updated, "\r\nzend_extension=opcache\r\n") {
		t.Fatalf("expected opcache enabled as zend_extension: %q", updated)
	}
	if !strings.Contains(updated, "\r\nextension=redis\r\n") {
		t.Fatalf("expected redis inserted: %q", updated)
	}
	if strings.Index(updated, "[PHP]") >= strings.Index(updated, "extension=redis") ||
		strings.Index(updated, "extension=redis") >= strings.Index(updated, "[Date]") {
		t.Fatalf("expected redis inserted before [Date] section: %q", updated)
	}
	assertNoTmpFiles(t, phpDir)
}

func TestSetPHPExtensionPreservesLFAndRejectsMissingDLLAndUnsafeNames(t *testing.T) {
	iniLF := "[PHP]\n;extension=opcache\n; keep comment\n"
	phpDir := setupFakePHPDir(t, []string{"php_opcache.dll"}, iniLF)
	iniPath := filepath.Join(phpDir, "php.ini")

	beforeStat, err := os.Stat(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "soap", true); err == nil {
		t.Fatal("expected missing DLL error for soap")
	}
	afterRaw, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	afterStat, err := os.Stat(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRaw) != iniLF || !afterStat.ModTime().Equal(beforeStat.ModTime()) {
		t.Fatalf("php.ini must stay untouched on missing DLL failure")
	}

	// Unsafe/injection extension names must be rejected.
	badNames := []string{
		"../evil",
		"gd\nauto_prepend_file=x",
		"auto_prepend_file",
		"foo;bar",
		"",
		strings.Repeat("a", 33),
		"gd ",
	}
	for _, bad := range badNames {
		if err := SetPHPExtensionEnabled(phpDir, bad, true); err == nil {
			t.Fatalf("expected unsafe extension name %q to be rejected", bad)
		}
	}

	// Raw .. traversal in phpDir must be rejected.
	if _, err := ValidatePHPDir(phpDir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + filepath.Base(phpDir)); err == nil {
		t.Fatal("expected raw .. traversal in phpDir to be rejected")
	}

	// Enable opcache using extension comment -> fixed to zend_extension, LF preserved.
	if err := os.WriteFile(iniPath, []byte("[PHP]\n;extension=opcache\n; keep comment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "opcache", true); err != nil {
		t.Fatalf("enable opcache failed: %v", err)
	}
	got, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "\r\n") || string(got) != "[PHP]\nzend_extension=opcache\n; keep comment\n" {
		t.Fatalf("unexpected LF output: %q", string(got))
	}
	assertNoTmpFiles(t, phpDir)

	// Mixed CRLF+LF, active wrong-directive extension=opcache upgrade, non-php_ custom DLL, and [PATH=] section boundary.
	customDLL := filepath.Join(phpDir, "ext", "custom.dll")
	if err := os.WriteFile(customDLL, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	mixed := "[PHP]\r\nextension=opcache\nextension=gd\r\n[PATH=C:/site]\r\nextension=intl\r\n"
	if err := os.WriteFile(iniPath, []byte(mixed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "opcache", true); err != nil {
		t.Fatalf("upgrade opcache failed: %v", err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "gd", false); err != nil {
		t.Fatalf("disable gd in mixed EOL failed: %v", err)
	}
	if err := SetPHPExtensionEnabled(phpDir, "custom", true); err != nil {
		t.Fatalf("enable custom.dll failed: %v", err)
	}
	gotMixed, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	wantMixed := "[PHP]\r\nzend_extension=opcache\n;extension=gd\r\nextension=custom.dll\r\n[PATH=C:/site]\r\nextension=intl\r\n"
	if string(gotMixed) != wantMixed {
		t.Fatalf("mixed-EOL mutation mismatch:\ngot:  %q\nwant: %q", string(gotMixed), wantMixed)
	}

	// Trailing slash path must not normalize to "ext".
	if _, ok := parsePHPExtDirectiveLine(`extension="C:\php\ext\"`); ok {
		t.Fatal("trailing slash extension path must be rejected")
	}
}

func TestPHPExtensionsRejectSymlinks(t *testing.T) {
	base := t.TempDir()
	realPHPDir := filepath.Join(base, "real-php")
	realExtDir := filepath.Join(realPHPDir, "ext")
	if err := os.MkdirAll(realExtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realIni := filepath.Join(realPHPDir, "php.ini")
	if err := os.WriteFile(realIni, []byte("[PHP]\nextension=gd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realExtDir, "php_gd.dll"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink phpDir.
	linkDir := filepath.Join(base, "link-php")
	if err := os.Symlink(realPHPDir, linkDir); err != nil {
		t.Skipf("OS denied symlink creation: %v", err)
	}
	if _, err := ValidatePHPDir(linkDir); err == nil {
		t.Fatal("expected symlink phpDir rejected")
	}

	// Symlink php.ini.
	symIniPHP := filepath.Join(base, "sym-ini-php")
	if err := os.MkdirAll(filepath.Join(symIniPHP, "ext"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realIni, filepath.Join(symIniPHP, "php.ini")); err != nil {
		t.Skipf("OS denied file symlink creation: %v", err)
	}
	if _, err := InspectPHPExtensions(symIniPHP); err == nil {
		t.Fatal("expected symlink php.ini rejected")
	}

	// Symlink ext dir.
	symExtPHP := filepath.Join(base, "sym-ext-php")
	if err := os.MkdirAll(symExtPHP, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(symExtPHP, "php.ini"), []byte("[PHP]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realExtDir, filepath.Join(symExtPHP, "ext")); err != nil {
		t.Skipf("OS denied dir symlink creation: %v", err)
	}
	if _, err := InspectPHPExtensions(symExtPHP); err == nil {
		t.Fatal("expected symlink ext dir rejected")
	}
}

func TestEnableAvailablePHPExtensionsIdempotent(t *testing.T) {
	ini := "[PHP]\r\n;extension_dir = \"ext\"\r\n;extension=curl\r\n;extension=mbstring\r\n;extension=imagick\r\n"
	phpDir := setupFakePHPDir(t, []string{"php_curl.dll", "php_mbstring.dll", "php_pdo_mysql.dll"}, ini)
	iniPath := filepath.Join(phpDir, "php.ini")

	enabled, err := EnableAvailablePHPExtensions(phpDir, []string{"curl", "mbstring", "pdo_mysql", "imagick"})
	if err != nil {
		t.Fatalf("EnableAvailablePHPExtensions: %v", err)
	}
	if strings.Join(enabled, ",") != "curl,mbstring,pdo_mysql" {
		t.Fatalf("enabled = %v, want [curl mbstring pdo_mysql]", enabled)
	}
	raw, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`extension_dir = "ext"`, "extension=curl", "extension=mbstring", "extension=pdo_mysql", ";extension=imagick"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %q in %q", want, string(raw))
		}
	}

	before, _ := os.Stat(iniPath)
	time.Sleep(25 * time.Millisecond)
	if _, err := EnableAvailablePHPExtensions(phpDir, []string{"curl", "mbstring", "pdo_mysql", "imagick"}); err != nil {
		t.Fatalf("second EnableAvailablePHPExtensions: %v", err)
	}
	after, _ := os.Stat(iniPath)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("php.ini should not be rewritten when unchanged")
	}
}

func TestResetPHPExtensionsToDefaultAndRollback(t *testing.T) {
	origIni := "[PHP]\n;extension_dir = \"ext\"\nextension=curl\nextension=redis\n;extension=gd\n"
	phpDir := setupFakePHPDir(t, []string{"php_curl.dll", "php_gd.dll", "php_redis.dll"}, origIni)
	iniPath := filepath.Join(phpDir, "php.ini")

	// Rollback when php -m fails to load target extension.
	rbRes, err := ResetPHPExtensionsToDefault(context.Background(), phpDir, func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "PHP Startup: Unable to load dynamic library 'gd'", nil
	})
	if err != nil {
		t.Fatalf("rollback ResetPHPExtensionsToDefault returned unexpected err: %v", err)
	}
	if rbRes.Verified {
		t.Fatalf("expected Verified=false on verification failure, got %+v", rbRes)
	}
	afterRB, _ := os.ReadFile(iniPath)
	if string(afterRB) != origIni {
		t.Fatalf("php.ini not rolled back:\ngot:  %q\nwant: %q", string(afterRB), origIni)
	}
	assertNoTmpFiles(t, phpDir)

	// Success enables available defaults (curl, gd) and disables non-default (redis).
	okRes, err := ResetPHPExtensionsToDefault(context.Background(), phpDir, func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "[PHP Modules]\ncurl\ngd\n[Zend Modules]\n", nil
	})
	if err != nil || !okRes.Verified {
		t.Fatalf("ResetPHPExtensionsToDefault failed: res=%+v err=%v", okRes, err)
	}
	if strings.Join(okRes.EnabledExtensions, ",") != "curl,gd" || strings.Join(okRes.DisabledExtensions, ",") != "redis" {
		t.Fatalf("unexpected reset diff: %+v", okRes)
	}
	afterOK, _ := os.ReadFile(iniPath)
	for _, want := range []string{`extension_dir = "ext"`, "extension=curl", "extension=gd", ";extension=redis"} {
		if !strings.Contains(string(afterOK), want) {
			t.Fatalf("missing %q in %q", want, string(afterOK))
		}
	}
	assertNoTmpFiles(t, phpDir)
}
