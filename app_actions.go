//go:build windows

package main

import (
    "context"
    "errors"
    "fmt"
    "net/url"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "syscall"
    "time"

    wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

    "havenamp/internal/config"
    "havenamp/internal/core"
    "havenamp/internal/db"
    "havenamp/internal/drivers"
    "havenamp/internal/project"
    "havenamp/internal/runtimecontrol"
    "havenamp/internal/setup"
    "havenamp/internal/share"
    "havenamp/internal/ssl"
    "havenamp/internal/sys"
    "havenamp/internal/vhost"
)

// ProjectSyncResult dikembalikan setiap kali daftar proyek berubah agar UI tahu
// apakah file hosts dan reload Nginx berhasil atau ada catatan peringatan.
type ProjectSyncResult struct {
    Project     *vhost.Project  `json:"project,omitempty"`
    Projects    []vhost.Project `json:"projects"`
    HostsSynced bool            `json:"hostsSynced"`
    NginxReload bool            `json:"nginxReloaded"`
    Warning     string          `json:"warning,omitempty"`
}

// DatabaseOverview menyediakan informasi koneksi MySQL dan ketersediaan Adminer.
type DatabaseOverview struct {
    MySQL            drivers.ServiceStatus `json:"mysql"`
    Host             string                `json:"host"`
    Port             int                   `json:"port"`
    DefaultUser      string                `json:"defaultUser"`
    DataDir          string                `json:"dataDir"`
    AdminerAvailable bool                  `json:"adminerAvailable"`
    AdminerPath      string                `json:"adminerPath"`
    AdminerDomain    string                `json:"adminerDomain"`
    AdminerURL       string                `json:"adminerUrl"`
}

// ModuleCard menampilkan modul inti maupun modul opsional masa depan (PostgreSQL, Apache).
type ModuleCard struct {
    ID          string `json:"id"`
    Name        string `json:"name"`
    Category    string `json:"category"`
    Installed   bool   `json:"installed"`
    Active      bool   `json:"active"`
    ComingSoon  bool   `json:"comingSoon"`
    Description string `json:"description"`
    BinaryPath  string `json:"binaryPath"`
}

// ModulesState merangkum daftar versi PHP, ekstensi php.ini, dan katalog modul server.
type ModulesState struct {
    ActivePHPVersion string             `json:"activePhpVersion"`
    PHPIniPath       string             `json:"phpIniPath"`
    PHPVersions      []sys.PHPVersion   `json:"phpVersions"`
    PHPExtensions    []sys.PHPExtension `json:"phpExtensions"`
    Modules          []ModuleCard       `json:"modules"`
}

// LogSource mendefinisikan satu tab sumber log pada halaman Log & Port.
type LogSource struct {
    ID    string `json:"id"`
    Label string `json:"label"`
    Path  string `json:"path"`
}

// LogContent membawa isi ekor log yang ditampilkan pada Live Log Viewer.
type LogContent struct {
    SourceID string   `json:"sourceId"`
    Path     string   `json:"path"`
    Lines    []string `json:"lines"`
}

// GetShareStatus mengembalikan status ketersediaan penyedia tunnel dan daftar sesi tunnel aktif.
func (a *App) GetShareStatus() (share.Status, error) {
    s, err := a.snapshot()
    if err != nil {
        return share.Status{}, err
    }
    return s.shareMgr.Status(), nil
}

// SetShareProvider mengubah penyedia tunnel aktif (cloudflare atau ngrok) dan menyimpannya ke app.json.
func (a *App) SetShareProvider(provider string) (share.Status, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    norm, err := share.NormalizeProvider(provider)
    if err != nil {
        return share.Status{}, err
    }

    s, err := a.snapshot()
    if err != nil {
        return share.Status{}, err
    }
    nextCfg := s.cfg

    nextCfg.ShareProvider = norm
    cfgPath := filepath.Join(s.paths.Root, "config", "app.json")
    if err := config.Save(cfgPath, nextCfg); err != nil {
        return share.Status{}, err
    }

    a.stateMu.Lock()
    a.cfg.ShareProvider = norm
    a.stateMu.Unlock()

    if err := s.shareMgr.SetProvider(norm); err != nil {
        return share.Status{}, err
    }
    return s.shareMgr.Status(), nil
}

// DownloadCloudflared mengunduh binary resmi cloudflared-windows-amd64.exe ke runtime/bin/cloudflared.
func (a *App) DownloadCloudflared() (share.Status, error) {
    s, err := a.snapshot()
    if err != nil {
        return share.Status{}, err
    }
    if _, err := s.shareMgr.DownloadBinary(context.Background()); err != nil {
        return share.Status{}, err
    }
    setup.InvalidateRuntimeSizeCache()
    return s.shareMgr.Status(), nil
}

// DownloadNgrok mengunduh dan mengekstrak binary resmi ngrok v3 ke runtime/bin/ngrok secara portabel.
func (a *App) DownloadNgrok() (share.Status, error) {
    s, err := a.snapshot()
    if err != nil {
        return share.Status{}, err
    }
    if _, err := s.shareMgr.DownloadNgrok(context.Background()); err != nil {
        return share.Status{}, err
    }
    setup.InvalidateRuntimeSizeCache()
    return s.shareMgr.Status(), nil
}

// SaveNgrokAuthToken memvalidasi serta menyimpan authtoken ngrok ke runtime/etc/ngrok/ngrok.yml dan app.json.
func (a *App) SaveNgrokAuthToken(token string) (share.Status, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    validToken, err := share.ValidateNgrokAuthToken(token)
    if err != nil {
        return share.Status{}, err
    }

    s, err := a.snapshot()
    if err != nil {
        return share.Status{}, err
    }
    nextCfg := s.cfg

    if err := s.shareMgr.ConfigureNgrokAuthToken(validToken); err != nil {
        return share.Status{}, err
    }

    nextCfg.SetNgrokAuthToken(validToken)
    cfgPath := filepath.Join(s.paths.Root, "config", "app.json")
    if err := config.Save(cfgPath, nextCfg); err != nil {
        return share.Status{}, err
    }

    a.stateMu.Lock()
    a.cfg.SetNgrokAuthToken(validToken)
    a.stateMu.Unlock()

    return s.shareMgr.Status(), nil
}

// StartProjectShare membuka tunnel publik sementara ke vhost lokal proyek memakai penyedia aktif.
func (a *App) StartProjectShare(projectID string) (share.TunnelInfo, error) {
    return a.StartProjectShareWithProvider(projectID, "")
}

