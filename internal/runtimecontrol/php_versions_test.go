package runtimecontrol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func createStubPHPDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "ext"), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", dir, err)
	}
	for _, name := range []string{"php.exe", "php-cgi.exe", "php.ini"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("stub"), 0o644); err != nil {
			t.Fatalf("WriteFile %s/%s: %v", dir, name, err)
		}
	}
}

func TestDiscoverPHPVersionsLayoutsAndIsolatedPorts(t *testing.T) {
	tests := []struct {
		name           string
		setupDirs      func(t *testing.T, runtimeRoot string) map[string]string
		opts           func(runtimeRoot string, configured map[string]string) PHPDiscoveryOptions
		wantIDs        []string
		wantPorts      map[string]int
		wantGlobalID   string
		wantLegacyFlag map[string]bool
	}{
		{
			name: "legacy single runtime/php keeps port 9000",
			setupDirs: func(t *testing.T, runtimeRoot string) map[string]string {
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php"))
				return nil
			},
			opts: func(runtimeRoot string, _ map[string]string) PHPDiscoveryOptions {
				return PHPDiscoveryOptions{
					RuntimeRoot: runtimeRoot,
				}
			},
			wantIDs:        []string{"default"},
			wantPorts:      map[string]int{"default": 9000},
			wantGlobalID:   "default",
			wantLegacyFlag: map[string]bool{"default": true},
		},
		{
			name: "single bin/php/php-8.3 backward compatible primary port",
			setupDirs: func(t *testing.T, runtimeRoot string) map[string]string {
				createStubPHPDir(t, filepath.Join(runtimeRoot, "bin", "php", "php-8.3.12"))
				return nil
			},
			opts: func(runtimeRoot string, _ map[string]string) PHPDiscoveryOptions {
				return PHPDiscoveryOptions{
					RuntimeRoot: runtimeRoot,
					PrimaryPort: 9001,
				}
			},
			wantIDs:      []string{"php-8.3.12"},
			wantPorts:    map[string]int{"php-8.3.12": 9001},
			wantGlobalID: "php-8.3.12",
		},
		{
			name: "multi-version php-8.1, php-8.2, php-8.3 get isolated 9081/9082/9083 ports",
			setupDirs: func(t *testing.T, runtimeRoot string) map[string]string {
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php-8.1.29"))
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php-8.2.20"))
				createStubPHPDir(t, filepath.Join(runtimeRoot, "bin", "php", "php-8.3.11"))
				return nil
			},
			opts: func(runtimeRoot string, _ map[string]string) PHPDiscoveryOptions {
				return PHPDiscoveryOptions{
					RuntimeRoot:     runtimeRoot,
					GlobalVersionID: "php-8.2.20",
				}
			},
			wantIDs:      []string{"php-8.3.11", "php-8.2.20", "php-8.1.29"},
			wantPorts:    map[string]int{"php-8.1.29": 9081, "php-8.2.20": 9082, "php-8.3.11": 9083},
			wantGlobalID: "php-8.2.20",
		},
		{
			name: "mixed legacy runtime/php and runtime/php-8.2 plus collision avoidance",
			setupDirs: func(t *testing.T, runtimeRoot string) map[string]string {
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php"))
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php-8.2.10"))
				custom82 := filepath.Join(runtimeRoot, "custom-php82")
				createStubPHPDir(t, custom82)
				return map[string]string{"php-8.2.15": custom82}
			},
			opts: func(runtimeRoot string, configured map[string]string) PHPDiscoveryOptions {
				return PHPDiscoveryOptions{
					RuntimeRoot:    runtimeRoot,
					ConfiguredDirs: configured,
					ReservedPorts:  map[int]bool{80: true, 3306: true},
					Runner: func(_ context.Context, _ string, _ string, _ ...string) (string, error) {
						return "PHP 8.0.30 (cli)", nil
					},
				}
			},
			wantIDs:        []string{"php-8.2.15", "php-8.2.10", "default"},
			wantPorts:      map[string]int{"default": 9000, "php-8.2.10": 9082, "php-8.2.15": 9100},
			wantGlobalID:   "php-8.2.15",
			wantLegacyFlag: map[string]bool{"default": true},
		},
		{
			name: "saved ports remain stable across re-discovery even with reserved port",
			setupDirs: func(t *testing.T, runtimeRoot string) map[string]string {
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php-8.1"))
				createStubPHPDir(t, filepath.Join(runtimeRoot, "php-8.3"))
				return nil
			},
			opts: func(runtimeRoot string, _ map[string]string) PHPDiscoveryOptions {
				return PHPDiscoveryOptions{
					RuntimeRoot: runtimeRoot,
					SavedPorts:  map[string]int{"php-8.1": 9051, "php-8.3": 9053},
				}
			},
			wantIDs:      []string{"php-8.3", "php-8.1"},
			wantPorts:    map[string]int{"php-8.1": 9051, "php-8.3": 9053},
			wantGlobalID: "php-8.3",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runtimeRoot := filepath.Join(t.TempDir(), "runtime")
			configured := tc.setupDirs(t, runtimeRoot)
			versions, portMap := DiscoverPHPVersions(tc.opts(runtimeRoot, configured))

			if len(versions) != len(tc.wantIDs) {
				t.Fatalf("len(versions) = %d, want %d: %+v", len(versions), len(tc.wantIDs), versions)
			}
			for i, wantID := range tc.wantIDs {
				if versions[i].ID != wantID {
					t.Fatalf("versions[%d].ID = %q, want %q", i, versions[i].ID, wantID)
				}
				if wantPort := tc.wantPorts[wantID]; versions[i].Port != wantPort || portMap[wantID] != wantPort {
					t.Fatalf("port[%s] = (%d, map=%d), want %d", wantID, versions[i].Port, portMap[wantID], wantPort)
				}
				if wantLegacy, ok := tc.wantLegacyFlag[wantID]; ok && versions[i].Legacy != wantLegacy {
					t.Fatalf("legacy[%s] = %v, want %v", wantID, versions[i].Legacy, wantLegacy)
				}
				if (versions[i].ID == tc.wantGlobalID) != versions[i].IsGlobal {
					t.Fatalf("IsGlobal[%s] = %v, want %v", wantID, versions[i].IsGlobal, versions[i].ID == tc.wantGlobalID)
				}
			}
		})
	}
}

