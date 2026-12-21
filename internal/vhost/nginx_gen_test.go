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

func TestNginxGeneratorMailpitConditionalHTTPAndHTTPSProxy(t *testing.T) {
	base := t.TempDir()
	sitesDir := filepath.Join(base, "sites-enabled")
	confDir := filepath.Join(base, "nginx", "conf")
	sslDir := filepath.Join(base, "ssl")
	mailpitBin := filepath.Join(base, "bin", "mailpit", "mailpit.exe")
	mailConfPath := filepath.Join(sitesDir, "auto.mail.test.conf")

	// 1. Saat mailpit.exe belum ada di disk, auto.mail.test.conf tidak boleh dibuat.
	genHTTP, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir:   sitesDir,
		NginxConfDir:      confDir,
		SSLDir:            sslDir,
		MailpitBinaryPath: mailpitBin,
		MailpitHTTPPort:   8027,
		HTTPPort:          80,
		HTTPSPort:         443,
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator HTTP: %v", err)
	}
	if _, err := genHTTP.SyncAll(nil); err != nil {
		t.Fatalf("SyncAll tanpa binary Mailpit gagal: %v", err)
	}
	if _, statErr := os.Stat(mailConfPath); !os.IsNotExist(statErr) {
		t.Fatalf("auto.mail.test.conf tidak boleh dibuat saat mailpit.exe belum ada")
	}

	// 2. Setelah mailpit.exe ada, SyncAll merender HTTP proxy + header WebSocket.
	if err := os.MkdirAll(filepath.Dir(mailpitBin), 0o755); err != nil {
		t.Fatalf("mkdir mailpit bin: %v", err)
	}
	if err := os.WriteFile(mailpitBin, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write stub mailpit.exe: %v", err)
	}

	changed, err := genHTTP.SyncAll(nil)
	if err != nil || !changed {
		t.Fatalf("SyncAll dengan binary Mailpit gagal atau tidak menandai changed: changed=%v err=%v", changed, err)
	}
	rawHTTP, err := os.ReadFile(mailConfPath)
	if err != nil {
		t.Fatalf("gagal membaca auto.mail.test.conf: %v", err)
	}
	httpConf := string(rawHTTP)
	for _, want := range []string{
		"listen 127.0.0.1:80;",
		"server_name mail.test;",
		"proxy_pass http://127.0.0.1:8027;",
		"proxy_http_version 1.1;",
		"proxy_set_header Upgrade $http_upgrade;",
		"proxy_set_header Connection $connection_upgrade;",
		"proxy_set_header Host $host;",
		"proxy_set_header X-Real-IP $remote_addr;",
		"proxy_set_header X-Forwarded-Proto $scheme;",
		"proxy_buffering off;",
	} {
		if !strings.Contains(httpConf, want) {
			t.Fatalf("auto.mail.test.conf HTTP kurang %q:\n%s", want, httpConf)
		}
	}
	if strings.Contains(httpConf, "ssl_certificate") {
		t.Fatalf("auto.mail.test.conf HTTP tidak boleh memuat blok SSL saat MailpitSSLEnabled=false")
	}

	// 3. Saat MailpitSSLEnabled=true, blok HTTPS 443 ikut dirender dengan sertifikat mail.test.
	genHTTPS, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir:   sitesDir,
		NginxConfDir:      confDir,
		SSLDir:            sslDir,
		MailpitBinaryPath: mailpitBin,
		MailpitHTTPPort:   8027,
		MailpitSSLEnabled: true,
		HTTPPort:          80,
		HTTPSPort:         443,
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator HTTPS: %v", err)
	}
	if changed, err := genHTTPS.SyncAll(nil); err != nil || !changed {
		t.Fatalf("SyncAll HTTPS Mailpit gagal: changed=%v err=%v", changed, err)
	}
	rawHTTPS, err := os.ReadFile(mailConfPath)
	if err != nil {
		t.Fatalf("gagal membaca auto.mail.test.conf HTTPS: %v", err)
	}
	httpsConf := string(rawHTTPS)
	for _, want := range []string{
		"listen 127.0.0.1:80;",
		"listen 127.0.0.1:443 ssl;",
		"http2 on;",
		`ssl_certificate     "` + filepath.ToSlash(filepath.Join(sslDir, "mail.test.crt")) + `";`,
		`ssl_certificate_key "` + filepath.ToSlash(filepath.Join(sslDir, "mail.test.key")) + `";`,
		"proxy_pass http://127.0.0.1:8027;",
	} {
		if !strings.Contains(httpsConf, want) {
			t.Fatalf("auto.mail.test.conf HTTPS kurang %q:\n%s", want, httpsConf)
		}
	}

	// 4. Ketika mailpit.exe dihapus, SyncAll otomatis menghapus auto.mail.test.conf.
	if err := os.Remove(mailpitBin); err != nil {
		t.Fatalf("remove stub mailpit.exe: %v", err)
	}
	if changed, err := genHTTPS.SyncAll(nil); err != nil || !changed {
		t.Fatalf("SyncAll cleanup setelah hapus mailpit.exe gagal: changed=%v err=%v", changed, err)
	}
	if _, statErr := os.Stat(mailConfPath); !os.IsNotExist(statErr) {
		t.Fatalf("auto.mail.test.conf seharusnya otomatis dihapus saat mailpit.exe tidak ada")
	}
}