// StartProjectShareWithProvider membuka tunnel publik sementara ke vhost lokal proyek memakai penyedia pilihan.
func (a *App) StartProjectShareWithProvider(projectID string, provider string) (share.TunnelInfo, error) {
    a.opMu.Lock()
    if a.quitting.Load() {
        a.opMu.Unlock()
        return share.TunnelInfo{}, errors.New("aplikasi sedang ditutup")
    }
    lifeCtx := a.lifecycleContext()
    if err := lifeCtx.Err(); err != nil {
        a.opMu.Unlock()
        return share.TunnelInfo{}, errors.New("aplikasi sedang ditutup")
    }
    a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return share.TunnelInfo{}, err
    }
    registry, nginx, mgr := s.registry, s.nginx, s.shareMgr
    httpPort, httpsPort, cfgProvider := s.cfg.Ports.HTTP, s.cfg.Ports.HTTPS, s.cfg.ShareProvider

    chosenProvider := strings.TrimSpace(provider)
    if chosenProvider == "" {
        chosenProvider = mgr.Provider()
        if chosenProvider == "" {
            chosenProvider = cfgProvider
        }
    }
    normProvider, err := share.NormalizeProvider(chosenProvider)
    if err != nil {
        return share.TunnelInfo{}, err
    }

    project, ok := registry.Get(projectID)
    if !ok {
        return share.TunnelInfo{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", projectID)
    }
    if vhost.IsReservedDomain(project.Domain) {
        return share.TunnelInfo{}, fmt.Errorf("domain %q dicadangkan oleh HavenAMP dan tidak boleh dibagikan ke publik", project.Domain)
    }
    if !nginx.Status().Running {
        return share.TunnelInfo{}, errors.New("Nginx sedang berhenti; nyalakan layanan terlebih dahulu sebelum membagikan proyek")
    }

    targetURL := fmt.Sprintf("http://127.0.0.1:%d", httpPort)
    if project.SSLEnabled {
        targetURL = fmt.Sprintf("https://127.0.0.1:%d", httpsPort)
    }

    return mgr.Start(lifeCtx, share.StartOptions{
        Provider:   normProvider,
        ProjectID:  project.ID,
        Domain:     project.Domain,
        TargetURL:  targetURL,
        OriginHost: project.Domain,
        HTTPPort:   httpPort,
        UseHTTPS:   project.SSLEnabled,
    })
}

// StopProjectShare menghentikan sesi tunnel publik milik satu proyek.
func (a *App) StopProjectShare(projectID string) error {
    s, err := a.snapshot()
    if err != nil {
        return err
    }
    return s.shareMgr.Stop(projectID)
}

// StopAllShares menghentikan seluruh sesi tunnel publik aktif.
func (a *App) StopAllShares() error {
    s, err := a.snapshot()
    if err != nil {
        return err
    }
    return s.shareMgr.StopAll()
}

// OpenExternalURL membuka URL publik (khusus skema http:// atau https://) di browser default.
func (a *App) OpenExternalURL(rawURL string) error {
    validated, err := validateExternalURL(rawURL)
    if err != nil {
        return err
    }

    a.stateMu.RLock()
    ctx := a.ctx
    a.stateMu.RUnlock()
    return openURL(ctx, validated)
}

func validateExternalURL(rawURL string) (string, error) {
    cleaned := strings.TrimSpace(rawURL)
    parsed, err := url.Parse(cleaned)
    if err != nil {
        return "", fmt.Errorf("URL tidak valid: %w", err)
    }
    scheme := strings.ToLower(parsed.Scheme)
    if (scheme != "http" && scheme != "https") || strings.TrimSpace(parsed.Host) == "" || parsed.Hostname() == "" {
        return "", errors.New("URL harus menggunakan skema http/https dengan host yang valid")
    }
    return parsed.String(), nil
}

// GetSSLStatus mengembalikan status Root CA lokal dan kepercayaannya pada Windows.
func (a *App) GetSSLStatus() (ssl.Status, error) {
    s, err := a.snapshot()
    if err != nil {
        return ssl.Status{}, err
    }
    return s.sslMgr.Status(), nil
}

// TrustLocalRootCA mencetak Root CA lokal bila belum ada, lalu memasangnya
// ke Windows Trusted Root Store melalui dialog UAC havenamp-hosts.exe.
func (a *App) TrustLocalRootCA() (ssl.Status, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ssl.Status{}, err
    }
    sslMgr, binDir := s.sslMgr, s.paths.BinDir

    pair, err := sslMgr.EnsureRootCA()
    if err != nil {
        return ssl.Status{}, err
    }
    helperPath := a.cachedHostsHelperPath(binDir)
    if helperPath == "" {
        return ssl.Status{}, errors.New("havenamp-hosts.exe tidak ditemukan; bangun ulang dengan build.ps1")
    }

    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    err = vhost.RunTrustCAElevated(ctx, helperPath, pair.CertPath)
    cancel()
    if err != nil {
        return ssl.Status{}, err
    }

    sslMgr.InvalidateTrustCache()
    a.invalidateDiagnosticsCache()
    if s.mailpit != nil && s.mailpit.IsInstalled() {
        if _, err := sslMgr.EnsureDomainCert(vhost.DefaultMailpitDomain); err != nil {
            return ssl.Status{}, err
        }
        vhostGen := a.refreshMailpitVHostGenLocked()
        _ = syncVHosts(s.registry, vhostGen, s.nginx, true)
    }
    return sslMgr.Status(), nil
}

