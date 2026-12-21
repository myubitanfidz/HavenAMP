//go:build windows

package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/diagnostics"
	"havenamp/internal/runtimecontrol"
	"havenamp/internal/vhost"
)

func readCertDNSNames(t *testing.T, certPath string) []string {
	t.Helper()
	raw, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatalf("ReadFile cert %s: %v", certPath, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatalf("invalid PEM in %s", certPath)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("ParseCertificate %s: %v", certPath, err)
	}
	return cert.DNSNames
}

func newTestLANApp(t *testing.T) (*App, string) {
	t.Helper()
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	if app.initErr != nil {
		t.Fatalf("newAppWithRuntimeRoot gagal: %v", app.initErr)
	}
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: true}, nil
	}
	app.inspectLANFirewallFn = func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) (core.LANFirewallStatus, error) {
		return core.LANFirewallStatus{Enabled: true, HTTPMatched: true, HTTPSMatched: true, Message: "ok"}, nil
	}
	return app, runtimeRoot
}

func TestAppGetLANNetworkState(t *testing.T) {
	app, _ := newTestLANApp(t)
	projDir := filepath.Join(t.TempDir(), "shop")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	p1, err := app.registry.Add(projDir, "shop")
	if err != nil {
		t.Fatalf("registry.Add: %v", err)
	}
	if _, err := app.registry.SetLANAccess(p1.ID, true, "192.168.1.10"); err != nil {
		t.Fatalf("SetLANAccess: %v", err)
	}

	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.50", []core.LANIPCandidate{
			{IP: "192.168.1.50", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170},
		}, nil
	}
	state := app.GetLANNetworkState()
	if state.CurrentIP != "192.168.1.50" || !state.FirewallEnabled || !state.NeedsIPSync || state.ActiveLANCount != 1 || state.StaleLANProjectCount != 1 {
		t.Fatalf("unexpected LANNetworkState: %+v", state)
	}

	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "", nil, core.ErrNoLANIPv4
	}
	noIPState := app.GetLANNetworkState()
	if noIPState.CurrentIP != "" || noIPState.Candidates == nil || len(noIPState.Candidates) != 0 || noIPState.NeedsIPSync {
		t.Fatalf("unexpected no-IP LANNetworkState: %+v", noIPState)
	}
}

