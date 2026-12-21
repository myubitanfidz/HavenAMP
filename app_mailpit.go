//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/config"
	"havenamp/internal/drivers"
	"havenamp/internal/installer"
	"havenamp/internal/setup"
	"havenamp/internal/ssl"
	"havenamp/internal/vhost"
)

const (
	mailpitInstallTimeout       = 5 * time.Minute
	mailpitAPITimeout           = 1500 * time.Millisecond
	mailpitMaxIdleConnsPerHost  = 2
	mailpitIdleConnTimeout      = 30 * time.Second
	mailpitMaxResponseBytes     = 512 << 10
	mailpitMessagesFetchLimit   = 50
)

var (
	defaultMailpitHTTPClient = newMailpitHTTPClient()

	mailpitOTPKeywordBeforeRe = regexp.MustCompile(`(?i)\b(?:otp|kode|code|verifikasi|verification|pin|token|passcode|auth)\b[^\d\r\n]{0,40}?\b(\d{4,8})\b`)
	mailpitOTPKeywordAfterRe  = regexp.MustCompile(`(?i)\b(\d{4,8})\b[^\d\r\n]{0,40}?\b(?:otp|kode|code|verifikasi|verification|pin|token|passcode|auth)\b`)
	mailpitOTPStandaloneRe    = regexp.MustCompile(`\b(\d{4,8})\b`)
	mailpitDateSuffixRe       = regexp.MustCompile(`^[-/.]\d{1,2}[-/.]\d{1,2}(?:\b|$)`)
	mailpitDatePrefixRe       = regexp.MustCompile(`(?:^|\b)\d{1,2}[-/.]\d{1,2}[-/.]$`)
)

// MailpitRecipientSummary merangkum total, pesan belum terbaca, dan OTP terbaru untuk satu alamat penerima.
type MailpitRecipientSummary struct {
	Address   string `json:"address"`
	Name      string `json:"name"`
	Total     int    `json:"total"`
	Unread    int    `json:"unread"`
	LatestOTP string `json:"latestOtp,omitempty"`
}

// MailpitStatus merangkum status runtime, URL webmail, konfigurasi, dan ringkasan inbox Mailpit.
type MailpitStatus struct {
	Installed      bool                      `json:"installed"`
	Running        bool                      `json:"running"`
	BinaryPath     string                    `json:"binaryPath"`
	WebmailURL     string                    `json:"webmailUrl"`
	DirectWebURL   string                    `json:"directWebUrl"`
	SMTPPort       int                       `json:"smtpPort"`
	HTTPPort       int                       `json:"httpPort"`
	StorageMode    string                    `json:"storageMode"`
	MaxMessages    int                       `json:"maxMessages"`
	TotalMessages  int                       `json:"totalMessages"`
	UnreadMessages int                       `json:"unreadMessages"`
	Recipients     []MailpitRecipientSummary `json:"recipients"`
	StatusError    string                    `json:"statusError,omitempty"`
}

type mailpitMessagesPayload struct {
	Total          *int                 `json:"total"`
	Unread         *int                 `json:"unread"`
	MessagesCount  *int                 `json:"messages_count"`
	MessagesUnread *int                 `json:"messages_unread"`
	Messages       []mailpitMessageMeta `json:"messages"`
}

type mailpitMessageMeta struct {
	ID      string               `json:"ID"`
	Read    bool                 `json:"Read"`
	Subject string               `json:"Subject"`
	Snippet string               `json:"Snippet"`
	To      []mailpitAddressMeta `json:"To"`
	Cc      []mailpitAddressMeta `json:"Cc"`
	Bcc     []mailpitAddressMeta `json:"Bcc"`
}

type mailpitAddressMeta struct {
	Address string `json:"Address"`
	Name    string `json:"Name"`
}

func newMailpitHTTPClient() *http.Client {
	return &http.Client{
		Timeout: mailpitAPITimeout,
		Transport: &http.Transport{
			MaxIdleConns:        4,
			MaxIdleConnsPerHost: mailpitMaxIdleConnsPerHost,
			IdleConnTimeout:     mailpitIdleConnTimeout,
		},
	}
}