// ToggleProjectSSL mengaktifkan atau menonaktifkan HTTPS untuk satu proyek,
// mencetak sertifikat leaf otomatis, memperbarui vhost Nginx, dan reload tanpa memicu UAC.
func (a *App) ToggleProjectSSL(id string, enabled bool) (ProjectSyncResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ProjectSyncResult{}, err
    }
    if s.registry == nil || s.vhostGen == nil || s.sslMgr == nil {
        return ProjectSyncResult{}, errors.New("registry proyek, generator vhost, atau pengelola SSL belum siap")
    }
    registry, sslMgr, vhostGen, nginx := s.registry, s.sslMgr, s.vhostGen, s.nginx

    project, ok := registry.Get(id)
    if !ok {
        return ProjectSyncResult{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }
    if enabled && project.LANAccess && strings.TrimSpace(project.LANIP) == "" {
        return ProjectSyncResult{}, fmt.Errorf("proyek LAN %s belum memiliki IP LAN yang valid", project.Domain)
    }

    prevAutoConfigs, err := vhostGen.SnapshotAutoConfigs()
    if err != nil {
        return ProjectSyncResult{}, fmt.Errorf("gagal mengambil snapshot vhost: %w", err)
    }
    nginxConfPath := s.paths.NginxConfFile()
    prevNginxConf, prevNginxConfExists, err := readOptionalFile(nginxConfPath)
    if err != nil {
        return ProjectSyncResult{}, fmt.Errorf("gagal mengambil snapshot nginx.conf: %w", err)
    }

    var (
        certBackup       sslCertBackup
        certTouched      bool
        registryTouched  bool
        nginxConfTouched bool
    )
    if enabled {
        certBackup, err = captureSSLCertBackup(sslMgr, project.Domain)
        if err != nil {
            return ProjectSyncResult{}, fmt.Errorf("gagal mengambil snapshot sertifikat SSL %s: %w", project.Domain, err)
        }
    }
    prevSSL := project.SSLEnabled

    rollback := func(cause error) (ProjectSyncResult, error) {
        var warnings []string
        if registryTouched {
            if _, rbErr := registry.SetSSL(id, prevSSL); rbErr != nil {
                warnings = append(warnings, fmt.Sprintf("rollback status SSL registry gagal: %v", rbErr))
            }
        }
        if rbVHostErr := vhostGen.RestoreAutoConfigs(prevAutoConfigs); rbVHostErr != nil {
            warnings = append(warnings, fmt.Sprintf("rollback vhost gagal: %v", rbVHostErr))
        }
        if nginxConfTouched {
            if rbConfErr := restoreOptionalFile(nginxConfPath, prevNginxConf, prevNginxConfExists); rbConfErr != nil {
                warnings = append(warnings, fmt.Sprintf("rollback nginx.conf gagal: %v", rbConfErr))
            }
        }
        if certTouched {
            if rbCertErr := restoreSSLCertBackup(certBackup); rbCertErr != nil {
                warnings = append(warnings, fmt.Sprintf("rollback sertifikat SSL gagal: %v", rbCertErr))
            }
        }
        if len(warnings) > 0 {
            return ProjectSyncResult{}, fmt.Errorf("%w | %s", cause, strings.Join(warnings, " | "))
        }
        return ProjectSyncResult{}, cause
    }

    if enabled {
        certTouched = true
        if project.LANAccess {
            lanDomain, domErr := core.BuildSSLIPDomain(project.Domain, project.LANIP)
            if domErr != nil {
                return ProjectSyncResult{}, fmt.Errorf("gagal membentuk domain sslip.io untuk %s: %w", project.Domain, domErr)
            }
            if _, certErr := sslMgr.EnsureDomainCertWithSANs(project.Domain, []string{lanDomain}); certErr != nil {
                return rollback(certErr)
            }
        } else if _, certErr := sslMgr.EnsureDomainCert(project.Domain); certErr != nil {
            return rollback(certErr)
        }
    }

    registryTouched = true
    updated, err := registry.SetSSL(id, enabled)
    if err != nil {
        return rollback(err)
    }

    projects := registry.List()
    if _, syncErr := vhostGen.SyncAll(projects); syncErr != nil {
        return rollback(fmt.Errorf("gagal menyinkronkan vhost Nginx: %w", syncErr))
    }

    if nginx != nil && (nginx.IsInstalled() || pathExists(nginxConfPath)) {
        nginxConfTouched = true
        if mapErr := nginx.EnsureWebSocketMap(); mapErr != nil {
            return rollback(fmt.Errorf("gagal memperbarui map WebSocket nginx.conf (perubahan SSL dibatalkan otomatis): %w", mapErr))
        }
    }

    ctx := s.ctx
    if ctx == nil {
        ctx = context.Background()
    }
    if _, valErr := a.validateNginxBeforeReload(ctx, s); valErr != nil {
        return rollback(fmt.Errorf("pra-validasi nginx -t gagal (perubahan SSL dibatalkan otomatis): %w", valErr))
    }

    nginxReloaded := false
    if nginx != nil && nginx.Status().Running {
        if reloadErr := nginx.Reload(); reloadErr != nil {
            return rollback(fmt.Errorf("reload Nginx gagal (perubahan SSL dibatalkan otomatis): %w", reloadErr))
        }
        nginxReloaded = true
    }

    result := ProjectSyncResult{
        Project:     &updated,
        Projects:    projects,
        HostsSynced: true,
        NginxReload: nginxReloaded,
    }

    if enabled && !sslMgr.Status().RootTrusted {
        result.Warning = "HTTPS aktif pada Nginx, tetapi Root CA belum dipasang ke Windows (klik Pasang Root CA agar browser tidak menampilkan peringatan)"
    }
    a.invalidateDiagnosticsCache()

    return result, nil
}

// ListProjects mengembalikan seluruh proyek yang terdaftar lintas folder/drive.
func (a *App) ListProjects() ([]vhost.Project, error) {
    s, err := a.snapshot()
    if err != nil {
        return nil, err
    }
    return s.registry.List(), nil
}

// PickFolderDialog membuka dialog pemilih folder native Windows.
func (a *App) PickFolderDialog(title string) (string, error) {
    ctx, err := a.wailsContext()
    if err != nil {
        return "", err
    }
    if strings.TrimSpace(title) == "" {
        title = "Pilih Folder Proyek"
    }

    return wailsRuntime.OpenDirectoryDialog(ctx, wailsRuntime.OpenDialogOptions{
        Title: title,
    })
}

// PickSQLFileDialog membuka dialog native Windows untuk memilih file .sql.
func (a *App) PickSQLFileDialog(title string) (string, error) {
    ctx, err := a.wailsContext()
    if err != nil {
        return "", err
    }
    if strings.TrimSpace(title) == "" {
        title = "Pilih File SQL untuk Diimpor"
    }

    return wailsRuntime.OpenFileDialog(ctx, wailsRuntime.OpenDialogOptions{
        Title: title,
        Filters: []wailsRuntime.FileFilter{
            {DisplayName: "File SQL (*.sql)", Pattern: "*.sql"},
        },
    })
}

// PickZipFileDialog membuka dialog native Windows untuk memilih file .zip runtime atau adminer.php.
func (a *App) PickZipFileDialog(title string) (string, error) {
    ctx, err := a.wailsContext()
    if err != nil {
        return "", err
    }
    if strings.TrimSpace(title) == "" {
        title = "Pilih Arsip ZIP Runtime atau adminer.php"
    }

    return wailsRuntime.OpenFileDialog(ctx, wailsRuntime.OpenDialogOptions{
        Title: title,
        Filters: []wailsRuntime.FileFilter{
            {DisplayName: "Paket Runtime & Adminer (*.zip, *.php)", Pattern: "*.zip;*.php"},
        },
    })
}

// SaveSQLFileDialog membuka dialog native Windows untuk menentukan lokasi simpan ekspor .sql.
func (a *App) SaveSQLFileDialog(defaultFilename string) (string, error) {
    ctx, err := a.wailsContext()
    if err != nil {
        return "", err
    }
    if strings.TrimSpace(defaultFilename) == "" {
        defaultFilename = "backup.sql"
    }
    if !strings.HasSuffix(strings.ToLower(defaultFilename), ".sql") {
        defaultFilename += ".sql"
    }

    return wailsRuntime.SaveFileDialog(ctx, wailsRuntime.SaveDialogOptions{
        Title:           "Simpan Ekspor Database SQL",
        DefaultFilename: defaultFilename,
        Filters: []wailsRuntime.FileFilter{
            {DisplayName: "File SQL (*.sql)", Pattern: "*.sql"},
        },
    })
}

// AddProject mendaftarkan folder proyek baru, mencetak vhost Nginx, reload Nginx bila aktif,
// lalu mencoba memperbarui file hosts Windows.
func (a *App) AddProject(rootPath string, customDomain string) (ProjectSyncResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ProjectSyncResult{}, err
    }

    project, err := s.registry.Add(rootPath, customDomain)
    if err != nil {
        return ProjectSyncResult{}, err
    }

    result := a.syncVHostsAndHosts(s.registry, s.vhostGen, s.nginx, s.paths, s.runHosts, s.mailpit)
    result.Project = &project
    return result, nil
}

