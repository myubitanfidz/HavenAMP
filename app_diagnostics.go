//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/diagnostics"
	"havenamp/internal/vhost"
)

const diagnosticSelfHealTimeout = 45 * time.Second

type diagFlightCall struct {
	done   chan struct{}
	report diagnostics.Report
	gen    uint64
}

func cloneDiagnosticsReport(r diagnostics.Report) diagnostics.Report {
	out := r
	if len(r.Items) > 0 {
		out.Items = make([]diagnostics.CheckItem, len(r.Items))
		for i, item := range r.Items {
			clonedItem := item
			if len(item.Details) > 0 {
				clonedItem.Details = append([]string(nil), item.Details...)
			}
			if len(item.Conflicts) > 0 {
				clonedItem.Conflicts = append([]diagnostics.PortConflictProcess(nil), item.Conflicts...)
			}
			out.Items[i] = clonedItem
		}
	}
	return out
}

func (a *App) invalidateDiagnosticsCache() {
	a.diagCacheMu.Lock()
	a.diagCacheValid = false
	a.diagCacheReport = diagnostics.Report{}
	a.diagCacheAt = time.Time{}
	a.diagCacheGen++
	a.diagCacheMu.Unlock()
}

// RunDiagnostics menjalankan empat pemeriksaan kesehatan sistem secara paralel dan read-only (tanpa memicu UAC),
// dengan single-flight dan memoization TTL singkat agar panggilan berdekatan tidak memicu netsh.exe ganda.
func (a *App) RunDiagnostics() (diagnostics.Report, error) {
	s, err := a.snapshot()
	if err != nil {
		return diagnostics.Report{}, err
	}

	a.diagCacheMu.Lock()
	if a.diagCacheValid && time.Since(a.diagCacheAt) < diagnosticsCacheTTL {
		cached := cloneDiagnosticsReport(a.diagCacheReport)
		a.diagCacheMu.Unlock()
		return cached, nil
	}
	if call := a.diagInFlight; call != nil && call.gen == a.diagCacheGen {
		a.diagCacheMu.Unlock()
		<-call.done
		return cloneDiagnosticsReport(call.report), nil
	}
	call := &diagFlightCall{
		done: make(chan struct{}),
		gen:  a.diagCacheGen,
	}
	a.diagInFlight = call
	a.diagCacheMu.Unlock()

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	report := a.diagnosticsEngine(s).RunAll(ctx)

	a.diagCacheMu.Lock()
	call.report = report
	if a.diagInFlight == call {
		a.diagInFlight = nil
	}
	if a.diagCacheGen == call.gen {
		a.diagCacheValid = true
		a.diagCacheReport = cloneDiagnosticsReport(report)
		a.diagCacheAt = time.Now()
	}
	a.diagCacheMu.Unlock()
	close(call.done)

	return cloneDiagnosticsReport(report), nil
}

// RunDiagnosticSelfHeal menjalankan perbaikan terkendali untuk satu checkID yang sah dan mengembalikan hasil recheck.
func (a *App) RunDiagnosticSelfHeal(checkID string) (diagnostics.HealResult, error) {
	id := diagnostics.CheckID(strings.TrimSpace(checkID))
	if !diagnostics.IsValidCheckID(id) {
		return diagnostics.HealResult{}, fmt.Errorf("diagnostics: check ID %q tidak valid", checkID)
	}

	if !a.diagHealMu.TryLock() {
		return diagnostics.HealResult{}, errors.New("diagnostics: perbaikan diagnostik sedang berjalan; tunggu hingga selesai")
	}
	defer a.diagHealMu.Unlock()
	defer a.invalidateDiagnosticsCache()

	s, err := a.snapshot()
	if err != nil {
		return diagnostics.HealResult{}, err
	}

	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, diagnosticSelfHealTimeout)
	defer cancel()

	return a.diagnosticsEngine(s).SelfHeal(ctx, id)
}

