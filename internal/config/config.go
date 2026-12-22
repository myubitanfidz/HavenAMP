package config

import (
    "encoding/json"
    "errors"
    "fmt"
    "maps"
    "os"
    "path/filepath"
    "sort"
    "strings"

    "havenamp/internal/core"
    "havenamp/internal/sys"
)

// AppVersion menyimpan versi aplikasi HavenAMP (dapat di-override via -ldflags saat build).
var AppVersion = "1.14.0"

const (
    CurrentSchemaVersion = "1.0.0"
    DefaultHTTPPort      = 80
    DefaultHTTPSPort     = 443
    DefaultMySQLPort     = 3306
    DefaultPHPCGIBase    = 9001
    DefaultPHPWorkers    = 4

    MemoryProfileBalanced  = "balanced"
    MemoryProfileLow       = "low"
    LowMemoryMaxPHPWorkers = 2

    ProviderCloudflare = "cloudflare"
    ProviderNgrok      = "ngrok"

    ProjectTypePHP   = "php"
    ProjectTypeProxy = "proxy"

    MinValidPort  = 1
    MaxValidPort  = 65535
    MinPHPWorkers = 1
    MaxPHPWorkers = 16

    DefaultMailpitSMTPPort    = 1025
    DefaultMailpitHTTPPort    = 8025
    MailpitStoragePersistent  = "persistent"
    MailpitStorageEphemeral   = "ephemeral"
    DefaultMailpitMaxMessages = 500
    MaxMailpitMaxMessages     = 50000
)

// PortsConfig menyimpan daftar port TCP yang dipakai layanan inti HavenAMP.
type PortsConfig struct {
    HTTP       int `json:"http"`
    HTTPS      int `json:"https"`
    MySQL      int `json:"mysql"`
    PHPCGIBase int `json:"phpCgiBase"`
}

// AppConfig menyimpan preferensi global aplikasi pada runtime/config/app.json.
type AppConfig struct {
    Version           string      `json:"version"`
    FirstRunCompleted bool        `json:"firstRunCompleted"`
    ActiveWebServer   string      `json:"activeWebServer"`
    ActivePHPVersion  string            `json:"activePhpVersion"`
    PHPVersionPorts   map[string]int    `json:"phpVersionPorts,omitempty"`
    PHPVersionDirs    map[string]string `json:"phpVersionDirs,omitempty"`
    Ports             PortsConfig       `json:"ports"`
    PHPPoolWorkers    int         `json:"phpPoolWorkers"`
    MemoryProfile     string      `json:"memoryProfile,omitempty"`
    SyncUserPath        bool        `json:"syncUserPath"`
    MinimizeToTray      bool        `json:"minimizeToTray"`
    StartMinimized      bool        `json:"startMinimized,omitempty"`
    AutoStartServices   bool        `json:"autoStartServices,omitempty"`
    SkipMySQLOnStartAll bool        `json:"skipMysqlOnStartAll,omitempty"`
    ShareProvider       string      `json:"shareProvider"`
    MailpitSMTPPort     int         `json:"mailpitSmtpPort,omitempty"`
    MailpitHTTPPort     int         `json:"mailpitHttpPort,omitempty"`
    MailpitStorageMode  string      `json:"mailpitStorageMode,omitempty"`
    MailpitMaxMessages  int         `json:"mailpitMaxMessages,omitempty"`
    ActiveMobileTarget  string      `json:"activeMobileTarget,omitempty"`
    AndroidSDKPath      string      `json:"androidSdkPath,omitempty"`
    ScrcpyPath          string      `json:"scrcpyPath,omitempty"`
    ngrokAuthToken      string
}

// NgrokAuthToken mengembalikan authtoken ngrok yang hanya tersedia di sisi backend Go.
func (c AppConfig) NgrokAuthToken() string {
    return c.ngrokAuthToken
}

// SetNgrokAuthToken memperbarui authtoken ngrok secara internal tanpa mengeksposnya ke JSON Wails IPC.
func (c *AppConfig) SetNgrokAuthToken(token string) {
    c.ngrokAuthToken = strings.TrimSpace(token)
}

// HasNgrokAuthToken memeriksa apakah authtoken ngrok sudah tersimpan pada konfigurasi.
func (c AppConfig) HasNgrokAuthToken() bool {
    return strings.TrimSpace(c.ngrokAuthToken) != ""
}