// AddProxyProject mendaftarkan proyek reverse proxy loopback (*.test -> 127.0.0.1:<proxyPort>),
// mencetak vhost Nginx, reload Nginx bila aktif, lalu menyinkronkan file hosts Windows.
func (a *App) AddProxyProject(rootPath string, customDomain string, proxyPort int) (ProjectSyncResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ProjectSyncResult{}, err
    }
    if s.registry == nil || s.vhostGen == nil {
        return ProjectSyncResult{}, errors.New("registry proyek atau generator vhost belum siap")
    }

    proj, err := s.registry.AddProxy(rootPath, customDomain, proxyPort, s.cfg.Ports.HTTP, s.cfg.Ports.HTTPS)
    if err != nil {
        return ProjectSyncResult{}, err
    }

    result := a.syncVHostsAndHosts(s.registry, s.vhostGen, s.nginx, s.paths, s.runHosts, s.mailpit)
    result.Project = &proj
    return result, nil
}

// UpdateProjectProxyPort memperbarui port upstream loopback proyek reverse proxy,
// menjalankan pra-validasi nginx -t, reload jika Nginx aktif, dan rollback otomatis jika gagal.
func (a *App) UpdateProjectProxyPort(projectID string, proxyPort int) ActionResult {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }
    if s.registry == nil || s.vhostGen == nil {
        return ActionResult{Success: false, Message: "Registry proyek atau generator vhost belum siap"}
    }

    trimmedID := strings.TrimSpace(projectID)
    if trimmedID == "" {
        return ActionResult{Success: false, Message: "ID proyek tidak boleh kosong"}
    }

    proj, ok := s.registry.Get(trimmedID)
    if !ok {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek dengan ID %q tidak ditemukan", trimmedID)}
    }
    if !proj.IsProxy() {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek %s bukan proyek reverse proxy", proj.Domain)}
    }
    if err := config.ValidateProxyPort(proxyPort, s.cfg.Ports.HTTP, s.cfg.Ports.HTTPS); err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }
    if proj.ProxyPort == proxyPort {
        return ActionResult{
            Success: true,
            Message: fmt.Sprintf("Port upstream %s sudah mengarah ke 127.0.0.1:%d", proj.Domain, proxyPort),
            Data:    fmt.Sprintf("127.0.0.1:%d", proxyPort),
        }
    }

    prevAutoConfigs, err := s.vhostGen.SnapshotAutoConfigs()
    if err != nil {
        return ActionResult{Success: false, Message: fmt.Sprintf("Gagal mengambil snapshot vhost: %v", err)}
    }
    nginxConfPath := s.paths.NginxConfFile()
    prevNginxConf, prevNginxConfExists, err := readOptionalFile(nginxConfPath)
    if err != nil {
        return ActionResult{Success: false, Message: fmt.Sprintf("Gagal mengambil snapshot nginx.conf: %v", err)}
    }
    nginxConfTouched := false

    prevPort := proj.ProxyPort
    updated, err := s.registry.SetProxyPort(proj.ID, proxyPort, s.cfg.Ports.HTTP, s.cfg.Ports.HTTPS)
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }

    rollback := func(cause error) ActionResult {
        var warnings []string
        if _, rbPortErr := s.registry.SetProxyPort(proj.ID, prevPort, s.cfg.Ports.HTTP, s.cfg.Ports.HTTPS); rbPortErr != nil {
            warnings = append(warnings, fmt.Sprintf("rollback port registry gagal: %v", rbPortErr))
        }
        if rbVHostErr := s.vhostGen.RestoreAutoConfigs(prevAutoConfigs); rbVHostErr != nil {
            warnings = append(warnings, fmt.Sprintf("rollback vhost gagal: %v", rbVHostErr))
        }
        if nginxConfTouched {
            if rbConfErr := restoreOptionalFile(nginxConfPath, prevNginxConf, prevNginxConfExists); rbConfErr != nil {
                warnings = append(warnings, fmt.Sprintf("rollback nginx.conf gagal: %v", rbConfErr))
            }
        }
        msg := cause.Error()
        if len(warnings) > 0 {
            msg = fmt.Sprintf("%s | %s", msg, strings.Join(warnings, " | "))
        }
        return ActionResult{Success: false, Message: msg, Warnings: warnings}
    }

    projects := s.registry.List()
    if _, syncErr := s.vhostGen.SyncAll(projects); syncErr != nil {
        return rollback(fmt.Errorf("gagal menyinkronkan vhost Nginx: %w", syncErr))
    }

    // Pastikan map $connection_upgrade ada di nginx.conf sebelum pra-validasi nginx -t.
    if s.nginx != nil && (s.nginx.IsInstalled() || pathExists(nginxConfPath)) {
        nginxConfTouched = true
        if mapErr := s.nginx.EnsureWebSocketMap(); mapErr != nil {
            return rollback(fmt.Errorf("gagal memperbarui map WebSocket nginx.conf (perubahan port proxy dibatalkan otomatis): %w", mapErr))
        }
    }

    ctx := s.ctx
    if ctx == nil {
        ctx = context.Background()
    }
    if _, valErr := a.validateNginxBeforeReload(ctx, s); valErr != nil {
        return rollback(fmt.Errorf("pra-validasi nginx -t gagal (perubahan port proxy dibatalkan otomatis): %w", valErr))
    }

    if s.nginx != nil && s.nginx.Status().Running {
        if reloadErr := s.nginx.Reload(); reloadErr != nil {
            return rollback(fmt.Errorf("reload Nginx gagal (perubahan port proxy dibatalkan otomatis): %w", reloadErr))
        }
    }

    stoppedDev, stopDevErr := a.stopProjectDevServer(proj.ID)
    a.invalidateDevServerPresetCache(proj.RootPath)
    a.invalidateDiagnosticsCache()
    target := fmt.Sprintf("127.0.0.1:%d", updated.ProxyPort)
    msg := fmt.Sprintf("Upstream reverse proxy %s diperbarui ke %s", updated.Domain, target)
    var warnings []string
    if stopDevErr != nil {
        warnings = append(warnings, fmt.Sprintf("Gagal menghentikan Dev Server lama: %v", stopDevErr))
    } else if stoppedDev {
        msg += " (Dev Server dihentikan agar menyesuaikan port baru)"
    }
    return ActionResult{
        Success:  true,
        Message:  msg,
        Data:     target,
        Warnings: warnings,
    }
}

// RelocateProject memindahkan jalur folder proyek yang sudah terdaftar ke lokasi/drive baru.
func (a *App) RelocateProject(id string, newRootPath string) (ProjectSyncResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ProjectSyncResult{}, err
    }

    project, err := s.registry.Relocate(id, newRootPath)
    if err != nil {
        return ProjectSyncResult{}, err
    }

    _, _ = a.stopProjectQueueWorker(id)
    _, stopDevErr := a.stopProjectDevServer(id)
    a.invalidateDevServerPresetCache("")

    result := a.syncVHostsAndHosts(s.registry, s.vhostGen, s.nginx, s.paths, s.runHosts, s.mailpit)
    if stopDevErr != nil {
        note := fmt.Sprintf("Gagal menghentikan Dev Server lama: %v", stopDevErr)
        if result.Warning != "" {
            result.Warning += " | " + note
        } else {
            result.Warning = note
        }
    }
    result.Project = &project
    return result, nil
}

