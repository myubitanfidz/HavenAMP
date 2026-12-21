//go:build windows

package main

import (
    "fmt"
    "os"
    "path/filepath"
    "strings"

    "havenamp/internal/config"
    "havenamp/internal/drivers"
    "havenamp/internal/setup"
    "havenamp/internal/sys"
)

// SettingsPayload membawa nilai pengaturan yang dikirim dari formulir halaman Pengaturan.
type SettingsPayload struct {
    HTTPPort            int    `json:"httpPort"`
    HTTPSPort           int    `json:"httpsPort"`
    MySQLPort           int    `json:"mysqlPort"`
    PHPCGIBasePort      int    `json:"phpCgiBasePort"`
    PHPPoolWorkers      int    `json:"phpPoolWorkers"`
    MemoryProfile       string `json:"memoryProfile,omitempty"`
    SyncUserPath        bool   `json:"syncUserPath"`
    MinimizeToTray      bool   `json:"minimizeToTray"`
    StartMinimized      bool   `json:"startMinimized,omitempty"`
    AutoStartServices   bool   `json:"autoStartServices,omitempty"`
    SkipMySQLOnStartAll bool   `json:"skipMysqlOnStartAll,omitempty"`
    MailpitSMTPPort     int    `json:"mailpitSmtpPort,omitempty"`
    MailpitHTTPPort     int    `json:"mailpitHttpPort,omitempty"`
    MailpitStorageMode  string `json:"mailpitStorageMode,omitempty"`
    MailpitMaxMessages  int    `json:"mailpitMaxMessages,omitempty"`
}

// SettingsResult merangkum konfigurasi tersimpan beserta layanan yang direstart otomatis.
type SettingsResult struct {
    Config     config.AppConfig `json:"config"`
    Restarted  []string         `json:"restarted,omitempty"`
    Warnings   []string         `json:"warnings,omitempty"`
    PathSynced bool             `json:"pathSynced"`
}

// GetSettings mengembalikan konfigurasi aplikasi aktif saat ini.
func (a *App) GetSettings() (config.AppConfig, error) {
    s, err := a.snapshot()
    if err != nil {
        return config.AppConfig{}, err
    }
    return s.cfg, nil
}

// UpdateSettings memvalidasi perubahan port dan worker, menyimpan ke app.json,
// mencetak ulang file konfigurasi terdampak, dan merestart layanan terkait jika aktif.
func (a *App) UpdateSettings(input SettingsPayload) (SettingsResult, error) {
    a.opMu.Lock()
    defer a.opMu.Unlock()

    s, err := a.snapshot()
    if err != nil {
        return SettingsResult{}, err
    }
    nextCfg := s.cfg

    nextCfg.Version = config.CurrentSchemaVersion
    nextCfg.Ports = config.PortsConfig{
        HTTP:       input.HTTPPort,
        HTTPS:      input.HTTPSPort,
        MySQL:      input.MySQLPort,
        PHPCGIBase: input.PHPCGIBasePort,
    }
    nextCfg.PHPPoolWorkers = input.PHPPoolWorkers
    if trimmedProfile := strings.TrimSpace(input.MemoryProfile); trimmedProfile != "" {
        nextCfg.MemoryProfile = strings.ToLower(trimmedProfile)
    }
    nextCfg.SyncUserPath = input.SyncUserPath
    nextCfg.MinimizeToTray = input.MinimizeToTray
    nextCfg.StartMinimized = input.StartMinimized
    nextCfg.AutoStartServices = input.AutoStartServices
    nextCfg.SkipMySQLOnStartAll = input.SkipMySQLOnStartAll
    if input.MailpitSMTPPort != 0 {
        nextCfg.MailpitSMTPPort = input.MailpitSMTPPort
    }
    if input.MailpitHTTPPort != 0 {
        nextCfg.MailpitHTTPPort = input.MailpitHTTPPort
    }
    if trimmedMode := strings.TrimSpace(input.MailpitStorageMode); trimmedMode != "" {
        nextCfg.MailpitStorageMode = strings.ToLower(trimmedMode)
    }
    if input.MailpitMaxMessages != 0 {
        nextCfg.MailpitMaxMessages = input.MailpitMaxMessages
    }

    return a.applyConfigUpdateLocked(nextCfg, false)
}

