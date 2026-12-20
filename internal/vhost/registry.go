package vhost

import (
    "encoding/json"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "sync"
    "time"

    "havenamp/internal/config"
    "havenamp/internal/core"
)

const (
    FrameworkLaravel   = "laravel"
    FrameworkPHPPublic = "php-public"
    FrameworkWordPress = "wordpress"
    FrameworkPHP       = "php"
    FrameworkStatic    = "static"
    FrameworkProxy     = "proxy"
    PHPVersionGlobal   = "global"
    ProjectTypePHP     = config.ProjectTypePHP
    ProjectTypeProxy   = config.ProjectTypeProxy
)

var safeProjectPHPVersionPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Project mewakili satu proyek lokal lintas folder atau lintas drive pada projects.json.
type Project struct {
    ID           string    `json:"id"`
    Name         string    `json:"name"`
    Domain       string    `json:"domain"`
    RootPath     string    `json:"rootPath"`
    DocumentRoot string    `json:"documentRoot"`
    Framework    string    `json:"framework"`
    Type         string    `json:"type,omitempty"`
    ProxyPort    int       `json:"proxyPort,omitempty"`
    PHPVersion   string    `json:"phpVersion,omitempty"`
    SSLEnabled   bool      `json:"sslEnabled"`
    LANAccess    bool      `json:"lanAccess,omitempty"`
    LANIP        string    `json:"lanIp,omitempty"`
    AutoManaged  bool      `json:"autoManaged"`
    CreatedAt    time.Time `json:"createdAt"`
    UpdatedAt    time.Time `json:"updatedAt"`
}

// EffectiveProjectType mengembalikan tipe proyek efektif ("php" bila kosong untuk kompatibilitas projects.json lama).
func (p Project) EffectiveProjectType() string {
    return config.EffectiveProjectType(p.Type)
}

// IsProxy mengembalikan true jika proyek ini memakai upstream reverse proxy loopback.
func (p Project) IsProxy() bool {
    return p.EffectiveProjectType() == ProjectTypeProxy
}

type registryFile struct {
    Projects []Project `json:"projects"`
}

// Registry mengelola daftar proyek di runtime/config/projects.json secara aman.
type Registry struct {
    mu       sync.Mutex
    filePath string
    projects []Project
}

// NewRegistry memuat daftar proyek dari filePath atau membuat daftar kosong bila file belum ada.
func NewRegistry(filePath string) (*Registry, error) {
    if strings.TrimSpace(filePath) == "" {
        return nil, errors.New("path file Registry tidak boleh kosong")
    }

    reg := &Registry{
        filePath: filepath.Clean(filePath),
        projects: make([]Project, 0),
    }

    if err := reg.load(); err != nil {
        return nil, err
    }
    return reg, nil
}

// DetectProjectRoot memeriksa isi folder proyek untuk menentukan document root
// (misalnya folder public/ pada Laravel) dan tipe framework secara otomatis.
func DetectProjectRoot(rootPath string) (string, string) {
    cleanedRoot := filepath.Clean(rootPath)
    publicDir := filepath.Join(cleanedRoot, "public")
    publicIndexPHP := filepath.Join(publicDir, "index.php")

    if fileExists(filepath.Join(cleanedRoot, "artisan")) && fileExists(publicIndexPHP) {
        return publicDir, FrameworkLaravel
    }
    if fileExists(publicIndexPHP) {
        return publicDir, FrameworkPHPPublic
    }
    if fileExists(filepath.Join(cleanedRoot, "wp-config.php")) ||
        fileExists(filepath.Join(cleanedRoot, "wp-includes", "version.php")) {
        return cleanedRoot, FrameworkWordPress
    }
    if fileExists(filepath.Join(cleanedRoot, "index.php")) {
        return cleanedRoot, FrameworkPHP
    }

    return cleanedRoot, FrameworkStatic
}