func TestAppToggleProjectLANAccessEnableDisableAndRollback(t *testing.T) {
	app, _ := newTestLANApp(t)
	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.42", []core.LANIPCandidate{
			{IP: "192.168.1.42", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170},
		}, nil
	}

	phpDir := filepath.Join(t.TempDir(), "blog")
	proxyDir := filepath.Join(t.TempDir(), "vite")
	for _, d := range []string{phpDir, proxyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	phpProj, err := app.registry.Add(phpDir, "blog")
	if err != nil {
		t.Fatalf("Add blog: %v", err)
	}
	if _, err := app.registry.SetSSL(phpProj.ID, true); err != nil {
		t.Fatalf("SetSSL blog: %v", err)
	}
	basePair, err := app.sslMgr.EnsureDomainCert(phpProj.Domain)
	if err != nil {
		t.Fatalf("EnsureDomainCert blog: %v", err)
	}

	proxyProj, err := app.registry.AddProxy(proxyDir, "vite", 5173, 80, 443)
	if err != nil {
		t.Fatalf("AddProxy vite: %v", err)
	}

	// Enable PHP+SSL LAN access -> SAN sslip.io added + auto._00_lan_default.conf with ssl_reject_handshake.
	res := app.ToggleProjectLANAccess(phpProj.ID, true)
	if !res.Success || !strings.Contains(res.Data, "https://blog.192.168.1.42.sslip.io") {
		t.Fatalf("ToggleProjectLANAccess(php, true) failed: %+v", res)
	}
	dnsNames := readCertDNSNames(t, basePair.CertPath)
	wantSANs := []string{"blog.test", "*.blog.test", "blog.192.168.1.42.sslip.io"}
	if !slices.Equal(dnsNames, wantSANs) {
		t.Fatalf("cert DNSNames = %v, want %v", dnsNames, wantSANs)
	}
	defaultPath := filepath.Join(app.paths.NginxSitesEnabledDir(), vhost.AutoLANDefaultConfigFilename)
	defaultRaw, err := os.ReadFile(defaultPath)
	if err != nil || !strings.Contains(string(defaultRaw), "ssl_reject_handshake on;") {
		t.Fatalf("expected %s with ssl_reject_handshake: err=%v raw=%s", vhost.AutoLANDefaultConfigFilename, err, string(defaultRaw))
	}

	// Enable proxy LAN access.
	proxyRes := app.ToggleProjectLANAccess(proxyProj.ID, true)
	if !proxyRes.Success || !strings.Contains(proxyRes.Data, "http://vite.192.168.1.42.sslip.io") {
		t.Fatalf("ToggleProjectLANAccess(proxy, true) failed: %+v", proxyRes)
	}
	proxyConfRaw, err := os.ReadFile(filepath.Join(app.paths.NginxSitesEnabledDir(), vhost.AutoConfigFilename(proxyProj.Domain)))
	if err != nil || !strings.Contains(string(proxyConfRaw), "vite.192.168.1.42.sslip.io") {
		t.Fatalf("proxy vhost missing sslip.io: err=%v raw=%s", err, string(proxyConfRaw))
	}

	// Rollback test: force nginx validation failure when disabling PHP LAN access.
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: false, Output: "syntax error"}, nil
	}
	failRes := app.ToggleProjectLANAccess(phpProj.ID, false)
	if failRes.Success {
		t.Fatalf("expected rollback failure when nginx -t invalid")
	}
	afterFail, _ := app.registry.Get(phpProj.ID)
	if !afterFail.LANAccess || afterFail.LANIP != "192.168.1.42" {
		t.Fatalf("registry was not rolled back: %+v", afterFail)
	}
	if gotDNS := readCertDNSNames(t, basePair.CertPath); !slices.Equal(gotDNS, wantSANs) {
		t.Fatalf("SSL cert was not rolled back: got %v, want %v", gotDNS, wantSANs)
	}
	phpConfAfterFail, _ := os.ReadFile(filepath.Join(app.paths.NginxSitesEnabledDir(), vhost.AutoConfigFilename(phpProj.Domain)))
	if !strings.Contains(string(phpConfAfterFail), "blog.192.168.1.42.sslip.io") {
		t.Fatalf("vhost was not rolled back:\n%s", string(phpConfAfterFail))
	}

	// Disable both with valid nginx -t -> removes auto._00_lan_default.conf and restores base cert.
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: true}, nil
	}
	if disPHP := app.ToggleProjectLANAccess(phpProj.ID, false); !disPHP.Success {
		t.Fatalf("disable php LAN failed: %+v", disPHP)
	}
	if baseDNS := readCertDNSNames(t, basePair.CertPath); !slices.Equal(baseDNS, []string{"blog.test", "*.blog.test"}) {
		t.Fatalf("expected base-only SAN after disabling LAN: %v", baseDNS)
	}
	if disProxy := app.ToggleProjectLANAccess(proxyProj.ID, false); !disProxy.Success {
		t.Fatalf("disable proxy LAN failed: %+v", disProxy)
	}
	if _, err := os.Stat(defaultPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted after disabling all LAN projects", vhost.AutoLANDefaultConfigFilename)
	}
}