// RemoveProject menghentikan tunnel terkait jika ada, menghapus proyek dari Registry,
// membersihkan vhost auto, dan menyinkronkan hosts.
func (a *App) RemoveProject(id string) (ProjectSyncResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ProjectSyncResult{}, err
    }

    if s.shareMgr != nil {
        _ = s.shareMgr.Stop(id)
    }
    _, _ = a.stopProjectQueueWorker(id)
    _, stopDevErr := a.stopProjectDevServer(id)
    a.invalidateDevServerPresetCache("")

    removed, err := s.registry.Remove(id)
    if err != nil {
        return ProjectSyncResult{}, err
    }

    result := a.syncVHostsAndHosts(s.registry, s.vhostGen, s.nginx, s.paths, s.runHosts, s.mailpit)
    if stopDevErr != nil {
        note := fmt.Sprintf("Gagal menghentikan Dev Server lama: %v", stopDevErr)
        if result.Warning != "" {
            result.Warning += " | " + note
        } else {
            result.Warning = note
        }
    }
    result.Project = &removed
    return result, nil
}

// SyncAllVHostsAndHosts menyinkronkan ulang seluruh konfigurasi vhost Nginx dan file hosts.
func (a *App) SyncAllVHostsAndHosts() (ProjectSyncResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ProjectSyncResult{}, err
    }

    vhostGen := a.ensureMailpitVHostConfigLocked(s)
    return a.syncVHostsAndHosts(s.registry, vhostGen, s.nginx, s.paths, s.runHosts, s.mailpit), nil
}

// SyncProjectMailEnv memperbarui konfigurasi MAIL_* pada berkas .env proyek agar mengarah ke SMTP Mailpit lokal.
func (a *App) SyncProjectMailEnv(projectID string) ActionResult {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }
    if s.registry == nil {
        return ActionResult{Success: false, Message: "Registry proyek belum siap"}
    }

    trimmedID := strings.TrimSpace(projectID)
    if trimmedID == "" {
        return ActionResult{Success: false, Message: "ID proyek tidak boleh kosong"}
    }

    proj, ok := s.registry.Get(trimmedID)
    if !ok {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek dengan ID %q tidak ditemukan", trimmedID)}
    }
    if proj.IsProxy() {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek reverse proxy %s tidak menggunakan sinkronisasi MAIL_* .env PHP", proj.Domain)}
    }

    rootPath := strings.TrimSpace(proj.RootPath)
    if rootPath == "" {
        return ActionResult{Success: false, Message: fmt.Sprintf("Path root proyek %s kosong", proj.Name)}
    }
    info, statErr := os.Stat(rootPath)
    if statErr != nil || !info.IsDir() {
        return ActionResult{Success: false, Message: fmt.Sprintf("Folder proyek %s tidak ditemukan di %s", proj.Name, rootPath)}
    }

    smtpPort := s.cfg.MailpitSMTPPort
    if smtpPort <= 0 {
        smtpPort = config.DefaultMailpitSMTPPort
    }

    envPath := filepath.Join(rootPath, ".env")
    if err := project.PatchProjectMailEnv(envPath, smtpPort); err != nil {
        return ActionResult{Success: false, Message: fmt.Sprintf("Gagal menyinkronkan .env proyek %s: %v", proj.Name, err)}
    }

    return ActionResult{
        Success: true,
        Message: fmt.Sprintf("Konfigurasi MAIL_* di %s disinkronkan ke 127.0.0.1:%d", envPath, smtpPort),
    }
}

const createNewConsoleFlag uint32 = 0x00000010

// OpenProjectTerminal membuka jendela PowerShell terisolasi di folder proyek dengan versi PHP proyek
// (dan Composer jika tersedia) di-prepend ke $env:PATH sesi tanpa mengubah PATH global Windows.
func (a *App) OpenProjectTerminal(projectID string) ActionResult {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }
    if s.registry == nil {
        return ActionResult{Success: false, Message: "Registry proyek belum siap"}
    }

    trimmedID := strings.TrimSpace(projectID)
    if trimmedID == "" {
        return ActionResult{Success: false, Message: "ID proyek tidak boleh kosong"}
    }

    proj, ok := s.registry.Get(trimmedID)
    if !ok {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek dengan ID %q tidak ditemukan", trimmedID)}
    }

    absRoot, err := validateProjectRootDir(proj.RootPath, proj.Name)
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }

    if proj.IsProxy() {
        launchFn := s.launchTerminalFn
        if launchFn == nil {
            launchFn = defaultLaunchProjectTerminal
        }
        if err := launchFn(absRoot, nil); err != nil {
            return ActionResult{Success: false, Message: fmt.Sprintf("Gagal membuka terminal proyek %s: %v", proj.Name, err)}
        }
        return ActionResult{
            Success: true,
            Message: fmt.Sprintf("Terminal PowerShell dibuka di %s", absRoot),
        }
    }

    phpBinDir, err := resolveProjectPHPBinDir(&s, proj.ID)
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }

    prependedPaths := []string{phpBinDir}
    composerDir := filepath.Clean(filepath.Join(s.paths.BinDir, "composer"))
    if hasComposerRuntimeBinary(composerDir) {
        prependedPaths = append(prependedPaths, composerDir)
    }

    launchFn := s.launchTerminalFn
    if launchFn == nil {
        launchFn = defaultLaunchProjectTerminal
    }
    if err := launchFn(absRoot, prependedPaths); err != nil {
        return ActionResult{Success: false, Message: fmt.Sprintf("Gagal membuka terminal proyek %s: %v", proj.Name, err)}
    }

    return ActionResult{
        Success: true,
        Message: fmt.Sprintf("Terminal PowerShell dibuka di %s (%s)", absRoot, filepath.Base(phpBinDir)),
    }
}

