package vhost

import (
    "bytes"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
)

const (
    autoConfigPrefix    = "auto."
    autoConfigSuffix    = ".conf"
    defaultHTTPVHost    = 80
    defaultHTTPSVHost   = 443
    defaultPHPPoolAlias = "havenamp_php_pool"
)

// NginxGeneratorConfig menentukan lokasi direktori sites-enabled, SSL, Adminer, dan port aktif.
type NginxGeneratorConfig struct {
    SitesEnabledDir string
    NginxConfDir    string
    SSLDir          string
    AdminerDir      string
    AdminerDomain   string
    HTTPPort        int
    HTTPSPort       int
    UpstreamName    string
}

// NginxGenerator menghasilkan file konfigurasi virtual host berawalan auto.
// tanpa menimpa konfigurasi manual pengguna yang tidak memiliki awalan auto.
type NginxGenerator struct {
    cfg NginxGeneratorConfig
}

// NewNginxGenerator membuat generator konfigurasi vhost Nginx dengan nilai bawaan aman.
func NewNginxGenerator(cfg NginxGeneratorConfig) (*NginxGenerator, error) {
    if strings.TrimSpace(cfg.SitesEnabledDir) == "" {
        return nil, errors.New("SitesEnabledDir tidak boleh kosong")
    }
    if strings.TrimSpace(cfg.NginxConfDir) == "" {
        return nil, errors.New("NginxConfDir tidak boleh kosong")
    }
    if cfg.HTTPPort <= 0 {
        cfg.HTTPPort = defaultHTTPVHost
    }
    if cfg.HTTPSPort <= 0 {
        cfg.HTTPSPort = defaultHTTPSVHost
    }
    if strings.TrimSpace(cfg.UpstreamName) == "" {
        cfg.UpstreamName = defaultPHPPoolAlias
    }
    if strings.TrimSpace(cfg.AdminerDomain) == "" {
        cfg.AdminerDomain = DefaultAdminerDomain
    }

    return &NginxGenerator{cfg: cfg}, nil
}

// AutoConfigFilename mengembalikan nama file vhost yang dikelola otomatis untuk domain tertentu.
func AutoConfigFilename(domain string) string {
    return autoConfigPrefix + domain + autoConfigSuffix
}

// SyncAll menyinkronkan seluruh proyek aktif serta vhost Adminer (db.test) bila tersedia,
// melewati penulisan file yang isinya identik, menghapus auto.*.conf usang, dan mengembalikan
// apakah ada file konfigurasi vhost yang benar-benar berubah.
func (g *NginxGenerator) SyncAll(projects []Project) (bool, error) {
    if err := os.MkdirAll(g.cfg.SitesEnabledDir, 0o755); err != nil {
        return false, fmt.Errorf("gagal membuat direktori sites-enabled %s: %w", g.cfg.SitesEnabledDir, err)
    }

    changed := false
    expectedFiles := make(map[string]struct{}, len(projects)+1)
    for _, project := range projects {
        if !project.AutoManaged {
            continue
        }

        content, err := g.RenderProjectConfig(project)
        if err != nil {
            return changed, err
        }

        filename := AutoConfigFilename(project.Domain)
        expectedFiles[strings.ToLower(filename)] = struct{}{}

        targetPath := filepath.Join(g.cfg.SitesEnabledDir, filename)
        desired := []byte(content)
        if existing, readErr := os.ReadFile(targetPath); readErr == nil && bytes.Equal(existing, desired) {
            continue
        }
        if err := writeFileAtomic(targetPath, desired); err != nil {
            return changed, fmt.Errorf("gagal menulis vhost %s: %w", filename, err)
        }
        changed = true
    }

    // Sertakan vhost Adminer otomatis (db.test) jika adminer.php tersedia.
    if HasAdminerBinary(g.cfg.AdminerDir) {
        if _, err := EnsureAdminerLauncher(g.cfg.AdminerDir); err != nil {
            return changed, err
        }
        adminerConf, err := g.RenderAdminerConfig()
        if err != nil {
            return changed, err
        }

        adminerFilename := AutoConfigFilename(g.cfg.AdminerDomain)
        expectedFiles[strings.ToLower(adminerFilename)] = struct{}{}

        targetPath := filepath.Join(g.cfg.SitesEnabledDir, adminerFilename)
        desired := []byte(adminerConf)
        if existing, readErr := os.ReadFile(targetPath); readErr != nil || !bytes.Equal(existing, desired) {
            if err := writeFileAtomic(targetPath, desired); err != nil {
                return changed, fmt.Errorf("gagal menulis vhost Adminer %s: %w", adminerFilename, err)
            }
            changed = true
        }
    }

    removed, err := g.removeStaleAutoConfigs(expectedFiles)
    if err != nil {
        return changed, err
    }
    if removed {
        changed = true
    }
    return changed, nil
}