func TestAppSyncAllLANProjectIPsAndRollback(t *testing.T) {
	app, _ := newTestLANApp(t)
	lanDir := filepath.Join(t.TempDir(), "portal")
	localDir := filepath.Join(t.TempDir(), "notes")
	for _, d := range []string{lanDir, localDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	lanProj, err := app.registry.Add(lanDir, "portal")
	if err != nil {
		t.Fatalf("Add portal: %v", err)
	}
	localProj, err := app.registry.Add(localDir, "notes")
	if err != nil {
		t.Fatalf("Add notes: %v", err)
	}
	if _, err := app.registry.SetSSL(lanProj.ID, true); err != nil {
		t.Fatalf("SetSSL portal: %v", err)
	}

	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.10", []core.LANIPCandidate{{IP: "192.168.1.10", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170}}, nil
	}
	if res := app.ToggleProjectLANAccess(lanProj.ID, true); !res.Success {
		t.Fatalf("enable LAN portal failed: %+v", res)
	}
	certPair := app.sslMgr.DomainCertPaths(lanProj.Domain)

	// Switch to new IP and force rollback first.
	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.88", []core.LANIPCandidate{{IP: "192.168.1.88", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170}}, nil
	}
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: false, Output: "invalid"}, nil
	}
	if failRes := app.SyncAllLANProjectIPs(); failRes.Success {
		t.Fatalf("expected SyncAllLANProjectIPs rollback failure")
	}
	rolledBack, _ := app.registry.Get(lanProj.ID)
	if rolledBack.LANIP != "192.168.1.10" {
		t.Fatalf("expected registry rollback to 192.168.1.10, got %+v", rolledBack)
	}
	if dns := readCertDNSNames(t, certPair.CertPath); !slices.Equal(dns, []string{"portal.test", "*.portal.test", "portal.192.168.1.10.sslip.io"}) {
		t.Fatalf("expected cert rollback to .10 SAN, got %v", dns)
	}

	// Succeed sync.
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: true}, nil
	}
	okRes := app.SyncAllLANProjectIPs()
	if !okRes.Success || okRes.Data != "192.168.1.88" {
		t.Fatalf("SyncAllLANProjectIPs failed: %+v", okRes)
	}
	updatedLAN, _ := app.registry.Get(lanProj.ID)
	updatedLocal, _ := app.registry.Get(localProj.ID)
	if updatedLAN.LANIP != "192.168.1.88" || updatedLocal.LANAccess || updatedLocal.LANIP != "" {
		t.Fatalf("unexpected sync result: lan=%+v local=%+v", updatedLAN, updatedLocal)
	}
	if dns := readCertDNSNames(t, certPair.CertPath); !slices.Equal(dns, []string{"portal.test", "*.portal.test", "portal.192.168.1.88.sslip.io"}) {
		t.Fatalf("expected updated cert SAN .88, got %v", dns)
	}
}

func TestAppSetLANFirewallAccess(t *testing.T) {
	app, _ := newTestLANApp(t)
	var enabledCalled, disabledCalled bool
	app.enableLANFirewallFn = func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error {
		enabledCalled = true
		return nil
	}
	app.disableLANFirewallFn = func(ctx context.Context) error {
		disabledCalled = true
		return nil
	}

	if res := app.SetLANFirewallAccess(true); !res.Success || !enabledCalled {
		t.Fatalf("SetLANFirewallAccess(true) failed: %+v", res)
	}
	if res := app.SetLANFirewallAccess(false); !res.Success || !disabledCalled {
		t.Fatalf("SetLANFirewallAccess(false) failed: %+v", res)
	}

	app.enableLANFirewallFn = func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error {
		return core.ErrFirewallUACCancelled
	}
	cancelRes := app.SetLANFirewallAccess(true)
	if cancelRes.Success || !strings.Contains(cancelRes.Message, core.ErrFirewallUACCancelled.Error()) {
		t.Fatalf("expected UAC cancel message, got %+v", cancelRes)
	}

	app.disableLANFirewallFn = func(ctx context.Context) error {
		return errors.New("boom")
	}
	errRes := app.SetLANFirewallAccess(false)
	if errRes.Success || !strings.Contains(errRes.Message, "boom") {
		t.Fatalf("expected wrapped error message, got %+v", errRes)
	}
}