func (a *App) diagnosticsEngine(s appSnapshot) *diagnostics.Engine {
	if a.diagEngineFn != nil {
		return a.diagEngineFn(s)
	}

	activeProjectsFn := func() []diagnostics.ProjectInfo {
		if s.registry == nil {
			return nil
		}
		projects := s.registry.List()
		out := make([]diagnostics.ProjectInfo, 0, len(projects))
		for _, p := range projects {
			out = append(out, diagnostics.ProjectInfo{
				Domain:     p.Domain,
				SSLEnabled: p.SSLEnabled,
			})
		}
		return out
	}

	ownedPIDsFn := func() map[int]bool {
		return a.ownServicePIDs(s.nginx, s.php, s.mysql)
	}

	probes := map[diagnostics.CheckID]diagnostics.ProbeFunc{
		diagnostics.CheckIDNTFSACL: func(ctx context.Context) (diagnostics.CheckItem, error) {
			targets := diagnostics.ProbeNTFSACLWindows(s.paths.Root)
			return diagnostics.EvaluateNTFSACL(targets), nil
		},
		diagnostics.CheckIDSSLRootCA: func(ctx context.Context) (diagnostics.CheckItem, error) {
			if s.sslMgr == nil {
				return diagnostics.CheckItem{}, errors.New("pengelola SSL belum siap")
			}
			var sslDomains []string
			for _, p := range activeProjectsFn() {
				if p.SSLEnabled {
					sslDomains = append(sslDomains, p.Domain)
				}
			}
			if shouldAuditMailpitSSL(s.mailpit, s.sslMgr) {
				sslDomains = append(sslDomains, vhost.DefaultMailpitDomain)
			}
			snap := diagnostics.ProbeSSLWindows(
				s.sslMgr.RootCertPath(),
				s.sslMgr.RootKeyPath(),
				sslDomains,
				func(domain string) string {
					return s.sslMgr.DomainCertPaths(domain).CertPath
				},
			)
			return diagnostics.EvaluateSSL(time.Now(), snap), nil
		},
		diagnostics.CheckIDPortConflicts: func(ctx context.Context) (diagnostics.CheckItem, error) {
			var phpPorts []int
			if s.php != nil {
				phpPorts = s.php.WorkerPorts()
			}
			in := diagnostics.ProbePortConflictsWindows(
				ctx,
				diagnostics.ServicePorts{
					HTTP:           s.cfg.Ports.HTTP,
					HTTPS:          s.cfg.Ports.HTTPS,
					MySQL:          s.cfg.Ports.MySQL,
					PHPWorkerPorts: phpPorts,
				},
				ownedPIDsFn(),
				s.paths.Root,
			)
			return diagnostics.EvaluatePortConflicts(in, diagnostics.CanBindLoopbackTCP).Item, nil
		},
		diagnostics.CheckIDHostsHelper: func(ctx context.Context) (diagnostics.CheckItem, error) {
			helperPath := a.cachedHostsHelperPath(s.paths.BinDir)
			domains := collectManagedDomains(s.registry, s.paths, s.mailpit)
			return diagnostics.ProbeHostsAndHelper(helperPath, vhost.DefaultWindowsHostsPath, domains), nil
		},
	}

	healers := map[diagnostics.CheckID]diagnostics.HealFunc{
		diagnostics.CheckIDNTFSACL: func(ctx context.Context) (string, error) {
			helperPath := a.cachedHostsHelperPath(s.paths.BinDir)
			if err := diagnostics.ValidatePEBinary(helperPath); err != nil {
				return "", fmt.Errorf("havenamp-hosts.exe tidak valid: %w", err)
			}
			a.opMu.Lock()
			defer a.opMu.Unlock()
			if err := vhost.RunHardenACLElevated(ctx, helperPath, s.paths.Root); err != nil {
				return "", mapDiagnosticUACError(err)
			}
			return "NTFS ACL direktori sensitif berhasil dikunci ulang", nil
		},
		diagnostics.CheckIDSSLRootCA: func(ctx context.Context) (string, error) {
			if s.sslMgr == nil {
				return "", errors.New("pengelola SSL belum siap")
			}
			helperPath := a.cachedHostsHelperPath(s.paths.BinDir)
			if err := diagnostics.ValidatePEBinary(helperPath); err != nil {
				return "", fmt.Errorf("havenamp-hosts.exe tidak valid: %w", err)
			}

			a.opMu.Lock()
			defer a.opMu.Unlock()

			pair, err := s.sslMgr.EnsureRootCA()
			if err != nil {
				return "", err
			}
			if s.registry != nil {
				for _, p := range s.registry.List() {
					if !p.SSLEnabled {
						continue
					}
					if p.LANAccess && strings.TrimSpace(p.LANIP) != "" {
						lanDomain, domErr := core.BuildSSLIPDomain(p.Domain, p.LANIP)
						if domErr != nil {
							return "", fmt.Errorf("gagal membentuk domain sslip.io untuk %s: %w", p.Domain, domErr)
						}
						if _, certErr := s.sslMgr.EnsureDomainCertWithSANs(p.Domain, []string{lanDomain}); certErr != nil {
							return "", certErr
						}
					} else if _, certErr := s.sslMgr.EnsureDomainCert(p.Domain); certErr != nil {
						return "", certErr
					}
				}
			}
			if s.mailpit != nil && s.mailpit.IsInstalled() {
				if _, certErr := s.sslMgr.EnsureDomainCert(vhost.DefaultMailpitDomain); certErr != nil {
					return "", certErr
				}
			}
			if err := vhost.RunTrustCAElevated(ctx, helperPath, pair.CertPath); err != nil {
				return "", mapDiagnosticUACError(err)
			}
			s.sslMgr.InvalidateTrustCache()
			if s.mailpit != nil && s.mailpit.IsInstalled() {
				vhostGen := a.refreshMailpitVHostGenLocked()
				_ = syncVHosts(s.registry, vhostGen, s.nginx, true)
			}
			return "Root CA dan sertifikat SSL lokal berhasil dipasang ulang", nil
		},
		diagnostics.CheckIDPortConflicts: func(ctx context.Context) (string, error) {
			a.opMu.Lock()
			defer a.opMu.Unlock()

			cur, err := a.snapshot()
			if err != nil {
				return "", err
			}
			var phpPorts []int
			if cur.php != nil {
				phpPorts = cur.php.WorkerPorts()
			}
			in := diagnostics.ProbePortConflictsWindows(
				ctx,
				diagnostics.ServicePorts{
					HTTP:           cur.cfg.Ports.HTTP,
					HTTPS:          cur.cfg.Ports.HTTPS,
					MySQL:          cur.cfg.Ports.MySQL,
					PHPWorkerPorts: phpPorts,
				},
				a.ownServicePIDs(cur.nginx, cur.php, cur.mysql),
				cur.paths.Root,
			)
			eval := diagnostics.EvaluatePortConflicts(in, diagnostics.CanBindLoopbackTCP)
			if !eval.Plan.Changed {
				return "Tidak ada konflik port yang perlu dipindahkan", nil
			}
			if !eval.Item.CanSelfHeal {
				return "", errors.New("tidak ditemukan kandidat port pengganti yang aman")
			}

			nextCfg := cur.cfg
			nextCfg.Version = config.CurrentSchemaVersion
			nextCfg.Ports.HTTP = eval.Plan.HTTP
			nextCfg.Ports.HTTPS = eval.Plan.HTTPS
			nextCfg.Ports.MySQL = eval.Plan.MySQL

			if _, err := a.applyConfigUpdateLocked(nextCfg, false); err != nil {
				return "", err
			}
			return fmt.Sprintf("Port layanan diperbarui secara atomik ke HTTP %d, HTTPS %d, MySQL %d", nextCfg.Ports.HTTP, nextCfg.Ports.HTTPS, nextCfg.Ports.MySQL), nil
		},
		diagnostics.CheckIDHostsHelper: func(ctx context.Context) (string, error) {
			helperPath := a.cachedHostsHelperPath(s.paths.BinDir)
			if err := diagnostics.ValidatePEBinary(helperPath); err != nil {
				return "", fmt.Errorf("havenamp-hosts.exe tidak valid: %w", err)
			}
			a.opMu.Lock()
			defer a.opMu.Unlock()

			runHosts := s.runHosts
			if runHosts == nil {
				runHosts = vhost.RunHostsHelperElevated
			}
			domains := collectManagedDomains(s.registry, s.paths, s.mailpit)
			if err := runHosts(ctx, helperPath, s.paths.TmpDir, domains); err != nil {
				return "", mapDiagnosticUACError(err)
			}
			return "File hosts Windows berhasil disinkronkan dengan daftar domain proyek", nil
		},
	}

	return diagnostics.NewEngine(diagnostics.Deps{
		Probes:         probes,
		Healers:        healers,
		ActiveProjects: activeProjectsFn,
		OwnedPIDs:      ownedPIDsFn,
		Clock:          time.Now,
		CheckTimeout:   diagnostics.DefaultCheckTimeout,
	})
}

func mapDiagnosticUACError(err error) error {
	if errors.Is(err, vhost.ErrUACCancelled) || diagnostics.IsUACCancelled(err) {
		return diagnostics.ErrUACCancelled
	}
	return err
}
