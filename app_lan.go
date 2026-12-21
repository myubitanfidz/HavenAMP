//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/ssl"
	"havenamp/internal/sys"
)

const (
	lanFirewallInspectTimeout = 5 * time.Second
	lanFirewallActionTimeout  = 30 * time.Second
)

// LANNetworkState merangkum status jaringan IPv4 LAN, aturan Firewall Private, dan kebutuhan sinkronisasi IP.
type LANNetworkState struct {
	CurrentIP            string                `json:"currentIp"`
	Candidates           []core.LANIPCandidate `json:"candidates"`
	FirewallEnabled      bool                  `json:"firewallEnabled"`
	FirewallMessage      string                `json:"firewallMessage"`
	HTTPPort             int                   `json:"httpPort"`
	HTTPSPort            int                   `json:"httpsPort"`
	NeedsIPSync          bool                  `json:"needsIpSync"`
	StaleLANProjectCount int                   `json:"staleLanProjectCount"`
	ActiveLANCount       int                   `json:"activeLanCount"`
}

type sslCertBackup struct {
	pair       ssl.CertPair
	certData   []byte
	certExists bool
	keyData    []byte
	keyExists  bool
}

func captureSSLCertBackup(mgr *ssl.Manager, domain string) (sslCertBackup, error) {
	pair := mgr.DomainCertPaths(domain)
	certData, certExists, err := readOptionalFile(pair.CertPath)
	if err != nil {
		return sslCertBackup{}, fmt.Errorf("gagal membaca sertifikat %s: %w", pair.CertPath, err)
	}
	keyData, keyExists, err := readOptionalFile(pair.KeyPath)
	if err != nil {
		return sslCertBackup{}, fmt.Errorf("gagal membaca kunci privat %s: %w", pair.KeyPath, err)
	}
	return sslCertBackup{
		pair:       pair,
		certData:   certData,
		certExists: certExists,
		keyData:    keyData,
		keyExists:  keyExists,
	}, nil
}

func restoreSSLCertBackup(b sslCertBackup) error {
	var errs []error
	if err := restoreOptionalFile(b.pair.CertPath, b.certData, b.certExists); err != nil {
		errs = append(errs, err)
	}
	if !b.keyExists {
		if err := os.Remove(b.pair.KeyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("gagal menghapus kunci privat rollback %s: %w", b.pair.KeyPath, err))
		}
		return errors.Join(errs...)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(b.pair.KeyPath), ".sslkey-*.tmp")
	if err != nil {
		errs = append(errs, fmt.Errorf("gagal membuat file sementara kunci privat %s: %w", b.pair.KeyPath, err))
		return errors.Join(errs...)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(b.keyData); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		errs = append(errs, fmt.Errorf("gagal menulis kunci privat sementara %s: %w", b.pair.KeyPath, err))
		return errors.Join(errs...)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		errs = append(errs, fmt.Errorf("gagal menutup kunci privat sementara %s: %w", b.pair.KeyPath, err))
		return errors.Join(errs...)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		errs = append(errs, fmt.Errorf("gagal mengatur izin kunci privat sementara %s: %w", b.pair.KeyPath, err))
		return errors.Join(errs...)
	}
	if err := sys.RestrictPathACL(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		errs = append(errs, fmt.Errorf("gagal mengunci ACL kunci privat sementara %s: %w", b.pair.KeyPath, err))
		return errors.Join(errs...)
	}
	if err := os.Rename(tmpPath, b.pair.KeyPath); err != nil {
		_ = os.Remove(tmpPath)
		errs = append(errs, fmt.Errorf("gagal memulihkan kunci privat %s: %w", b.pair.KeyPath, err))
	}
	return errors.Join(errs...)
}

func effectiveLANPorts(s appSnapshot) (int, int) {
	httpPort := s.cfg.Ports.HTTP
	if httpPort <= 0 {
		httpPort = config.DefaultHTTPPort
	}
	httpsPort := s.cfg.Ports.HTTPS
	if httpsPort <= 0 {
		httpsPort = config.DefaultHTTPSPort
	}
	return httpPort, httpsPort
}

