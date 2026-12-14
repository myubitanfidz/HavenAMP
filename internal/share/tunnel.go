//go:build windows

package share

import (
    "archive/zip"
    "bufio"
    "context"
    "crypto/sha256"
    "crypto/subtle"
    "encoding/hex"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "net/http"
    "net/url"
    "os"
    "os/exec"
    "path/filepath"
    "regexp"
    "sort"
    "strings"
    "sync"
    "syscall"
    "time"

    "golang.org/x/sys/windows"

    "havenamp/internal/core"
    "havenamp/internal/sys"
)

const (
    ProviderCloudflare = "cloudflare"
    ProviderNgrok      = "ngrok"

    // CloudflaredReleaseAPIURL adalah endpoint resmi GitHub Releases API untuk cloudflared.
    CloudflaredReleaseAPIURL = "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"
    // CloudflaredDownloadURL adalah rilis resmi Windows 64-bit dari repositori cloudflare/cloudflared.
    CloudflaredDownloadURL = "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe"
    // NgrokDownloadURL adalah arsip zip resmi Windows 64-bit untuk ngrok v3 stable.
    // Catatan keamanan: endpoint rolling Equinox ini tidak menyediakan manifest SHA-256 resmi
    // dari upstream; integritas bergantung pada TLS + allowlist host + validasi ZIP/PE kecuali
    // hash pin diberikan melalui ngrokExpectedSHA256.
    NgrokDownloadURL = "https://bin.equinox.io/c/bNyj1mQVY4c/ngrok-v3-stable-windows-amd64.zip"

    cloudflaredAssetName           = "cloudflared-windows-amd64.exe"
    createNoWindowFlag      uint32 = 0x08000000
    defaultStartTimeout            = 25 * time.Second
    defaultStopTimeout             = 5 * time.Second
    releaseAPITimeout              = 20 * time.Second
    downloadTimeout                = 5 * time.Minute
    maxDownloadRedirects           = 5
    maxReleaseManifestBytes        = int64(2 * 1024 * 1024)
    minValidBinaryBytes            = 1024 * 1024 // Pastikan hasil unduhan bukan halaman error HTML kecil
    maxExtractedBinaryBytes        = 128 * 1024 * 1024
    maxDownloadArchiveBytes        = 160 * 1024 * 1024
    maxScannerLineBytes            = 256 * 1024
    maxTailLines                   = 8
    binaryMissCacheTTL             = 30 * time.Second
)