// Add mendaftarkan folder proyek baru dari lokasi atau drive mana pun ke Registry.
func (r *Registry) Add(rootPath string, customDomain string) (Project, error) {
    absRoot, err := validateDirectory(rootPath)
    if err != nil {
        return Project{}, err
    }

    projectName := filepath.Base(absRoot)
    rawDomain := customDomain
    if strings.TrimSpace(rawDomain) == "" {
        rawDomain = projectName
    }

    domain, err := NormalizeDomain(rawDomain)
    if err != nil {
        return Project{}, err
    }
    if IsReservedDomain(domain) {
        return Project{}, fmt.Errorf("domain %q dicadangkan oleh HavenAMP dan tidak boleh dipakai proyek", domain)
    }

    docRoot, framework := DetectProjectRoot(absRoot)

    r.mu.Lock()
    defer r.mu.Unlock()

    for _, existing := range r.projects {
        if strings.EqualFold(existing.Domain, domain) {
            return Project{}, fmt.Errorf("domain %q sudah digunakan oleh proyek %q", domain, existing.Name)
        }
        if normalizePathKey(existing.RootPath) == normalizePathKey(absRoot) {
            return Project{}, fmt.Errorf("folder %q sudah terdaftar sebagai proyek %q", absRoot, existing.Domain)
        }
    }

    now := time.Now().UTC()
    project := Project{
        ID:           r.generateUniqueIDLocked(projectName),
        Name:         projectName,
        Domain:       domain,
        RootPath:     absRoot,
        DocumentRoot: docRoot,
        Framework:    framework,
        SSLEnabled:   false,
        AutoManaged:  true,
        CreatedAt:    now,
        UpdatedAt:    now,
    }

    r.projects = append(r.projects, project)
    if err := r.saveLocked(); err != nil {
        r.projects = r.projects[:len(r.projects)-1]
        return Project{}, err
    }

    return project, nil
}

// AddProxy mendaftarkan proyek reverse proxy loopback (127.0.0.1:<proxyPort>) tanpa syarat public/ atau file PHP.
func (r *Registry) AddProxy(rootPath string, customDomain string, proxyPort, nginxHTTPPort, nginxHTTPSPort int) (Project, error) {
    absRoot, err := validateDirectory(rootPath)
    if err != nil {
        return Project{}, err
    }
    if err := config.ValidateProxyPort(proxyPort, nginxHTTPPort, nginxHTTPSPort); err != nil {
        return Project{}, err
    }

    projectName := filepath.Base(absRoot)
    rawDomain := customDomain
    if strings.TrimSpace(rawDomain) == "" {
        rawDomain = projectName
    }

    domain, err := NormalizeDomain(rawDomain)
    if err != nil {
        return Project{}, err
    }
    if IsReservedDomain(domain) {
        return Project{}, fmt.Errorf("domain %q dicadangkan oleh HavenAMP dan tidak boleh dipakai proyek", domain)
    }

    r.mu.Lock()
    defer r.mu.Unlock()

    for _, existing := range r.projects {
        if strings.EqualFold(existing.Domain, domain) {
            return Project{}, fmt.Errorf("domain %q sudah digunakan oleh proyek %q", domain, existing.Name)
        }
        if normalizePathKey(existing.RootPath) == normalizePathKey(absRoot) {
            return Project{}, fmt.Errorf("folder %q sudah terdaftar sebagai proyek %q", absRoot, existing.Domain)
        }
    }

    now := time.Now().UTC()
    project := Project{
        ID:           r.generateUniqueIDLocked(projectName),
        Name:         projectName,
        Domain:       domain,
        RootPath:     absRoot,
        DocumentRoot: absRoot,
        Framework:    FrameworkProxy,
        Type:         ProjectTypeProxy,
        ProxyPort:    proxyPort,
        PHPVersion:   "",
        SSLEnabled:   false,
        AutoManaged:  true,
        CreatedAt:    now,
        UpdatedAt:    now,
    }

    r.projects = append(r.projects, project)
    if err := r.saveLocked(); err != nil {
        r.projects = r.projects[:len(r.projects)-1]
        return Project{}, err
    }

    return project, nil
}