// Clone mengembalikan salinan AppConfig dengan map PHPVersionPorts dan PHPVersionDirs yang terisolasi.
func (c AppConfig) Clone() AppConfig {
    out := c
    out.PHPVersionPorts = maps.Clone(c.PHPVersionPorts)
    out.PHPVersionDirs = maps.Clone(c.PHPVersionDirs)
    return out
}

type diskAppConfig struct {
    AppConfig
    NgrokAuthToken string `json:"ngrokAuthToken,omitempty"`
}

// DefaultAppConfig mengembalikan konfigurasi awal yang siap pakai tanpa ubah manual.
func DefaultAppConfig() AppConfig {
    return AppConfig{
        Version:           CurrentSchemaVersion,
        FirstRunCompleted: false,
        ActiveWebServer:   "nginx",
        ActivePHPVersion:  "",
        Ports: PortsConfig{
            HTTP:       DefaultHTTPPort,
            HTTPS:      DefaultHTTPSPort,
            MySQL:      DefaultMySQLPort,
            PHPCGIBase: DefaultPHPCGIBase,
        },
        PHPPoolWorkers: DefaultPHPWorkers,
        MemoryProfile:  MemoryProfileBalanced,
        SyncUserPath:       true,
        MinimizeToTray:     true,
        ShareProvider:      ProviderCloudflare,
        MailpitSMTPPort:    DefaultMailpitSMTPPort,
        MailpitHTTPPort:    DefaultMailpitHTTPPort,
        MailpitStorageMode: MailpitStoragePersistent,
        MailpitMaxMessages: DefaultMailpitMaxMessages,
    }
}

