//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/drivers"
	"havenamp/internal/setup"
	"havenamp/internal/share"
	"havenamp/internal/ssl"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
)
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

// StartAllServices menyalakan PHP pool, Nginx, dan MySQL secara paralel untuk layanan yang terpasang.
func (a *App) StartAllServices() (ActionResult, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}, errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}
	vhostGen, registry := s.vhostGen, s.registry
	skipMySQL := s.cfg.SkipMySQLOnStartAll
	ordered := []drivers.ServiceDriver{s.php, s.nginx, s.mysql}
	if skipMySQL {
		ordered = []drivers.ServiceDriver{s.php, s.nginx}
	}

	if vhostGen != nil && registry != nil {
		_, _ = vhostGen.SyncAll(registry.List())
	}

	startedFlags := make([]bool, len(ordered))
	slotWarnings := make([]string, len(ordered))
	slotErrs := make([]error, len(ordered))

	var wg sync.WaitGroup
	wg.Add(len(ordered))
	for i, drv := range ordered {
		go func(idx int, d drivers.ServiceDriver) {
			defer wg.Done()
			if drv.ID() == "php" {
				if !d.IsInstalled() {
					slotWarnings[idx] = fmt.Sprintf("%s dilewati karena binary belum terpasang", d.DisplayName())
					return
				}
				if err := startPHPPoolsForSnapshot(s); err != nil {
					slotErrs[idx] = err
					slotWarnings[idx] = fmt.Sprintf("%s gagal menyala: %v", d.DisplayName(), err)
					return
				}
				startedFlags[idx] = true
				return
			}
			if !d.IsInstalled() {
				slotWarnings[idx] = fmt.Sprintf("%s dilewati karena binary belum terpasang", d.DisplayName())
				return
			}
			if err := d.Start(); err != nil {
				slotErrs[idx] = err
				slotWarnings[idx] = fmt.Sprintf("%s gagal menyala: %v", d.DisplayName(), err)
				return
			}
			startedFlags[idx] = true
		}(i, drv)
	}
	wg.Wait()
	a.emitPortConflicts(slotErrs...)

	warnings := make([]string, 0, len(ordered))
	startedCount := 0
	for i := range ordered {
		if startedFlags[i] {
			startedCount++
		}
		if slotWarnings[i] != "" {
			warnings = append(warnings, slotWarnings[i])
		}
	}

	a.refreshTrayTooltip()
	return formatStartAllResult(startedCount, warnings, skipMySQL), nil
}

func formatStartAllResult(startedCount int, warnings []string, skipMySQL bool) ActionResult {
	if startedCount == 0 && len(warnings) > 0 {
		return ActionResult{
			Success:  false,
			Message:  "Belum ada layanan yang berhasil menyala",
			Warnings: warnings,
		}
	}

	if len(warnings) > 0 {
		msg := fmt.Sprintf("%d layanan aktif dengan beberapa peringatan", startedCount)
		if skipMySQL {
			msg = fmt.Sprintf("%d layanan aktif dengan beberapa peringatan (MySQL mode on-demand)", startedCount)
		}
		return ActionResult{
			Success:  false,
			Message:  msg,
			Warnings: warnings,
		}
	}

	msg := fmt.Sprintf("%d layanan aktif dan siap digunakan", startedCount)
	if skipMySQL {
		msg = fmt.Sprintf("%d layanan aktif (MySQL dilewati — mode on-demand)", startedCount)
	}
	return ActionResult{
		Success:  true,
		Message:  msg,
		Warnings: warnings,
	}
}