func hasDomainCertPair(sslMgr *ssl.Manager, domain string) bool {
	if sslMgr == nil {
		return false
	}
	pair := sslMgr.DomainCertPaths(domain)
	return pathExists(pair.CertPath) && pathExists(pair.KeyPath)
}

func isMailpitSSLActive(mailpit drivers.ServiceDriver, sslMgr *ssl.Manager) bool {
	return mailpit != nil && mailpit.IsInstalled() && hasDomainCertPair(sslMgr, vhost.DefaultMailpitDomain)
}

func shouldAuditMailpitSSL(mailpit drivers.ServiceDriver, sslMgr *ssl.Manager) bool {
	if mailpit == nil || !mailpit.IsInstalled() || sslMgr == nil {
		return false
	}
	return hasDomainCertPair(sslMgr, vhost.DefaultMailpitDomain) || sslMgr.Status().RootTrusted
}

func formatMailpitWebmailURL(cfg config.AppConfig, sslActive bool) string {
	if sslActive {
		return formatHTTPSURL(vhost.DefaultMailpitDomain, cfg.Ports.HTTPS)
	}
	return formatHTTPURL(vhost.DefaultMailpitDomain, cfg.Ports.HTTP)
}

func effectiveMailpitPorts(cfg config.AppConfig) (int, int) {
	smtpPort := cfg.MailpitSMTPPort
	if smtpPort <= 0 {
		smtpPort = config.DefaultMailpitSMTPPort
	}
	httpPort := cfg.MailpitHTTPPort
	if httpPort <= 0 {
		httpPort = config.DefaultMailpitHTTPPort
	}
	return smtpPort, httpPort
}

func mailpitClientFromSnapshot(s appSnapshot) *http.Client {
	if s.mailpitHTTPClient != nil {
		return s.mailpitHTTPClient
	}
	return defaultMailpitHTTPClient
}

func (a *App) refreshMailpitVHostGenLocked() *vhost.NginxGenerator {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	_ = a.rebuildVHostGeneratorWithPortsLocked(a.globalPHPPort, a.cfg.PHPVersionPorts)
	return a.vhostGen
}

func (a *App) ensureMailpitVHostConfigLocked(s appSnapshot) *vhost.NginxGenerator {
	if s.mailpit != nil && s.mailpit.IsInstalled() && s.sslMgr != nil {
		if !hasDomainCertPair(s.sslMgr, vhost.DefaultMailpitDomain) && s.sslMgr.Status().RootTrusted {
			_, _ = s.sslMgr.EnsureDomainCert(vhost.DefaultMailpitDomain)
		}
	}
	return a.refreshMailpitVHostGenLocked()
}

// GetMailpitReleaseURL mengembalikan tautan halaman rilis resmi Mailpit di GitHub.
func (a *App) GetMailpitReleaseURL() string {
	return installer.MailpitReleasesPageURL
}

