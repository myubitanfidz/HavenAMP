package vhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderProjectConfigLaravelPublicRootAndTryFiles(t *testing.T) {
	base := t.TempDir()
	laravelRoot := filepath.Join(base, "my-laravel")
	publicDir := filepath.Join(laravelRoot, "public")
	if err := os.MkdirAll(publicDir, 0o755); err != nil {
		t.Fatalf("mkdir public: %v", err)
	}
	if err := os.WriteFile(filepath.Join(laravelRoot, "artisan"), []byte("#!/usr/bin/env php\n"), 0o644); err != nil {
		t.Fatalf("write artisan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(publicDir, "index.php"), []byte("<?php echo 'ok';\n"), 0o644); err != nil {
		t.Fatalf("write public/index.php: %v", err)
	}

	docRoot, framework := DetectProjectRoot(laravelRoot)
	if framework != FrameworkLaravel {
		t.Fatalf("DetectProjectRoot framework = %q, want %q", framework, FrameworkLaravel)
	}
	if filepath.Clean(docRoot) != filepath.Clean(publicDir) {
		t.Fatalf("DetectProjectRoot docRoot = %q, want %q", docRoot, publicDir)
	}

	gen, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir: filepath.Join(base, "sites-enabled"),
		NginxConfDir:    filepath.Join(base, "nginx", "conf"),
		HTTPPort:        80,
		UpstreamName:    "havenamp_php_pool",
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator: %v", err)
	}

	conf, err := gen.RenderProjectConfig(Project{
		Name:         "my-laravel",
		Domain:       "my-laravel.test",
		RootPath:     laravelRoot,
		DocumentRoot: docRoot,
		Framework:    framework,
		AutoManaged:  true,
	})
	if err != nil {
		t.Fatalf("RenderProjectConfig(Laravel) failed: %v", err)
	}

	wantRoot := `root "` + filepath.ToSlash(filepath.Clean(publicDir)) + `";`
	for _, want := range []string{
		"listen 127.0.0.1:80;",
		"server_name my-laravel.test *.my-laravel.test;",
		wantRoot,
		"try_files $uri $uri/ /index.php?$query_string;",
		`location ~ \.php$`,
	} {
		if !strings.Contains(conf, want) {
			t.Fatalf("Laravel vhost config missing %q:\n%s", want, conf)
		}
	}

	staticConf, err := gen.RenderProjectConfig(Project{
		Name:         "static-site",
		Domain:       "static-site.test",
		RootPath:     filepath.Join(base, "static-site"),
		DocumentRoot: filepath.Join(base, "static-site"),
		Framework:    FrameworkStatic,
		AutoManaged:  true,
	})
	if err != nil {
		t.Fatalf("RenderProjectConfig(Static) failed: %v", err)
	}
	if !strings.Contains(staticConf, "try_files $uri $uri/ =404;") {
		t.Fatalf("Static vhost config should use =404 fallback:\n%s", staticConf)
	}
}

func TestNginxGeneratorPerDomainFastCGIPortsAndRollbackSnapshot(t *testing.T) {
	base := t.TempDir()
	sitesDir := filepath.Join(base, "sites-enabled")
	confDir := filepath.Join(base, "nginx", "conf")
	sslDir := filepath.Join(base, "ssl")

	gen, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir:   sitesDir,
		NginxConfDir:      confDir,
		SSLDir:            sslDir,
		HTTPPort:          80,
		HTTPSPort:         443,
		GlobalFastCGIPort: 9082,
		VersionFastCGIPorts: map[string]int{
			"php-8.1": 9081,
			"php-8.2": 9082,
			"php-8.3": 9083,
		},
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator: %v", err)
	}

	cases := []struct {
		name        string
		project     Project
		wantPass    string
		wantErr     bool
	}{
		{
			name: "empty phpVersion follows global port",
			project: Project{
				Name:         "site-empty",
				Domain:       "site-empty.test",
				DocumentRoot: filepath.Join(base, "site-empty"),
				Framework:    FrameworkPHP,
				AutoManaged:  true,
			},
			wantPass: "fastcgi_pass 127.0.0.1:9082;",
		},
		{
			name: "explicit global follows global port",
			project: Project{
				Name:         "site-global",
				Domain:       "site-global.test",
				DocumentRoot: filepath.Join(base, "site-global"),
				Framework:    FrameworkLaravel,
				PHPVersion:   PHPVersionGlobal,
				AutoManaged:  true,
			},
			wantPass: "fastcgi_pass 127.0.0.1:9082;",
		},
		{
			name: "specific php-8.1 HTTP override",
			project: Project{
				Name:         "site-81",
				Domain:       "site-81.test",
				DocumentRoot: filepath.Join(base, "site-81"),
				Framework:    FrameworkPHP,
				PHPVersion:   "php-8.1",
				AutoManaged:  true,
			},
			wantPass: "fastcgi_pass 127.0.0.1:9081;",
		},
		{
			name: "specific php-8.3 HTTPS override",
			project: Project{
				Name:         "site-83",
				Domain:       "site-83.test",
				DocumentRoot: filepath.Join(base, "site-83"),
				Framework:    FrameworkPHP,
				PHPVersion:   "php-8.3",
				SSLEnabled:   true,
				AutoManaged:  true,
			},
			wantPass: "fastcgi_pass 127.0.0.1:9083;",
		},
		{
			name: "unknown php version rejected when port map active",
			project: Project{
				Name:         "site-bad",
				Domain:       "site-bad.test",
				DocumentRoot: filepath.Join(base, "site-bad"),
				Framework:    FrameworkPHP,
				PHPVersion:   "php-7.4",
				AutoManaged:  true,
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, renderErr := gen.RenderProjectConfig(tc.project)
			if tc.wantErr {
				if renderErr == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				return
			}
			if renderErr != nil {
				t.Fatalf("RenderProjectConfig(%s): %v", tc.name, renderErr)
			}
			if !strings.Contains(out, tc.wantPass) {
				t.Fatalf("config missing %q:\n%s", tc.wantPass, out)
			}
		})
	}

	// Verify SyncAll + SnapshotAutoConfigs + RestoreAutoConfigs round-trip.
	p1 := cases[1].project
	if _, err := gen.SyncAll([]Project{p1}); err != nil {
		t.Fatalf("SyncAll initial: %v", err)
	}
	snap, err := gen.SnapshotAutoConfigs()
	if err != nil {
		t.Fatalf("SnapshotAutoConfigs: %v", err)
	}

	p1Mutated := p1
	p1Mutated.PHPVersion = "php-8.1"
	p2Added := cases[2].project
	p2Added.Domain = "extra-81.test"
	if _, err := gen.SyncAll([]Project{p1Mutated, p2Added}); err != nil {
		t.Fatalf("SyncAll mutated: %v", err)
	}

	if err := gen.RestoreAutoConfigs(snap); err != nil {
		t.Fatalf("RestoreAutoConfigs: %v", err)
	}

	restoredRaw, err := os.ReadFile(filepath.Join(sitesDir, AutoConfigFilename(p1.Domain)))
	if err != nil {
		t.Fatalf("ReadFile restored vhost: %v", err)
	}
	if !strings.Contains(string(restoredRaw), "fastcgi_pass 127.0.0.1:9082;") {
		t.Fatalf("restored vhost did not revert fastcgi_pass:\n%s", string(restoredRaw))
	}
	if _, err := os.Stat(filepath.Join(sitesDir, AutoConfigFilename(p2Added.Domain))); !os.IsNotExist(err) {
		t.Fatalf("extra vhost created after snapshot should be removed on restore")
	}
}
