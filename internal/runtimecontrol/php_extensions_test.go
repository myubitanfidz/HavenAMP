package runtimecontrol

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"havenamp/internal/sys"
)

func setupTestPHPEnv(t *testing.T, iniContent string, dllFiles []string) (string, string, string) {
	t.Helper()
	phpDir := filepath.Join(t.TempDir(), "php")
	extDir := filepath.Join(phpDir, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("MkdirAll extDir: %v", err)
	}
	for _, dll := range dllFiles {
		if err := os.WriteFile(filepath.Join(extDir, dll), []byte("dll"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", dll, err)
		}
	}
	iniPath := filepath.Join(phpDir, "php.ini")
	if err := os.WriteFile(iniPath, []byte(iniContent), 0o644); err != nil {
		t.Fatalf("WriteFile php.ini: %v", err)
	}
	exePath := filepath.Join(phpDir, "php.exe")
	if err := os.WriteFile(exePath, []byte("exe"), 0o644); err != nil {
		t.Fatalf("WriteFile php.exe: %v", err)
	}
	return exePath, iniPath, extDir
}

func TestPHPExtensionManagerList(t *testing.T) {
	t.Parallel()

	ini := strings.Join([]string{
		"; Komentar pengguna",
		"memory_limit = 256M",
		"extension=curl",
		";extension=intl",
		"zend_extension=opcache",
		"extension=ghost_not_in_ext",
	}, "\r\n")
	dlls := []string{"php_curl.dll", "php_intl.dll", "php_opcache.dll", "php_pdo_mysql.dll", "readme.txt"}
	exePath, iniPath, extDir := setupTestPHPEnv(t, ini, dlls)

	mgr := &PHPExtensionManager{
		PHPExePath: exePath,
		PHPIniPath: iniPath,
		ExtDir:     extDir,
		Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
			return "[PHP Modules]\ncurl\nCore\n\n[Zend Modules]\nZend OPcache\n", nil
		},
	}

	list, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	want := []PHPExtensionInfo{
		{Name: "curl", DLLName: "php_curl.dll", Enabled: true, Loaded: true, Recommended: true},
		{Name: "intl", DLLName: "php_intl.dll", Enabled: false, Loaded: false, Recommended: false},
		{Name: "opcache", DLLName: "php_opcache.dll", Enabled: true, Loaded: true, Recommended: false},
		{Name: "pdo_mysql", DLLName: "php_pdo_mysql.dll", Enabled: false, Loaded: false, Recommended: true},
	}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("List() = %+v, want %+v", list, want)
	}
}

func TestPHPExtensionManagerToggleAndPreserveFormat(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		initialIni     string
		extName        string
		enable         bool
		wantLineEnding string
		wantContains   []string
		wantAbsent     []string
		running        bool
	}{
		{
			name: "enable commented extension preserves CRLF and comments",
			initialIni: strings.Join([]string{
				"; User header comment",
				"memory_limit = 512M",
				";extension=intl ; inline note",
				"extension=curl",
			}, "\r\n"),
			extName:        "intl",
			enable:         true,
			wantLineEnding: "\r\n",
			wantContains: []string{
				"; User header comment",
				"memory_limit = 512M",
				"extension=intl ; inline note",
			},
			wantAbsent: []string{";extension=intl"},
			running:    true,
		},
		{
			name: "disable active extension comments line without deleting",
			initialIni: strings.Join([]string{
				"; Header LF",
				"extension=curl",
				"extension=intl",
			}, "\n"),
			extName:        "intl",
			enable:         false,
			wantLineEnding: "\n",
			wantContains: []string{
				"; Header LF",
				"extension=curl",
				";extension=intl",
			},
			running: false,
		},
		{
			name: "enable missing extension appends after extension block",
			initialIni: strings.Join([]string{
				"extension=curl",
				"",
				"[Session]",
				"session.gc_maxlifetime = 1440",
			}, "\n"),
			extName:        "pdo_mysql",
			enable:         true,
			wantLineEnding: "\n",
			wantContains: []string{
				"extension=curl\nextension=pdo_mysql\n\n[Session]",
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dlls := []string{"php_curl.dll", "php_intl.dll", "php_pdo_mysql.dll"}
			exePath, iniPath, extDir := setupTestPHPEnv(t, tc.initialIni, dlls)

			mgr := &PHPExtensionManager{
				PHPExePath:   exePath,
				PHPIniPath:   iniPath,
				ExtDir:       extDir,
				IsPHPRunning: func() bool { return tc.running },
				Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
					raw, _ := os.ReadFile(iniPath)
					lines, _ := sys.SplitLinesPreserveEnding(string(raw))
					active := sys.ParseActivePHPExtensions(lines)
					var mods []string
					mods = append(mods, "[PHP Modules]")
					for k := range active {
						mods = append(mods, k)
					}
					return strings.Join(mods, "\n"), nil
				},
			}

			res, err := mgr.SetEnabled(context.Background(), tc.extName, tc.enable)
			if err != nil {
				t.Fatalf("SetEnabled failed: %v", err)
			}
			if !res.Verified || res.Enabled != tc.enable || res.RestartRequired != tc.running {
				t.Fatalf("unexpected SetEnabled result: %+v", res)
			}

			rawAfter, err := os.ReadFile(iniPath)
			if err != nil {
				t.Fatalf("ReadFile php.ini: %v", err)
			}
			after := string(rawAfter)
			if tc.wantLineEnding == "\r\n" && !strings.Contains(after, "\r\n") {
				t.Errorf("expected CRLF line endings to be preserved")
			}
			if tc.wantLineEnding == "\n" && strings.Contains(after, "\r\n") {
				t.Errorf("expected LF line endings to be preserved without CRLF")
			}
			for _, token := range tc.wantContains {
				if !strings.Contains(after, token) {
					t.Errorf("php.ini missing %q\nactual:\n%s", token, after)
				}
			}
			for _, token := range tc.wantAbsent {
				if strings.Contains(after, token) {
					t.Errorf("php.ini should not contain %q\nactual:\n%s", token, after)
				}
			}
		})
	}
}