func (a *App) applyConfigUpdateLocked(nextCfg config.AppConfig, forceStartChanged bool) (SettingsResult, error) {
    s, err := a.snapshot()
    if err != nil {
        return SettingsResult{}, err
    }
    prevCfg, paths, prevNginx, prevPHP, prevPHPPools, prevMySQL, prevMailpit, registry := s.cfg, s.paths, s.nginx, s.php, s.phpPools, s.mysql, s.mailpit, s.registry

    if err := config.Validate(nextCfg); err != nil {
        return SettingsResult{}, err
    }
    if registry != nil {
        for _, p := range registry.List() {
            if !p.IsProxy() || p.ProxyPort <= 0 {
                continue
            }
            if p.ProxyPort == nextCfg.Ports.HTTP || p.ProxyPort == nextCfg.Ports.HTTPS {
                return SettingsResult{}, fmt.Errorf("port Nginx bentrok dengan proyek reverse proxy %s: %w", p.Domain, config.ValidateProxyPort(p.ProxyPort, nextCfg.Ports.HTTP, nextCfg.Ports.HTTPS))
            }
        }
    }

    prevProfile := normalizeMemoryProfileValue(prevCfg.MemoryProfile)
    nextCfg.MemoryProfile = normalizeMemoryProfileValue(nextCfg.MemoryProfile)
    profileChanged := prevProfile != nextCfg.MemoryProfile

    prevMailpitMode := normalizeMailpitStorageModeValue(prevCfg.MailpitStorageMode)
    nextCfg.MailpitStorageMode = normalizeMailpitStorageModeValue(nextCfg.MailpitStorageMode)

    phpChanged := prevCfg.Ports.PHPCGIBase != nextCfg.Ports.PHPCGIBase ||
        prevCfg.PHPPoolWorkers != nextCfg.PHPPoolWorkers ||
        profileChanged
    httpOrHTTPSChanged := prevCfg.Ports.HTTP != nextCfg.Ports.HTTP ||
        prevCfg.Ports.HTTPS != nextCfg.Ports.HTTPS
    nginxChanged := httpOrHTTPSChanged || phpChanged
    mysqlChanged := prevCfg.Ports.MySQL != nextCfg.Ports.MySQL ||
        profileChanged
    mailpitChanged := prevCfg.MailpitSMTPPort != nextCfg.MailpitSMTPPort ||
        prevCfg.MailpitHTTPPort != nextCfg.MailpitHTTPPort ||
        prevMailpitMode != nextCfg.MailpitStorageMode ||
        prevCfg.MailpitMaxMessages != nextCfg.MailpitMaxMessages
    pathToggleChanged := prevCfg.SyncUserPath != nextCfg.SyncUserPath

    nginxWasRunning := prevNginx != nil && prevNginx.Status().Running
    phpWasRunning := isAnyPHPActive(s)
    mysqlWasRunning := prevMySQL != nil && prevMySQL.Status().Running
    mailpitWasRunning := prevMailpit != nil && prevMailpit.Status().Running

    restartNginx := nginxChanged && (nginxWasRunning || forceStartChanged)
    restartPHP := phpChanged && phpWasRunning
    restartMySQL := mysqlChanged && (mysqlWasRunning || forceStartChanged)
    restartMailpit := mailpitChanged && mailpitWasRunning

    warnings := make([]string, 0)
    if httpOrHTTPSChanged && registry != nil {
        for _, p := range registry.List() {
            if p.LANAccess {
                warnings = append(warnings, fmt.Sprintf("Port HTTP/HTTPS berubah ke %d/%d: sinkronkan ulang aturan Windows Firewall LAN agar akses LAN tetap berjalan.", nextCfg.Ports.HTTP, nextCfg.Ports.HTTPS))
                break
            }
        }
    }
    if nginxChanged && nginxWasRunning {
        if err := prevNginx.Stop(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Stop Nginx: %v", err))
        }
    }
    if phpChanged {
        if prevPHPPools != nil {
            if err := prevPHPPools.StopAll(); err != nil {
                warnings = append(warnings, fmt.Sprintf("Stop PHP Pool: %v", err))
            }
        }
        if prevPHP != nil {
            if err := prevPHP.Stop(); err != nil {
                warnings = append(warnings, fmt.Sprintf("Stop PHP Pool: %v", err))
            }
        }
    }
    if mysqlChanged && mysqlWasRunning {
        if err := prevMySQL.Stop(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Stop MySQL: %v", err))
        }
    }
    if mailpitChanged && mailpitWasRunning {
        if err := prevMailpit.Stop(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Stop Mailpit: %v", err))
        }
    }

    var nextMailpit drivers.ServiceDriver
    if mailpitChanged || prevMailpit == nil {
        nextMailpit = newMailpitDriver(s.pm, paths, nextCfg)
    }

    prepared, err := a.preparePHPState(nextCfg, nextMailpit)
    if err != nil {
        return SettingsResult{}, err
    }

    cfgPath := filepath.Join(paths.Root, "config", "app.json")
    if err := config.Save(cfgPath, prepared.cfg); err != nil {
        return SettingsResult{}, err
    }

    a.stateMu.Lock()
    a.applyPreparedPHPStateLocked(prepared)
    if nextMailpit != nil {
        a.mailpit = nextMailpit
    }
    nginx := a.nginx
    php := a.php
    mysql := a.mysql
    mailpit := a.mailpit
    vhostGen := a.vhostGen
    a.stateMu.Unlock()
    if a.versionCache != nil {
        a.versionCache.Reset()
    }
    a.invalidateLANFirewallCache()
    a.invalidateDiagnosticsCache()

    if nginxChanged {
        if nginx.IsInstalled() || pathExists(paths.NginxConfFile()) {
            if err := nginx.WriteConfig(); err != nil {
                warnings = append(warnings, fmt.Sprintf("Tulis ulang nginx.conf: %v", err))
            }
        }
        if _, err := vhostGen.SyncAll(registry.List()); err != nil {
            warnings = append(warnings, fmt.Sprintf("Sinkronisasi vhost Nginx: %v", err))
        }
    } else if prevCfg.MailpitHTTPPort != nextCfg.MailpitHTTPPort && mailpit != nil && mailpit.IsInstalled() {
        if syncRes := syncVHosts(registry, vhostGen, nginx, true); syncRes.Warning != "" {
            warnings = append(warnings, syncRes.Warning)
        }
    }

    if mysqlChanged {
        if mysql.IsInstalled() || pathExists(paths.MySQLConfFile()) {
            if err := mysql.WriteConfig(); err != nil {
                warnings = append(warnings, fmt.Sprintf("Tulis ulang my.ini: %v", err))
            }
        }
    }

    pathSynced := false
    if pathToggleChanged {
        if nextCfg.SyncUserPath {
            desired := make([]string, 0, 2)
            if php.IsInstalled() {
                desired = append(desired, paths.PHPCurrentDir())
            }
            if mysql.IsInstalled() {
                desired = append(desired, filepath.Join(paths.MySQLDir(), "bin"))
            }
            if len(desired) > 0 {
                changed, err := sys.SyncUserPath(desired, paths.BinDir)
                if err != nil {
                    warnings = append(warnings, fmt.Sprintf("Sinkronisasi User PATH: %v", err))
                } else {
                    pathSynced = changed
                }
            }
        } else {
            changed, err := sys.RemoveManagedUserPaths(paths.BinDir)
            if err != nil {
                warnings = append(warnings, fmt.Sprintf("Hapus User PATH HavenAMP: %v", err))
            } else {
                pathSynced = changed
            }
        }
    }

    restarted := make([]string, 0, 4)
    if restartPHP {
        if updatedSnap, snapErr := a.snapshot(); snapErr == nil {
            if err := startPHPPoolsForSnapshot(updatedSnap); err != nil {
                warnings = append(warnings, fmt.Sprintf("Start ulang PHP Pool gagal: %v", err))
            } else {
                restarted = append(restarted, "PHP FastCGI Pool")
            }
        }
    }
    if restartNginx && nginx.IsInstalled() {
        if err := nginx.Start(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Start ulang Nginx gagal: %v", err))
        } else {
            restarted = append(restarted, "Nginx")
        }
    }
    if restartMySQL && mysql.IsInstalled() {
        if err := mysql.Start(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Start ulang MySQL gagal: %v", err))
        } else {
            restarted = append(restarted, "MySQL")
        }
    }
    if restartMailpit && mailpit != nil && mailpit.IsInstalled() {
        if err := mailpit.Start(); err != nil {
            warnings = append(warnings, fmt.Sprintf("Start ulang Mailpit gagal: %v", err))
        } else {
            restarted = append(restarted, "Mailpit")
        }
    }

    result := SettingsResult{
        Config:     nextCfg,
        Restarted:  restarted,
        Warnings:   warnings,
        PathSynced: pathSynced,
    }

    a.refreshTrayTooltip()
    return result, nil
}