// InstallMailpit mengunduh dan memasang rilis terbaru Mailpit secara on-demand ke runtime/bin/mailpit/mailpit.exe.
// Unduhan dan verifikasi SHA-256 dieksekusi ke direktori staging di luar opMu; opMu hanya dikunci pada fase
// kritis stop-swap-restart biner agar layanan lain tidak terblokir selama unduhan.
func (a *App) InstallMailpit() (ActionResult, error) {
	a.mailpitInstallMu.Lock()
	defer a.mailpitInstallMu.Unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}, errors.New("aplikasi sedang ditutup")
	}

	initialSnap, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}

	baseCtx := a.lifecycleContext()
	if initialSnap.ctx != nil {
		baseCtx = initialSnap.ctx
	}
	ctx, cancel := context.WithTimeout(baseCtx, mailpitInstallTimeout)
	defer cancel()

	// Jalur stub kustom untuk unit test legacy yang memverifikasi stop->install->start langsung.
	if initialSnap.installMailpitFn != nil {
		a.opMu.Lock()
		defer a.opMu.Unlock()

		if a.quitting.Load() {
			return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}, errors.New("aplikasi sedang ditutup")
		}
		s, snapErr := a.snapshot()
		if snapErr != nil {
			return ActionResult{}, snapErr
		}
		wasRunning := s.mailpit != nil && s.mailpit.Status().Running
		if wasRunning {
			if err := s.mailpit.Stop(); err != nil {
				return ActionResult{}, fmt.Errorf("gagal menghentikan Mailpit sebelum instalasi: %w", err)
			}
		}
		res, installErr := s.installMailpitFn(ctx, s.paths.MailpitBinary(), installer.MailpitInstallOptions{})
		if installErr != nil {
			if wasRunning {
				_ = s.mailpit.Start()
			}
			a.refreshTrayTooltip()
			return ActionResult{}, installErr
		}
		return a.finalizeMailpitBinaryInstallLocked(s, wasRunning, res, "dipasang")
	}

	// Jalur produksi: unduh dan verifikasi SHA-256 ke staging DI LUAR opMu.Lock().
	stageFn := initialSnap.stageMailpitFn
	if stageFn == nil {
		stageFn = installer.StageLatestMailpit
	}
	staged, stageErr := stageFn(ctx, filepath.Dir(initialSnap.paths.MailpitBinary()), installer.MailpitInstallOptions{})
	if stageErr != nil {
		return ActionResult{}, stageErr
	}
	defer staged.Cleanup()

	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}, errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}

	wasRunning := s.mailpit != nil && s.mailpit.Status().Running
	if wasRunning {
		if err := s.mailpit.Stop(); err != nil {
			return ActionResult{}, fmt.Errorf("gagal menghentikan Mailpit sebelum instalasi: %w", err)
		}
	}

	res, installErr := installer.ApplyStagedMailpit(staged, s.paths.MailpitBinary())
	if installErr != nil {
		if wasRunning {
			_ = s.mailpit.Start()
		}
		a.refreshTrayTooltip()
		return ActionResult{}, installErr
	}

	return a.finalizeMailpitBinaryInstallLocked(s, wasRunning, res, "dipasang")
}

// ImportMailpitBinary membuka dialog pilih berkas lokal (.zip atau .exe) untuk memasang atau mengganti
// biner Mailpit secara offline dengan validasi Zip-Slip/PE header dan restart aman bila sedang aktif.
// Dialog pemilih berkas dijalankan di luar opMu dengan guard anti-double-open agar tidak memblokir layanan lain.
func (a *App) ImportMailpitBinary() ActionResult {
	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}
	if !a.mailpitDialogOpen.CompareAndSwap(false, true) {
		return ActionResult{Success: false, Message: "Dialog pemilihan berkas Mailpit sudah terbuka"}
	}
	defer a.mailpitDialogOpen.Store(false)

	dialogSnap, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	const dialogTitle = "Pilih Arsip ZIP atau Biner Mailpit"
	var selectedPath string
	if dialogSnap.selectMailpitFileFn != nil {
		selectedPath, err = dialogSnap.selectMailpitFileFn(dialogTitle)
	} else {
		var ctx context.Context
		ctx, err = a.wailsContext()
		if err != nil {
			return ActionResult{Success: false, Message: err.Error()}
		}
		selectedPath, err = wailsRuntime.OpenFileDialog(ctx, wailsRuntime.OpenDialogOptions{
			Title: dialogTitle,
			Filters: []wailsRuntime.FileFilter{
				{DisplayName: "Paket & Biner Mailpit (*.zip, *.exe)", Pattern: "*.zip;*.exe"},
				{DisplayName: "Arsip ZIP (*.zip)", Pattern: "*.zip"},
				{DisplayName: "Executable Windows (*.exe)", Pattern: "*.exe"},
			},
		})
	}
	if err != nil {
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal membuka dialog pemilihan berkas Mailpit: %v", err),
		}
	}

	selectedPath = strings.TrimSpace(selectedPath)
	if selectedPath == "" {
		return ActionResult{
			Success: false,
			Message: "Import Mailpit dibatalkan",
		}
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	wasRunning := s.mailpit != nil && s.mailpit.Status().Running
	if wasRunning {
		if stopErr := s.mailpit.Stop(); stopErr != nil {
			return ActionResult{
				Success: false,
				Message: fmt.Sprintf("Gagal menghentikan Mailpit sebelum import: %v", stopErr),
			}
		}
	}

	res, installErr := installer.InstallMailpitFromLocalFile(selectedPath, s.paths.MailpitBinary())
	if installErr != nil {
		if wasRunning {
			_ = s.mailpit.Start()
		}
		a.refreshTrayTooltip()
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Gagal mengimpor biner Mailpit: %v", installErr),
		}
	}

	out, finalizeErr := a.finalizeMailpitBinaryInstallLocked(s, wasRunning, res, "diimpor")
	if finalizeErr != nil && out.Message == "" {
		out.Message = finalizeErr.Error()
	}
	return out
}