func TestPHPExtensionManagerRejectsInvalidAndMissingDLL(t *testing.T) {
	t.Parallel()

	exePath, iniPath, extDir := setupTestPHPEnv(t, "extension=curl\n", []string{"php_curl.dll"})
	mgr := &PHPExtensionManager{
		PHPExePath: exePath,
		PHPIniPath: iniPath,
		ExtDir:     extDir,
	}

	if _, err := mgr.SetEnabled(context.Background(), "../evil", true); err == nil {
		t.Errorf("expected error for illegal extension name")
	}
	if _, err := mgr.SetEnabled(context.Background(), "curl;evil", true); err == nil {
		t.Errorf("expected error for semicolon in extension name")
	}
	if _, err := mgr.SetEnabled(context.Background(), "xdebug", true); err == nil {
		t.Errorf("expected error for extension missing from ext/")
	}
}

func TestPHPExtensionManagerResetToDefault(t *testing.T) {
	t.Parallel()

	ini := strings.Join([]string{
		"; Komentar penting",
		"memory_limit = 512M",
		"upload_max_filesize = 128M",
		"extension=curl",
		";extension=mbstring",
		"extension=xdebug",
		"zend_extension=opcache",
	}, "\r\n")
	dlls := []string{
		"php_curl.dll",
		"php_fileinfo.dll",
		"php_mbstring.dll",
		"php_pdo_mysql.dll",
		"php_xdebug.dll",
		"php_opcache.dll",
	}
	exePath, iniPath, extDir := setupTestPHPEnv(t, ini, dlls)

	mgr := &PHPExtensionManager{
		PHPExePath:   exePath,
		PHPIniPath:   iniPath,
		ExtDir:       extDir,
		IsPHPRunning: func() bool { return true },
		Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
			raw, _ := os.ReadFile(iniPath)
			lines, _ := sys.SplitLinesPreserveEnding(string(raw))
			active := sys.ParseActivePHPExtensions(lines)
			mods := []string{"[PHP Modules]"}
			for k := range active {
				mods = append(mods, k)
			}
			return strings.Join(mods, "\n"), nil
		},
	}

	res, err := mgr.ResetToDefault(context.Background())
	if err != nil {
		t.Fatalf("ResetToDefault failed: %v", err)
	}
	if !res.Verified || !res.RestartRequired {
		t.Fatalf("unexpected ResetToDefault flags: %+v", res)
	}

	wantEnabled := []string{"curl", "fileinfo", "mbstring", "pdo_mysql"}
	if !reflect.DeepEqual(res.EnabledExtensions, wantEnabled) {
		t.Errorf("EnabledExtensions = %v, want %v", res.EnabledExtensions, wantEnabled)
	}
	wantDisabled := []string{"opcache", "xdebug"}
	if !reflect.DeepEqual(res.DisabledExtensions, wantDisabled) {
		t.Errorf("DisabledExtensions = %v, want %v", res.DisabledExtensions, wantDisabled)
	}

	rawAfter, _ := os.ReadFile(iniPath)
	after := string(rawAfter)
	for _, keep := range []string{
		"; Komentar penting",
		"memory_limit = 512M",
		"upload_max_filesize = 128M",
		";extension=xdebug",
		";zend_extension=opcache",
		"extension=fileinfo",
		"extension=mbstring",
		"extension=pdo_mysql",
	} {
		if !strings.Contains(after, keep) {
			t.Errorf("php.ini missing %q after reset:\n%s", keep, after)
		}
	}
}

