//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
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