// SetProxyPort memperbarui port upstream loopback proyek reverse proxy secara atomik.
func (r *Registry) SetProxyPort(id string, proxyPort, nginxHTTPPort, nginxHTTPSPort int) (Project, error) {
    if err := config.ValidateProxyPort(proxyPort, nginxHTTPPort, nginxHTTPSPort); err != nil {
        return Project{}, err
    }

    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            break
        }
    }
    if targetIdx == -1 {
        return Project{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    previous := r.projects[targetIdx]
    if !previous.IsProxy() {
        return Project{}, fmt.Errorf("proyek %s bukan proyek reverse proxy", previous.Domain)
    }
    if previous.ProxyPort == proxyPort {
        return previous, nil
    }

    updated := previous
    updated.ProxyPort = proxyPort
    updated.UpdatedAt = time.Now().UTC()

    r.projects[targetIdx] = updated
    if err := r.saveLocked(); err != nil {
        r.projects[targetIdx] = previous
        return Project{}, err
    }

    return updated, nil
}

// Relocate memindahkan jalur folder proyek yang sudah terdaftar ke lokasi/drive baru
// sambil mendeteksi ulang document root dan mempertahankan domain proyek.
func (r *Registry) Relocate(id string, newRootPath string) (Project, error) {
    absRoot, err := validateDirectory(newRootPath)
    if err != nil {
        return Project{}, err
    }

    docRoot, framework := DetectProjectRoot(absRoot)

    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            continue
        }
        if normalizePathKey(existing.RootPath) == normalizePathKey(absRoot) {
            return Project{}, fmt.Errorf("folder %q sudah terdaftar pada proyek lain (%s)", absRoot, existing.Domain)
        }
    }

    if targetIdx == -1 {
        return Project{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    previous := r.projects[targetIdx]
    updated := previous
    updated.RootPath = absRoot
    if previous.IsProxy() {
        updated.DocumentRoot = absRoot
        updated.Framework = FrameworkProxy
    } else {
        updated.DocumentRoot = docRoot
        updated.Framework = framework
    }
    updated.UpdatedAt = time.Now().UTC()

    r.projects[targetIdx] = updated
    if err := r.saveLocked(); err != nil {
        r.projects[targetIdx] = previous
        return Project{}, err
    }

    return updated, nil
}

// NormalizeProjectPHPVersion menormalkan pilihan versi PHP domain menjadi "global" atau ID versi spesifik.
func NormalizeProjectPHPVersion(raw string) string {
    trimmed := strings.TrimSpace(raw)
    if trimmed == "" || strings.EqualFold(trimmed, PHPVersionGlobal) {
        return PHPVersionGlobal
    }
    return trimmed
}

// SetPHPVersion menetapkan versi PHP per domain ("global" atau ID versi spesifik) secara atomik.
func (r *Registry) SetPHPVersion(id string, phpVersion string) (Project, error) {
    normalized := NormalizeProjectPHPVersion(phpVersion)
    if normalized != PHPVersionGlobal && !safeProjectPHPVersionPattern.MatchString(normalized) {
        return Project{}, fmt.Errorf("versi PHP proyek %q tidak valid", phpVersion)
    }

    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            break
        }
    }
    if targetIdx == -1 {
        return Project{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    previous := r.projects[targetIdx]
    if previous.IsProxy() {
        return Project{}, fmt.Errorf("proyek reverse proxy %s tidak menggunakan PHP-FPM", previous.Domain)
    }
    if previous.PHPVersion == normalized {
        return previous, nil
    }

    updated := previous
    updated.PHPVersion = normalized
    updated.UpdatedAt = time.Now().UTC()

    r.projects[targetIdx] = updated
    if err := r.saveLocked(); err != nil {
        r.projects[targetIdx] = previous
        return Project{}, err
    }

    return updated, nil
}

// SetSSL mengaktifkan atau menonaktifkan status HTTPS untuk satu proyek pada Registry.
func (r *Registry) SetSSL(id string, enabled bool) (Project, error) {
    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            break
        }
    }
    if targetIdx == -1 {
        return Project{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    previous := r.projects[targetIdx]
    if previous.SSLEnabled == enabled {
        return previous, nil
    }

    updated := previous
    updated.SSLEnabled = enabled
    updated.UpdatedAt = time.Now().UTC()

    r.projects[targetIdx] = updated
    if err := r.saveLocked(); err != nil {
        r.projects[targetIdx] = previous
        return Project{}, err
    }

    return updated, nil
}

// SetLANAccess mengaktifkan atau menonaktifkan akses LAN untuk satu proyek beserta IP IPv4 tervalidasi.
func (r *Registry) SetLANAccess(id string, enabled bool, lanIP string) (Project, error) {
    nextIP := ""
    if enabled {
        validIP, err := core.ValidateLANIPv4(lanIP)
        if err != nil {
            return Project{}, fmt.Errorf("IP LAN proyek tidak valid: %w", err)
        }
        nextIP = validIP
    }

    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            break
        }
    }
    if targetIdx == -1 {
        return Project{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    previous := r.projects[targetIdx]
    if previous.LANAccess == enabled && previous.LANIP == nextIP {
        return previous, nil
    }

    updated := previous
    updated.LANAccess = enabled
    updated.LANIP = nextIP
    updated.UpdatedAt = time.Now().UTC()

    r.projects[targetIdx] = updated
    if err := r.saveLocked(); err != nil {
        r.projects[targetIdx] = previous
        return Project{}, err
    }

    return updated, nil
}

// RestoreLANAccess memulihkan status LANAccess dan LANIP saat rollback tanpa memvalidasi ulang IP lama/kosong.
func (r *Registry) RestoreLANAccess(id string, enabled bool, lanIP string) error {
    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            break
        }
    }
    if targetIdx == -1 {
        return fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    previous := r.projects[targetIdx]
    if previous.LANAccess == enabled && previous.LANIP == lanIP {
        return nil
    }

    updated := previous
    updated.LANAccess = enabled
    updated.LANIP = lanIP
    updated.UpdatedAt = time.Now().UTC()

    r.projects[targetIdx] = updated
    if err := r.saveLocked(); err != nil {
        r.projects[targetIdx] = previous
        return err
    }

    return nil
}