func (a *App) finalizeMailpitBinaryInstallLocked(
	s appSnapshot,
	wasRunning bool,
	res installer.MailpitInstallResult,
	actionVerb string,
) (ActionResult, error) {
	setup.InvalidateRuntimeSizeCache()
	drivers.InvalidateInstalledCache(s.paths.MailpitBinary())
	if s.versionCache != nil {
		s.versionCache.Invalidate(s.paths.MailpitBinary())
	}

	var warnings []string
	if pathExists(s.paths.MailpitBinary()) {
		vhostGen := a.ensureMailpitVHostConfigLocked(s)
		if syncRes := syncVHosts(s.registry, vhostGen, s.nginx, true); syncRes.Warning != "" {
			warnings = append(warnings, syncRes.Warning)
		}
	}

	if wasRunning {
		if startErr := s.mailpit.Start(); startErr != nil {
			a.emitPortConflictIfAny(startErr)
			a.refreshTrayTooltip()
			warn := fmt.Sprintf("Mailpit berhasil %s, tetapi gagal menyalakan kembali: %v", actionVerb, startErr)
			return ActionResult{
				Success:  false,
				Message:  warn,
				Warnings: append(warnings, warn),
			}, fmt.Errorf("Mailpit berhasil %s, tetapi gagal menyalakan kembali: %w", actionVerb, startErr)
		}
	}

	a.refreshTrayTooltip()

	ver := strings.TrimSpace(res.Version)
	msg := fmt.Sprintf("Mailpit berhasil %s", actionVerb)
	if ver != "" {
		msg = fmt.Sprintf("Mailpit %s berhasil %s", ver, actionVerb)
	} else if len(res.SHA256) >= 12 {
		msg = fmt.Sprintf("Mailpit berhasil %s (SHA-256: %s...)", actionVerb, res.SHA256[:12])
	}
	if wasRunning {
		msg += " dan dinyalakan kembali"
	}

	return ActionResult{
		Success:  true,
		Message:  msg,
		Warnings: warnings,
	}, nil
}

