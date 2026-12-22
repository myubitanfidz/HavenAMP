//go:build windows

package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const (
	// LANFirewallRuleHTTP adalah nama aturan Windows Firewall inbound HTTP untuk Nginx LAN.
	LANFirewallRuleHTTP = "HavenAMP-Nginx-LAN-HTTP"
	// LANFirewallRuleHTTPS adalah nama aturan Windows Firewall inbound HTTPS untuk Nginx LAN.
	LANFirewallRuleHTTPS = "HavenAMP-Nginx-LAN-HTTPS"

	netFWDirectionIn     = 1
	netFWActionAllow     = 1
	netFWProfile2Private = 2
	netFWProtocolTCP     = 6

	firewallInspectTimeout = 5 * time.Second
)

// ErrFirewallUACCancelled menandakan pengguna membatalkan dialog UAC Firewall Windows.
var ErrFirewallUACCancelled = ErrUACCancelled

// LANFirewallStatus merangkum status aturan Windows Firewall khusus profil Private untuk Nginx.
type LANFirewallStatus struct {
	Enabled      bool   `json:"enabled"`
	HTTPMatched  bool   `json:"httpMatched"`
	HTTPSMatched bool   `json:"httpsMatched"`
	Message      string `json:"message"`
}

type firewallRuleRecord struct {
	Name            string `json:"Name"`
	Enabled         bool   `json:"Enabled"`
	Direction       int64  `json:"Direction"`
	Action          int64  `json:"Action"`
	Profiles        int64  `json:"Profiles"`
	Protocol        int64  `json:"Protocol"`
	LocalPorts      string `json:"LocalPorts"`
	ApplicationName string `json:"ApplicationName"`
}

var (
	runInspectFirewallScriptFn  = defaultRunInspectFirewallScript
	runElevatedFirewallScriptFn = defaultRunElevatedFirewallScript
)

// ValidateFirewallNginxPath memvalidasi path absolut lokal menuju binary regular nginx.exe.
func ValidateFirewallNginxPath(raw string, statFn func(string) (os.FileInfo, error)) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("path nginx.exe untuk Firewall tidak boleh kosong")
	}
	if strings.TrimSpace(raw) != raw {
		return "", fmt.Errorf("path nginx.exe %q tidak boleh memiliki whitespace di awal/akhir", raw)
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("path nginx.exe %q mengandung karakter kontrol", raw)
		}
	}
	if strings.ContainsAny(raw, "'\"`$;|&<>\r\n") {
		return "", fmt.Errorf("path nginx.exe %q mengandung metakarakter shell tidak aman", raw)
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "", fmt.Errorf("path UNC %q tidak diizinkan untuk aturan Firewall", raw)
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("path nginx.exe %q harus absolut", raw)
	}

	cleaned := filepath.Clean(raw)
	if strings.HasPrefix(cleaned, `\\`) || strings.HasPrefix(cleaned, `//`) {
		return "", fmt.Errorf("path UNC %q tidak diizinkan untuk aturan Firewall", raw)
	}
	if !strings.EqualFold(filepath.Base(cleaned), "nginx.exe") {
		return "", fmt.Errorf("path Firewall %q harus merujuk ke nginx.exe", cleaned)
	}

	if statFn == nil {
		statFn = os.Lstat
	}
	info, err := statFn(cleaned)
	if err != nil {
		return "", fmt.Errorf("file nginx.exe tidak ditemukan di %s: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("path %s adalah symlink dan tidak diizinkan untuk aturan Firewall", cleaned)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return "", fmt.Errorf("path %s bukan file regular nginx.exe", cleaned)
	}
	return cleaned, nil
}

func validateFirewallPorts(httpPort, httpsPort int) error {
	if httpPort < 1 || httpPort > 65535 {
		return fmt.Errorf("port HTTP Firewall %d tidak valid (harus 1-65535)", httpPort)
	}
	if httpsPort < 1 || httpsPort > 65535 {
		return fmt.Errorf("port HTTPS Firewall %d tidak valid (harus 1-65535)", httpsPort)
	}
	if httpPort == httpsPort {
		return fmt.Errorf("port HTTP dan HTTPS Firewall tidak boleh sama (%d)", httpPort)
	}
	return nil
}