func TestPHPExtensionManagerRollbackOnVerifyFailure(t *testing.T) {
	t.Parallel()

	t.Run("rollback SetEnabled on php -m dynamic library error", func(t *testing.T) {
		t.Parallel()
		orig := "; keep me\r\nmemory_limit = 256M\r\n;extension=intl\r\n"
		exePath, iniPath, extDir := setupTestPHPEnv(t, orig, []string{"php_intl.dll"})

		mgr := &PHPExtensionManager{
			PHPExePath:   exePath,
			PHPIniPath:   iniPath,
			ExtDir:       extDir,
			IsPHPRunning: func() bool { return true },
			Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
				return "PHP Warning: PHP Startup: Unable to load dynamic library 'intl'\n[PHP Modules]\nCore", errors.New("exit status 1")
			},
		}

		res, err := mgr.SetEnabled(context.Background(), "intl", true)
		if err != nil {
			t.Fatalf("SetEnabled returned unexpected hard error: %v", err)
		}
		if res.Verified || res.Enabled || res.RestartRequired {
			t.Fatalf("expected Verified=false and rolled-back state, got %+v", res)
		}
		if !strings.Contains(strings.ToLower(res.Message), "dipulihkan") {
			t.Errorf("expected rollback message, got %q", res.Message)
		}

		gotBytes, _ := os.ReadFile(iniPath)
		if !bytes.Equal(gotBytes, []byte(orig)) {
			t.Fatalf("php.ini not restored exactly:\ngot:  %q\nwant: %q", string(gotBytes), orig)
		}
		if _, statErr := os.Stat(iniPath + ".bak"); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("php.ini.bak should be cleaned up after rollback")
		}
	})

	t.Run("rollback ResetToDefault on missing expected module", func(t *testing.T) {
		t.Parallel()
		orig := "memory_limit = 512M\nextension=xdebug\n"
		exePath, iniPath, extDir := setupTestPHPEnv(t, orig, []string{"php_curl.dll", "php_xdebug.dll"})

		mgr := &PHPExtensionManager{
			PHPExePath: exePath,
			PHPIniPath: iniPath,
			ExtDir:     extDir,
			Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
				return "[PHP Modules]\nCore\n", nil // missing curl
			},
		}

		res, err := mgr.ResetToDefault(context.Background())
		if err != nil {
			t.Fatalf("ResetToDefault returned hard error: %v", err)
		}
		if res.Verified || res.RestartRequired {
			t.Fatalf("expected Verified=false, got %+v", res)
		}
		gotBytes, _ := os.ReadFile(iniPath)
		if !bytes.Equal(gotBytes, []byte(orig)) {
			t.Fatalf("php.ini not restored after failed reset:\ngot:  %q\nwant: %q", string(gotBytes), orig)
		}
	})
}