// Validate memastikan rentang port, jumlah worker PHP, dan keunikan seluruh port valid.
func Validate(cfg AppConfig) error {
    if err := validatePortRange("HTTP", cfg.Ports.HTTP); err != nil {
        return err
    }
    if err := validatePortRange("HTTPS", cfg.Ports.HTTPS); err != nil {
        return err
    }
    if err := validatePortRange("MySQL", cfg.Ports.MySQL); err != nil {
        return err
    }
    if err := validatePortRange("PHP-CGI awal", cfg.Ports.PHPCGIBase); err != nil {
        return err
    }
    if err := validatePortRange("Mailpit SMTP", cfg.MailpitSMTPPort); err != nil {
        return err
    }
    if err := validatePortRange("Mailpit HTTP", cfg.MailpitHTTPPort); err != nil {
        return err
    }

    if cfg.PHPPoolWorkers < MinPHPWorkers || cfg.PHPPoolWorkers > MaxPHPWorkers {
        return fmt.Errorf("jumlah worker PHP harus di antara %d sampai %d", MinPHPWorkers, MaxPHPWorkers)
    }

    lastPHPPort := cfg.Ports.PHPCGIBase + cfg.PHPPoolWorkers - 1
    if lastPHPPort > MaxValidPort {
        return fmt.Errorf("rentang port PHP-CGI (%d-%d) melebihi batas port %d", cfg.Ports.PHPCGIBase, lastPHPPort, MaxValidPort)
    }

    used := make(map[int]string, 5+cfg.PHPPoolWorkers)
    register := func(port int, owner string) error {
        if existing, clash := used[port]; clash {
            return fmt.Errorf("port %d bentrok antara %s dan %s", port, existing, owner)
        }
        used[port] = owner
        return nil
    }

    if err := register(cfg.Ports.HTTP, "HTTP"); err != nil {
        return err
    }
    if err := register(cfg.Ports.HTTPS, "HTTPS"); err != nil {
        return err
    }
    if err := register(cfg.Ports.MySQL, "MySQL"); err != nil {
        return err
    }
    for i := 0; i < cfg.PHPPoolWorkers; i++ {
        port := cfg.Ports.PHPCGIBase + i
        if err := register(port, fmt.Sprintf("PHP worker #%d", i+1)); err != nil {
            return err
        }
    }
    if err := register(cfg.MailpitSMTPPort, "Mailpit SMTP"); err != nil {
        return err
    }
    if err := register(cfg.MailpitHTTPPort, "Mailpit HTTP"); err != nil {
        return err
    }

    phpRangeEnd := cfg.Ports.PHPCGIBase + MaxPHPWorkers - 1
    if cfg.MailpitSMTPPort >= cfg.Ports.PHPCGIBase && cfg.MailpitSMTPPort <= phpRangeEnd {
        return fmt.Errorf("port Mailpit SMTP (%d) bentrok dengan rentang port worker PHP (%d-%d)", cfg.MailpitSMTPPort, cfg.Ports.PHPCGIBase, phpRangeEnd)
    }
    if cfg.MailpitHTTPPort >= cfg.Ports.PHPCGIBase && cfg.MailpitHTTPPort <= phpRangeEnd {
        return fmt.Errorf("port Mailpit HTTP (%d) bentrok dengan rentang port worker PHP (%d-%d)", cfg.MailpitHTTPPort, cfg.Ports.PHPCGIBase, phpRangeEnd)
    }

    storageMode := strings.ToLower(strings.TrimSpace(cfg.MailpitStorageMode))
    if storageMode != "" && storageMode != MailpitStoragePersistent && storageMode != MailpitStorageEphemeral {
        return fmt.Errorf("mode penyimpanan Mailpit %q tidak dikenali (gunakan %q atau %q)", cfg.MailpitStorageMode, MailpitStoragePersistent, MailpitStorageEphemeral)
    }
    if cfg.MailpitMaxMessages < 1 || cfg.MailpitMaxMessages > MaxMailpitMaxMessages {
        return fmt.Errorf("batas pesan Mailpit harus di antara 1 sampai %d", MaxMailpitMaxMessages)
    }

    provider := strings.ToLower(strings.TrimSpace(cfg.ShareProvider))
    if provider != "" && provider != ProviderCloudflare && provider != ProviderNgrok {
        return fmt.Errorf("penyedia tunnel %q tidak dikenali (gunakan %q atau %q)", cfg.ShareProvider, ProviderCloudflare, ProviderNgrok)
    }

    profile := strings.ToLower(strings.TrimSpace(cfg.MemoryProfile))
    if profile != "" && profile != MemoryProfileBalanced && profile != MemoryProfileLow {
        return fmt.Errorf("profil memori %q tidak dikenali (gunakan %q atau %q)", cfg.MemoryProfile, MemoryProfileBalanced, MemoryProfileLow)
    }

    if len(cfg.PHPVersionPorts) > 0 {
        verKeys := make([]string, 0, len(cfg.PHPVersionPorts))
        for k := range cfg.PHPVersionPorts {
            verKeys = append(verKeys, k)
        }
        sort.Strings(verKeys)

        activeVer := strings.TrimSpace(cfg.ActivePHPVersion)
        effectiveWorkers := EffectivePHPWorkers(cfg)

        seenBasePorts := make(map[int]string, len(verKeys))
        primaryOwner := ""
        for _, verID := range verKeys {
            port := cfg.PHPVersionPorts[verID]
            if err := validatePortRange("PHP "+verID, port); err != nil {
                return err
            }
            if prevVer, clash := seenBasePorts[port]; clash {
                return fmt.Errorf("port PHP %d bentrok antara versi %s dan %s", port, prevVer, verID)
            }
            seenBasePorts[port] = verID
            if port == cfg.Ports.PHPCGIBase {
                primaryOwner = verID
            }
        }

        checkCorePortConflict := func(verID string, port int) error {
            switch port {
            case cfg.Ports.HTTP:
                return fmt.Errorf("port PHP %s (%d) bentrok dengan port HTTP (%d)", verID, port, cfg.Ports.HTTP)
            case cfg.Ports.HTTPS:
                return fmt.Errorf("port PHP %s (%d) bentrok dengan port HTTPS (%d)", verID, port, cfg.Ports.HTTPS)
            case cfg.Ports.MySQL:
                return fmt.Errorf("port PHP %s (%d) bentrok dengan port MySQL (%d)", verID, port, cfg.Ports.MySQL)
            case cfg.MailpitSMTPPort:
                return fmt.Errorf("port PHP %s (%d) bentrok dengan port Mailpit SMTP (%d)", verID, port, cfg.MailpitSMTPPort)
            case cfg.MailpitHTTPPort:
                return fmt.Errorf("port PHP %s (%d) bentrok dengan port Mailpit HTTP (%d)", verID, port, cfg.MailpitHTTPPort)
            }
            return nil
        }

        primaryRangeEnd := cfg.Ports.PHPCGIBase + effectiveWorkers - 1
        for _, verID := range verKeys {
            port := cfg.PHPVersionPorts[verID]

            // Konsisten dengan alokasi worker di internal/drivers/php_pool.go:
            // - Versi tunggal atau versi utama/aktif memakai rentang multi-worker (effectiveWorkers).
            // - Versi non-global pada layout multi-PHP memakai 1 worker dan tidak boleh masuk ke
            //   rentang worker pool utama (PHPCGIBase .. PHPCGIBase+effectiveWorkers-1).
            workerCount := 1
            isPrimaryRangeOwner := len(verKeys) == 1 || port == cfg.Ports.PHPCGIBase
            isActiveMulti := len(verKeys) > 1 && activeVer != "" && strings.EqualFold(strings.TrimSpace(verID), activeVer)
            if isPrimaryRangeOwner || isActiveMulti {
                workerCount = effectiveWorkers
            }

            lastPort := port + workerCount - 1
            if lastPort > MaxValidPort {
                return fmt.Errorf("rentang port PHP %s (%d-%d) melebihi batas port %d", verID, port, lastPort, MaxValidPort)
            }

            if !isPrimaryRangeOwner && port > cfg.Ports.PHPCGIBase && port <= primaryRangeEnd {
                owner := primaryOwner
                if owner == "" {
                    owner = fmt.Sprintf("PHP-CGI utama (%d-%d)", cfg.Ports.PHPCGIBase, primaryRangeEnd)
                }
                return fmt.Errorf("port PHP %d bentrok antara versi %s dan %s", port, owner, verID)
            }

            for i := 0; i < workerCount; i++ {
                p := port + i
                if err := checkCorePortConflict(verID, p); err != nil {
                    return err
                }
                if isPrimaryRangeOwner && i > 0 {
                    if otherVer, clash := seenBasePorts[p]; clash && otherVer != verID {
                        return fmt.Errorf("port PHP %d bentrok antara versi %s dan %s", p, verID, otherVer)
                    }
                }
            }
        }
    }

    return nil
}