// EncodePowerShellUTF16LE mengodekan skrip PowerShell ke base64 UTF-16LE untuk flag -EncodedCommand.
func EncodePowerShellUTF16LE(script string) string {
	u16 := utf16.Encode([]rune(script))
	buf := make([]byte, len(u16)*2)
	for i, code := range u16 {
		binary.LittleEndian.PutUint16(buf[i*2:], code)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// BuildInspectLANFirewallScript menghasilkan skrip PowerShell yang membaca aturan Firewall HavenAMP sebagai JSON array.
func BuildInspectLANFirewallScript() string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$fw = New-Object -ComObject HNetCfg.FwPolicy2
$targets = @('%s', '%s')
$matched = @(
  foreach ($r in $fw.Rules) {
    if ($targets -contains $r.Name) {
      [PSCustomObject]@{
        Name            = [string]$r.Name
        Enabled         = [bool]$r.Enabled
        Direction       = [int]$r.Direction
        Action          = [int]$r.Action
        Profiles        = [int]$r.Profiles
        Protocol        = [int]$r.Protocol
        LocalPorts      = [string]$r.LocalPorts
        ApplicationName = [string]$r.ApplicationName
      }
    }
  }
)
if ($matched.Count -eq 0) {
  Write-Output '[]'
} else {
  Write-Output (ConvertTo-Json -InputObject $matched -Compress)
}
`, LANFirewallRuleHTTP, LANFirewallRuleHTTPS)
}

// BuildEnableLANFirewallScript menghasilkan skrip PowerShell untuk membuat aturan inbound TCP khusus profil Private.
func BuildEnableLANFirewallScript(nginxExePath string, httpPort, httpsPort int) (string, error) {
	validPath, err := ValidateFirewallNginxPath(nginxExePath, os.Lstat)
	if err != nil {
		return "", err
	}
	if err := validateFirewallPorts(httpPort, httpsPort); err != nil {
		return "", err
	}

	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$netsh = Join-Path $env:SystemRoot 'System32\netsh.exe'
$null = & $netsh advfirewall firewall delete rule name='%s'
$null = & $netsh advfirewall firewall delete rule name='%s'
$global:LASTEXITCODE = 0
try {
  & $netsh advfirewall firewall add rule name='%s' dir=in action=allow protocol=TCP localport=%d profile=private program='%s'
  if ($LASTEXITCODE -ne 0) { throw "Gagal menambah aturan Firewall HTTP (exit $LASTEXITCODE)" }
  & $netsh advfirewall firewall add rule name='%s' dir=in action=allow protocol=TCP localport=%d profile=private program='%s'
  if ($LASTEXITCODE -ne 0) { throw "Gagal menambah aturan Firewall HTTPS (exit $LASTEXITCODE)" }
} catch {
  $null = & $netsh advfirewall firewall delete rule name='%s'
  $null = & $netsh advfirewall firewall delete rule name='%s'
  throw
}
`,
		LANFirewallRuleHTTP,
		LANFirewallRuleHTTPS,
		LANFirewallRuleHTTP,
		httpPort,
		validPath,
		LANFirewallRuleHTTPS,
		httpsPort,
		validPath,
		LANFirewallRuleHTTP,
		LANFirewallRuleHTTPS,
	), nil
}