func TestNginxGeneratorReverseProxyHTTPHTTPSAndValidation(t *testing.T) {
	base := t.TempDir()
	sitesDir := filepath.Join(base, "sites-enabled")
	confDir := filepath.Join(base, "nginx", "conf")
	sslDir := filepath.Join(base, "ssl")

	gen, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir: sitesDir,
		NginxConfDir:    confDir,
		SSLDir:          sslDir,
		HTTPPort:        8080,
		HTTPSPort:       8443,
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator: %v", err)
	}

	httpProj := Project{
		Name:        "vite-app",
		Domain:      "vite-app.test",
		Type:        ProjectTypeProxy,
		Framework:   FrameworkProxy,
		ProxyPort:   5173,
		AutoManaged: true,
	}
	httpConf, err := gen.RenderProjectConfig(httpProj)
	if err != nil {
		t.Fatalf("RenderProjectConfig(proxy HTTP) failed: %v", err)
	}

	proxyMustHave := []string{
		"proxy_pass http://127.0.0.1:5173;",
		"proxy_http_version 1.1;",
		"proxy_set_header Upgrade $http_upgrade;",
		"proxy_set_header Connection $connection_upgrade;",
		"proxy_set_header Host $host;",
		"proxy_set_header X-Real-IP $remote_addr;",
		"proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;",
		"proxy_set_header X-Forwarded-Proto $scheme;",
		"proxy_read_timeout 86400s;",
		"proxy_buffering off;",
	}
	for _, want := range append([]string{
		"listen 127.0.0.1:8080;",
		"server_name vite-app.test *.vite-app.test;",
	}, proxyMustHave...) {
		if !strings.Contains(httpConf, want) {
			t.Fatalf("proxy HTTP vhost missing %q:\n%s", want, httpConf)
		}
	}
	for _, forbidden := range []string{"fastcgi_pass", `root "`, "ssl_certificate"} {
		if strings.Contains(httpConf, forbidden) {
			t.Fatalf("proxy HTTP vhost must not contain %q:\n%s", forbidden, httpConf)
		}
	}

	httpsProj := httpProj
	httpsProj.SSLEnabled = true
	httpsConf, err := gen.RenderProjectConfig(httpsProj)
	if err != nil {
		t.Fatalf("RenderProjectConfig(proxy HTTPS) failed: %v", err)
	}
	for _, want := range append([]string{
		"listen 127.0.0.1:8080;",
		"return 301 https://$host:8443$request_uri;",
		"listen 127.0.0.1:8443 ssl;",
		"http2 on;",
		`ssl_certificate     "` + filepath.ToSlash(filepath.Join(sslDir, "vite-app.test.crt")) + `";`,
		`ssl_certificate_key "` + filepath.ToSlash(filepath.Join(sslDir, "vite-app.test.key")) + `";`,
		"ssl_protocols       TLSv1.2 TLSv1.3;",
		"ssl_session_cache   shared:SSL:10m;",
		"ssl_session_timeout 10m;",
	}, proxyMustHave...) {
		if !strings.Contains(httpsConf, want) {
			t.Fatalf("proxy HTTPS vhost missing %q:\n%s", want, httpsConf)
		}
	}
	for _, forbidden := range []string{"fastcgi_pass", `root "`} {
		if strings.Contains(httpsConf, forbidden) {
			t.Fatalf("proxy HTTPS vhost must not contain %q:\n%s", forbidden, httpsConf)
		}
	}

	for _, badPort := range []int{0, -5, 65536, 8080, 8443} {
		bad := httpProj
		bad.ProxyPort = badPort
		if _, err := gen.RenderProjectConfig(bad); err == nil {
			t.Fatalf("RenderProjectConfig should reject invalid/loop proxy port %d", badPort)
		}
	}

	noSSLGen, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir: sitesDir,
		NginxConfDir:    confDir,
		HTTPPort:        80,
		HTTPSPort:       443,
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator noSSL: %v", err)
	}
	if _, err := noSSLGen.RenderProjectConfig(httpsProj); err == nil {
		t.Fatalf("RenderProjectConfig(proxy HTTPS) should fail when SSLDir is empty")
	}

	// Default port 443 redirect omits :443, and SyncAll writes mixed PHP + proxy vhosts cleanly.
	defaultGen, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir: sitesDir,
		NginxConfDir:    confDir,
		SSLDir:          sslDir,
		HTTPPort:        80,
		HTTPSPort:       443,
		GlobalFastCGIPort: 9082,
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator default ports: %v", err)
	}
	defaultHTTPS, err := defaultGen.RenderProjectConfig(httpsProj)
	if err != nil {
		t.Fatalf("RenderProjectConfig(proxy HTTPS default 443) failed: %v", err)
	}
	if !strings.Contains(defaultHTTPS, "return 301 https://$host$request_uri;") {
		t.Fatalf("default HTTPS redirect should omit :443:\n%s", defaultHTTPS)
	}
	phpProj := Project{
		Name:         "php-site",
		Domain:       "php-site.test",
		DocumentRoot: filepath.Join(base, "php-site"),
		Framework:    FrameworkPHP,
		AutoManaged:  true,
	}
	if _, err := defaultGen.SyncAll([]Project{phpProj, httpsProj}); err != nil {
		t.Fatalf("SyncAll mixed PHP+proxy failed: %v", err)
	}
	mixedPHP, err := os.ReadFile(filepath.Join(sitesDir, AutoConfigFilename(phpProj.Domain)))
	if err != nil || !strings.Contains(string(mixedPHP), "fastcgi_pass 127.0.0.1:9082;") {
		t.Fatalf("mixed PHP vhost invalid: err=%v content=%s", err, string(mixedPHP))
	}
	mixedProxy, err := os.ReadFile(filepath.Join(sitesDir, AutoConfigFilename(httpsProj.Domain)))
	if err != nil || !strings.Contains(string(mixedProxy), "proxy_pass http://127.0.0.1:5173;") {
		t.Fatalf("mixed proxy vhost invalid: err=%v content=%s", err, string(mixedProxy))
	}
}