// SyncProjectFullEnv menyelaraskan APP_URL, blok DB_* (plus membuat database jika MySQL aktif),
// dan blok MAIL_* ke Mailpit secara aman tanpa menghapus kunci .env kustom pengguna.
func (a *App) SyncProjectFullEnv(projectID string) ActionResult {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }
    if s.registry == nil {
        return ActionResult{Success: false, Message: "Registry proyek belum siap"}
    }

    trimmedID := strings.TrimSpace(projectID)
    if trimmedID == "" {
        return ActionResult{Success: false, Message: "ID proyek tidak boleh kosong"}
    }

    proj, ok := s.registry.Get(trimmedID)
    if !ok {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek dengan ID %q tidak ditemukan", trimmedID)}
    }
    if proj.IsProxy() {
        return ActionResult{Success: false, Message: fmt.Sprintf("Proyek reverse proxy %s tidak menggunakan sinkronisasi .env PHP/Laravel", proj.Domain)}
    }

    absRoot, err := validateProjectRootDir(proj.RootPath, proj.Name)
    if err != nil {
        return ActionResult{Success: false, Message: err.Error()}
    }

    appURL := formatHTTPURL(proj.Domain, s.cfg.Ports.HTTP)
    if proj.SSLEnabled {
        appURL = formatHTTPSURL(proj.Domain, s.cfg.Ports.HTTPS)
    }

    mysqlPort := s.cfg.Ports.MySQL
    if mysqlPort <= 0 {
        mysqlPort = config.DefaultMySQLPort
    }
    smtpPort := s.cfg.MailpitSMTPPort
    if smtpPort <= 0 {
        smtpPort = config.DefaultMailpitSMTPPort
    }

    envPath := filepath.Join(absRoot, ".env")
    dbName, err := resolveProjectDatabaseName(envPath, proj)
    if err != nil {
        return ActionResult{Success: false, Message: fmt.Sprintf("Gagal memvalidasi DB_DATABASE proyek %s: %v", proj.Name, err)}
    }

    err = project.PatchProjectFullEnv(envPath, project.FullEnvParams{
        AppURL:       appURL,
        DBConnection: "mysql",
        DBHost:       "127.0.0.1",
        DBPort:       mysqlPort,
        DBDatabase:   dbName,
        DBUsername:   "root",
        DBPassword:   "",
        MailSMTPPort: smtpPort,
    })
    if err != nil {
        return ActionResult{Success: false, Message: fmt.Sprintf("Gagal menyinkronkan .env proyek %s: %v", proj.Name, err)}
    }

    mysqlRunning := false
    if s.mysqlRunningFn != nil {
        mysqlRunning = s.mysqlRunningFn(s)
    } else if s.mysql != nil {
        mysqlRunning = s.mysql.Status().Running
    }

    if !mysqlRunning {
        return ActionResult{
            Success: true,
            Message: fmt.Sprintf(
                ".env disinkronkan: APP_URL=%s · DB=%s (MySQL :%d sedang berhenti, database belum dibuat otomatis) · Mail=127.0.0.1:%d",
                appURL, dbName, mysqlPort, smtpPort,
            ),
            Warnings: []string{
                "MySQL sedang berhenti; nyalakan MySQL lalu jalankan Sync Full .env ulang jika database belum ada.",
            },
        }
    }

    baseCtx := s.ctx
    if baseCtx == nil {
        baseCtx = context.Background()
    }
    var dbErr error
    if s.createProjectDBFn != nil {
        dbErr = s.createProjectDBFn(baseCtx, s, dbName)
    } else if s.dbMgr == nil {
        dbErr = errors.New("manajer database MySQL belum siap")
    } else {
        dbErr = s.dbMgr.CreateDatabaseIfNotExists(baseCtx, dbName)
    }
    if dbErr != nil {
        return ActionResult{
            Success:  false,
            Message:  fmt.Sprintf(".env diperbarui, tetapi gagal menyiapkan database %s: %v", dbName, dbErr),
            Warnings: []string{dbErr.Error()},
        }
    }

    return ActionResult{
        Success: true,
        Message: fmt.Sprintf(
            ".env disinkronkan: APP_URL=%s · DB=%s (MySQL :%d siap) · Mail=127.0.0.1:%d",
            appURL, dbName, mysqlPort, smtpPort,
        ),
    }
}

func validateProjectRootDir(rootPath string, projectName string) (string, error) {
    trimmed := strings.TrimSpace(rootPath)
    if trimmed == "" {
        return "", fmt.Errorf("Path root proyek %s kosong", projectName)
    }
    absRoot, err := filepath.Abs(filepath.Clean(trimmed))
    if err != nil {
        return "", fmt.Errorf("Path root proyek %s tidak valid: %w", projectName, err)
    }
    info, statErr := os.Stat(absRoot)
    if statErr != nil || !info.IsDir() {
        return "", fmt.Errorf("Folder proyek %s tidak ditemukan di %s", projectName, absRoot)
    }
    return absRoot, nil
}

