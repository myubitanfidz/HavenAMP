//go:build windows

package drivers

import (
    "context"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "time"

    "havenamp/internal/core"
    "havenamp/internal/runtimecontrol"
)

const (
    nginxProcessID     = "nginx"
    defaultHTTPPort    = 80
    defaultHTTPSPort   = 443
    nginxStartTimeout  = 5 * time.Second
    nginxStopTimeout   = 5 * time.Second
    nginxGracefulDelay = 2 * time.Second
)

const fallbackMimeTypes = `types {
    text/html                             html htm shtml;
    text/css                              css;
    text/xml                              xml;
    application/javascript                js mjs;
    application/json                      json;
    image/gif                             gif;
    image/jpeg                            jpeg jpg;
    image/png                             png;
    image/svg+xml                         svg svgz;
    image/webp                            webp;
    image/x-icon                          ico;
    font/woff                             woff;
    font/woff2                            woff2;
    application/octet-stream              bin exe dll;
}
`

const fallbackFastCGIParams = `fastcgi_param  QUERY_STRING       $query_string;
fastcgi_param  REQUEST_METHOD     $request_method;
fastcgi_param  CONTENT_TYPE       $content_type;
fastcgi_param  CONTENT_LENGTH     $content_length;

fastcgi_param  SCRIPT_NAME        $fastcgi_script_name;
fastcgi_param  REQUEST_URI        $request_uri;
fastcgi_param  DOCUMENT_URI       $document_uri;
fastcgi_param  DOCUMENT_ROOT      $document_root;
fastcgi_param  SERVER_PROTOCOL    $server_protocol;
fastcgi_param  REQUEST_SCHEME     $scheme;
fastcgi_param  HTTPS              $https if_not_empty;

fastcgi_param  GATEWAY_INTERFACE  CGI/1.1;
fastcgi_param  SERVER_SOFTWARE    nginx/$nginx_version;

fastcgi_param  REMOTE_ADDR        $remote_addr;
fastcgi_param  REMOTE_PORT        $remote_port;
fastcgi_param  SERVER_ADDR        $server_addr;
fastcgi_param  SERVER_PORT        $server_port;
fastcgi_param  SERVER_NAME        $server_name;

fastcgi_param  REDIRECT_STATUS    200;
`

// NginxConfig menentukan port, direktori runtime, dan daftar port upstream PHP-CGI.
type NginxConfig struct {
    Paths          RuntimePaths
    HTTPPort       int
    HTTPSPort      int
    PHPWorkerPorts []int
    StopTimeout    time.Duration
}

// NginxDriver mengelola siklus hidup Nginx di Windows beserta konfigurasi portabelnya.
type NginxDriver struct {
    pm               *core.ProcessManager
    cfg              NginxConfig
    validateConfigFn func(ctx context.Context) (runtimecontrol.NginxValidationResult, error)
}

// NewNginxDriver membuat driver Nginx dengan nilai bawaan aman jika field kosong.
func NewNginxDriver(pm *core.ProcessManager, cfg NginxConfig) *NginxDriver {
    if cfg.HTTPPort <= 0 {
        cfg.HTTPPort = defaultHTTPPort
    }
    if cfg.HTTPSPort <= 0 {
        cfg.HTTPSPort = defaultHTTPSPort
    }
    if len(cfg.PHPWorkerPorts) == 0 {
        cfg.PHPWorkerPorts = []int{9001, 9002, 9003, 9004}
    }
    if cfg.StopTimeout <= 0 {
        cfg.StopTimeout = nginxStopTimeout
    }

    return &NginxDriver{
        pm:  pm,
        cfg: cfg,
    }
}

func (d *NginxDriver) ID() string          { return nginxProcessID }
func (d *NginxDriver) DisplayName() string { return "Nginx" }
func (d *NginxDriver) IsInstalled() bool   { return cachedFileExists(d.cfg.Paths.NginxBinary()) }

func (d *NginxDriver) LogFiles() []string {
    return []string{
        filepath.Join(d.cfg.Paths.LogsDir, "nginx-error.log"),
        filepath.Join(d.cfg.Paths.LogsDir, "nginx-access.log"),
    }
}

// ValidateBinary memastikan file nginx.exe ada dan dapat dieksekusi dengan flag -v.
func (d *NginxDriver) ValidateBinary() error {
    if !d.IsInstalled() {
        return fmt.Errorf("binary Nginx tidak ditemukan di %s", d.cfg.Paths.NginxBinary())
    }

    ctx, cancel := context.WithTimeout(context.Background(), defaultCmdTimeout)
    defer cancel()

    out, err := runHiddenCommand(ctx, d.cfg.Paths.NginxDir(), d.cfg.Paths.NginxBinary(), "-v")
    if err != nil {
        return fmt.Errorf("validasi binary Nginx gagal (%s): %w", out, err)
    }
    return nil
}