func detectLANIPForSnapshot(s appSnapshot) (string, []core.LANIPCandidate, error) {
	fn := s.detectLANIPFn
	if fn == nil {
		fn = core.DetectPrimaryLANIPv4
	}
	ip, candidates, err := fn()
	if candidates == nil {
		candidates = []core.LANIPCandidate{}
	}
	return ip, candidates, err
}

func (a *App) runNginxMutationTx(
	s appSnapshot,
	actionLabel string,
	mutate func() (func() []string, error),
) ActionResult {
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
	var rollbackMutate func() []string
	rollback := func(cause error) ActionResult {
		var warnings []string
		if rollbackMutate != nil {
			warnings = append(warnings, rollbackMutate()...)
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

	rollbackMutate, err = mutate()
	if err != nil {
		return rollback(err)
	}

	if _, syncErr := s.vhostGen.SyncAll(s.registry.List()); syncErr != nil {
		return rollback(fmt.Errorf("gagal menyinkronkan vhost Nginx: %w", syncErr))
	}

	if s.nginx != nil && (s.nginx.IsInstalled() || pathExists(nginxConfPath)) {
		nginxConfTouched = true
		if mapErr := s.nginx.EnsureWebSocketMap(); mapErr != nil {
			return rollback(fmt.Errorf("gagal memperbarui map WebSocket nginx.conf (%s dibatalkan otomatis): %w", actionLabel, mapErr))
		}
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if _, valErr := a.validateNginxBeforeReload(ctx, s); valErr != nil {
		return rollback(fmt.Errorf("pra-validasi nginx -t gagal (%s dibatalkan otomatis): %w", actionLabel, valErr))
	}

	if s.nginx != nil && s.nginx.Status().Running {
		if reloadErr := s.nginx.Reload(); reloadErr != nil {
			return rollback(fmt.Errorf("reload Nginx gagal (%s dibatalkan otomatis): %w", actionLabel, reloadErr))
		}
	}

	a.invalidateDiagnosticsCache()
	return ActionResult{Success: true}
}

const lanFirewallCacheTTL = 20 * time.Second

type lanFirewallCacheKey struct {
	nginxExe  string
	httpPort  int
	httpsPort int
}

func (a *App) invalidateLANFirewallCache() {
	a.lanFWCacheMu.Lock()
	a.lanFWCacheValid = false
	a.lanFWCacheAt = time.Time{}
	a.lanFWCacheStatus = core.LANFirewallStatus{}
	a.lanFWCacheMu.Unlock()
}

// GetLANNetworkState membaca status IPv4 LAN, aturan Windows Firewall Private, dan jumlah proyek LAN secara read-only.
func (a *App) GetLANNetworkState() LANNetworkState {
	state := LANNetworkState{
		Candidates: []core.LANIPCandidate{},
	}

	s, err := a.snapshot()
	if err != nil {
		state.FirewallMessage = fmt.Sprintf("State aplikasi belum siap: %v", err)
		return state
	}

	httpPort, httpsPort := effectiveLANPorts(s)
	state.HTTPPort = httpPort
	state.HTTPSPort = httpsPort

	currentIP, candidates, detectErr := detectLANIPForSnapshot(s)
	state.Candidates = candidates
	var detectNote string
	if detectErr == nil {
		state.CurrentIP = currentIP
	} else if !errors.Is(detectErr, core.ErrNoLANIPv4) {
		detectNote = fmt.Sprintf("Gagal mendeteksi IPv4 LAN: %v", detectErr)
	}

	if s.registry != nil {
		for _, proj := range s.registry.List() {
			if !proj.LANAccess {
				continue
			}
			state.ActiveLANCount++
			if state.CurrentIP != "" && proj.LANIP != state.CurrentIP {
				state.StaleLANProjectCount++
			}
		}
	}
	state.NeedsIPSync = state.StaleLANProjectCount > 0

	nginxExe := s.paths.NginxBinary()
	fwKey := lanFirewallCacheKey{
		nginxExe:  strings.ToLower(filepath.Clean(nginxExe)),
		httpPort:  httpPort,
		httpsPort: httpsPort,
	}

	var fwStatus core.LANFirewallStatus
	var fwErr error
	cacheHit := false

	a.lanFWCacheMu.Lock()
	if a.lanFWCacheValid && a.lanFWCacheKey == fwKey && time.Since(a.lanFWCacheAt) < lanFirewallCacheTTL {
		fwStatus = a.lanFWCacheStatus
		cacheHit = true
	}
	a.lanFWCacheMu.Unlock()

	if !cacheHit {
		baseCtx := s.ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		inspectCtx, cancel := context.WithTimeout(baseCtx, lanFirewallInspectTimeout)
		defer cancel()

		inspectFn := s.inspectLANFirewallFn
		if inspectFn == nil {
			inspectFn = core.InspectLANFirewallStatus
		}
		fwStatus, fwErr = inspectFn(inspectCtx, nginxExe, httpPort, httpsPort)
		if fwErr == nil {
			a.lanFWCacheMu.Lock()
			a.lanFWCacheValid = true
			a.lanFWCacheKey = fwKey
			a.lanFWCacheStatus = fwStatus
			a.lanFWCacheAt = time.Now()
			a.lanFWCacheMu.Unlock()
		}
	}
	if fwErr != nil {
		state.FirewallEnabled = false
		state.FirewallMessage = fmt.Sprintf("Gagal memeriksa status Firewall: %v", fwErr)
	} else {
		state.FirewallEnabled = fwStatus.Enabled
		state.FirewallMessage = fwStatus.Message
	}
	if detectNote != "" {
		if state.FirewallMessage != "" {
			state.FirewallMessage += " | " + detectNote
		} else {
			state.FirewallMessage = detectNote
		}
	}
	return state
}

// ToggleProjectLANAccess mengaktifkan atau menonaktifkan akses LAN (sslip.io) untuk satu proyek dengan rollback atomik.
func (a *App) ToggleProjectLANAccess(projectID string, enabled bool) ActionResult {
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
	if !proj.AutoManaged {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Proyek %s tidak dikelola otomatis (autoManaged=false), sehingga akses LAN tidak dapat diubah otomatis", proj.Domain),
		}
	}

	httpPort, httpsPort := effectiveLANPorts(s)

	var (
		targetIP  string
		lanDomain string
	)
	if enabled {
		ip, _, detectErr := detectLANIPForSnapshot(s)
		if detectErr != nil {
			return ActionResult{Success: false, Message: fmt.Sprintf("Tidak dapat mengaktifkan akses LAN: %v", detectErr)}
		}
		targetIP = ip
		lanDomain, err = core.BuildSSLIPDomain(proj.Domain, targetIP)
		if err != nil {
			return ActionResult{Success: false, Message: fmt.Sprintf("Gagal membentuk domain sslip.io: %v", err)}
		}
	}

	if proj.LANAccess == enabled && (!enabled || proj.LANIP == targetIP) {
		if !enabled {
			return ActionResult{
				Success: true,
				Message: fmt.Sprintf("Akses LAN sudah nonaktif untuk %s", proj.Domain),
			}
		}
		accessURL := formatHTTPURL(lanDomain, httpPort)
		if proj.SSLEnabled {
			accessURL = formatHTTPSURL(lanDomain, httpsPort)
		}
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Akses LAN sudah aktif untuk %s di %s", proj.Domain, accessURL),
			Data:    accessURL,
		}
	}

	var certBackup sslCertBackup
	if proj.SSLEnabled && s.sslMgr != nil {
		certBackup, err = captureSSLCertBackup(s.sslMgr, proj.Domain)
		if err != nil {
			return ActionResult{Success: false, Message: fmt.Sprintf("Gagal mengambil snapshot sertifikat SSL: %v", err)}
		}
	}

	prevLAN := proj.LANAccess
	prevLANIP := proj.LANIP

	res := a.runNginxMutationTx(s, "perubahan LAN", func() (func() []string, error) {
		certTouched := false
		registryTouched := false
		rollbackFn := func() []string {
			var warnings []string
			if registryTouched {
				if rbErr := s.registry.RestoreLANAccess(proj.ID, prevLAN, prevLANIP); rbErr != nil {
					warnings = append(warnings, fmt.Sprintf("rollback registry LAN gagal: %v", rbErr))
				}
			}
			if certTouched {
				if rbErr := restoreSSLCertBackup(certBackup); rbErr != nil {
					warnings = append(warnings, fmt.Sprintf("rollback sertifikat SSL gagal: %v", rbErr))
				}
			}
			return warnings
		}

		if proj.SSLEnabled && s.sslMgr != nil {
			certTouched = true
			if enabled {
				if _, certErr := s.sslMgr.EnsureDomainCertWithSANs(proj.Domain, []string{lanDomain}); certErr != nil {
					return rollbackFn, fmt.Errorf("gagal memperbarui sertifikat SSL dengan SAN LAN %s: %w", lanDomain, certErr)
				}
			} else {
				if _, certErr := s.sslMgr.EnsureDomainCert(proj.Domain); certErr != nil {
					return rollbackFn, fmt.Errorf("gagal memulihkan sertifikat SSL domain %s: %w", proj.Domain, certErr)
				}
			}
		}

		registryTouched = true
		if _, setErr := s.registry.SetLANAccess(proj.ID, enabled, targetIP); setErr != nil {
			return rollbackFn, fmt.Errorf("gagal menyimpan status akses LAN: %w", setErr)
		}
		return rollbackFn, nil
	})
	if !res.Success {
		return res
	}

	if !enabled {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Akses LAN dinonaktifkan untuk %s (kembali loopback-only)", proj.Domain),
		}
	}

	accessURL := formatHTTPURL(lanDomain, httpPort)
	if proj.SSLEnabled {
		accessURL = formatHTTPSURL(lanDomain, httpsPort)
	}
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Akses LAN aktif untuk %s di %s", proj.Domain, accessURL),
		Data:    accessURL,
	}
}