func TestPHPExtensionManagerCopyExtensionsFrom(t *testing.T) {
	t.Parallel()

	t.Run("additive copy with zend_extension skipped missing DLL and idempotent repeat", func(t *testing.T) {
		t.Parallel()
		srcIni := filepath.Join(t.TempDir(), "source-php.ini")
		srcContent := strings.Join([]string{
			"extension=curl",
			"extension=intl",
			"extension=imagick",
			"zend_extension=opcache",
			"zend_extension=xdebug",
			";extension=soap",
		}, "\r\n")
		if err := os.WriteFile(srcIni, []byte(srcContent), 0o644); err != nil {
			t.Fatalf("WriteFile srcIni: %v", err)
		}

		targetIniContent := strings.Join([]string{
			"; Target header",
			";extension_dir = \"ext\"",
			"extension=curl",
			"extension=mbstring",
			";extension=opcache",
			"",
			"[Session]",
			"session.gc_maxlifetime = 1440",
		}, "\r\n")
		exePath, targetIniPath, extDir := setupTestPHPEnv(t, targetIniContent, []string{
			"php_curl.dll",
			"php_intl.dll",
			"php_mbstring.dll",
			"php_opcache.dll",
			"php_xdebug.dll",
		})

		phpMCalls := 0
		mgr := &PHPExtensionManager{
			PHPExePath:   exePath,
			PHPIniPath:   targetIniPath,
			ExtDir:       extDir,
			IsPHPRunning: func() bool { return true },
			Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
				phpMCalls++
				raw, _ := os.ReadFile(targetIniPath)
				lines, _ := sys.SplitLinesPreserveEnding(string(raw))
				active := sys.ParseActivePHPExtensions(lines)
				mods := []string{"[PHP Modules]"}
				for k := range active {
					if k == "opcache" {
						mods = append(mods, "Zend OPcache")
					} else {
						mods = append(mods, k)
					}
				}
				return strings.Join(mods, "\n"), nil
			},
		}

		res, err := mgr.CopyExtensionsFrom(context.Background(), srcIni)
		if err != nil {
			t.Fatalf("CopyExtensionsFrom failed: %v", err)
		}
		if !res.Verified || !res.RestartRequired {
			t.Fatalf("unexpected flags: %+v", res)
		}
		if phpMCalls != 1 {
			t.Fatalf("expected 1 php -m call, got %d", phpMCalls)
		}
		if !reflect.DeepEqual(res.CopiedExtensions, []string{"intl", "opcache", "xdebug"}) {
			t.Fatalf("CopiedExtensions = %v", res.CopiedExtensions)
		}
		if !reflect.DeepEqual(res.SkippedExtensions, []string{"imagick"}) {
			t.Fatalf("SkippedExtensions = %v", res.SkippedExtensions)
		}
		if !reflect.DeepEqual(res.AlreadyEnabled, []string{"curl"}) {
			t.Fatalf("AlreadyEnabled = %v", res.AlreadyEnabled)
		}

		afterBytes, _ := os.ReadFile(targetIniPath)
		after := string(afterBytes)
		if !strings.Contains(after, "\r\n") {
			t.Errorf("expected CRLF preserved")
		}
		for _, want := range []string{
			`extension_dir = "ext"`,
			"extension=mbstring",
			"extension=curl",
			"extension=intl",
			"zend_extension=opcache",
			"zend_extension=xdebug",
		} {
			if !strings.Contains(after, want) {
				t.Errorf("target php.ini missing %q:\n%s", want, after)
			}
		}

		// Idempotent repeat: 0 new extensions copied, no php -m spawned, non-nil empty slice.
		res2, err := mgr.CopyExtensionsFrom(context.Background(), srcIni)
		if err != nil {
			t.Fatalf("second CopyExtensionsFrom failed: %v", err)
		}
		if !res2.Verified || res2.RestartRequired || phpMCalls != 1 {
			t.Fatalf("second CopyExtensionsFrom unexpected: res=%+v calls=%d", res2, phpMCalls)
		}
		if res2.CopiedExtensions == nil || len(res2.CopiedExtensions) != 0 {
			t.Fatalf("expected non-nil empty CopiedExtensions, got %#v", res2.CopiedExtensions)
		}
		if !reflect.DeepEqual(res2.AlreadyEnabled, []string{"curl", "intl", "opcache", "xdebug"}) {
			t.Fatalf("second AlreadyEnabled = %v", res2.AlreadyEnabled)
		}
	})

	t.Run("atomic rollback on php -m failure", func(t *testing.T) {
		t.Parallel()
		srcIni := filepath.Join(t.TempDir(), "src.ini")
		if err := os.WriteFile(srcIni, []byte("extension=intl\n"), 0o644); err != nil {
			t.Fatalf("WriteFile srcIni: %v", err)
		}
		orig := "; keep intact\r\n;extension=intl\r\n"
		exePath, targetIniPath, extDir := setupTestPHPEnv(t, orig, []string{"php_intl.dll"})

		mgr := &PHPExtensionManager{
			PHPExePath:   exePath,
			PHPIniPath:   targetIniPath,
			ExtDir:       extDir,
			IsPHPRunning: func() bool { return true },
			Runner: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
				return "[PHP Modules]\nCore\n", nil
			},
		}

		res, err := mgr.CopyExtensionsFrom(context.Background(), srcIni)
		if err != nil {
			t.Fatalf("CopyExtensionsFrom returned hard error: %v", err)
		}
		if res.Verified || res.RestartRequired || res.CopiedExtensions == nil || len(res.CopiedExtensions) != 0 {
			t.Fatalf("expected rollback result, got %+v", res)
		}
		gotBytes, _ := os.ReadFile(targetIniPath)
		if !bytes.Equal(gotBytes, []byte(orig)) {
			t.Fatalf("target php.ini not rolled back:\ngot:  %q\nwant: %q", string(gotBytes), orig)
		}
		if _, statErr := os.Stat(targetIniPath + ".bak"); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("php.ini.bak should be removed after rollback")
		}
	})
}