func TestResolvePHPVersionPathsAndValidation(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	dir81 := filepath.Join(runtimeRoot, "php-8.1.29")
	dir83 := filepath.Join(runtimeRoot, "php-8.3.11")
	createStubPHPDir(t, dir81)
	createStubPHPDir(t, dir83)

	versions, _ := DiscoverPHPVersions(PHPDiscoveryOptions{
		RuntimeRoot:     runtimeRoot,
		GlobalVersionID: "php-8.3.11",
	})

	globalVer, err := ResolvePHPVersion(versions, "global")
	if err != nil || globalVer.ID != "php-8.3.11" {
		t.Fatalf("ResolvePHPVersion(global) = %+v (%v)", globalVer, err)
	}
	if globalVer.IniPath != filepath.Join(dir83, "php.ini") || globalVer.ExtDir != filepath.Join(dir83, "ext") {
		t.Fatalf("paths global tidak sesuai: %+v", globalVer)
	}

	ver81, err := ResolvePHPVersion(versions, "php-8.1.29")
	if err != nil || ver81.ID != "php-8.1.29" {
		t.Fatalf("ResolvePHPVersion(php-8.1.29) = %+v (%v)", ver81, err)
	}
	if ver81.IniPath != filepath.Join(dir81, "php.ini") || ver81.ExtDir != filepath.Join(dir81, "ext") {
		t.Fatalf("paths php-8.1.29 tidak sesuai: %+v", ver81)
	}

	if _, err := ResolvePHPVersion(versions, "../evil"); err == nil {
		t.Fatalf("ResolvePHPVersion seharusnya menolak ID tidak aman")
	}
	if _, err := ResolvePHPVersion(versions, "php-7.4"); err == nil {
		t.Fatalf("ResolvePHPVersion seharusnya menolak versi yang tidak terpasang")
	}
}