// GetMailpitStatus mengembalikan status layanan Mailpit serta ringkasan multi-inbox tanpa memuat isi HTML atau lampiran ke RAM.
func (a *App) GetMailpitStatus() MailpitStatus {
	s, err := a.snapshot()
	if err != nil {
		return MailpitStatus{
			Recipients:  []MailpitRecipientSummary{},
			StatusError: err.Error(),
		}
	}

	smtpPort, httpPort := effectiveMailpitPorts(s.cfg)
	storageMode := normalizeMailpitStorageModeValue(s.cfg.MailpitStorageMode)
	maxMessages := s.cfg.MailpitMaxMessages
	if maxMessages <= 0 {
		maxMessages = config.DefaultMailpitMaxMessages
	}

	installed := s.mailpit != nil && s.mailpit.IsInstalled()
	running := false
	if s.mailpit != nil {
		st := s.mailpit.Status()
		installed = st.Installed
		running = st.Running
		if st.Port > 0 {
			httpPort = st.Port
		}
	}

	sslActive := isMailpitSSLActive(s.mailpit, s.sslMgr)
	out := MailpitStatus{
		Installed:    installed,
		Running:      running,
		BinaryPath:   s.paths.MailpitBinary(),
		WebmailURL:   formatMailpitWebmailURL(s.cfg, sslActive),
		DirectWebURL: fmt.Sprintf("http://127.0.0.1:%d", httpPort),
		SMTPPort:     smtpPort,
		HTTPPort:     httpPort,
		StorageMode:  storageMode,
		MaxMessages:  maxMessages,
		Recipients:   []MailpitRecipientSummary{},
	}

	if !installed || !running {
		return out
	}

	if err := populateMailpitInboxSummary(&out, mailpitClientFromSnapshot(s), httpPort); err != nil {
		out.StatusError = err.Error()
	}
	return out
}

func isMailpitDateToken(text string, start, end int) bool {
	if end-start != 4 {
		return false
	}
	return mailpitDateSuffixRe.MatchString(text[end:]) || mailpitDatePrefixRe.MatchString(text[:start])
}

func isExcludedFallbackOTP(code string) bool {
	switch code {
	case "1025", "8025", "3306", "8080":
		return true
	}
	if len(code) == 4 && code >= "2020" && code <= "2035" {
		return true
	}
	if len(code) == 8 &&
		code[:4] >= "2020" && code[:4] <= "2035" &&
		code[4:6] >= "01" && code[4:6] <= "12" &&
		code[6:8] >= "01" && code[6:8] <= "31" {
		return true
	}
	return false
}

func matchContextualOTP(text string) string {
	for _, re := range []*regexp.Regexp{mailpitOTPKeywordBeforeRe, mailpitOTPKeywordAfterRe} {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] && !isMailpitDateToken(text, m[2], m[3]) {
				return text[m[2]:m[3]]
			}
		}
	}
	return ""
}

func matchStandaloneOTP(text string) string {
	for _, m := range mailpitOTPStandaloneRe.FindAllStringSubmatchIndex(text, -1) {
		if len(m) < 4 || m[2] < 0 || m[3] <= m[2] {
			continue
		}
		if isMailpitDateToken(text, m[2], m[3]) {
			continue
		}
		code := text[m[2]:m[3]]
		if isExcludedFallbackOTP(code) {
			continue
		}
		return code
	}
	return ""
}

// extractLatestOTP mengekstrak kode OTP 4-8 digit dari Subject dan Snippet pesan Mailpit tanpa memuat body HTML.
func extractLatestOTP(subject string, snippet string) string {
	sub := strings.TrimSpace(subject)
	snip := strings.TrimSpace(snippet)

	if otp := matchContextualOTP(sub); otp != "" {
		return otp
	}
	if otp := matchContextualOTP(snip); otp != "" {
		return otp
	}
	if otp := matchStandaloneOTP(sub); otp != "" {
		return otp
	}
	if otp := matchStandaloneOTP(snip); otp != "" {
		return otp
	}
	return ""
}