// Load membaca app.json dari filePath atau mengembalikan nilai bawaan jika file belum ada.
func Load(filePath string) (AppConfig, error) {
    if filePath == "" {
        return AppConfig{}, errors.New("path file konfigurasi tidak boleh kosong")
    }

    cfg := DefaultAppConfig()
    raw, err := os.ReadFile(filePath)
    if err != nil {
        if errors.Is(err, os.ErrNotExist) {
            return cfg, nil
        }
        return AppConfig{}, fmt.Errorf("gagal membaca konfigurasi %s: %w", filePath, err)
    }
    if len(raw) == 0 {
        return cfg, nil
    }

    disk := diskAppConfig{AppConfig: cfg}
    if err := json.Unmarshal(raw, &disk); err != nil {
        return AppConfig{}, fmt.Errorf("format JSON konfigurasi %s rusak: %w", filePath, err)
    }

    cfg = disk.AppConfig
    cfg.SetNgrokAuthToken(disk.NgrokAuthToken)
    normalizeDefaults(&cfg)
    return cfg, nil
}

// Save menyimpan AppConfig secara atomik melalui file sementara agar tidak korup saat crash.
func Save(filePath string, cfg AppConfig) error {
    if filePath == "" {
        return errors.New("path file konfigurasi tidak boleh kosong")
    }
    normalizeDefaults(&cfg)

    cfgDir := filepath.Dir(filePath)
    if err := os.MkdirAll(cfgDir, 0o755); err != nil {
        return fmt.Errorf("gagal membuat direktori konfigurasi: %w", err)
    }
    if err := sys.RestrictPathACL(cfgDir); err != nil {
        return fmt.Errorf("gagal mengunci ACL direktori konfigurasi: %w", err)
    }

    disk := diskAppConfig{
        AppConfig:      cfg,
        NgrokAuthToken: strings.TrimSpace(cfg.ngrokAuthToken),
    }
    payload, err := json.MarshalIndent(disk, "", "  ")
    if err != nil {
        return fmt.Errorf("gagal menyusun JSON konfigurasi: %w", err)
    }
    payload = append(payload, '\n')

    if err := core.WriteFileAtomic(filePath, payload, 0o600, core.WithRestrictACL(sys.RestrictPathACL)); err != nil {
        return fmt.Errorf("gagal menyimpan file konfigurasi secara atomik: %w", err)
    }
    return nil
}

func validatePortRange(label string, port int) error {
    if port < MinValidPort || port > MaxValidPort {
        return fmt.Errorf("port %s (%d) harus berada di rentang %d-%d", label, port, MinValidPort, MaxValidPort)
    }
    return nil
}