// SyncLANIPForAll menyinkronkan IPv4 LAN terbaru pada seluruh proyek dengan LANAccess aktif.
func (r *Registry) SyncLANIPForAll(lanIP string) ([]Project, int, error) {
    validIP, err := core.ValidateLANIPv4(lanIP)
    if err != nil {
        return nil, 0, fmt.Errorf("IP LAN sinkronisasi tidak valid: %w", err)
    }

    r.mu.Lock()
    defer r.mu.Unlock()

    changed := 0
    for _, existing := range r.projects {
        if existing.LANAccess && existing.LANIP != validIP {
            changed++
        }
    }
    if changed == 0 {
        result := make([]Project, len(r.projects))
        copy(result, r.projects)
        return result, 0, nil
    }

    prev := make([]Project, len(r.projects))
    copy(prev, r.projects)
    now := time.Now().UTC()
    for i := range r.projects {
        if r.projects[i].LANAccess && r.projects[i].LANIP != validIP {
            r.projects[i].LANIP = validIP
            r.projects[i].UpdatedAt = now
        }
    }

    if err := r.saveLocked(); err != nil {
        r.projects = prev
        return nil, 0, err
    }

    result := make([]Project, len(r.projects))
    copy(result, r.projects)
    return result, changed, nil
}

// Remove menghapus proyek dari Registry berdasarkan ID dan mengembalikan data yang terhapus.
func (r *Registry) Remove(id string) (Project, error) {
    r.mu.Lock()
    defer r.mu.Unlock()

    targetIdx := -1
    for i, existing := range r.projects {
        if existing.ID == id {
            targetIdx = i
            break
        }
    }
    if targetIdx == -1 {
        return Project{}, fmt.Errorf("proyek dengan ID %q tidak ditemukan", id)
    }

    removed := r.projects[targetIdx]
    next := make([]Project, 0, len(r.projects)-1)
    next = append(next, r.projects[:targetIdx]...)
    next = append(next, r.projects[targetIdx+1:]...)

    prev := r.projects
    r.projects = next
    if err := r.saveLocked(); err != nil {
        r.projects = prev
        return Project{}, err
    }

    return removed, nil
}

// Get mencari satu proyek berdasarkan ID.
func (r *Registry) Get(id string) (Project, bool) {
    r.mu.Lock()
    defer r.mu.Unlock()

    for _, existing := range r.projects {
        if existing.ID == id {
            return existing, true
        }
    }
    return Project{}, false
}