func populateMailpitInboxSummary(out *MailpitStatus, client *http.Client, httpPort int) error {
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/api/v1/messages?limit=%d", httpPort, mailpitMessagesFetchLimit)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("gagal membuat permintaan status Mailpit: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("API lokal Mailpit belum siap: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("API lokal Mailpit mengembalikan HTTP %d", resp.StatusCode)
	}

	var payload mailpitMessagesPayload
	limited := io.LimitReader(resp.Body, mailpitMaxResponseBytes)
	if err := json.NewDecoder(limited).Decode(&payload); err != nil {
		return fmt.Errorf("gagal membaca metadata pesan Mailpit: %w", err)
	}

	unreadFromMeta := 0
	type recipientAgg struct {
		Address   string
		Name      string
		Total     int
		Unread    int
		LatestOTP string
	}
	byAddr := make(map[string]*recipientAgg)

	for _, msg := range payload.Messages {
		if !msg.Read {
			unreadFromMeta++
		}
		msgOTP := extractLatestOTP(msg.Subject, msg.Snippet)
		seenInMsg := make(map[string]struct{}, len(msg.To)+len(msg.Cc)+len(msg.Bcc))
		for _, group := range [][]mailpitAddressMeta{msg.To, msg.Cc, msg.Bcc} {
			for _, rec := range group {
				addr := strings.TrimSpace(rec.Address)
				if addr == "" {
					continue
				}
				key := strings.ToLower(addr)
				if _, dup := seenInMsg[key]; dup {
					continue
				}
				seenInMsg[key] = struct{}{}

				agg, exists := byAddr[key]
				if !exists {
					agg = &recipientAgg{
						Address: addr,
						Name:    strings.TrimSpace(rec.Name),
					}
					byAddr[key] = agg
				} else if agg.Name == "" {
					if name := strings.TrimSpace(rec.Name); name != "" {
						agg.Name = name
					}
				}
				agg.Total++
				if !msg.Read {
					agg.Unread++
				}
				if agg.LatestOTP == "" && msgOTP != "" {
					agg.LatestOTP = msgOTP
				}
			}
		}
	}

	recipients := make([]MailpitRecipientSummary, 0, len(byAddr))
	for _, agg := range byAddr {
		recipients = append(recipients, MailpitRecipientSummary{
			Address:   agg.Address,
			Name:      agg.Name,
			Total:     agg.Total,
			Unread:    agg.Unread,
			LatestOTP: agg.LatestOTP,
		})
	}
	sort.Slice(recipients, func(i, j int) bool {
		if recipients[i].Unread != recipients[j].Unread {
			return recipients[i].Unread > recipients[j].Unread
		}
		if recipients[i].Total != recipients[j].Total {
			return recipients[i].Total > recipients[j].Total
		}
		return strings.ToLower(recipients[i].Address) < strings.ToLower(recipients[j].Address)
	})

	totalMessages := len(payload.Messages)
	if payload.Total != nil {
		totalMessages = *payload.Total
	} else if payload.MessagesCount != nil {
		totalMessages = *payload.MessagesCount
	}

	unreadMessages := unreadFromMeta
	if payload.Unread != nil {
		unreadMessages = *payload.Unread
	} else if payload.MessagesUnread != nil {
		unreadMessages = *payload.MessagesUnread
	}

	out.TotalMessages = totalMessages
	out.UnreadMessages = unreadMessages
	out.Recipients = recipients
	return nil
}