func resolveProjectPHPBinDir(s *appSnapshot, projectIDOrDomain string) (string, error) {
    if s == nil {
        return "", errors.New("snapshot aplikasi tidak tersedia")
    }
    if s.registry == nil {
        return "", errors.New("registry proyek belum siap")
    }

    key := strings.TrimSpace(projectIDOrDomain)
    if key == "" {
        return "", errors.New("identitas proyek tidak boleh kosong")
    }

    proj, ok := s.registry.Get(key)
    if !ok {
        proj, ok = s.registry.FindByDomain(key)
    }
    if !ok {
        return "", fmt.Errorf("proyek %q tidak ditemukan", key)
    }

    reqVer := vhost.NormalizeProjectPHPVersion(proj.PHPVersion)
    if reqVer != vhost.PHPVersionGlobal {
        if !runtimecontrol.IsSafePHPVersionID(reqVer) || strings.Contains(reqVer, "..") || strings.ContainsAny(reqVer, `/\`) {
            return "", fmt.Errorf("versi PHP proyek %q tidak valid", proj.PHPVersion)
        }
    }

    versions, _ := discoverPHPVersionsForSnapshot(*s)
    verInfo, err := runtimecontrol.ResolvePHPVersion(versions, reqVer)
    if err != nil {
        return "", fmt.Errorf("biner PHP proyek (%s) belum terpasang: %w", reqVer, err)
    }

    rawDir := strings.TrimSpace(verInfo.Dir)
    if rawDir == "" {
        return "", fmt.Errorf("direktori biner PHP %s kosong", verInfo.ID)
    }
    cleanDir, err := filepath.Abs(filepath.Clean(rawDir))
    if err != nil {
        return "", fmt.Errorf("direktori biner PHP %s tidak valid: %w", verInfo.ID, err)
    }

    if !isAllowedPHPDir(*s, cleanDir) {
        return "", fmt.Errorf("direktori biner PHP %q berada di luar runtime HavenAMP", cleanDir)
    }

    dirInfo, err := os.Stat(cleanDir)
    if err != nil || !dirInfo.IsDir() {
        return "", fmt.Errorf("direktori biner PHP %s tidak ditemukan di %s", verInfo.ID, cleanDir)
    }

    phpExe := filepath.Join(cleanDir, "php.exe")
    if filepath.Dir(phpExe) != cleanDir {
        return "", fmt.Errorf("jalur php.exe %q tidak valid", phpExe)
    }
    exeInfo, err := os.Stat(phpExe)
    if err != nil || exeInfo.IsDir() {
        return "", fmt.Errorf("php.exe tidak ditemukan di %s", cleanDir)
    }

    return cleanDir, nil
}

func isAllowedPHPDir(s appSnapshot, cleanDir string) bool {
    runtimeRoot := strings.TrimSpace(s.paths.Root)
    if runtimeRoot != "" {
        if absRoot, err := filepath.Abs(filepath.Clean(runtimeRoot)); err == nil {
            if rel, relErr := filepath.Rel(absRoot, cleanDir); relErr == nil {
                if !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
                    return true
                }
            }
        }
    }

    for _, configured := range s.cfg.PHPVersionDirs {
        trimmed := strings.TrimSpace(configured)
        if trimmed == "" {
            continue
        }
        if absCfg, err := filepath.Abs(filepath.Clean(trimmed)); err == nil {
            if strings.EqualFold(absCfg, cleanDir) {
                return true
            }
        }
    }
    return false
}

func hasComposerRuntimeBinary(composerDir string) bool {
    info, err := os.Stat(composerDir)
    if err != nil || !info.IsDir() {
        return false
    }
    for _, name := range []string{"composer.bat", "composer.cmd", "composer.exe", "composer.phar"} {
        if fInfo, err := os.Stat(filepath.Join(composerDir, name)); err == nil && !fInfo.IsDir() {
            return true
        }
    }
    return false
}

func buildIsolatedPowerShellCommand(prependedPaths []string) (string, error) {
    seen := make(map[string]struct{}, len(prependedPaths))
    cleaned := make([]string, 0, len(prependedPaths))
    for _, raw := range prependedPaths {
        if strings.ContainsAny(raw, "\r\n\x00") {
            return "", errors.New("path environment terminal tidak boleh mengandung karakter kontrol")
        }
        trimmed := strings.TrimSpace(raw)
        if trimmed == "" {
            continue
        }
        norm := filepath.Clean(trimmed)
        key := strings.ToLower(norm)
        if _, exists := seen[key]; exists {
            continue
        }
        seen[key] = struct{}{}
        cleaned = append(cleaned, norm)
    }
    if len(cleaned) == 0 {
        return "", errors.New("daftar path PHP untuk sesi terminal kosong")
    }

    prefix := strings.Join(cleaned, ";")
    return fmt.Sprintf("$env:PATH = %s + ';' + $env:PATH; & php -v", psSingleQuote(prefix)), nil
}

func psSingleQuote(s string) string {
    return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func defaultLaunchProjectTerminal(projectDir string, prependedPaths []string) error {
    absDir, err := filepath.Abs(filepath.Clean(strings.TrimSpace(projectDir)))
    if err != nil {
        return fmt.Errorf("jalur folder proyek tidak valid: %w", err)
    }
    if strings.HasPrefix(absDir, "-") {
        return fmt.Errorf("jalur folder proyek tidak valid: %q", absDir)
    }
    info, err := os.Stat(absDir)
    if err != nil || !info.IsDir() {
        return fmt.Errorf("folder proyek tidak ditemukan di %s", absDir)
    }

    shellExe := core.WindowsPowerShellExe()
    if pwshPath, lookErr := exec.LookPath("pwsh.exe"); lookErr == nil && strings.TrimSpace(pwshPath) != "" {
        shellExe = pwshPath
    }

    var cmd *exec.Cmd
    if len(prependedPaths) == 0 {
        cmd = exec.Command(shellExe, "-NoExit")
    } else {
        psCmd, err := buildIsolatedPowerShellCommand(prependedPaths)
        if err != nil {
            return err
        }
        cmd = exec.Command(shellExe, "-NoExit", "-Command", psCmd)
    }
    cmd.Dir = absDir
    cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsoleFlag}
    if err := cmd.Start(); err != nil {
        return err
    }
    go func() {
        _ = cmd.Wait()
    }()
    return nil
}

func resolveProjectDatabaseName(envPath string, proj vhost.Project) (string, error) {
    existing, found, err := project.ReadEnvKey(envPath, "DB_DATABASE")
    if err != nil {
        return "", err
    }
    trimmed := strings.TrimSpace(existing)
    if found && trimmed != "" && !strings.EqualFold(trimmed, "laravel") {
        if err := db.ValidateDatabaseName(trimmed); err != nil {
            return "", err
        }
        return trimmed, nil
    }
    return deriveProjectDatabaseName(proj.Domain, proj.Name)
}

func deriveProjectDatabaseName(domain string, name string) (string, error) {
    base := strings.TrimSpace(domain)
    if base != "" {
        base = strings.TrimSuffix(strings.ToLower(base), ".test")
    } else {
        base = strings.ToLower(strings.TrimSpace(name))
    }

    var b strings.Builder
    b.Grow(len(base))
    prevUnderscore := false
    for _, r := range base {
        if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
            b.WriteRune(r)
            prevUnderscore = false
        } else if !prevUnderscore {
            b.WriteByte('_')
            prevUnderscore = true
        }
    }

    slug := strings.Trim(b.String(), "_")
    if len(slug) > 64 {
        slug = strings.Trim(slug[:64], "_")
    }
    if slug == "" {
        slug = "app_db"
    }

    if db.ValidateDatabaseName(slug) != nil {
        if len(slug) > 61 {
            slug = strings.Trim(slug[:61], "_")
        }
        slug += "_db"
    }
    if err := db.ValidateDatabaseName(slug); err != nil {
        return "", err
    }
    return slug, nil
}

// OpenProjectInBrowser membuka domain proyek di browser default Windows dengan skema HTTP atau HTTPS.
func (a *App) OpenProjectInBrowser(domain string) error {
    if err := vhost.ValidateDomain(domain); err != nil {
        return err
    }

    a.stateMu.RLock()
    httpPort := a.cfg.Ports.HTTP
    httpsPort := a.cfg.Ports.HTTPS
    ctx := a.ctx
    registry := a.registry
    a.stateMu.RUnlock()

    sslEnabled := false
    if registry != nil {
        if project, found := registry.FindByDomain(domain); found {
            sslEnabled = project.SSLEnabled
        }
    }

    var url string
    if sslEnabled {
        url = fmt.Sprintf("https://%s", domain)
        if httpsPort != 443 && httpsPort > 0 {
            url = fmt.Sprintf("https://%s:%d", domain, httpsPort)
        }
    } else {
        url = fmt.Sprintf("http://%s", domain)
        if httpPort != 80 && httpPort > 0 {
            url = fmt.Sprintf("http://%s:%d", domain, httpPort)
        }
    }

    return openURL(ctx, url)
}

// OpenAdminer memastikan peluncur lokal & vhost db.test siap, menyinkronkan file hosts
// hanya jika db.test belum terdaftar, lalu membuka http://db.test di browser.
func (a *App) OpenAdminer() (ActionResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return ActionResult{}, err
    }
    paths, registry, vhostGen, nginx, php, mysql, httpPort, ctx, runHosts := s.paths, s.registry, s.vhostGen, s.nginx, s.php, s.mysql, s.cfg.Ports.HTTP, s.ctx, s.runHosts

    adminerDir := adminerDirForPaths(paths)
    if !vhost.HasAdminerBinary(adminerDir) {
        return ActionResult{}, fmt.Errorf("file adminer.php tidak ditemukan di %s", adminerDir)
    }

    syncRes := syncVHosts(registry, vhostGen, nginx, true)
    warnings := make([]string, 0)
    if syncRes.Warning != "" {
        warnings = append(warnings, syncRes.Warning)
    }

    mysqlStartedOnDemand := false
    if mysql != nil && !mysql.Status().Running {
        if !mysql.IsInstalled() {
            warnings = append(warnings, "MySQL belum terpasang; pasang modul MySQL agar http://db.test dapat terhubung ke database")
        } else if err := mysql.Start(); err != nil {
            a.emitPortConflictIfAny(err)
            warnings = append(warnings, fmt.Sprintf("Gagal menyalakan MySQL secara on-demand: %v", err))
        } else {
            mysqlStartedOnDemand = true
            a.refreshTrayTooltip()
        }
    }

    if !nginx.Status().Running || !php.Status().Running {
        warnings = append(warnings, "Pastikan layanan Nginx dan PHP sedang aktif agar http://db.test dapat diakses")
    }

    needHostsSync := !vhost.HasManagedDomain(vhost.DefaultWindowsHostsPath, vhost.DefaultAdminerDomain)
    helperPath := a.cachedHostsHelperPath(paths.BinDir)
    domains := collectManagedDomains(registry, paths, s.mailpit)

    if needHostsSync {
        if helperPath == "" {
            warnings = append(warnings, "havenamp-hosts.exe tidak ditemukan; tambahkan 127.0.0.1 db.test secara manual atau bangun ulang helper")
        } else {
            if runHosts == nil {
                runHosts = vhost.RunHostsHelperElevated
            }
            uacCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
            err := runHosts(uacCtx, helperPath, paths.TmpDir, domains)
            cancel()
            if err != nil {
                if errors.Is(err, vhost.ErrUACCancelled) {
                    warnings = append(warnings, "Elevasi UAC dibatalkan; domain db.test belum terdaftar di file hosts")
                } else {
                    warnings = append(warnings, fmt.Sprintf("Gagal mendaftarkan db.test ke hosts: %v", err))
                }
            }
        }
    }

    url := formatHTTPURL(vhost.DefaultAdminerDomain, httpPort)
    if err := a.launchURL(ctx, url); err != nil {
        return ActionResult{}, err
    }

    msg := fmt.Sprintf("Membuka Adminer di %s", url)
    if mysqlStartedOnDemand {
        msg = fmt.Sprintf("Membuka Adminer di %s (MySQL dinyalakan otomatis)", url)
    }

    return ActionResult{
        Success:  len(warnings) == 0,
        Message:  msg,
        Warnings: warnings,
    }, nil
}

func adminerDirForPaths(paths drivers.RuntimePaths) string {
    return filepath.Join(paths.BinDir, "adminer")
}

func collectManagedDomains(registry *vhost.Registry, paths drivers.RuntimePaths, mailpit drivers.ServiceDriver) []string {
    domains := registry.Domains()
    if vhost.HasAdminerBinary(adminerDirForPaths(paths)) {
        domains = append(domains, vhost.DefaultAdminerDomain)
    }
    if mailpit != nil && mailpit.IsInstalled() {
        domains = append(domains, vhost.DefaultMailpitDomain)
    }
    return domains
}

func syncVHostsOnly(registry *vhost.Registry, vhostGen *vhost.NginxGenerator, nginx *drivers.NginxDriver) ProjectSyncResult {
    return syncVHosts(registry, vhostGen, nginx, false)
}

func syncVHosts(registry *vhost.Registry, vhostGen *vhost.NginxGenerator, nginx *drivers.NginxDriver, reloadOnlyIfChanged bool) ProjectSyncResult {
    projects := registry.List()
    warnings := make([]string, 0)
    reloaded := false

    changed, err := vhostGen.SyncAll(projects)
    if err != nil {
        warnings = append(warnings, fmt.Sprintf("Generator vhost Nginx gagal: %v", err))
    } else if (!reloadOnlyIfChanged || changed) && nginx.Status().Running {
        if err := nginx.EnsureWebSocketMap(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Perbarui map WebSocket nginx.conf gagal: %v", err))
        } else if err := nginx.Reload(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Reload Nginx gagal: %v", err))
        } else {
            reloaded = true
        }
    }

    return ProjectSyncResult{
        Projects:    projects,
        HostsSynced: true,
        NginxReload: reloaded,
        Warning:     strings.Join(warnings, " | "),
    }
}

func (a *App) syncVHostsAndHosts(
    registry *vhost.Registry,
    vhostGen *vhost.NginxGenerator,
    nginx *drivers.NginxDriver,
    paths drivers.RuntimePaths,
    runHosts func(ctx context.Context, helperExePath string, tmpDir string, domains []string) error,
    mailpit drivers.ServiceDriver,
) ProjectSyncResult {
    result := syncVHostsOnly(registry, vhostGen, nginx)
    result.HostsSynced = false

    warnings := make([]string, 0, 2)
    if result.Warning != "" {
        warnings = append(warnings, result.Warning)
    }

    helperPath := a.cachedHostsHelperPath(paths.BinDir)
    if helperPath == "" {
        warnings = append(warnings, "havenamp-hosts.exe belum tersedia; vhost Nginx tersimpan namun file hosts belum diperbarui")
    } else {
        if runHosts == nil {
            runHosts = vhost.RunHostsHelperElevated
        }
        ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
        err := runHosts(ctx, helperPath, paths.TmpDir, collectManagedDomains(registry, paths, mailpit))
        cancel()

        if err == nil {
            result.HostsSynced = true
        } else if errors.Is(err, vhost.ErrUACCancelled) {
            warnings = append(warnings, "Elevasi UAC dibatalkan; klik Sinkronkan Hosts nanti untuk memperbarui domain")
        } else {
            warnings = append(warnings, fmt.Sprintf("Sinkronisasi file hosts gagal: %v", err))
        }
    }

    result.Warning = strings.Join(warnings, " | ")
    a.invalidateDiagnosticsCache()
    return result
}

func formatHTTPURL(domain string, httpPort int) string {
    if httpPort > 0 && httpPort != 80 {
        return fmt.Sprintf("http://%s:%d", domain, httpPort)
    }
    return fmt.Sprintf("http://%s", domain)
}

func formatHTTPSURL(domain string, httpsPort int) string {
    if httpsPort > 0 && httpsPort != 443 {
        return fmt.Sprintf("https://%s:%d", domain, httpsPort)
    }
    return fmt.Sprintf("https://%s", domain)
}

func (a *App) launchURL(ctx context.Context, url string) error {
    a.stateMu.RLock()
    fn := a.openURLFn
    a.stateMu.RUnlock()
    if fn != nil {
        return fn(ctx, url)
    }
    return openURL(ctx, url)
}

func openURL(ctx context.Context, url string) error {
    if ctx != nil {
        wailsRuntime.BrowserOpenURL(ctx, url)
        return nil
    }
    cmd := exec.Command(core.System32Exe("rundll32.exe"), "url.dll,FileProtocolHandler", url)
    if err := cmd.Start(); err != nil {
        return err
    }
    go func() {
        _ = cmd.Wait()
    }()
    return nil
}

// IsRootCATrusted mengembalikan status apakah Root CA HavenAMP sudah dipercaya oleh store Windows.
func (a *App) IsRootCATrusted() bool {
    a.stateMu.RLock()
    if a.initErr != nil || a.sslMgr == nil {
        a.stateMu.RUnlock()
        return false
    }
    sslMgr := a.sslMgr
    a.stateMu.RUnlock()

    return sslMgr.IsRootCATrusted()
}