func TestAppToggleProjectLANAccessRejectsManualAndRollsBackEmptyLegacyIP(t *testing.T) {
	app, runtimeRoot := newTestLANApp(t)
	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.42", []core.LANIPCandidate{
			{IP: "192.168.1.42", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170},
		}, nil
	}

	manualDir := filepath.Join(t.TempDir(), "manual")
	legacyDir := filepath.Join(t.TempDir(), "legacy-lan")
	for _, d := range []string{manualDir, legacyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	regPath := filepath.Join(runtimeRoot, "config", "projects.json")
	manualJSON := `{"projects":[` +
		`{"id":"prj_manual","name":"manual","domain":"manual.test","rootPath":` + `"` + filepath.ToSlash(manualDir) + `"` + `,"documentRoot":` + `"` + filepath.ToSlash(manualDir) + `"` + `,"framework":"php","sslEnabled":false,"autoManaged":false},` +
		`{"id":"prj_legacy","name":"legacy-lan","domain":"legacy-lan.test","rootPath":` + `"` + filepath.ToSlash(legacyDir) + `"` + `,"documentRoot":` + `"` + filepath.ToSlash(legacyDir) + `"` + `,"framework":"php","sslEnabled":false,"lanAccess":true,"lanIp":"","autoManaged":true}` +
		`]}`
	if err := os.MkdirAll(filepath.Dir(regPath), 0o755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := os.WriteFile(regPath, []byte(manualJSON), 0o644); err != nil {
		t.Fatalf("write projects.json: %v", err)
	}
	reg, err := vhost.NewRegistry(regPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	app.registry = reg

	manualRes := app.ToggleProjectLANAccess("prj_manual", true)
	if manualRes.Success || !strings.Contains(manualRes.Message, "autoManaged=false") {
		t.Fatalf("expected !AutoManaged rejection, got %+v", manualRes)
	}

	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: false, Output: "bad config"}, nil
	}
	rbRes := app.ToggleProjectLANAccess("prj_legacy", false)
	if rbRes.Success {
		t.Fatalf("expected rollback failure for prj_legacy")
	}
	if len(rbRes.Warnings) != 0 {
		t.Fatalf("expected zero rollback warnings when restoring empty legacy LANIP, got %v", rbRes.Warnings)
	}
	gotLegacy, _ := app.registry.Get("prj_legacy")
	if !gotLegacy.LANAccess || gotLegacy.LANIP != "" {
		t.Fatalf("expected prj_legacy restored to LANAccess=true LANIP='', got %+v", gotLegacy)
	}
}

func TestAppToggleProjectSSLRollbackOnLANProject(t *testing.T) {
	app, _ := newTestLANApp(t)
	app.detectLANIPFn = func() (string, []core.LANIPCandidate, error) {
		return "192.168.1.42", []core.LANIPCandidate{
			{IP: "192.168.1.42", InterfaceName: "Wi-Fi", PrivateRFC1918: true, Score: 170},
		}, nil
	}

	projDir := filepath.Join(t.TempDir(), "lan-ssl")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	proj, err := app.registry.Add(projDir, "lan-ssl")
	if err != nil {
		t.Fatalf("registry.Add: %v", err)
	}
	if res := app.ToggleProjectLANAccess(proj.ID, true); !res.Success {
		t.Fatalf("ToggleProjectLANAccess(true) failed: %+v", res)
	}
	vhostPath := filepath.Join(app.paths.NginxSitesEnabledDir(), vhost.AutoConfigFilename(proj.Domain))
	beforeVHost, err := os.ReadFile(vhostPath)
	if err != nil {
		t.Fatalf("ReadFile vhost before: %v", err)
	}
	certPair := app.sslMgr.DomainCertPaths(proj.Domain)

	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{Valid: false, Output: "invalid ssl"}, nil
	}
	if _, err := app.ToggleProjectSSL(proj.ID, true); err == nil {
		t.Fatalf("expected ToggleProjectSSL to fail and roll back when nginx -t invalid")
	}

	afterProj, _ := app.registry.Get(proj.ID)
	if afterProj.SSLEnabled {
		t.Fatalf("expected SSLEnabled rolled back to false, got %+v", afterProj)
	}
	afterVHost, err := os.ReadFile(vhostPath)
	if err != nil || string(afterVHost) != string(beforeVHost) {
		t.Fatalf("expected vhost rolled back identically: err=%v", err)
	}
	if _, err := os.Stat(certPair.CertPath); !os.IsNotExist(err) {
		t.Fatalf("expected newly generated cert to be removed on rollback, stat err=%v", err)
	}
	if _, err := os.Stat(certPair.KeyPath); !os.IsNotExist(err) {
		t.Fatalf("expected newly generated key to be removed on rollback, stat err=%v", err)
	}
}