var (
    cloudflaredAllowedHosts = []string{
        "api.github.com",
        "github.com",
        "objects.githubusercontent.com",
        "release-assets.githubusercontent.com",
    }
    ngrokAllowedHosts = []string{
        "bin.equinox.io",
        "dl.equinox.io",
        "equinox.io",
        "equinox-binaries.s3.amazonaws.com",
        "dl.ngrok.com",
    }
    sha256HexPattern        = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)
    tryCloudflareURLPattern = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
    ngrokURLPattern         = regexp.MustCompile(`https://[a-z0-9-]+(?:\.[a-z0-9-]+)*\.ngrok(?:-free)?\.(?:app|dev|io)\b`)
    ngrokAuthTokenPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
    originHostPattern       = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?(?::[0-9]{1,5})?$`)
)

// StartOptions mendefinisikan target origin lokal yang akan dibagikan melalui tunnel publik.
type StartOptions struct {
    Provider   string
    ProjectID  string
    Domain     string
    TargetURL  string
    OriginHost string
    HTTPPort   int
    UseHTTPS   bool
}

// TunnelInfo merangkum satu sesi tunnel aktif untuk ditampilkan pada kartu proyek.
type TunnelInfo struct {
    Provider  string    `json:"provider"`
    ProjectID string    `json:"projectId"`
    Domain    string    `json:"domain"`
    PublicURL string    `json:"publicUrl"`
    TargetURL string    `json:"targetUrl"`
    PID       int       `json:"pid"`
    Running   bool      `json:"running"`
    StartedAt time.Time `json:"startedAt,omitempty"`
    LastError string    `json:"lastError,omitempty"`
}

// Status merangkum ketersediaan binary penyedia tunnel dan daftar tunnel aktif saat ini.
type Status struct {
    Provider             string       `json:"provider"`
    Installed            bool         `json:"installed"`
    BinaryPath           string       `json:"binaryPath"`
    CloudflareInstalled  bool         `json:"cloudflareInstalled"`
    CloudflareBinaryPath string       `json:"cloudflareBinaryPath"`
    NgrokInstalled       bool         `json:"ngrokInstalled"`
    NgrokBinaryPath      string       `json:"ngrokBinaryPath"`
    NgrokConfigPath      string       `json:"ngrokConfigPath"`
    NgrokAuthConfigured  bool         `json:"ngrokAuthConfigured"`
    NgrokAuthMasked      string       `json:"ngrokAuthMasked,omitempty"`
    ActiveCount          int          `json:"activeCount"`
    Tunnels              []TunnelInfo `json:"tunnels"`
}

// DownloadProgress merangkum progres unduhan/ekstraksi binary tunnel untuk UI.
type DownloadProgress struct {
    Provider   string `json:"provider"`
    Stage      string `json:"stage,omitempty"`
    Downloaded int64  `json:"downloaded"`
    Total      int64  `json:"total"`
    Percent    int    `json:"percent"`
}

type activeTunnel struct {
    info      TunnelInfo
    cmd       *exec.Cmd
    done      chan struct{}
    lastLines []string
    tailMu    sync.Mutex
}

// Manager mengelola sesi tunnel multi-provider (Cloudflare Quick Tunnel dan ngrok)
// secara aman terhadap konkurensi dan bebas proses yatim.
type Manager struct {
    binDir             string
    logsDir            string
    etcDir             string
    provider           string
    startTimeout             time.Duration
    downloadURL              string
    cloudflaredReleaseAPIURL string
    ngrokDownloadURL         string
    ngrokExpectedSHA256      string
    allowLoopbackHTTP        bool
    httpClient               *http.Client
    minBinaryBytes     int64
    mu                 sync.Mutex
    tunnels            map[string]*activeTunnel
    starting           map[string]struct{}
    ngrokToken         string
    ngrokTokenMasked   string
    buildCmd           func(binary string, opts StartOptions) *exec.Cmd
    binCacheMu           sync.RWMutex
    cachedBinPath        string
    cachedBinUTF16       *uint16
    cachedMissUntil      time.Time
    cachedNgrokBinPath   string
    cachedNgrokBinUTF16  *uint16
    cachedNgrokMissUntil time.Time
    cbMu               sync.RWMutex
    onStatusChange     func(Status)
    onDownloadProg     func(DownloadProgress)
}

// NewManager membuat pengelola tunnel portabel berbasis runtime/bin dan runtime/etc.
func NewManager(binDir string, logsDir string) *Manager {
    m := &Manager{
        binDir:           binDir,
        logsDir:          logsDir,
        etcDir:           filepath.Join(filepath.Dir(binDir), "etc"),
        provider:         ProviderCloudflare,
        startTimeout:             defaultStartTimeout,
        downloadURL:              CloudflaredDownloadURL,
        cloudflaredReleaseAPIURL: CloudflaredReleaseAPIURL,
        ngrokDownloadURL:         NgrokDownloadURL,
        httpClient:               &http.Client{Timeout: downloadTimeout},
        minBinaryBytes:   minValidBinaryBytes,
        tunnels:          make(map[string]*activeTunnel),
        starting:         make(map[string]struct{}),
    }
    m.buildCmd = m.defaultCommand
    return m
}

// SetEtcDir menentukan direktori runtime/etc portabel tempat menyimpan konfigurasi ngrok.yml.
func (m *Manager) SetEtcDir(etcDir string) {
    cleaned := strings.TrimSpace(etcDir)
    if cleaned == "" {
        return
    }
    m.mu.Lock()
    if m.etcDir != cleaned {
        m.etcDir = cleaned
        m.ngrokToken = ""
        m.ngrokTokenMasked = ""
    }
    m.mu.Unlock()
}

// Provider mengembalikan penyedia tunnel aktif saat ini (cloudflare atau ngrok).
func (m *Manager) Provider() string {
    m.mu.Lock()
    p := m.provider
    m.mu.Unlock()
    if p == "" {
        return ProviderCloudflare
    }
    return p
}

// SetProvider memvalidasi dan mengubah penyedia tunnel default pada Manager.
func (m *Manager) SetProvider(provider string) error {
    norm, err := NormalizeProvider(provider)
    if err != nil {
        return err
    }
    m.mu.Lock()
    m.provider = norm
    m.mu.Unlock()
    m.emitStatusChange()
    return nil
}

// SetCallbacks mendaftarkan callback opsional untuk perubahan status tunnel dan progres unduhan.
func (m *Manager) SetCallbacks(onStatusChange func(Status), onDownloadProgress func(DownloadProgress)) {
    m.cbMu.Lock()
    m.onStatusChange = onStatusChange
    m.onDownloadProg = onDownloadProgress
    m.cbMu.Unlock()
}

func (m *Manager) emitStatusChange() {
    m.cbMu.RLock()
    fn := m.onStatusChange
    m.cbMu.RUnlock()
    if fn != nil {
        fn(m.Status())
    }
}

func (m *Manager) emitDownloadProgress(p DownloadProgress) {
    m.cbMu.RLock()
    fn := m.onDownloadProg
    m.cbMu.RUnlock()
    if fn != nil {
        fn(p)
    }
}

// NormalizeProvider menormalkan nama penyedia tunnel menjadi cloudflare atau ngrok.
func NormalizeProvider(raw string) (string, error) {
    cleaned := strings.ToLower(strings.TrimSpace(raw))
    switch cleaned {
    case "", ProviderCloudflare:
        return ProviderCloudflare, nil
    case ProviderNgrok:
        return ProviderNgrok, nil
    default:
        return "", fmt.Errorf("penyedia tunnel %q tidak didukung (pilih %q atau %q)", raw, ProviderCloudflare, ProviderNgrok)
    }
}

// ValidateNgrokAuthToken memvalidasi format authtoken ngrok untuk mencegah injeksi YAML atau argumen CLI.
func ValidateNgrokAuthToken(raw string) (string, error) {
    cleaned := strings.TrimSpace(raw)
    if cleaned == "" {
        return "", errors.New("authtoken ngrok tidak boleh kosong")
    }
    if len(cleaned) < 16 || len(cleaned) > 256 {
        return "", errors.New("panjang authtoken ngrok harus di antara 16 hingga 256 karakter")
    }
    if !ngrokAuthTokenPattern.MatchString(cleaned) {
        return "", errors.New("authtoken ngrok mengandung karakter tidak valid")
    }
    return cleaned, nil
}

// MaskAuthToken menyamarkan bagian tengah token agar aman ditampilkan pada antarmuka pengguna.
func MaskAuthToken(raw string) string {
    trimmed := strings.TrimSpace(raw)
    if trimmed == "" {
        return ""
    }
    runes := []rune(trimmed)
    if len(runes) <= 8 {
        return "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022"
    }
    return string(runes[:4]) + "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022" + string(runes[len(runes)-4:])
}

// ExtractTryCloudflareURL mengambil URL publik trycloudflare.com pertama dari baris log cloudflared.
func ExtractTryCloudflareURL(line string) (string, bool) {
    match := tryCloudflareURLPattern.FindString(strings.ToLower(line))
    if match == "" {
        return "", false
    }
    return match, true
}

// ExtractNgrokURL mengambil URL endpoint publik ngrok (.ngrok-free.app/.dev/.io, .ngrok.app/.dev/.io)
// tanpa pernah mencocokkan tautan dokumentasi atau error di ngrok.com.
func ExtractNgrokURL(line string) (string, bool) {
    match := ngrokURLPattern.FindString(strings.ToLower(line))
    if match == "" {
        return "", false
    }
    return match, true
}

// BuildTunnelArgs menyusun argumen CLI cloudflared agar Host header cocok dengan vhost Nginx lokal.
func BuildTunnelArgs(opts StartOptions) []string {
    args := []string{
        "tunnel",
        "--no-autoupdate",
        "--edge-ip-version", "4",
        "--protocol", "http2",
        "--url", opts.TargetURL,
    }
    if strings.TrimSpace(opts.OriginHost) != "" {
        args = append(args, "--http-host-header", opts.OriginHost)
    }
    if opts.UseHTTPS {
        if strings.TrimSpace(opts.OriginHost) != "" {
            args = append(args, "--origin-server-name", opts.OriginHost)
        }
        args = append(args, "--no-tls-verify")
    }
    return args
}

// BuildNgrokArgs menyusun argumen CLI ngrok v3 portabel dengan file konfigurasi terisolasi dan Host header vhost.
func BuildNgrokArgs(opts StartOptions, configPath string) []string {
    target := strings.TrimSpace(opts.TargetURL)
    if target == "" && opts.HTTPPort > 0 {
        target = fmt.Sprintf("http://127.0.0.1:%d", opts.HTTPPort)
    }
    hostHeader := strings.TrimSpace(opts.OriginHost)
    if hostHeader == "" && opts.HTTPPort > 0 {
        hostHeader = fmt.Sprintf("127.0.0.1:%d", opts.HTTPPort)
    }

    args := []string{"http"}
    if strings.TrimSpace(configPath) != "" {
        args = append(args, "--config", strings.TrimSpace(configPath))
    }
    if hostHeader != "" {
        args = append(args, "--host-header="+hostHeader)
    }
    args = append(args, "--log=stdout", "--log-format=logfmt", target)
    return args
}

// ManagedBinaryPath mengembalikan lokasi simpan portabel untuk cloudflared.exe di runtime/bin.
func (m *Manager) ManagedBinaryPath() string {
    return filepath.Join(m.binDir, "cloudflared", "cloudflared.exe")
}

func fastFileExistsUTF16(ptr *uint16) bool {
    if ptr == nil {
        return false
    }
    attrs, err := windows.GetFileAttributes(ptr)
    return err == nil && attrs != windows.INVALID_FILE_ATTRIBUTES && (attrs&windows.FILE_ATTRIBUTE_DIRECTORY) == 0
}

// FindBinary mencari cloudflared.exe di direktori portabel runtime/bin lalu jatuh ke PATH sistem.
// Hasil pencarian di-cache agar polling status berkala tidak memindai seluruh direktori PATH berulang kali.
func (m *Manager) FindBinary() string {
    m.binCacheMu.RLock()
    cached := m.cachedBinPath
    cachedUTF16 := m.cachedBinUTF16
    missUntil := m.cachedMissUntil
    m.binCacheMu.RUnlock()

    if cached != "" && fastFileExistsUTF16(cachedUTF16) {
        return cached
    }

    candidates := []string{
        m.ManagedBinaryPath(),
        filepath.Join(m.binDir, "cloudflared.exe"),
    }
    for _, candidate := range candidates {
        if fileExists(candidate) {
            m.setCachedBinary(candidate)
            return candidate
        }
    }

    if cached == "" && time.Now().Before(missUntil) {
        return ""
    }

    if found, err := exec.LookPath("cloudflared.exe"); err == nil {
        m.setCachedBinary(found)
        return found
    }

    m.binCacheMu.Lock()
    m.cachedBinPath = ""
    m.cachedBinUTF16 = nil
    m.cachedMissUntil = time.Now().Add(binaryMissCacheTTL)
    m.binCacheMu.Unlock()
    return ""
}

func (m *Manager) setCachedBinary(path string) {
    var utf16Ptr *uint16
    if path != "" {
        utf16Ptr, _ = windows.UTF16PtrFromString(path)
    }
    m.binCacheMu.Lock()
    m.cachedBinPath = path
    m.cachedBinUTF16 = utf16Ptr
    m.cachedMissUntil = time.Time{}
    m.binCacheMu.Unlock()
}

// ManagedNgrokBinaryPath mengembalikan lokasi simpan portabel untuk ngrok.exe di runtime/bin/ngrok.
func (m *Manager) ManagedNgrokBinaryPath() string {
    return filepath.Join(m.binDir, "ngrok", "ngrok.exe")
}

// FindNgrokBinary mencari ngrok.exe khusus di direktori portabel runtime/bin tanpa menyentuh PATH sistem
// agar tidak pernah bentrok dengan instalasi ngrok global versi lama atau mengotori direktori pengguna.
func (m *Manager) FindNgrokBinary() string {
    m.binCacheMu.RLock()
    cached := m.cachedNgrokBinPath
    cachedUTF16 := m.cachedNgrokBinUTF16
    missUntil := m.cachedNgrokMissUntil
    m.binCacheMu.RUnlock()

    if cached != "" && fastFileExistsUTF16(cachedUTF16) {
        return cached
    }
    if cached == "" && time.Now().Before(missUntil) {
        return ""
    }

    candidates := []string{
        m.ManagedNgrokBinaryPath(),
        filepath.Join(m.binDir, "ngrok.exe"),
    }
    for _, candidate := range candidates {
        if fileExists(candidate) {
            m.setCachedNgrokBinary(candidate)
            return candidate
        }
    }

    m.binCacheMu.Lock()
    m.cachedNgrokBinPath = ""
    m.cachedNgrokBinUTF16 = nil
    m.cachedNgrokMissUntil = time.Now().Add(binaryMissCacheTTL)
    m.binCacheMu.Unlock()
    return ""
}

func (m *Manager) setCachedNgrokBinary(path string) {
    var utf16Ptr *uint16
    if path != "" {
        utf16Ptr, _ = windows.UTF16PtrFromString(path)
    }
    m.binCacheMu.Lock()
    m.cachedNgrokBinPath = path
    m.cachedNgrokBinUTF16 = utf16Ptr
    m.cachedNgrokMissUntil = time.Time{}
    m.binCacheMu.Unlock()
}

// ManagedNgrokConfigPath mengembalikan path file konfigurasi ngrok portabel di runtime/etc/ngrok/ngrok.yml.
func (m *Manager) ManagedNgrokConfigPath() string {
    m.mu.Lock()
    etcDir := m.etcDir
    m.mu.Unlock()
    if strings.TrimSpace(etcDir) == "" {
        etcDir = filepath.Join(filepath.Dir(m.binDir), "etc")
    }
    return filepath.Join(etcDir, "ngrok", "ngrok.yml")
}

// SeedNgrokAuthToken memuat authtoken ngrok ke memori saat cold-start tanpa menulis ulang
// runtime/etc/ngrok/ngrok.yml apabila file konfigurasi tersebut sudah tersedia di disk.
func (m *Manager) SeedNgrokAuthToken(rawToken string) error {
    validToken, err := ValidateNgrokAuthToken(rawToken)
    if err != nil {
        return err
    }
    if !fileExists(m.ManagedNgrokConfigPath()) {
        return m.ConfigureNgrokAuthToken(validToken)
    }

    masked := MaskAuthToken(validToken)
    m.mu.Lock()
    m.ngrokToken = validToken
    m.ngrokTokenMasked = masked
    m.mu.Unlock()
    return nil
}

// ConfigureNgrokAuthToken memvalidasi authtoken dan menulis runtime/etc/ngrok/ngrok.yml secara atomik.
func (m *Manager) ConfigureNgrokAuthToken(rawToken string) error {
    validToken, err := ValidateNgrokAuthToken(rawToken)
    if err != nil {
        return err
    }

    cfgPath := m.ManagedNgrokConfigPath()
    cfgDir := filepath.Dir(cfgPath)
    if err := os.MkdirAll(cfgDir, 0o700); err != nil {
        return fmt.Errorf("gagal membuat direktori konfigurasi ngrok: %w", err)
    }
    if err := sys.RestrictPathACL(cfgDir); err != nil {
        return fmt.Errorf("gagal mengunci ACL direktori konfigurasi ngrok: %w", err)
    }

    content := fmt.Sprintf("version: \"3\"\nagent:\n  authtoken: %q\n  web_addr: false\n", validToken)

    tmpFile, err := os.CreateTemp(cfgDir, "ngrok-*.yml.tmp")
    if err != nil {
        return fmt.Errorf("gagal membuat file sementara konfigurasi ngrok: %w", err)
    }
    tmpPath := tmpFile.Name()
    renamed := false
    defer func() {
        if !renamed {
            _ = os.Remove(tmpPath)
        }
    }()

    if err := tmpFile.Chmod(0o600); err != nil {
        _ = tmpFile.Close()
        return fmt.Errorf("gagal mengatur izin file konfigurasi ngrok: %w", err)
    }
    if _, err := tmpFile.WriteString(content); err != nil {
        _ = tmpFile.Close()
        return fmt.Errorf("gagal menulis konfigurasi ngrok: %w", err)
    }
    if err := tmpFile.Close(); err != nil {
        return fmt.Errorf("gagal menutup konfigurasi ngrok: %w", err)
    }
    if err := sys.RestrictPathACL(tmpPath); err != nil {
        return fmt.Errorf("gagal mengunci ACL konfigurasi ngrok: %w", err)
    }
    if err := os.Rename(tmpPath, cfgPath); err != nil {
        return fmt.Errorf("gagal menyimpan konfigurasi ngrok ke %s: %w", cfgPath, err)
    }
    renamed = true

    masked := MaskAuthToken(validToken)
    m.mu.Lock()
    m.ngrokToken = validToken
    m.ngrokTokenMasked = masked
    m.mu.Unlock()

    m.emitStatusChange()
    return nil
}

func (m *Manager) ensureNgrokAuthLoaded() (bool, string, string) {
    cfgPath := m.ManagedNgrokConfigPath()
    if !fileExists(cfgPath) {
        m.mu.Lock()
        m.ngrokToken = ""
        m.ngrokTokenMasked = ""
        m.mu.Unlock()
        return false, "", ""
    }

    m.mu.Lock()
    token := m.ngrokToken
    masked := m.ngrokTokenMasked
    m.mu.Unlock()
    if masked != "" {
        return true, masked, token
    }

    diskToken, ok := readNgrokAuthTokenFromConfig(cfgPath)
    if !ok {
        return false, "", ""
    }
    diskMasked := MaskAuthToken(diskToken)

    m.mu.Lock()
    if m.ngrokTokenMasked == "" {
        m.ngrokToken = diskToken
        m.ngrokTokenMasked = diskMasked
    }
    token = m.ngrokToken
    masked = m.ngrokTokenMasked
    m.mu.Unlock()
    return masked != "", masked, token
}

func readNgrokAuthTokenFromConfig(cfgPath string) (string, bool) {
    raw, err := os.ReadFile(cfgPath)
    if err != nil {
        return "", false
    }
    scanner := bufio.NewScanner(strings.NewReader(string(raw)))
    for scanner.Scan() {
        trimmed := strings.TrimSpace(scanner.Text())
        if trimmed == "" || strings.HasPrefix(trimmed, "#") {
            continue
        }
        lower := strings.ToLower(trimmed)
        if !strings.HasPrefix(lower, "authtoken:") {
            continue
        }
        val := strings.TrimSpace(trimmed[len("authtoken:"):])
        if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
            val = val[1 : len(val)-1]
        }
        validToken, err := ValidateNgrokAuthToken(val)
        if err == nil {
            return validToken, true
        }
    }
    return "", false
}

func (m *Manager) currentNgrokToken() string {
    m.mu.Lock()
    t := m.ngrokToken
    m.mu.Unlock()
    return t
}

// Status mengembalikan ketersediaan binary penyedia tunnel, status authtoken ngrok, dan sesi tunnel aktif.
func (m *Manager) Status() Status {
    cfBinPath := m.FindBinary()
    ngrokBinPath := m.FindNgrokBinary()
    ngrokCfgPath := m.ManagedNgrokConfigPath()
    ngrokAuthConfigured, ngrokAuthMasked, _ := m.ensureNgrokAuthLoaded()

    m.mu.Lock()
    provider := m.provider
    if provider == "" {
        provider = ProviderCloudflare
    }
    tunnels := make([]TunnelInfo, 0, len(m.tunnels))
    for _, item := range m.tunnels {
        if item.info.Running && item.info.PublicURL != "" {
            tunnels = append(tunnels, item.info)
        }
    }
    m.mu.Unlock()

    sort.Slice(tunnels, func(i, j int) bool {
        return tunnels[i].Domain < tunnels[j].Domain
    })

    cfInstalled := cfBinPath != ""
    ngrokInstalled := ngrokBinPath != ""
    installed := cfInstalled
    activeBinPath := cfBinPath
    if provider == ProviderNgrok {
        installed = ngrokInstalled
        activeBinPath = ngrokBinPath
    }

    return Status{
        Provider:             provider,
        Installed:            installed,
        BinaryPath:           activeBinPath,
        CloudflareInstalled:  cfInstalled,
        CloudflareBinaryPath: cfBinPath,
        NgrokInstalled:       ngrokInstalled,
        NgrokBinaryPath:      ngrokBinPath,
        NgrokConfigPath:      ngrokCfgPath,
        NgrokAuthConfigured:  ngrokAuthConfigured,
        NgrokAuthMasked:      ngrokAuthMasked,
        ActiveCount:          len(tunnels),
        Tunnels:              tunnels,
    }
}

// DownloadBinary mengunduh rilis resmi cloudflared-windows-amd64.exe ke runtime/bin/cloudflared/
// secara atomik dengan verifikasi SHA-256 fail-closed dari metadata rilis resmi serta header PE (MZ).
func (m *Manager) DownloadBinary(ctx context.Context) (string, error) {
    dstPath := m.ManagedBinaryPath()
    dstDir := filepath.Dir(dstPath)
    if err := os.MkdirAll(dstDir, 0o755); err != nil {
        return "", fmt.Errorf("gagal membuat folder cloudflared: %w", err)
    }

    dlURL, expectedDigest, err := m.resolveCloudflaredRelease(ctx)
    if err != nil {
        return "", err
    }

    minBytes := m.minBinaryBytes
    if minBytes <= 0 {
        minBytes = minValidBinaryBytes
    }

    tmpPath, written, total, err := m.downloadToTempFile(
        ctx,
        dlURL,
        cloudflaredAllowedHosts,
        expectedDigest,
        dstDir,
        "cloudflared-*.tmp",
        ProviderCloudflare,
        "cloudflared",
        100,
    )
    if err != nil {
        return "", err
    }
    renamed := false
    defer func() {
        if !renamed {
            _ = os.Remove(tmpPath)
        }
    }()

    if written < minBytes {
        return "", fmt.Errorf("ukuran file cloudflared terlalu kecil (%d byte), unduhan kemungkinan tidak utuh", written)
    }
    if !hasWindowsPEHeader(tmpPath) {
        return "", errors.New("file yang diunduh bukan executable Windows yang valid")
    }

    if err := os.Rename(tmpPath, dstPath); err != nil {
        return "", fmt.Errorf("gagal menyimpan cloudflared.exe ke %s: %w", dstPath, err)
    }
    renamed = true

    m.emitDownloadProgress(DownloadProgress{
        Provider:   ProviderCloudflare,
        Stage:      "ready",
        Downloaded: written,
        Total:      total,
        Percent:    100,
    })

    m.setCachedBinary(dstPath)
    m.emitStatusChange()
    return dstPath, nil
}

// DownloadNgrok mengunduh arsip zip resmi ngrok v3 Windows amd64, memverifikasi SHA-256 bila
// pin hash dikonfigurasi, mengekstrak ngrok.exe secara aman, memverifikasi header PE (MZ),
// dan menyimpannya secara atomik ke runtime/bin/ngrok/ngrok.exe.
func (m *Manager) DownloadNgrok(ctx context.Context) (string, error) {
    dstPath := m.ManagedNgrokBinaryPath()
    dstDir := filepath.Dir(dstPath)
    if err := os.MkdirAll(dstDir, 0o755); err != nil {
        return "", fmt.Errorf("gagal membuat folder ngrok: %w", err)
    }

    dlURL := m.ngrokDownloadURL
    if dlURL == "" {
        dlURL = NgrokDownloadURL
    }
    var expectedDigest []byte
    if strings.TrimSpace(m.ngrokExpectedSHA256) != "" {
        var err error
        expectedDigest, err = decodeSHA256Hex(m.ngrokExpectedSHA256)
        if err != nil {
            return "", fmt.Errorf("checksum SHA-256 ngrok tidak valid: %w", err)
        }
    }

    minBytes := m.minBinaryBytes
    if minBytes <= 0 {
        minBytes = minValidBinaryBytes
    }

    tmpZipPath, written, total, err := m.downloadToTempFile(
        ctx,
        dlURL,
        ngrokAllowedHosts,
        expectedDigest,
        dstDir,
        "ngrok-*.zip.tmp",
        ProviderNgrok,
        "ngrok",
        90,
    )
    if err != nil {
        return "", err
    }
    defer func() {
        _ = os.Remove(tmpZipPath)
    }()

    zr, err := zip.OpenReader(tmpZipPath)
    if err != nil {
        return "", fmt.Errorf("file unduhan ngrok bukan arsip ZIP yang valid: %w", err)
    }
    zrClosed := false
    defer func() {
        if !zrClosed {
            _ = zr.Close()
        }
    }()

    var targetEntry *zip.File
    for _, entry := range zr.File {
        slashName := filepath.ToSlash(entry.Name)
        if strings.Contains(slashName, "..") || strings.Contains(entry.Name, "..") {
            return "", fmt.Errorf("arsip zip ngrok mengandung path tidak aman: %q", entry.Name)
        }
        info := entry.FileInfo()
        if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
            continue
        }
        if strings.EqualFold(filepath.Base(slashName), "ngrok.exe") {
            targetEntry = entry
            break
        }
    }
    if targetEntry == nil {
        return "", errors.New("ngrok.exe tidak ditemukan di dalam arsip ZIP unduhan")
    }

    m.emitDownloadProgress(DownloadProgress{
        Provider:   ProviderNgrok,
        Stage:      "extracting",
        Downloaded: written,
        Total:      total,
        Percent:    95,
    })

    rc, err := targetEntry.Open()
    if err != nil {
        return "", fmt.Errorf("gagal membuka entri ngrok.exe dari arsip ZIP: %w", err)
    }

    exeFile, err := os.CreateTemp(dstDir, "ngrok-*.exe.tmp")
    if err != nil {
        _ = rc.Close()
        return "", fmt.Errorf("gagal membuat file sementara ekstraksi ngrok: %w", err)
    }
    tmpExePath := exeFile.Name()
    exeRenamed := false
    defer func() {
        if !exeRenamed {
            _ = os.Remove(tmpExePath)
        }
    }()

    extractedBytes, copyErr := io.Copy(exeFile, io.LimitReader(rc, maxExtractedBinaryBytes+1))
    _ = rc.Close()
    _ = zr.Close()
    zrClosed = true

    if copyErr != nil {
        _ = exeFile.Close()
        return "", fmt.Errorf("gagal mengekstrak ngrok.exe: %w", copyErr)
    }
    if err := exeFile.Close(); err != nil {
        return "", fmt.Errorf("gagal menutup file hasil ekstraksi ngrok.exe: %w", err)
    }

    if extractedBytes > maxExtractedBinaryBytes {
        return "", fmt.Errorf("ukuran ngrok.exe melebihi batas aman (%d byte)", maxExtractedBinaryBytes)
    }
    if extractedBytes < minBytes {
        return "", fmt.Errorf("ukuran file ngrok.exe terlalu kecil (%d byte), unduhan kemungkinan tidak utuh", extractedBytes)
    }
    if !hasWindowsPEHeader(tmpExePath) {
        return "", errors.New("file ngrok.exe hasil ekstraksi bukan executable Windows yang valid")
    }

    if err := os.Rename(tmpExePath, dstPath); err != nil {
        return "", fmt.Errorf("gagal menyimpan ngrok.exe ke %s: %w", dstPath, err)
    }
    exeRenamed = true

    m.emitDownloadProgress(DownloadProgress{
        Provider:   ProviderNgrok,
        Stage:      "ready",
        Downloaded: written,
        Total:      total,
        Percent:    100,
    })

    m.setCachedNgrokBinary(dstPath)
    m.emitStatusChange()
    return dstPath, nil
}

type githubReleaseResponse struct {
    Body   string `json:"body"`
    Assets []struct {
        Name               string `json:"name"`
        BrowserDownloadURL string `json:"browser_download_url"`
        Digest             string `json:"digest"`
    } `json:"assets"`
}

func (m *Manager) resolveCloudflaredRelease(ctx context.Context) (string, []byte, error) {
    apiURL := strings.TrimSpace(m.cloudflaredReleaseAPIURL)
    if apiURL == "" {
        apiURL = CloudflaredReleaseAPIURL
    }
    if err := validateTunnelDownloadURL(apiURL, cloudflaredAllowedHosts, m.allowLoopbackHTTP); err != nil {
        return "", nil, fmt.Errorf("URL API rilis cloudflared tidak valid: %w", err)
    }

    apiCtx, cancel := ensureTimeout(ctx, releaseAPITimeout)
    defer cancel()

    client := m.buildDownloadClient(cloudflaredAllowedHosts, releaseAPITimeout)
    req, err := http.NewRequestWithContext(apiCtx, http.MethodGet, apiURL, nil)
    if err != nil {
        return "", nil, fmt.Errorf("gagal menyiapkan permintaan metadata rilis cloudflared: %w", err)
    }
    req.Header.Set("User-Agent", "HavenAMP-local-dev/1.0")
    req.Header.Set("Accept", "application/vnd.github+json")

    resp, err := client.Do(req)
    if err != nil {
        return "", nil, fmt.Errorf("gagal mengambil metadata rilis cloudflared: %w", err)
    }
    defer func() {
        _ = resp.Body.Close()
    }()

    if resp.StatusCode != http.StatusOK {
        return "", nil, fmt.Errorf("API rilis cloudflared mengembalikan status HTTP %d", resp.StatusCode)
    }

    raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseManifestBytes+1))
    if err != nil {
        return "", nil, fmt.Errorf("gagal membaca metadata rilis cloudflared: %w", err)
    }
    if int64(len(raw)) > maxReleaseManifestBytes {
        return "", nil, fmt.Errorf("metadata rilis cloudflared melebihi batas %d byte", maxReleaseManifestBytes)
    }

    var rel githubReleaseResponse
    if err := json.Unmarshal(raw, &rel); err != nil {
        return "", nil, fmt.Errorf("format JSON rilis cloudflared tidak valid: %w", err)
    }

    var assetURL string
    var digestRaw string
    for _, asset := range rel.Assets {
        if strings.EqualFold(strings.TrimSpace(asset.Name), cloudflaredAssetName) {
            assetURL = strings.TrimSpace(asset.BrowserDownloadURL)
            digestRaw = strings.TrimSpace(asset.Digest)
            break
        }
    }
    if assetURL == "" {
        return "", nil, fmt.Errorf("aset %s tidak ditemukan pada rilis terbaru cloudflared", cloudflaredAssetName)
    }
    if err := validateTunnelDownloadURL(assetURL, cloudflaredAllowedHosts, m.allowLoopbackHTTP); err != nil {
        return "", nil, fmt.Errorf("URL aset cloudflared tidak tepercaya: %w", err)
    }

    var expectedDigest []byte
    if digestRaw != "" {
        lower := strings.ToLower(digestRaw)
        if !strings.HasPrefix(lower, "sha256:") {
            return "", nil, fmt.Errorf("format digest aset cloudflared tidak didukung: %q", digestRaw)
        }
        expectedDigest, err = decodeSHA256Hex(digestRaw[len("sha256:"):])
        if err != nil {
            return "", nil, fmt.Errorf("digest SHA-256 aset cloudflared tidak valid: %w", err)
        }
    } else {
        expectedDigest, err = extractNamedSHA256FromReleaseBody(rel.Body, cloudflaredAssetName)
        if err != nil {
            return "", nil, fmt.Errorf("checksum SHA-256 untuk %s tidak ditemukan pada rilis cloudflared: %w", cloudflaredAssetName, err)
        }
    }

    return assetURL, expectedDigest, nil
}

func extractNamedSHA256FromReleaseBody(body string, assetName string) ([]byte, error) {
    target := strings.ToLower(strings.TrimSpace(assetName))
    scanner := bufio.NewScanner(strings.NewReader(body))
    for scanner.Scan() {
        line := strings.TrimSpace(scanner.Text())
        if line == "" || !strings.Contains(strings.ToLower(line), target) {
            continue
        }
        match := sha256HexPattern.FindString(line)
        if match == "" {
            continue
        }
        digest, err := decodeSHA256Hex(match)
        if err == nil {
            return digest, nil
        }
    }
    return nil, errors.New("checksum SHA-256 tidak tersedia atau korup")
}

func decodeSHA256Hex(raw string) ([]byte, error) {
    trimmed := strings.TrimSpace(raw)
    if len(trimmed) != sha256.Size*2 {
        return nil, fmt.Errorf("panjang hash SHA-256 tidak valid (%d karakter)", len(trimmed))
    }
    decoded, err := hex.DecodeString(trimmed)
    if err != nil || len(decoded) != sha256.Size {
        return nil, errors.New("encoding hex SHA-256 tidak valid")
    }
    return decoded, nil
}

func validateTunnelDownloadURL(rawURL string, allowedHosts []string, allowLoopbackHTTP bool) error {
    trimmed := strings.TrimSpace(rawURL)
    if trimmed == "" {
        return errors.New("URL unduhan kosong")
    }
    u, err := url.Parse(trimmed)
    if err != nil {
        return fmt.Errorf("URL unduhan tidak valid: %w", err)
    }
    if u.User != nil {
        return errors.New("URL unduhan tidak boleh mengandung userinfo")
    }
    host := strings.ToLower(strings.TrimSpace(u.Hostname()))
    if host == "" {
        return errors.New("hostname URL unduhan kosong")
    }

    scheme := strings.ToLower(u.Scheme)
    isLoopback := host == "127.0.0.1" || host == "localhost"
    if scheme == "http" {
        if allowLoopbackHTTP && isLoopback {
            return nil
        }
        return fmt.Errorf("skema HTTP tidak aman ditolak untuk host %q", host)
    }
    if scheme != "https" {
        return fmt.Errorf("skema URL %q tidak diizinkan", u.Scheme)
    }
    if allowLoopbackHTTP && isLoopback {
        return nil
    }
    for _, allowed := range allowedHosts {
        if strings.EqualFold(strings.TrimSpace(allowed), host) {
            return nil
        }
    }
    return fmt.Errorf("host unduhan %q tidak masuk daftar tepercaya", host)
}

func (m *Manager) buildDownloadClient(allowedHosts []string, timeout time.Duration) *http.Client {
    client := &http.Client{Timeout: timeout}
    if m.httpClient != nil {
        client.Transport = m.httpClient.Transport
        client.Jar = m.httpClient.Jar
        if m.httpClient.Timeout > 0 && m.httpClient.Timeout < timeout {
            client.Timeout = m.httpClient.Timeout
        }
    }
    allowLoopback := m.allowLoopbackHTTP
    client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
        if len(via) > maxDownloadRedirects {
            return fmt.Errorf("unduhan dihentikan setelah %d redirect", maxDownloadRedirects)
        }
        if err := validateTunnelDownloadURL(req.URL.String(), allowedHosts, allowLoopback); err != nil {
            return fmt.Errorf("redirect diblokir: %w", err)
        }
        return nil
    }
    return client
}

func (m *Manager) downloadToTempFile(
    ctx context.Context,
    dlURL string,
    allowedHosts []string,
    expectedDigest []byte,
    dstDir string,
    tempPattern string,
    provider string,
    label string,
    maxPercent int,
) (string, int64, int64, error) {
    if err := validateTunnelDownloadURL(dlURL, allowedHosts, m.allowLoopbackHTTP); err != nil {
        return "", 0, 0, fmt.Errorf("URL unduhan %s ditolak: %w", label, err)
    }

    dlCtx, cancel := ensureTimeout(ctx, downloadTimeout)
    defer cancel()

    client := m.buildDownloadClient(allowedHosts, downloadTimeout)

    req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, dlURL, nil)
    if err != nil {
        return "", 0, 0, fmt.Errorf("gagal menyiapkan permintaan unduh %s: %w", label, err)
    }
    req.Header.Set("User-Agent", "HavenAMP-local-dev/1.0")

    resp, err := client.Do(req)
    if err != nil {
        return "", 0, 0, fmt.Errorf("gagal mengunduh %s: %w", label, err)
    }
    defer func() {
        _ = resp.Body.Close()
    }()

    if resp.StatusCode != http.StatusOK {
        return "", 0, 0, fmt.Errorf("server unduhan %s mengembalikan status HTTP %d", label, resp.StatusCode)
    }
    if resp.ContentLength > maxDownloadArchiveBytes {
        return "", 0, 0, fmt.Errorf("ukuran unduhan %s melebihi batas aman (%d byte)", label, maxDownloadArchiveBytes)
    }

    outFile, err := os.CreateTemp(dstDir, tempPattern)
    if err != nil {
        return "", 0, 0, fmt.Errorf("gagal membuat file sementara di %s: %w", dstDir, err)
    }
    tmpPath := outFile.Name()
    keepTmp := false
    defer func() {
        if !keepTmp {
            _ = os.Remove(tmpPath)
        }
    }()

    total := resp.ContentLength
    limitedBody := io.LimitReader(resp.Body, maxDownloadArchiveBytes+1)
    hasher := sha256.New()
    writer := io.MultiWriter(outFile, hasher)
    var written int64
    buf := make([]byte, 32*1024)
    lastEmitAt := time.Time{}
    lastPercent := -1

    for {
        n, readErr := limitedBody.Read(buf)
        if n > 0 {
            written += int64(n)
            if written > maxDownloadArchiveBytes {
                _ = outFile.Close()
                return "", 0, 0, fmt.Errorf("ukuran unduhan %s melebihi batas aman (%d byte)", label, maxDownloadArchiveBytes)
            }
            if _, writeErr := writer.Write(buf[:n]); writeErr != nil {
                _ = outFile.Close()
                return "", 0, 0, fmt.Errorf("gagal menulis unduhan %s: %w", label, writeErr)
            }
            percent := 0
            if total > 0 {
                percent = int(written * int64(maxPercent) / total)
                if percent > maxPercent {
                    percent = maxPercent
                }
            }
            now := time.Now()
            if lastEmitAt.IsZero() || now.Sub(lastEmitAt) >= 100*time.Millisecond || (total > 0 && percent-lastPercent >= 2) {
                lastEmitAt = now
                lastPercent = percent
                m.emitDownloadProgress(DownloadProgress{
                    Provider:   provider,
                    Stage:      "downloading",
                    Downloaded: written,
                    Total:      total,
                    Percent:    percent,
                })
            }
        }
        if readErr == io.EOF {
            break
        }
        if readErr != nil {
            _ = outFile.Close()
            return "", 0, 0, fmt.Errorf("unduhan %s terputus: %w", label, readErr)
        }
    }

    if err := outFile.Close(); err != nil {
        return "", 0, 0, fmt.Errorf("gagal menutup file unduhan %s: %w", label, err)
    }

    if len(expectedDigest) > 0 {
        actualDigest := hasher.Sum(nil)
        if subtle.ConstantTimeCompare(actualDigest, expectedDigest) != 1 {
            return "", 0, 0, fmt.Errorf(
                "checksum SHA-256 %s tidak cocok: harap %s, dapat %s",
                label,
                hex.EncodeToString(expectedDigest),
                hex.EncodeToString(actualDigest),
            )
        }
    }

    if total <= 0 {
        total = written
    }
    keepTmp = true
    return tmpPath, written, total, nil
}

// Start menyalakan tunnel publik untuk satu proyek menggunakan penyedia pilihan (cloudflare atau ngrok)
// dan menunggu hingga URL publik berhasil dibaca dari output proses tunnel.
func (m *Manager) Start(ctx context.Context, opts StartOptions) (TunnelInfo, error) {
    if strings.TrimSpace(opts.ProjectID) == "" {
        return TunnelInfo{}, errors.New("ProjectID dan TargetURL wajib diisi untuk memulai tunnel")
    }
    if strings.TrimSpace(opts.TargetURL) == "" && opts.HTTPPort > 0 {
        opts.TargetURL = fmt.Sprintf("http://127.0.0.1:%d", opts.HTTPPort)
    }
    if strings.TrimSpace(opts.TargetURL) == "" {
        return TunnelInfo{}, errors.New("ProjectID dan TargetURL wajib diisi untuk memulai tunnel")
    }

    parsedTarget, err := url.Parse(strings.TrimSpace(opts.TargetURL))
    if err != nil || (parsedTarget.Scheme != "http" && parsedTarget.Scheme != "https") || strings.TrimSpace(parsedTarget.Host) == "" || parsedTarget.Hostname() == "" {
        return TunnelInfo{}, fmt.Errorf("TargetURL tunnel tidak valid: %q", opts.TargetURL)
    }
    opts.TargetURL = parsedTarget.String()

    if host := strings.TrimSpace(opts.OriginHost); host != "" {
        if len(host) > 253 || !originHostPattern.MatchString(host) {
            return TunnelInfo{}, fmt.Errorf("OriginHost tunnel tidak valid: %q", opts.OriginHost)
        }
        opts.OriginHost = host
    } else {
        opts.OriginHost = ""
    }

    provider := m.Provider()
    if strings.TrimSpace(opts.Provider) != "" {
        normProvider, normErr := NormalizeProvider(opts.Provider)
        if normErr != nil {
            return TunnelInfo{}, normErr
        }
        provider = normProvider
    }
    opts.Provider = provider

    m.mu.Lock()
    if existing, exists := m.tunnels[opts.ProjectID]; exists && existing.info.Running {
        info := existing.info
        m.mu.Unlock()
        return info, nil
    }
    if _, busy := m.starting[opts.ProjectID]; busy {
        m.mu.Unlock()
        return TunnelInfo{}, fmt.Errorf("tunnel untuk proyek %q sedang dalam proses dinyalakan", opts.ProjectID)
    }
    if m.starting == nil {
        m.starting = make(map[string]struct{})
    }
    m.starting[opts.ProjectID] = struct{}{}
    m.mu.Unlock()

    released := false
    defer func() {
        if released {
            return
        }
        m.mu.Lock()
        delete(m.starting, opts.ProjectID)
        m.mu.Unlock()
    }()

    var (
        binPath       string
        redactToken   string
        providerLabel = "cloudflared"
    )
    if provider == ProviderNgrok {
        providerLabel = "ngrok"
        binPath = m.FindNgrokBinary()
        if binPath == "" {
            return TunnelInfo{}, errors.New("ngrok.exe belum terpasang; klik Install ngrok terlebih dahulu")
        }
        configured, _, loadedToken := m.ensureNgrokAuthLoaded()
        if !configured || !fileExists(m.ManagedNgrokConfigPath()) {
            return TunnelInfo{}, errors.New("authtoken ngrok belum dikonfigurasi; simpan authtoken terlebih dahulu")
        }
        redactToken = loadedToken
    } else {
        binPath = m.FindBinary()
        if binPath == "" {
            return TunnelInfo{}, errors.New("cloudflared.exe belum ditemukan; klik Unduh cloudflared Otomatis terlebih dahulu")
        }
    }

    logFile, err := openProviderTunnelLog(m.logsDir, provider)
    if err != nil {
        return TunnelInfo{}, err
    }

    pr, pw := io.Pipe()
    cmd := m.buildCmd(binPath, opts)
    cmd.Stdout = pw
    cmd.Stderr = pw

    if err := cmd.Start(); err != nil {
        _ = pw.Close()
        _ = pr.Close()
        closeQuietly(logFile)
        return TunnelInfo{}, fmt.Errorf("gagal menjalankan %s: %w", providerLabel, err)
    }

    startedAt := time.Now().UTC()
    pid := cmd.Process.Pid
    entry := &activeTunnel{
        info: TunnelInfo{
            Provider:  provider,
            ProjectID: opts.ProjectID,
            Domain:    opts.Domain,
            TargetURL: opts.TargetURL,
            PID:       pid,
            Running:   true,
            StartedAt: startedAt,
        },
        cmd:  cmd,
        done: make(chan struct{}),
    }

    urlCh := make(chan string, 1)
    readerDone := make(chan struct{})

    go m.drainOutput(pr, logFile, entry, redactToken, urlCh, readerDone)
    go m.waitExit(opts.ProjectID, entry, pw, logFile, readerDone)

    m.mu.Lock()
    m.tunnels[opts.ProjectID] = entry
    delete(m.starting, opts.ProjectID)
    released = true
    m.mu.Unlock()

    waitCtx, cancel := ensureTimeout(ctx, m.startTimeout)
    defer cancel()

    select {
    case publicURL := <-urlCh:
        m.mu.Lock()
        entry.info.PublicURL = publicURL
        result := entry.info
        m.mu.Unlock()
        m.emitStatusChange()
        return result, nil

    case <-entry.done:
        return TunnelInfo{}, fmt.Errorf("%s berhenti sebelum URL publik terbentuk (%s)", providerLabel, entry.tailSummary())

    case <-waitCtx.Done():
        _ = m.Stop(opts.ProjectID)
        if provider == ProviderNgrok {
            return TunnelInfo{}, fmt.Errorf("batas waktu menunggu URL publik ngrok habis (%s)", entry.tailSummary())
        }
        return TunnelInfo{}, fmt.Errorf("batas waktu menunggu URL trycloudflare.com habis (%s)", entry.tailSummary())
    }
}

// Stop menghentikan pohon proses cloudflared milik satu proyek.
func (m *Manager) Stop(projectID string) error {
    m.mu.Lock()
    entry, exists := m.tunnels[projectID]
    if !exists {
        m.mu.Unlock()
        return nil
    }
    pid := entry.info.PID
    done := entry.done
    m.mu.Unlock()

    killErr := core.KillProcessTree(pid)
    if killErr != nil && entry.cmd != nil && entry.cmd.Process != nil {
        killErr = entry.cmd.Process.Kill()
    }

    timer := time.NewTimer(defaultStopTimeout)
    defer timer.Stop()

    select {
    case <-done:
        return nil
    case <-timer.C:
        if killErr != nil {
            return fmt.Errorf("gagal menghentikan tunnel proyek %q (PID %d): %w", projectID, pid, killErr)
        }
        return fmt.Errorf("tunnel proyek %q (PID %d) melewati batas waktu berhenti", projectID, pid)
    }
}

// StopAll menghentikan seluruh sesi Quick Tunnel yang sedang berjalan secara paralel.
func (m *Manager) StopAll() error {
    m.mu.Lock()
    ids := make([]string, 0, len(m.tunnels))
    for id := range m.tunnels {
        ids = append(ids, id)
    }
    m.mu.Unlock()

    if len(ids) == 0 {
        return nil
    }
    if len(ids) == 1 {
        return m.Stop(ids[0])
    }

    errs := make([]error, len(ids))
    var wg sync.WaitGroup
    for i, id := range ids {
        wg.Add(1)
        go func(idx int, projectID string) {
            defer wg.Done()
            errs[idx] = m.Stop(projectID)
        }(i, id)
    }
    wg.Wait()
    return errors.Join(errs...)
}

func (m *Manager) drainOutput(
    pr *io.PipeReader,
    logFile *os.File,
    entry *activeTunnel,
    redactToken string,
    urlCh chan<- string,
    readerDone chan<- struct{},
) {
    defer close(readerDone)
    defer func() {
        _ = pr.Close()
    }()

    scanner := bufio.NewScanner(pr)
    scanner.Buffer(make([]byte, 0, 16*1024), maxScannerLineBytes)

    urlSent := false
    for scanner.Scan() {
        line := scanner.Text()
        if redactToken != "" && strings.Contains(line, redactToken) {
            line = strings.ReplaceAll(line, redactToken, "[REDACTED]")
        }
        if entry.info.Provider == ProviderNgrok {
            if curToken := m.currentNgrokToken(); curToken != "" && curToken != redactToken && strings.Contains(line, curToken) {
                line = strings.ReplaceAll(line, curToken, "[REDACTED]")
            }
        }

        if logFile != nil {
            _, _ = fmt.Fprintf(logFile, "[%s] %s\n", entry.info.Domain, line)
        }

        trimmed := strings.TrimSpace(line)
        if trimmed != "" {
            entry.appendTail(trimmed)
        }

        if !urlSent {
            var (
                publicURL string
                ok        bool
            )
            if entry.info.Provider == ProviderNgrok {
                publicURL, ok = ExtractNgrokURL(line)
            } else {
                publicURL, ok = ExtractTryCloudflareURL(line)
            }
            if ok {
                urlSent = true
                urlCh <- publicURL
            }
        }
    }
    if scanErr := scanner.Err(); scanErr != nil {
        errLine := fmt.Sprintf("tunnel output read error: %v", scanErr)
        entry.appendTail(errLine)
        if logFile != nil {
            _, _ = fmt.Fprintf(logFile, "[%s] %s\n", entry.info.Domain, errLine)
        }
    }
}

func (m *Manager) waitExit(
    projectID string,
    entry *activeTunnel,
    pw *io.PipeWriter,
    logFile *os.File,
    readerDone <-chan struct{},
) {
    exitErr := entry.cmd.Wait()
    _ = pw.Close()
    <-readerDone
    closeQuietly(logFile)

    m.mu.Lock()
    entry.info.Running = false
    if exitErr != nil {
        entry.info.LastError = exitErr.Error()
    }
    if current, ok := m.tunnels[projectID]; ok && current == entry {
        delete(m.tunnels, projectID)
    }
    close(entry.done)
    m.mu.Unlock()
    m.emitStatusChange()
}

func (a *activeTunnel) appendTail(line string) {
    a.tailMu.Lock()
    defer a.tailMu.Unlock()

    a.lastLines = append(a.lastLines, line)
    if len(a.lastLines) > maxTailLines {
        a.lastLines = a.lastLines[len(a.lastLines)-maxTailLines:]
    }
}

func (a *activeTunnel) tailSummary() string {
    a.tailMu.Lock()
    defer a.tailMu.Unlock()

    if len(a.lastLines) == 0 {
        if a.info.Provider == ProviderNgrok {
            return "periksa koneksi internet, authtoken, dan log ngrok"
        }
        return "periksa koneksi internet dan log cloudflared"
    }
    return strings.Join(a.lastLines, " | ")
}

func (m *Manager) defaultCommand(binary string, opts StartOptions) *exec.Cmd {
    if opts.Provider == ProviderNgrok {
        return defaultNgrokCommand(binary, opts, m.ManagedNgrokConfigPath())
    }
    return defaultTunnelCommand(binary, opts)
}

func defaultTunnelCommand(binary string, opts StartOptions) *exec.Cmd {
    cmd := exec.Command(binary, BuildTunnelArgs(opts)...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    return cmd
}

func defaultNgrokCommand(binary string, opts StartOptions, configPath string) *exec.Cmd {
    cmd := exec.Command(binary, BuildNgrokArgs(opts, configPath)...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    return cmd
}

func openProviderTunnelLog(logsDir string, provider string) (*os.File, error) {
    if strings.TrimSpace(logsDir) == "" {
        return nil, nil
    }
    if err := os.MkdirAll(logsDir, 0o755); err != nil {
        return nil, fmt.Errorf("gagal membuat folder log tunnel %s: %w", logsDir, err)
    }
    fileName := "cloudflared.log"
    if provider == ProviderNgrok {
        fileName = "ngrok.log"
    }
    logPath := filepath.Join(logsDir, fileName)
    file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
    if err != nil {
        return nil, fmt.Errorf("gagal membuka log tunnel %s: %w", logPath, err)
    }
    return file, nil
}

func hasWindowsPEHeader(path string) bool {
    file, err := os.Open(path)
    if err != nil {
        return false
    }
    defer func() {
        _ = file.Close()
    }()

    var header [2]byte
    if _, err := io.ReadFull(file, header[:]); err != nil {
        return false
    }
    return header[0] == 'M' && header[1] == 'Z'
}

func ensureTimeout(ctx context.Context, fallback time.Duration) (context.Context, context.CancelFunc) {
    if ctx == nil {
        return context.WithTimeout(context.Background(), fallback)
    }
    if _, hasDeadline := ctx.Deadline(); hasDeadline {
        return ctx, func() {}
    }
    return context.WithTimeout(ctx, fallback)
}

func closeQuietly(file *os.File) {
    if file != nil {
        _ = file.Close()
    }
}

func fileExists(path string) bool {
    info, err := os.Stat(path)
    return err == nil && !info.IsDir()
}