// OpenMailpit menyalakan Mailpit secara on-demand bila mati, menyelaraskan vhost/hosts mail.test,
// lalu membuka antarmuka webmail (dengan filter penerima opsional) di browser default.
func (a *App) OpenMailpit(recipientFilter string) ActionResult {
	trimmedFilter := strings.TrimSpace(recipientFilter)
	if strings.ContainsAny(trimmedFilter, "\r\n\x00") {
		return ActionResult{Success: false, Message: "Filter penerima tidak valid"}
	}

	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if s.mailpit == nil || !s.mailpit.IsInstalled() {
		return ActionResult{
			Success: false,
			Message: "Mailpit belum terpasang; pasang Mailpit terlebih dahulu",
		}
	}

	warnings := make([]string, 0)
	startedOnDemand := false
	if !s.mailpit.Status().Running {
		if startErr := s.mailpit.Start(); startErr != nil {
			a.emitPortConflictIfAny(startErr)
			a.refreshTrayTooltip()
			return ActionResult{
				Success: false,
				Message: fmt.Sprintf("Gagal menyalakan Mailpit secara on-demand: %v", startErr),
			}
		}
		startedOnDemand = true
		a.refreshTrayTooltip()
	}

	vhostGen := a.ensureMailpitVHostConfigLocked(s)
	syncRes := syncVHosts(s.registry, vhostGen, s.nginx, true)
	if syncRes.Warning != "" {
		warnings = append(warnings, syncRes.Warning)
	}

	if s.nginx == nil || !s.nginx.Status().Running {
		warnings = append(warnings, "Pastikan layanan Nginx sedang aktif agar mail.test dapat diakses")
	}

	hostsPath := s.hostsFilePath
	if hostsPath == "" {
		hostsPath = vhost.DefaultWindowsHostsPath
	}
	if !vhost.HasManagedDomain(hostsPath, vhost.DefaultMailpitDomain) {
		helperPath := a.cachedHostsHelperPath(s.paths.BinDir)
		domains := collectManagedDomains(s.registry, s.paths, s.mailpit)
		if helperPath == "" {
			warnings = append(warnings, "havenamp-hosts.exe tidak ditemukan; tambahkan 127.0.0.1 mail.test secara manual atau bangun ulang helper")
		} else {
			runHosts := s.runHosts
			if runHosts == nil {
				runHosts = vhost.RunHostsHelperElevated
			}
			uacCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			hostsErr := runHosts(uacCtx, helperPath, s.paths.TmpDir, domains)
			cancel()
			if hostsErr != nil {
				if errors.Is(hostsErr, vhost.ErrUACCancelled) {
					warnings = append(warnings, "Elevasi UAC dibatalkan; domain mail.test belum terdaftar di file hosts")
				} else {
					warnings = append(warnings, fmt.Sprintf("Gagal mendaftarkan mail.test ke hosts: %v", hostsErr))
				}
			}
		}
	}

	sslActive := isMailpitSSLActive(s.mailpit, s.sslMgr)
	targetURL := formatMailpitWebmailURL(s.cfg, sslActive)
	if trimmedFilter != "" {
		queryVal := trimmedFilter
		if !strings.HasPrefix(strings.ToLower(queryVal), "to:") {
			queryVal = "to:" + queryVal
		}
		targetURL = strings.TrimRight(targetURL, "/") + "/search?" + url.Values{"q": {queryVal}}.Encode()
	}

	if err := a.launchURL(s.ctx, targetURL); err != nil {
		return ActionResult{
			Success:  false,
			Message:  fmt.Sprintf("Gagal membuka Mailpit di %s: %v", targetURL, err),
			Warnings: warnings,
		}
	}

	msg := fmt.Sprintf("Membuka Mailpit di %s", targetURL)
	if startedOnDemand {
		msg = fmt.Sprintf("Membuka Mailpit di %s (Mailpit dinyalakan otomatis)", targetURL)
	}
	return ActionResult{
		Success:  len(warnings) == 0,
		Message:  msg,
		Warnings: warnings,
	}
}

// ClearMailpitInbox menghapus seluruh pesan dari inbox lokal Mailpit yang sedang berjalan.
func (a *App) ClearMailpitInbox() ActionResult {
	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	if s.mailpit == nil || !s.mailpit.IsInstalled() {
		return ActionResult{Success: false, Message: "Mailpit belum terpasang"}
	}
	st := s.mailpit.Status()
	if !st.Running {
		return ActionResult{Success: false, Message: "Mailpit sedang berhenti; nyalakan Mailpit terlebih dahulu"}
	}

	_, httpPort := effectiveMailpitPorts(s.cfg)
	if st.Port > 0 {
		httpPort = st.Port
	}

	endpoint := fmt.Sprintf("http://127.0.0.1:%d/api/v1/messages", httpPort)
	req, err := http.NewRequest(http.MethodDelete, endpoint, nil)
	if err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("Gagal membuat permintaan hapus inbox: %v", err)}
	}

	resp, err := mailpitClientFromSnapshot(s).Do(req)
	if err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("Gagal mengosongkan inbox Mailpit: %v", err)}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return ActionResult{Success: false, Message: fmt.Sprintf("Mailpit menolak penghapusan inbox (HTTP %d)", resp.StatusCode)}
	}

	return ActionResult{
		Success: true,
		Message: "Seluruh pesan Mailpit berhasil dihapus",
	}
}