// InitIfNeeded menyiapkan direktori sementara, file pendukung mime/fastcgi,
// dan file nginx.conf jika belum tersedia.
func (d *NginxDriver) InitIfNeeded() error {
    tmpRoot := d.cfg.Paths.NginxTmpDir()
    err := ensureDirs(
        d.cfg.Paths.NginxConfDir(),
        d.cfg.Paths.NginxSitesEnabledDir(),
        d.cfg.Paths.LogsDir,
        filepath.Join(tmpRoot, "client_body"),
        filepath.Join(tmpRoot, "proxy"),
        filepath.Join(tmpRoot, "fastcgi"),
        filepath.Join(tmpRoot, "uwsgi"),
        filepath.Join(tmpRoot, "scgi"),
    )
    if err != nil {
        return err
    }

    if err := d.ensureSupportFile("mime.types", fallbackMimeTypes); err != nil {
        return err
    }
    if err := d.ensureSupportFile("fastcgi_params", fallbackFastCGIParams); err != nil {
        return err
    }

    if !core.FileExists(d.cfg.Paths.NginxConfFile()) {
        return d.WriteConfig()
    }
    return d.EnsureWebSocketMap()
}

// EnsureWebSocketMap memastikan nginx.conf memuat map $connection_upgrade untuk proxy WebSocket Mailpit.
func (d *NginxDriver) EnsureWebSocketMap() error {
    confFile := d.cfg.Paths.NginxConfFile()
    if !core.FileExists(confFile) {
        if !d.IsInstalled() {
            return nil
        }
        return d.WriteConfig()
    }
    raw, err := os.ReadFile(confFile)
    if err != nil {
        return fmt.Errorf("gagal membaca konfigurasi Nginx %s: %w", confFile, err)
    }
    if strings.Contains(string(raw), "$connection_upgrade") {
        return nil
    }
    return d.WriteConfig()
}

// WriteConfig mencetak ulang file nginx.conf sesuai port aktif dan pool PHP-CGI terbaru.
func (d *NginxDriver) WriteConfig() error {
    checks := []struct {
        label string
        path  string
    }{
        {"root", d.cfg.Paths.Root},
        {"confDir", d.cfg.Paths.NginxConfDir()},
        {"logsDir", d.cfg.Paths.LogsDir},
        {"tmpDir", d.cfg.Paths.NginxTmpDir()},
        {"sitesEnabledDir", d.cfg.Paths.NginxSitesEnabledDir()},
        {"nginxConfFile", d.cfg.Paths.NginxConfFile()},
    }
    for _, item := range checks {
        if item.label == "root" && strings.TrimSpace(item.path) == "" {
            continue
        }
        if err := validateConfigPath(item.path); err != nil {
            return fmt.Errorf("path konfigurasi Nginx (%s) tidak aman: %w", item.label, err)
        }
    }

    if err := ensureDirs(d.cfg.Paths.NginxConfDir(), d.cfg.Paths.NginxSitesEnabledDir()); err != nil {
        return err
    }

    content := d.renderConfig()
    if err := core.WriteFileAtomic(d.cfg.Paths.NginxConfFile(), []byte(content), 0o644); err != nil {
        return fmt.Errorf("gagal menulis konfigurasi Nginx %s: %w", d.cfg.Paths.NginxConfFile(), err)
    }
    return nil
}

func validateConfigPath(path string) error {
    if strings.TrimSpace(path) == "" {
        return fmt.Errorf("path kosong")
    }
    if strings.ContainsAny(path, "\r\n\x00\";{}") {
        return fmt.Errorf("path %q mengandung karakter terlarang", path)
    }
    return nil
}

// ValidateConfig menjalankan `nginx -t` dan mengembalikan hasil terstruktur tanpa menghentikan layanan aktif.
func (d *NginxDriver) ValidateConfig(ctx context.Context) (runtimecontrol.NginxValidationResult, error) {
    if !d.IsInstalled() {
        return runtimecontrol.NginxValidationResult{}, fmt.Errorf("binary Nginx tidak ditemukan di %s", d.cfg.Paths.NginxBinary())
    }
    if d.validateConfigFn != nil {
        return d.validateConfigFn(ctx)
    }
    return runtimecontrol.ValidateNginxConfig(
        ctx,
        d.cfg.Paths.NginxBinary(),
        d.cfg.Paths.Root,
        d.cfg.Paths.NginxConfFile(),
    )
}