func TestNginxGeneratorLANAccessIsolationAndRollback(t *testing.T) {
	base := t.TempDir()
	sitesDir := filepath.Join(base, "sites-enabled")
	confDir := filepath.Join(base, "nginx", "conf")
	sslDir := filepath.Join(base, "ssl")

	gen, err := NewNginxGenerator(NginxGeneratorConfig{
		SitesEnabledDir:   sitesDir,
		NginxConfDir:      confDir,
		SSLDir:            sslDir,
		HTTPPort:          8080,
		HTTPSPort:         8443,
		GlobalFastCGIPort: 9082,
	})
	if err != nil {
		t.Fatalf("NewNginxGenerator: %v", err)
	}

	phpLocal := Project{
		Name:         "local-php",
		Domain:       "local-php.test",
		DocumentRoot: filepath.Join(base, "local-php"),
		Framework:    FrameworkPHP,
		AutoManaged:  true,
	}
	phpLAN := Project{
		Name:         "lan-php",
		Domain:       "lan-php.test",
		DocumentRoot: filepath.Join(base, "lan-php"),
		Framework:    FrameworkPHP,
		LANAccess:    true,
		LANIP:        "192.168.1.42",
		AutoManaged:  true,
	}
	proxyLAN := Project{
		Name:        "lan-proxy",
		Domain:      "lan-proxy.test",
		Type:        ProjectTypeProxy,
		Framework:   FrameworkProxy,
		ProxyPort:   5173,
		LANAccess:   true,
		LANIP:       "192.168.1.42",
		AutoManaged: true,
	}

	// Non-LAN tetap loopback-only.
	localConf, err := gen.RenderProjectConfig(phpLocal)
	if err != nil {
		t.Fatalf("RenderProjectConfig(local): %v", err)
	}
	if strings.Contains(localConf, "listen 8080;") || strings.Contains(localConf, "sslip.io") {
		t.Fatalf("non-LAN vhost must stay loopback-only:\n%s", localConf)
	}

	// PHP HTTP & HTTPS LAN.
	phpLANConf, err := gen.RenderProjectConfig(phpLAN)
	if err != nil {
		t.Fatalf("RenderProjectConfig(phpLAN): %v", err)
	}
	for _, want := range []string{
		"listen 127.0.0.1:8080;",
		"listen 8080;",
		"server_name lan-php.test *.lan-php.test lan-php.192.168.1.42.sslip.io;",
	} {
		if !strings.Contains(phpLANConf, want) {
			t.Fatalf("PHP HTTP LAN missing %q:\n%s", want, phpLANConf)
		}
	}

	phpLANSSL := phpLAN
	phpLANSSL.SSLEnabled = true
	phpLANSSLConf, err := gen.RenderProjectConfig(phpLANSSL)
	if err != nil {
		t.Fatalf("RenderProjectConfig(phpLANSSL): %v", err)
	}
	for _, want := range []string{
		"listen 127.0.0.1:8080;",
		"listen 8080;",
		"listen 127.0.0.1:8443 ssl;",
		"listen 8443 ssl;",
		"server_name lan-php.test *.lan-php.test lan-php.192.168.1.42.sslip.io;",
	} {
		if !strings.Contains(phpLANSSLConf, want) {
			t.Fatalf("PHP HTTPS LAN missing %q:\n%s", want, phpLANSSLConf)
		}
	}
	if strings.Count(phpLANSSLConf, "lan-php.192.168.1.42.sslip.io") != 2 {
		t.Fatalf("expected sslip.io in both redirect and HTTPS blocks:\n%s", phpLANSSLConf)
	}

	// Proxy HTTP & HTTPS LAN.
	proxyLANConf, err := gen.RenderProjectConfig(proxyLAN)
	if err != nil {
		t.Fatalf("RenderProjectConfig(proxyLAN): %v", err)
	}
	for _, want := range []string{
		"listen 127.0.0.1:8080;",
		"listen 8080;",
		"server_name lan-proxy.test *.lan-proxy.test lan-proxy.192.168.1.42.sslip.io;",
	} {
		if !strings.Contains(proxyLANConf, want) {
			t.Fatalf("Proxy HTTP LAN missing %q:\n%s", want, proxyLANConf)
		}
	}

	proxyLANSSL := proxyLAN
	proxyLANSSL.SSLEnabled = true
	proxyLANSSLConf, err := gen.RenderProjectConfig(proxyLANSSL)
	if err != nil {
		t.Fatalf("RenderProjectConfig(proxyLANSSL): %v", err)
	}
	for _, want := range []string{
		"listen 127.0.0.1:8443 ssl;",
		"listen 8443 ssl;",
		"server_name lan-proxy.test *.lan-proxy.test lan-proxy.192.168.1.42.sslip.io;",
	} {
		if !strings.Contains(proxyLANSSLConf, want) {
			t.Fatalf("Proxy HTTPS LAN missing %q:\n%s", want, proxyLANSSLConf)
		}
	}

	// Invalid LAN IP ditolak.
	badLAN := phpLAN
	badLAN.LANIP = "127.0.0.1"
	if _, err := gen.RenderProjectConfig(badLAN); err == nil {
		t.Fatalf("RenderProjectConfig should reject invalid LANIP")
	}

	defaultPath := filepath.Join(sitesDir, AutoLANDefaultConfigFilename)

	// 1. Hanya LAN HTTP -> default reject memuat return 444 tanpa ssl_reject_handshake.
	if _, err := gen.SyncAll([]Project{phpLocal, phpLAN}); err != nil {
		t.Fatalf("SyncAll LAN HTTP: %v", err)
	}
	rawDefaultHTTP, err := os.ReadFile(defaultPath)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", AutoLANDefaultConfigFilename, err)
	}
	if !strings.Contains(string(rawDefaultHTTP), "listen 8080 default_server;") || !strings.Contains(string(rawDefaultHTTP), "return 444;") {
		t.Fatalf("unexpected HTTP default reject config:\n%s", string(rawDefaultHTTP))
	}
	if strings.Contains(string(rawDefaultHTTP), "ssl_reject_handshake on;") {
		t.Fatalf("HTTP-only LAN default reject must not include ssl_reject_handshake:\n%s", string(rawDefaultHTTP))
	}

	snapWithHTTPOnly, err := gen.SnapshotAutoConfigs()
	if err != nil {
		t.Fatalf("SnapshotAutoConfigs: %v", err)
	}
	if _, ok := snapWithHTTPOnly[AutoLANDefaultConfigFilename]; !ok {
		t.Fatalf("SnapshotAutoConfigs should include %s", AutoLANDefaultConfigFilename)
	}

	// 2. LAN HTTPS -> ssl_reject_handshake on; ditambahkan.
	if _, err := gen.SyncAll([]Project{phpLocal, phpLANSSL}); err != nil {
		t.Fatalf("SyncAll LAN HTTPS: %v", err)
	}
	rawDefaultHTTPS, err := os.ReadFile(defaultPath)
	if err != nil {
		t.Fatalf("expected %s for HTTPS: %v", AutoLANDefaultConfigFilename, err)
	}
	for _, want := range []string{"listen 8443 ssl default_server;", "ssl_reject_handshake on;\n    return 444;"} {
		if !strings.Contains(string(rawDefaultHTTPS), want) {
			t.Fatalf("HTTPS default reject missing %q:\n%s", want, string(rawDefaultHTTPS))
		}
	}

	// 3. RestoreAutoConfigs memulihkan versi HTTP-only dari auto._00_lan_default.conf.
	if err := gen.RestoreAutoConfigs(snapWithHTTPOnly); err != nil {
		t.Fatalf("RestoreAutoConfigs: %v", err)
	}
	restoredDefault, err := os.ReadFile(defaultPath)
	if err != nil || strings.Contains(string(restoredDefault), "ssl_reject_handshake on;") {
		t.Fatalf("RestoreAutoConfigs did not revert %s: err=%v content=%s", AutoLANDefaultConfigFilename, err, string(restoredDefault))
	}

	// 4. 0 proyek LAN -> auto._00_lan_default.conf otomatis dihapus.
	if _, err := gen.SyncAll([]Project{phpLocal}); err != nil {
		t.Fatalf("SyncAll no LAN: %v", err)
	}
	if _, err := os.Stat(defaultPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed when no LAN projects remain", AutoLANDefaultConfigFilename)
	}
}