func TestAppSetLANFirewallAccessRejectsConcurrentRun(t *testing.T) {
	app, _ := newTestLANApp(t)
	started := make(chan struct{})
	release := make(chan struct{})

	app.enableLANFirewallFn = func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error {
		close(started)
		<-release
		return nil
	}

	done := make(chan ActionResult, 1)
	go func() {
		done <- app.SetLANFirewallAccess(true)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatalf("first SetLANFirewallAccess did not start in time")
	}

	busyRes := app.SetLANFirewallAccess(false)
	if busyRes.Success || !strings.Contains(busyRes.Message, "sedang berjalan") {
		t.Fatalf("expected concurrent SetLANFirewallAccess to be rejected, got %+v", busyRes)
	}

	close(release)
	select {
	case firstRes := <-done:
		if !firstRes.Success {
			t.Fatalf("first SetLANFirewallAccess failed: %+v", firstRes)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("first SetLANFirewallAccess did not finish in time")
	}
}

func TestDiagnosticsSSLHealPreservesLANSSLSAN(t *testing.T) {
	app, _ := newTestLANApp(t)
	projDir := filepath.Join(t.TempDir(), "heal-lan")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	proj, err := app.registry.Add(projDir, "heal-lan")
	if err != nil {
		t.Fatalf("registry.Add: %v", err)
	}
	if _, err := app.registry.SetLANAccess(proj.ID, true, "192.168.1.77"); err != nil {
		t.Fatalf("SetLANAccess: %v", err)
	}
	if _, err := app.registry.SetSSL(proj.ID, true); err != nil {
		t.Fatalf("SetSSL: %v", err)
	}

	fakeHelper := filepath.Join(t.TempDir(), "havenamp-hosts.exe")
	if err := os.WriteFile(fakeHelper, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write fake helper: %v", err)
	}
	app.hostsHelperPath = fakeHelper

	snap, err := app.snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	// Pre-cancelled context stops RunTrustCAElevated before any ShellExecuteExW/UAC call.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = app.diagnosticsEngine(snap).SelfHeal(ctx, diagnostics.CheckIDSSLRootCA)

	certPair := app.sslMgr.DomainCertPaths(proj.Domain)
	gotDNS := readCertDNSNames(t, certPair.CertPath)
	wantSANs := []string{"heal-lan.test", "*.heal-lan.test", "heal-lan.192.168.1.77.sslip.io"}
	if !slices.Equal(gotDNS, wantSANs) {
		t.Fatalf("diagnostics SSL heal DNSNames = %v, want %v", gotDNS, wantSANs)
	}
}

func TestUpdateSettingsWarnsLANFirewallOnPortChange(t *testing.T) {
	app, _ := newTestLANApp(t)
	cfg := app.cfg
	payload := SettingsPayload{
		HTTPPort:       cfg.Ports.HTTP,
		HTTPSPort:      cfg.Ports.HTTPS,
		MySQLPort:      cfg.Ports.MySQL,
		PHPCGIBasePort: cfg.Ports.PHPCGIBase,
		PHPPoolWorkers: cfg.PHPPoolWorkers,
		SyncUserPath:   false,
		MinimizeToTray: cfg.MinimizeToTray,
	}

	// Without LAN projects, changing HTTP port emits no Firewall LAN warning.
	payload.HTTPPort = 8081
	resNoLAN, err := app.UpdateSettings(payload)
	if err != nil {
		t.Fatalf("UpdateSettings(no LAN) failed: %v", err)
	}
	for _, w := range resNoLAN.Warnings {
		if strings.Contains(strings.ToLower(w), "firewall lan") {
			t.Fatalf("unexpected LAN firewall warning without LAN projects: %v", resNoLAN.Warnings)
		}
	}

	// With a LAN project active, changing HTTPS port emits explicit Firewall LAN warning.
	projDir := filepath.Join(t.TempDir(), "lan-warn")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	proj, err := app.registry.Add(projDir, "lan-warn")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.registry.SetLANAccess(proj.ID, true, "192.168.1.42"); err != nil {
		t.Fatal(err)
	}

	payload.HTTPSPort = 8444
	resLAN, err := app.UpdateSettings(payload)
	if err != nil {
		t.Fatalf("UpdateSettings(with LAN) failed: %v", err)
	}
	found := false
	for _, w := range resLAN.Warnings {
		if strings.Contains(strings.ToLower(w), "firewall lan") && strings.Contains(w, "8081/8444") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected LAN firewall sync warning in SettingsResult.Warnings, got: %v", resLAN.Warnings)
	}
}