// StopAllServices mematikan tunnel aktif, Nginx, PHP pool, dan MySQL secara paralel lalu menyapu proses tersisa.
func (a *App) StopAllServices() (ActionResult, error) {
	a.cancelDatabaseImport()
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}
	shareMgr := s.shareMgr
	ordered := make([]drivers.ServiceDriver, 0, 4)
	ordered = append(ordered, s.nginx, s.php, s.mysql)
	if s.mailpit != nil {
		ordered = append(ordered, s.mailpit)
	}
	pm := s.pm

	slotWarnings := make([]string, 1+len(ordered))
	var wg sync.WaitGroup
	wg.Add(len(ordered))
	if shareMgr != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := shareMgr.StopAll(); err != nil {
				slotWarnings[0] = fmt.Sprintf("Public Share Tunnel: %v", err)
			}
		}()
	}
	for i, drv := range ordered {
		go func(idx int, d drivers.ServiceDriver) {
			defer wg.Done()
			if d == nil {
				return
			}
			if d.ID() == "php" {
				if err := stopPHPPoolsForSnapshot(s); err != nil {
					slotWarnings[1+idx] = fmt.Sprintf("%s: %v", d.DisplayName(), err)
				}
				return
			}
			if err := d.Stop(); err != nil {
				slotWarnings[1+idx] = fmt.Sprintf("%s: %v", d.DisplayName(), err)
			}
		}(i, drv)
	}
	wg.Wait()

	warnings := make([]string, 0, len(slotWarnings)+1)
	for _, w := range slotWarnings {
		if w != "" {
			warnings = append(warnings, w)
		}
	}

	if pm != nil {
		if err := pm.StopAll(serviceStopTimeout); err != nil {
			warnings = append(warnings, err.Error())
		}
	}

	a.refreshTrayTooltip()

	return ActionResult{
		Success:  len(warnings) == 0,
		Message:  "Seluruh layanan telah dihentikan",
		Warnings: warnings,
	}, nil
}

// StartService menyalakan satu layanan spesifik (nginx, php, mysql, atau mailpit).
func (a *App) StartService(serviceID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	a.stateMu.RLock()
	drv, err := a.getDriverLocked(serviceID)
	a.stateMu.RUnlock()
	if err != nil {
		return err
	}

	if serviceID == "nginx" && s.vhostGen != nil && s.registry != nil {
		_, _ = s.vhostGen.SyncAll(s.registry.List())
	}
	if serviceID == "php" {
		err = startPHPPoolsForSnapshot(s)
	} else {
		err = drv.Start()
	}
	if err != nil {
		a.emitPortConflictIfAny(err)
	}

	a.refreshTrayTooltip()
	return err
}

// StopService menghentikan satu layanan spesifik.
func (a *App) StopService(serviceID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	a.stateMu.RLock()
	drv, err := a.getDriverLocked(serviceID)
	a.stateMu.RUnlock()
	if err != nil {
		return err
	}

	if serviceID == "mysql" {
		if a.dbCloneActive.Load() > 0 && !a.quitting.Load() {
			return errors.New("tidak dapat menghentikan MySQL saat duplikasi database sedang berlangsung")
		}
		a.cancelDatabaseImport()
	}
	if serviceID == "php" {
		err = stopPHPPoolsForSnapshot(s)
	} else {
		err = drv.Stop()
	}

	a.refreshTrayTooltip()
	return err
}

// ReloadService memuat ulang satu layanan spesifik tanpa mengganggu layanan lain.
func (a *App) ReloadService(serviceID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	a.stateMu.RLock()
	drv, err := a.getDriverLocked(serviceID)
	a.stateMu.RUnlock()
	if err != nil {
		return err
	}
	if serviceID == "nginx" && s.vhostGen != nil && s.registry != nil {
		_, _ = s.vhostGen.SyncAll(s.registry.List())
	}
	if serviceID == "php" {
		return reloadPHPPoolsForSnapshot(s)
	}
	return drv.Reload()
}

func (a *App) getDriverLocked(serviceID string) (drivers.ServiceDriver, error) {
	if a.initErr != nil {
		return nil, a.initErr
	}

	switch serviceID {
	case "nginx":
		return a.nginx, nil
	case "php":
		return a.php, nil
	case "mysql":
		return a.mysql, nil
	case "mailpit":
		if a.mailpit == nil {
			return nil, fmt.Errorf("layanan %q belum diinisialisasi", serviceID)
		}
		return a.mailpit, nil
	default:
		return nil, fmt.Errorf("layanan %q tidak dikenali", serviceID)
	}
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

// isRootCATrusted mengembalikan status apakah Root CA HavenAMP sudah dipercaya oleh store Windows.
func (a *App) isRootCATrusted() bool {
    a.stateMu.RLock()
    if a.initErr != nil || a.sslMgr == nil {
        a.stateMu.RUnlock()
        return false
    }
    sslMgr := a.sslMgr
    a.stateMu.RUnlock()

    return sslMgr.IsRootCATrusted()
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