// RenderAdminerConfig menyusun blok server Nginx khusus Adminer lokal (db.test).
func (g *NginxGenerator) RenderAdminerConfig() (string, error) {
    if err := ValidateDomain(g.cfg.AdminerDomain); err != nil {
        return "", fmt.Errorf("domain Adminer %q tidak valid: %w", g.cfg.AdminerDomain, err)
    }

    adminerRoot := filepath.ToSlash(filepath.Clean(g.cfg.AdminerDir))
    fastCGIParams := filepath.ToSlash(filepath.Join(g.cfg.NginxConfDir, "fastcgi_params"))

    return fmt.Sprintf(`# Dihasilkan otomatis oleh HavenAMP untuk klien database lokal Adminer.
server {
    listen 127.0.0.1:%d;
    server_name %s;
    root "%s";
    index index.php adminer.php;
    charset utf-8;
    client_max_body_size 512M;

    # adminer.php hanya boleh dimuat lewat peluncur index.php (cek loopback + header proxy).
    location = /adminer.php {
        deny all;
    }

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }

    location ~ \.php$ {
        try_files $uri =404;
        fastcgi_pass %s;
        fastcgi_index index.php;
        include "%s";
        fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
    }
}
`,
        g.cfg.HTTPPort,
        g.cfg.AdminerDomain,
        adminerRoot,
        g.cfg.UpstreamName,
        fastCGIParams,
    ), nil
}

// RenderProjectConfig menyusun isi file virtual host Nginx (HTTP atau HTTPS) untuk satu proyek.
func (g *NginxGenerator) RenderProjectConfig(project Project) (string, error) {
    if err := ValidateDomain(project.Domain); err != nil {
        return "", fmt.Errorf("domain proyek %q tidak valid: %w", project.Name, err)
    }

    docRoot := filepath.ToSlash(filepath.Clean(project.DocumentRoot))
    if strings.TrimSpace(docRoot) == "" || strings.ContainsAny(docRoot, "\r\n\";") {
        return "", fmt.Errorf("documentRoot %q mengandung karakter tidak aman untuk Nginx", project.DocumentRoot)
    }

    fastCGIParams := filepath.ToSlash(filepath.Join(g.cfg.NginxConfDir, "fastcgi_params"))

    tryFilesRule := "try_files $uri $uri/ /index.php?$query_string;"
    if strings.EqualFold(project.Framework, FrameworkStatic) {
        tryFilesRule = "try_files $uri $uri/ =404;"
    }

    if project.SSLEnabled {
        return g.renderHTTPSConfig(project, docRoot, tryFilesRule, fastCGIParams)
    }

    return fmt.Sprintf(`# Dihasilkan otomatis oleh HavenAMP. Hapus awalan "auto." pada nama file ini jika ingin mengedit manual.
server {
    listen 127.0.0.1:%d;
    server_name %s *.%s;
    root "%s";
    index index.php index.html index.htm;
    charset utf-8;

    location / {
        %s
    }

    location ~ \.php$ {
        try_files $uri =404;
        fastcgi_pass %s;
        fastcgi_index index.php;
        include "%s";
        fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
    }

    location ~ /\.(?!well-known).* {
        deny all;
    }
}
`,
        g.cfg.HTTPPort,
        project.Domain,
        project.Domain,
        docRoot,
        tryFilesRule,
        g.cfg.UpstreamName,
        fastCGIParams,
    ), nil
}