func TestNginxGeneratorRejectsDollarAndBraces(t *testing.T) {
	base := t.TempDir()
	badChars := []string{"$", "{", "}", "\r", "\n", "\x00", `"`, ";"}

	for _, ch := range badChars {
		badPath := filepath.Join(base, "dir"+ch+"x")
		gen, err := NewNginxGenerator(NginxGeneratorConfig{
			SitesEnabledDir: filepath.Join(base, "sites"),
			NginxConfDir:    filepath.Join(base, "conf"),
			SSLDir:          filepath.Join(base, "ssl"),
			AdminerDir:      filepath.Join(base, "adminer"),
			HTTPPort:        8080,
			HTTPSPort:       8443,
		})
		if err != nil {
			t.Fatalf("NewNginxGenerator: %v", err)
		}

		// 1. docRoot
		if _, err := gen.RenderProjectConfig(Project{
			Name:         "bad-doc",
			Domain:       "bad-doc.test",
			DocumentRoot: badPath,
			Framework:    FrameworkPHP,
			AutoManaged:  true,
		}); err == nil {
			t.Fatalf("expected RenderProjectConfig to reject docRoot char %q", ch)
		}

		// 2. NginxConfDir (fastcgi_params)
		badConfGen, _ := NewNginxGenerator(NginxGeneratorConfig{
			SitesEnabledDir: filepath.Join(base, "sites"),
			NginxConfDir:    badPath,
			SSLDir:          filepath.Join(base, "ssl"),
			AdminerDir:      filepath.Join(base, "adminer"),
			HTTPPort:        8080,
			HTTPSPort:       8443,
		})
		if _, err := badConfGen.RenderProjectConfig(Project{
			Name:         "bad-conf",
			Domain:       "bad-conf.test",
			DocumentRoot: filepath.Join(base, "ok"),
			Framework:    FrameworkPHP,
			AutoManaged:  true,
		}); err == nil {
			t.Fatalf("expected RenderProjectConfig to reject fastcgi_params char %q", ch)
		}

		// 3. AdminerDir
		badAdminerGen, _ := NewNginxGenerator(NginxGeneratorConfig{
			SitesEnabledDir: filepath.Join(base, "sites"),
			NginxConfDir:    filepath.Join(base, "conf"),
			SSLDir:          filepath.Join(base, "ssl"),
			AdminerDir:      badPath,
			HTTPPort:        8080,
			HTTPSPort:       8443,
		})
		if _, err := badAdminerGen.RenderAdminerConfig(); err == nil {
			t.Fatalf("expected RenderAdminerConfig to reject AdminerDir char %q", ch)
		}

		// 4. SSLDir (certPath / keyPath)
		badSSLGen, _ := NewNginxGenerator(NginxGeneratorConfig{
			SitesEnabledDir:   filepath.Join(base, "sites"),
			NginxConfDir:      filepath.Join(base, "conf"),
			SSLDir:            badPath,
			AdminerDir:        filepath.Join(base, "adminer"),
			MailpitSSLEnabled: true,
			HTTPPort:          8080,
			HTTPSPort:         8443,
		})
		if _, err := badSSLGen.RenderProjectConfig(Project{
			Name:         "bad-ssl",
			Domain:       "bad-ssl.test",
			DocumentRoot: filepath.Join(base, "ok"),
			Framework:    FrameworkPHP,
			SSLEnabled:   true,
			AutoManaged:  true,
		}); err == nil {
			t.Fatalf("expected RenderProjectConfig(SSL) to reject SSLDir char %q", ch)
		}
		if _, err := badSSLGen.RenderProjectConfig(Project{
			Name:        "bad-proxy-ssl",
			Domain:      "bad-proxy-ssl.test",
			Type:        ProjectTypeProxy,
			Framework:   FrameworkProxy,
			ProxyPort:   5173,
			SSLEnabled:  true,
			AutoManaged: true,
		}); err == nil {
			t.Fatalf("expected renderProxyProjectConfig(SSL) to reject SSLDir char %q", ch)
		}
		if _, err := badSSLGen.RenderMailpitConfig(); err == nil {
			t.Fatalf("expected RenderMailpitConfig(SSL) to reject SSLDir char %q", ch)
		}
	}
}