// TestConfig menjalankan nginx -t untuk mencegah kegagalan saat start, reload, atau restart.
func (d *NginxDriver) TestConfig() error {
    ctx, cancel := context.WithTimeout(context.Background(), runtimecontrol.DefaultCommandTimeout)
    defer cancel()

    res, err := d.ValidateConfig(ctx)
    if err != nil {
        return err
    }
    if !res.Valid {
        return &runtimecontrol.NginxConfigError{Result: res}
    }
    return nil
}

// Start memvalidasi konfigurasi, memeriksa bentrok port, lalu menjalankan Nginx di latar belakang.
func (d *NginxDriver) Start() error {
    if !d.IsInstalled() {
        return fmt.Errorf("Nginx belum terpasang di %s", d.cfg.Paths.NginxBinary())
    }
    if d.pm.Status(nginxProcessID).Running {
        return nil
    }
    if err := d.InitIfNeeded(); err != nil {
        return err
    }
    if err := d.TestConfig(); err != nil {
        return err
    }

    runtimeBinDirs := core.DefaultRuntimeBinDirs(d.cfg.Paths.BinDir)
    if err := d.checkPortBeforeStart(nginxProcessID, "Nginx", d.cfg.HTTPPort, runtimeBinDirs); err != nil {
        return err
    }
    if d.hasHTTPSVHost() {
        if err := d.checkPortBeforeStart("nginx-https", "Nginx HTTPS", d.cfg.HTTPSPort, runtimeBinDirs); err != nil {
            return err
        }
    }

    _, err := d.pm.Start(core.ProcessSpec{
        ID:         nginxProcessID,
        BinaryPath: d.cfg.Paths.NginxBinary(),
        Args: []string{
            "-p", toForwardSlash(d.cfg.Paths.Root),
            "-c", toForwardSlash(d.cfg.Paths.NginxConfFile()),
        },
        WorkDir: d.cfg.Paths.NginxDir(),
        LogPath: filepath.Join(d.cfg.Paths.LogsDir, "nginx-stdout.log"),
    })
    if err != nil {
        return err
    }

    if err := waitForPortState(d.cfg.HTTPPort, true, nginxStartTimeout, func() bool {
        return d.pm.Status(nginxProcessID).Running
    }); err != nil {
        _ = d.pm.Stop(nginxProcessID, d.cfg.StopTimeout)
        return fmt.Errorf("Nginx gagal mendengarkan port %d: %w", d.cfg.HTTPPort, err)
    }

    return nil
}

// Stop mencoba pengiriman sinyal quit secara halus sebelum menutup pohon proses Nginx.
func (d *NginxDriver) Stop() error {
    if d.IsInstalled() && d.pm.Status(nginxProcessID).Running {
        ctx, cancel := context.WithTimeout(context.Background(), nginxGracefulDelay)
        _, _ = runHiddenCommand(
            ctx,
            d.cfg.Paths.NginxDir(),
            d.cfg.Paths.NginxBinary(),
            "-p", toForwardSlash(d.cfg.Paths.Root),
            "-c", toForwardSlash(d.cfg.Paths.NginxConfFile()),
            "-s", "quit",
        )
        cancel()

        _ = waitForPortState(d.cfg.HTTPPort, false, nginxGracefulDelay, nil)
    }

    return d.pm.Stop(nginxProcessID, d.cfg.StopTimeout)
}

// Reload memvalidasi sintaks terlebih dahulu sebelum memuat ulang konfigurasi Nginx aktif.
func (d *NginxDriver) Reload() error {
    if !d.pm.Status(nginxProcessID).Running {
        return fmt.Errorf("Nginx sedang tidak berjalan")
    }
    if err := d.TestConfig(); err != nil {
        return err
    }

    ctx, cancel := context.WithTimeout(context.Background(), defaultCmdTimeout)
    defer cancel()

    out, err := runHiddenCommand(
        ctx,
        d.cfg.Paths.NginxDir(),
        d.cfg.Paths.NginxBinary(),
        "-p", toForwardSlash(d.cfg.Paths.Root),
        "-c", toForwardSlash(d.cfg.Paths.NginxConfFile()),
        "-s", "reload",
    )
    if err != nil {
        return fmt.Errorf("gagal reload Nginx (%s): %w", out, err)
    }
    return nil
}

// Restart memvalidasi konfigurasi lebih dulu agar Nginx yang aktif tidak dimatikan bila sintaks rusak.
func (d *NginxDriver) Restart() error {
    if err := d.TestConfig(); err != nil {
        return err
    }
    if err := d.Stop(); err != nil {
        return err
    }
    return d.Start()
}