// FindByDomain mencari proyek berdasarkan nama domain (tidak peka huruf besar/kecil).
func (r *Registry) FindByDomain(domain string) (Project, bool) {
    r.mu.Lock()
    defer r.mu.Unlock()

    for _, existing := range r.projects {
        if strings.EqualFold(existing.Domain, domain) {
            return existing, true
        }
    }
    return Project{}, false
}

// Count mengembalikan jumlah proyek yang terdaftar tanpa mengalokasikan salinan slice.
func (r *Registry) Count() int {
    r.mu.Lock()
    defer r.mu.Unlock()

    return len(r.projects)
}

// List mengembalikan salinan seluruh proyek yang terdaftar.
func (r *Registry) List() []Project {
    r.mu.Lock()
    defer r.mu.Unlock()

    result := make([]Project, len(r.projects))
    copy(result, r.projects)
    return result
}

// Domains mengembalikan seluruh domain dari proyek yang terdaftar untuk sinkronisasi file hosts.
func (r *Registry) Domains() []string {
    r.mu.Lock()
    defer r.mu.Unlock()

    domains := make([]string, 0, len(r.projects))
    for _, project := range r.projects {
        domains = append(domains, project.Domain)
    }
    return domains
}

func (r *Registry) load() error {
    raw, err := os.ReadFile(r.filePath)
    if err != nil {
        if errors.Is(err, os.ErrNotExist) {
            return nil
        }
        return fmt.Errorf("gagal membaca Registry %s: %w", r.filePath, err)
    }
    if len(raw) == 0 {
        return nil
    }

    var parsed registryFile
    if err := json.Unmarshal(raw, &parsed); err != nil {
        return fmt.Errorf("format JSON Registry %s rusak: %w", r.filePath, err)
    }
    if parsed.Projects != nil {
        r.projects = parsed.Projects
    }
    return nil
}

func (r *Registry) saveLocked() error {
    if err := os.MkdirAll(filepath.Dir(r.filePath), 0o755); err != nil {
        return fmt.Errorf("gagal membuat direktori Registry: %w", err)
    }

    payload, err := json.MarshalIndent(registryFile{Projects: r.projects}, "", "  ")
    if err != nil {
        return fmt.Errorf("gagal menyusun JSON Registry: %w", err)
    }

    tmpPath := r.filePath + ".tmp"
    if err := os.WriteFile(tmpPath, payload, 0o644); err != nil {
        return fmt.Errorf("gagal menulis file sementara Registry: %w", err)
    }
    if err := os.Rename(tmpPath, r.filePath); err != nil {
        _ = os.Remove(tmpPath)
        return fmt.Errorf("gagal mengganti file Registry secara atomik: %w", err)
    }
    return nil
}

func (r *Registry) generateUniqueIDLocked(projectName string) string {
    slug := strings.ToLower(strings.TrimSpace(projectName))
    slug = nonSlugCharPattern.ReplaceAllString(slug, "-")
    slug = multiDashPattern.ReplaceAllString(slug, "-")
    slug = strings.Trim(slug, ".-")
    if slug == "" {
        slug = "app"
    }

    baseID := "prj_" + slug
    candidate := baseID
    counter := 2

    for r.hasIDLocked(candidate) {
        candidate = fmt.Sprintf("%s_%d", baseID, counter)
        counter++
    }
    return candidate
}

func (r *Registry) hasIDLocked(id string) bool {
    for _, existing := range r.projects {
        if existing.ID == id {
            return true
        }
    }
    return false
}

func validateDirectory(dirPath string) (string, error) {
    if strings.TrimSpace(dirPath) == "" {
        return "", errors.New("path folder proyek tidak boleh kosong")
    }

    absPath, err := filepath.Abs(dirPath)
    if err != nil {
        return "", fmt.Errorf("gagal menyelesaikan path absolut %q: %w", dirPath, err)
    }

    info, err := os.Stat(absPath)
    if err != nil {
        return "", fmt.Errorf("folder proyek %q tidak ditemukan: %w", absPath, err)
    }
    if !info.IsDir() {
        return "", fmt.Errorf("path %q bukan sebuah direktori", absPath)
    }
    return absPath, nil
}

func normalizePathKey(p string) string {
    return strings.ToLower(filepath.Clean(p))
}

func fileExists(path string) bool {
    info, err := os.Stat(path)
    return err == nil && !info.IsDir()
}