// BuildDisableLANFirewallScript menghasilkan skrip PowerShell idempoten untuk menghapus aturan Firewall LAN HavenAMP.
func BuildDisableLANFirewallScript() string {
	return fmt.Sprintf(`$ErrorActionPreference = 'SilentlyContinue'
$netsh = Join-Path $env:SystemRoot 'System32\netsh.exe'
$null = & $netsh advfirewall firewall delete rule name='%s'
$null = & $netsh advfirewall firewall delete rule name='%s'
$ErrorActionPreference = 'Stop'
$fw = New-Object -ComObject HNetCfg.FwPolicy2
$targets = @('%s', '%s')
$remaining = @(
  foreach ($r in $fw.Rules) {
    if ($targets -contains $r.Name) {
      [string]$r.Name
    }
  }
)
if ($remaining.Count -gt 0) {
  [Console]::Error.WriteLine("Aturan Firewall masih tersisa: " + ($remaining -join ', '))
  exit 1
}
exit 0
`, LANFirewallRuleHTTP, LANFirewallRuleHTTPS, LANFirewallRuleHTTP, LANFirewallRuleHTTPS)
}

// ParseLANFirewallStatusJSON memvalidasi JSON aturan Firewall agar hanya profil Private, port, dan binary Nginx tepat yang lolos.
func ParseLANFirewallStatusJSON(rawJSON, nginxExePath string, httpPort, httpsPort int) (LANFirewallStatus, error) {
	if err := validateFirewallPorts(httpPort, httpsPort); err != nil {
		return LANFirewallStatus{}, err
	}
	expectedExe := normalizeFirewallExePath(nginxExePath)

	trimmed := strings.TrimSpace(rawJSON)
	var rules []firewallRuleRecord
	if trimmed != "" && trimmed != "null" {
		switch trimmed[0] {
		case '[':
			if err := json.Unmarshal([]byte(trimmed), &rules); err != nil {
				return LANFirewallStatus{}, fmt.Errorf("gagal mengurai array JSON status Firewall: %w", err)
			}
		case '{':
			var single firewallRuleRecord
			if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
				return LANFirewallStatus{}, fmt.Errorf("gagal mengurai objek JSON status Firewall: %w", err)
			}
			rules = []firewallRuleRecord{single}
		default:
			return LANFirewallStatus{}, errors.New("keluaran JSON status Firewall tidak valid")
		}
	}

	httpPortStr := strconv.Itoa(httpPort)
	httpsPortStr := strconv.Itoa(httpsPort)

	var (
		httpSeen, httpBad     bool
		httpsSeen, httpsBad   bool
		httpIssue, httpsIssue string
	)

	for _, rule := range rules {
		switch {
		case strings.EqualFold(rule.Name, LANFirewallRuleHTTP):
			httpSeen = true
			if reason := validateSingleFirewallRule(rule, httpPortStr, expectedExe); reason != "" {
				httpBad = true
				httpIssue = reason
			}
		case strings.EqualFold(rule.Name, LANFirewallRuleHTTPS):
			httpsSeen = true
			if reason := validateSingleFirewallRule(rule, httpsPortStr, expectedExe); reason != "" {
				httpsBad = true
				httpsIssue = reason
			}
		}
	}

	httpMatched := httpSeen && !httpBad
	httpsMatched := httpsSeen && !httpsBad
	enabled := httpMatched && httpsMatched

	if enabled {
		return LANFirewallStatus{
			Enabled:      true,
			HTTPMatched:  true,
			HTTPSMatched: true,
			Message:      "Aturan Windows Firewall khusus jaringan Private aktif untuk HTTP dan HTTPS.",
		}, nil
	}

	var issues []string
	if !httpSeen {
		issues = append(issues, fmt.Sprintf("aturan HTTP (%s) belum ada", LANFirewallRuleHTTP))
	} else if httpBad {
		issues = append(issues, fmt.Sprintf("aturan HTTP tidak cocok (%s)", httpIssue))
	}
	if !httpsSeen {
		issues = append(issues, fmt.Sprintf("aturan HTTPS (%s) belum ada", LANFirewallRuleHTTPS))
	} else if httpsBad {
		issues = append(issues, fmt.Sprintf("aturan HTTPS tidak cocok (%s)", httpsIssue))
	}

	return LANFirewallStatus{
		Enabled:      false,
		HTTPMatched:  httpMatched,
		HTTPSMatched: httpsMatched,
		Message:      strings.Join(issues, "; "),
	}, nil
}