func (d *NginxDriver) Status() ServiceStatus {
    info := d.pm.Status(nginxProcessID)
    pids := emptyPIDs
    if info.Running && info.PID > 0 {
        pids = []int{info.PID}
    }

    return ServiceStatus{
        ID:        d.ID(),
        Name:      d.DisplayName(),
        Installed: d.IsInstalled(),
        Running:   info.Running,
        Port:      d.cfg.HTTPPort,
        PIDs:      pids,
        LastError: info.LastError,
    }
}

func (d *NginxDriver) ensureSupportFile(filename, fallbackContent string) error {
    src := filepath.Join(d.cfg.Paths.NginxDir(), "conf", filename)
    dst := filepath.Join(d.cfg.Paths.NginxConfDir(), filename)

    copied, err := copyFileIfMissing(src, dst)
    if err != nil {
        return err
    }
    if copied || core.FileExists(dst) {
        return nil
    }

    if err := core.WriteFileAtomic(dst, []byte(fallbackContent), 0o644); err != nil {
        return fmt.Errorf("gagal membuat file pendukung %s: %w", filename, err)
    }
    return nil
}

func (d *NginxDriver) renderConfig() string {
    var upstream strings.Builder
    for _, port := range d.cfg.PHPWorkerPorts {
        fmt.Fprintf(&upstream, "        server 127.0.0.1:%d max_fails=2 fail_timeout=3s;\n", port)
    }

    confDir := toForwardSlash(d.cfg.Paths.NginxConfDir())
    logsDir := toForwardSlash(d.cfg.Paths.LogsDir)
    tmpDir := toForwardSlash(d.cfg.Paths.NginxTmpDir())
    sitesGlob := toForwardSlash(filepath.Join(d.cfg.Paths.NginxSitesEnabledDir(), "*.conf"))

    return fmt.Sprintf(`worker_processes  1;
error_log  "%s/nginx-error.log" warn;
pid        "%s/nginx.pid";

events {
    worker_connections  1024;
}

http {
    include       "%s/mime.types";
    default_type  application/octet-stream;

    access_log  "%s/nginx-access.log" combined buffer=32k flush=2s;
    sendfile        on;
    keepalive_timeout  65;
    client_max_body_size 128M;
    gzip            on;
    gzip_min_length 1024;
    gzip_types      text/plain text/css application/json application/javascript text/xml application/xml image/svg+xml;

    client_body_temp_path "%s/client_body";
    proxy_temp_path       "%s/proxy";
    fastcgi_temp_path     "%s/fastcgi";
    uwsgi_temp_path       "%s/uwsgi";
    scgi_temp_path        "%s/scgi";

    map $http_upgrade $connection_upgrade {
        default upgrade;
        ''      close;
    }

    upstream havenamp_php_pool {
%s    }

    server {
        listen       127.0.0.1:%d default_server;
        server_name  localhost;

        location / {
            return 200 "HavenAMP Nginx aktif\n";
            add_header Content-Type text/plain;
        }
    }

    include "%s";
}
`,
        logsDir,
        tmpDir,
        confDir,
        logsDir,
        tmpDir,
        tmpDir,
        tmpDir,
        tmpDir,
        tmpDir,
        upstream.String(),
        d.cfg.HTTPPort,
        sitesGlob,
    )
}

func (d *NginxDriver) checkPortBeforeStart(serviceID, serviceName string, port int, runtimeBinDirs []string) error {
    portStatus, err := core.InspectPort(port)
    if err != nil {
        return fmt.Errorf("gagal memeriksa port %s %d: %w", serviceName, port, err)
    }
    return ensurePortAvailableOrConflict(serviceID, serviceName, portStatus, nil, runtimeBinDirs)
}

func (d *NginxDriver) hasHTTPSVHost() bool {
    entries, err := os.ReadDir(d.cfg.Paths.NginxSitesEnabledDir())
    if err != nil {
        return false
    }
    httpsListen := fmt.Sprintf(":%d ssl", d.cfg.HTTPSPort)
    for _, entry := range entries {
        if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".conf") {
            continue
        }
        raw, err := os.ReadFile(filepath.Join(d.cfg.Paths.NginxSitesEnabledDir(), entry.Name()))
        if err != nil {
            continue
        }
        lower := strings.ToLower(string(raw))
        if strings.Contains(lower, httpsListen) || strings.Contains(lower, "ssl_certificate") {
            return true
        }
    }
    return false
}