func (g *NginxGenerator) renderHTTPSConfig(project Project, docRoot, tryFilesRule, fastCGIParams string) (string, error) {
    if strings.TrimSpace(g.cfg.SSLDir) == "" {
        return "", errors.New("SSLDir belum dikonfigurasi pada NginxGenerator")
    }

    certPath := filepath.ToSlash(filepath.Join(g.cfg.SSLDir, project.Domain+".crt"))
    keyPath := filepath.ToSlash(filepath.Join(g.cfg.SSLDir, project.Domain+".key"))

    redirectTarget := "https://$host$request_uri"
    if g.cfg.HTTPSPort != defaultHTTPSVHost {
        redirectTarget = fmt.Sprintf("https://$host:%d$request_uri", g.cfg.HTTPSPort)
    }

    return fmt.Sprintf(`# Dihasilkan otomatis oleh HavenAMP (HTTPS aktif). Hapus awalan "auto." jika ingin mengedit manual.
server {
    listen 127.0.0.1:%d;
    server_name %s *.%s;
    return 301 %s;
}

server {
    listen 127.0.0.1:%d ssl;
    http2 on;
    server_name %s *.%s;
    root "%s";
    index index.php index.html index.htm;
    charset utf-8;

    ssl_certificate     "%s";
    ssl_certificate_key "%s";
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:SSL:10m;
    ssl_session_timeout 10m;

    location / {
        %s
    }

    location ~ \.php$ {
        try_files $uri =404;
        fastcgi_pass %s;
        fastcgi_index index.php;
        include "%s";
        fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
        fastcgi_param HTTPS on;
    }

    location ~ /\.(?!well-known).* {
        deny all;
    }
}
`,
        g.cfg.HTTPPort,
        project.Domain,
        project.Domain,
        redirectTarget,
        g.cfg.HTTPSPort,
        project.Domain,
        project.Domain,
        docRoot,
        certPath,
        keyPath,
        tryFilesRule,
        g.cfg.UpstreamName,
        fastCGIParams,
    ), nil
}

func (g *NginxGenerator) removeStaleAutoConfigs(expectedFiles map[string]struct{}) (bool, error) {
    entries, err := os.ReadDir(g.cfg.SitesEnabledDir)
    if err != nil {
        return false, fmt.Errorf("gagal membaca folder sites-enabled: %w", err)
    }

    removed := false
    for _, entry := range entries {
        if entry.IsDir() {
            continue
        }
        name := entry.Name()
        lowerName := strings.ToLower(name)
        if !strings.HasPrefix(lowerName, autoConfigPrefix) || !strings.HasSuffix(lowerName, autoConfigSuffix) {
            continue
        }
        if _, keep := expectedFiles[lowerName]; keep {
            continue
        }

        stalePath := filepath.Join(g.cfg.SitesEnabledDir, name)
        if err := os.Remove(stalePath); err != nil {
            return removed, fmt.Errorf("gagal menghapus vhost lama %s: %w", name, err)
        }
        removed = true
    }

    return removed, nil
}

func writeFileAtomic(targetPath string, content []byte) error {
    tmpPath := targetPath + ".tmp"
    if err := os.WriteFile(tmpPath, content, 0o644); err != nil {
        return err
    }
    if err := os.Rename(tmpPath, targetPath); err != nil {
        _ = os.Remove(tmpPath)
        return err
    }
    return nil
}