// SyncAllLANProjectIPs menyelaraskan seluruh proyek LAN ke alamat IPv4 terbaru beserta SAN SSL dan reload Nginx.
func (a *App) SyncAllLANProjectIPs() ActionResult {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if s.registry == nil || s.vhostGen == nil {
		return ActionResult{Success: false, Message: "Registry proyek atau generator vhost belum siap"}
	}

	currentIP, _, detectErr := detectLANIPForSnapshot(s)
	if detectErr != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("Gagal mendeteksi IPv4 LAN terbaru: %v", detectErr)}
	}

	existingProjects := s.registry.List()
	prevIPs := make(map[string]string)
	certBackups := make([]sslCertBackup, 0)
	staleSSLProjects := make([]string, 0)

	for _, proj := range existingProjects {
		if !proj.LANAccess || proj.LANIP == currentIP {
			continue
		}
		prevIPs[proj.ID] = proj.LANIP
		if proj.SSLEnabled && s.sslMgr != nil {
			backup, capErr := captureSSLCertBackup(s.sslMgr, proj.Domain)
			if capErr != nil {
				return ActionResult{Success: false, Message: fmt.Sprintf("Gagal mengambil snapshot sertifikat SSL %s: %v", proj.Domain, capErr)}
			}
			certBackups = append(certBackups, backup)
			staleSSLProjects = append(staleSSLProjects, proj.Domain)
		}
	}

	if len(prevIPs) == 0 {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Semua proyek LAN sudah menggunakan IP %s", currentIP),
			Data:    currentIP,
		}
	}

	changedCount := 0
	res := a.runNginxMutationTx(s, "sinkronisasi IP LAN", func() (func() []string, error) {
		registryTouched := false
		certsTouched := false
		rollbackFn := func() []string {
			var warnings []string
			if registryTouched {
				for id, oldIP := range prevIPs {
					if rbErr := s.registry.RestoreLANAccess(id, true, oldIP); rbErr != nil {
						warnings = append(warnings, fmt.Sprintf("rollback IP LAN %s gagal: %v", id, rbErr))
					}
				}
			}
			if certsTouched {
				for _, b := range certBackups {
					if rbErr := restoreSSLCertBackup(b); rbErr != nil {
						warnings = append(warnings, fmt.Sprintf("rollback sertifikat SSL %s gagal: %v", b.pair.CertPath, rbErr))
					}
				}
			}
			return warnings
		}

		registryTouched = true
		_, count, syncErr := s.registry.SyncLANIPForAll(currentIP)
		if syncErr != nil {
			return rollbackFn, fmt.Errorf("gagal memperbarui IP LAN proyek: %w", syncErr)
		}
		changedCount = count

		if len(staleSSLProjects) > 0 && s.sslMgr != nil {
			certsTouched = true
			for _, domain := range staleSSLProjects {
				lanDomain, domErr := core.BuildSSLIPDomain(domain, currentIP)
				if domErr != nil {
					return rollbackFn, fmt.Errorf("gagal membentuk domain sslip.io untuk %s: %w", domain, domErr)
				}
				if _, certErr := s.sslMgr.EnsureDomainCertWithSANs(domain, []string{lanDomain}); certErr != nil {
					return rollbackFn, fmt.Errorf("gagal memperbarui sertifikat SSL %s dengan SAN %s: %w", domain, lanDomain, certErr)
				}
			}
		}
		return rollbackFn, nil
	})
	if !res.Success {
		return res
	}

	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("%d proyek LAN disinkronkan ke IP %s", changedCount, currentIP),
		Data:    currentIP,
	}
}