// EffectiveProjectType menormalkan tipe proyek menjadi "proxy" atau default "php" (backward-compatible).
func EffectiveProjectType(raw string) string {
    if strings.EqualFold(strings.TrimSpace(raw), ProjectTypeProxy) {
        return ProjectTypeProxy
    }
    return ProjectTypePHP
}

// ValidateProxyPort memvalidasi port upstream reverse proxy loopback dan mencegah infinite loop
// jika port bertabrakan dengan port HTTP atau HTTPS Nginx yang aktif.
func ValidateProxyPort(port, nginxHTTPPort, nginxHTTPSPort int) error {
    if err := validatePortRange("Reverse Proxy", port); err != nil {
        return err
    }
    if nginxHTTPPort > 0 && port == nginxHTTPPort {
        return fmt.Errorf("port Reverse Proxy (%d) tidak boleh sama dengan port HTTP Nginx aktif (%d) untuk mencegah infinite proxy loop", port, nginxHTTPPort)
    }
    if nginxHTTPSPort > 0 && port == nginxHTTPSPort {
        return fmt.Errorf("port Reverse Proxy (%d) tidak boleh sama dengan port HTTPS Nginx aktif (%d) untuk mencegah infinite proxy loop", port, nginxHTTPSPort)
    }
    return nil
}

func normalizeDefaults(cfg *AppConfig) {
    if cfg.Version == "" {
        cfg.Version = CurrentSchemaVersion
    }
    if cfg.ActiveWebServer == "" {
        cfg.ActiveWebServer = "nginx"
    }
    if cfg.Ports.HTTP <= 0 {
        cfg.Ports.HTTP = DefaultHTTPPort
    }
    if cfg.Ports.HTTPS <= 0 {
        cfg.Ports.HTTPS = DefaultHTTPSPort
    }
    if cfg.Ports.MySQL <= 0 {
        cfg.Ports.MySQL = DefaultMySQLPort
    }
    if cfg.Ports.PHPCGIBase <= 0 {
        cfg.Ports.PHPCGIBase = DefaultPHPCGIBase
    }
    if cfg.PHPPoolWorkers <= 0 {
        cfg.PHPPoolWorkers = DefaultPHPWorkers
    }
    cfg.ActivePHPVersion = strings.TrimSpace(cfg.ActivePHPVersion)
    cfg.MemoryProfile = strings.ToLower(strings.TrimSpace(cfg.MemoryProfile))
    if cfg.MemoryProfile == "" {
        cfg.MemoryProfile = MemoryProfileBalanced
    }
    cfg.ShareProvider = strings.ToLower(strings.TrimSpace(cfg.ShareProvider))
    if cfg.ShareProvider == "" {
        cfg.ShareProvider = ProviderCloudflare
    }
    if cfg.MailpitSMTPPort <= 0 {
        cfg.MailpitSMTPPort = DefaultMailpitSMTPPort
    }
    if cfg.MailpitHTTPPort <= 0 {
        cfg.MailpitHTTPPort = DefaultMailpitHTTPPort
    }
    cfg.MailpitStorageMode = strings.ToLower(strings.TrimSpace(cfg.MailpitStorageMode))
    if cfg.MailpitStorageMode == "" {
        cfg.MailpitStorageMode = MailpitStoragePersistent
    }
    if cfg.MailpitMaxMessages <= 0 {
        cfg.MailpitMaxMessages = DefaultMailpitMaxMessages
    }
    cfg.ActiveMobileTarget = strings.TrimSpace(cfg.ActiveMobileTarget)
    cfg.AndroidSDKPath = strings.TrimSpace(cfg.AndroidSDKPath)
    cfg.ScrcpyPath = strings.TrimSpace(cfg.ScrcpyPath)
}

// EffectivePHPWorkers mengembalikan jumlah worker PHP efektif sesuai profil memori aktif
// tanpa mengubah nilai cfg.PHPPoolWorkers yang disimpan pengguna.
func EffectivePHPWorkers(cfg AppConfig) int {
    workers := cfg.PHPPoolWorkers
    if workers < MinPHPWorkers {
        workers = MinPHPWorkers
    } else if workers > MaxPHPWorkers {
        workers = MaxPHPWorkers
    }
    if strings.EqualFold(strings.TrimSpace(cfg.MemoryProfile), MemoryProfileLow) && workers > LowMemoryMaxPHPWorkers {
        return LowMemoryMaxPHPWorkers
    }
    return workers
}