func validateSingleFirewallRule(rule firewallRuleRecord, wantPort, wantExe string) string {
	if !rule.Enabled {
		return "aturan nonaktif"
	}
	if rule.Direction != netFWDirectionIn {
		return "arah bukan inbound"
	}
	if rule.Action != netFWActionAllow {
		return "aksi bukan allow"
	}
	if rule.Profiles != netFWProfile2Private {
		return "profil bukan khusus jaringan Private"
	}
	if rule.Protocol != netFWProtocolTCP {
		return "protokol bukan TCP"
	}
	if strings.TrimSpace(rule.LocalPorts) != wantPort {
		return fmt.Sprintf("port %q berbeda dari %s", rule.LocalPorts, wantPort)
	}
	if normalizeFirewallExePath(rule.ApplicationName) != wantExe {
		return "path binary aplikasi tidak cocok dengan nginx.exe aktif"
	}
	return ""
}

func normalizeFirewallExePath(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		if strings.HasPrefix(strings.ToLower(cleaned), "%systemroot%") {
			cleaned = sysRoot + cleaned[len("%systemroot%"):]
		}
	}
	return strings.ToLower(filepath.Clean(cleaned))
}

// InspectLANFirewallStatus memeriksa keberadaan dan kesesuaian aturan Windows Firewall Nginx tanpa UAC.
func InspectLANFirewallStatus(ctx context.Context, nginxExePath string, httpPort, httpsPort int) (LANFirewallStatus, error) {
	validPath, err := ValidateFirewallNginxPath(nginxExePath, os.Lstat)
	if err != nil {
		return LANFirewallStatus{}, err
	}
	if err := validateFirewallPorts(httpPort, httpsPort); err != nil {
		return LANFirewallStatus{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	runCtx, cancel := context.WithTimeout(ctx, firewallInspectTimeout)
	defer cancel()

	out, err := runInspectFirewallScriptFn(runCtx, BuildInspectLANFirewallScript())
	if err != nil {
		return LANFirewallStatus{}, fmt.Errorf("gagal memeriksa aturan Windows Firewall: %w", err)
	}
	return ParseLANFirewallStatusJSON(out, validPath, httpPort, httpsPort)
}

// EnableLANFirewallRules membuat aturan inbound Private untuk HTTP dan HTTPS Nginx dalam satu prompt UAC.
func EnableLANFirewallRules(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error {
	script, err := BuildEnableLANFirewallScript(nginxExePath, httpPort, httpsPort)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return runElevatedFirewallScriptFn(ctx, script)
}

// DisableLANFirewallRules menghapus aturan Windows Firewall LAN HavenAMP dalam satu prompt UAC.
func DisableLANFirewallRules(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return runElevatedFirewallScriptFn(ctx, BuildDisableLANFirewallScript())
}

func firewallPowerShellExePath() string {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil || strings.TrimSpace(sysDir) == "" {
		sysDir = `C:\Windows\System32`
	}
	return filepath.Join(sysDir, "WindowsPowerShell", "v1.0", "powershell.exe")
}

func defaultRunInspectFirewallScript(ctx context.Context, script string) (string, error) {
	encoded := EncodePowerShellUTF16LE(script)
	cmd := exec.CommandContext(ctx, firewallPowerShellExePath(), "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: CreateNoWindowFlag,
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText != "" {
			return "", fmt.Errorf("%w: %s", err, errText)
		}
		return "", err
	}
	return stdout.String(), nil
}

func defaultRunElevatedFirewallScript(ctx context.Context, script string) error {
	psExe := firewallPowerShellExePath()
	params := "-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + EncodePowerShellUTF16LE(script)
	return RunElevatedProcess(ctx, psExe, params, filepath.Dir(psExe), "Firewall Windows")
}