// SetLANFirewallAccess membuat atau menghapus aturan Windows Firewall khusus jaringan Private untuk Nginx.
func (a *App) SetLANFirewallAccess(enabled bool) ActionResult {
	if !a.lanFirewallBusy.CompareAndSwap(false, true) {
		return ActionResult{
			Success: false,
			Message: "Perubahan aturan Windows Firewall sedang berjalan; tunggu hingga selesai",
		}
	}
	defer a.lanFirewallBusy.Store(false)

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	httpPort, httpsPort := effectiveLANPorts(s)
	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(baseCtx, lanFirewallActionTimeout)
	defer cancel()

	if enabled {
		enableFn := s.enableLANFirewallFn
		if enableFn == nil {
			enableFn = core.EnableLANFirewallRules
		}
		err = enableFn(runCtx, s.paths.NginxBinary(), httpPort, httpsPort)
	} else {
		disableFn := s.disableLANFirewallFn
		if disableFn == nil {
			disableFn = core.DisableLANFirewallRules
		}
		err = disableFn(runCtx)
	}

	if err != nil {
		if errors.Is(err, core.ErrFirewallUACCancelled) {
			return ActionResult{Success: false, Message: core.ErrFirewallUACCancelled.Error()}
		}
		return ActionResult{Success: false, Message: fmt.Sprintf("Gagal memperbarui aturan Windows Firewall: %v", err)}
	}

	a.invalidateLANFirewallCache()
	a.invalidateDiagnosticsCache()

	if enabled {
		return ActionResult{
			Success: true,
			Message: fmt.Sprintf("Aturan Windows Firewall khusus jaringan Private diaktifkan untuk port %d dan %d", httpPort, httpsPort),
		}
	}
	return ActionResult{
		Success: true,
		Message: "Aturan Windows Firewall LAN HavenAMP berhasil dihapus",
	}
}