// ResetDefaultSettings mengembalikan seluruh port dan preferensi ke standar v1.0.
func (a *App) ResetDefaultSettings() (SettingsResult, error) {
    def := config.DefaultAppConfig()
    return a.UpdateSettings(SettingsPayload{
        HTTPPort:            def.Ports.HTTP,
        HTTPSPort:           def.Ports.HTTPS,
        MySQLPort:           def.Ports.MySQL,
        PHPCGIBasePort:      def.Ports.PHPCGIBase,
        PHPPoolWorkers:      def.PHPPoolWorkers,
        MemoryProfile:       def.MemoryProfile,
        SyncUserPath:        def.SyncUserPath,
        MinimizeToTray:      def.MinimizeToTray,
        StartMinimized:      def.StartMinimized,
        AutoStartServices:   def.AutoStartServices,
        SkipMySQLOnStartAll: def.SkipMySQLOnStartAll,
        MailpitSMTPPort:     def.MailpitSMTPPort,
        MailpitHTTPPort:     def.MailpitHTTPPort,
        MailpitStorageMode:  def.MailpitStorageMode,
        MailpitMaxMessages:  def.MailpitMaxMessages,
    })
}

func normalizeMailpitStorageModeValue(mode string) string {
    if strings.EqualFold(strings.TrimSpace(mode), config.MailpitStorageEphemeral) {
        return config.MailpitStorageEphemeral
    }
    return config.MailpitStoragePersistent
}

func normalizeMemoryProfileValue(profile string) string {
    normalized := strings.ToLower(strings.TrimSpace(profile))
    if normalized == "" {
        return config.MemoryProfileBalanced
    }
    return normalized
}

// RunHealthCheck menjalankan audit menyeluruh atas kondisi runtime, konfigurasi, dan port.
func (a *App) RunHealthCheck() (setup.HealthReport, error) {
    s, err := a.snapshot()
    if err != nil {
        return setup.HealthReport{}, err
    }
    in := setup.HealthCheckInput{
        RuntimeRoot:  s.paths.Root,
        Config:       s.cfg,
        Nginx:        s.nginx,
        PHP:          s.php,
        MySQL:        s.mysql,
        SSLMgr:       s.sslMgr,
        VersionCache: s.versionCache,
        HelperPath:   a.cachedHostsHelperPath(s.paths.BinDir),
    }
    return setup.RunHealthCheck(in), nil
}

func pathExists(path string) bool {
    _, err := os.Stat(path)
    return err == nil
}