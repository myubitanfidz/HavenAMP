package diagnostics

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// HostsHelperSnapshot holds the inspected state of havenamp-hosts.exe and the Windows hosts file.
type HostsHelperSnapshot struct {
	HelperPath      string
	HelperValid     bool
	HelperErr       string
	HostsPath       string
	HostsContent    string
	HostsReadErr    string
	ExpectedDomains []string
}

// ValidatePEHeader reports whether data starts with the DOS/PE magic bytes "MZ".
func ValidatePEHeader(data []byte) bool {
	return len(data) >= 2 && data[0] == 'M' && data[1] == 'Z'
}

// ValidatePEBinary verifies that path points to a non-empty file starting with a valid PE "MZ" header.
func ValidatePEBinary(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("path binary havenamp-hosts.exe tidak ditemukan")
	}
	cleaned := filepath.Clean(trimmed)
	info, err := os.Stat(cleaned)
	if err != nil {
		return fmt.Errorf("gagal memeriksa binary helper %s: %w", cleaned, err)
	}
	if info.IsDir() {
		return fmt.Errorf("path helper %s adalah direktori, bukan file executable", cleaned)
	}
	if info.Size() < 2 {
		return fmt.Errorf("ukuran binary helper %s tidak valid (%d byte)", cleaned, info.Size())
	}

	f, err := os.Open(cleaned)
	if err != nil {
		return fmt.Errorf("gagal membuka binary helper %s: %w", cleaned, err)
	}
	defer func() {
		_ = f.Close()
	}()

	var header [2]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return fmt.Errorf("gagal membaca header PE %s: %w", cleaned, err)
	}
	if !ValidatePEHeader(header[:]) {
		return fmt.Errorf("binary helper %s tidak memiliki header PE MZ yang valid", cleaned)
	}
	return nil
}

// ParseHostsContent parses hosts file entries into a map of lowercase hostname -> ordered list of mapped IPs.
// Comments (#), mixed spaces/tabs, and duplicate entries are preserved accurately.
func ParseHostsContent(content string) map[string][]string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	entries := make(map[string][]string)
	for _, rawLine := range lines {
		if idx := strings.IndexByte(rawLine, '#'); idx >= 0 {
			rawLine = rawLine[:idx]
		}
		fields := strings.Fields(rawLine)
		if len(fields) < 2 {
			continue
		}
		ip := fields[0]
		for _, host := range fields[1:] {
			key := strings.ToLower(strings.TrimSpace(host))
			if key == "" {
				continue
			}
			entries[key] = append(entries[key], ip)
		}
	}
	return entries
}

// EvaluateHostsAndHelper evaluates helper binary integrity and hosts file synchronization without OS calls.
func EvaluateHostsAndHelper(snap HostsHelperSnapshot) CheckItem {
	item := CheckItem{
		ID:            CheckIDHostsHelper,
		Title:         "Helper & File Hosts",
		Details:       []string{},
		RequiresAdmin: false,
	}

	if !snap.HelperValid {
		item.Status = StatusCritical
		item.Summary = "Binary helper havenamp-hosts.exe hilang atau korup"
		if snap.HelperErr != "" {
			item.Details = append(item.Details, snap.HelperErr)
		} else {
			item.Details = append(item.Details, fmt.Sprintf("Helper tidak valid di %s", snap.HelperPath))
		}
		item.CanSelfHeal = false
		item.RequiresAdmin = false
		item.SuggestedAction = "Pasang ulang atau perbarui HavenAMP lewat installer/updater resmi untuk memulihkan havenamp-hosts.exe"
		return item
	}

	item.RequiresAdmin = true
	item.Details = append(item.Details, fmt.Sprintf("Helper valid (PE MZ): %s", snap.HelperPath))

	if snap.HostsReadErr != "" {
		item.Status = StatusWarning
		item.Summary = "File hosts Windows tidak dapat dibaca"
		item.Details = append(item.Details, snap.HostsReadErr)
		item.CanSelfHeal = true
		item.SuggestedAction = "Sinkronkan ulang file hosts menggunakan havenamp-hosts.exe"
		return item
	}

	parsed := ParseHostsContent(snap.HostsContent)
	expected := normalizeUniqueDomains(snap.ExpectedDomains)

	missing := make([]string, 0)
	conflicted := make([]string, 0)
	duplicated := make([]string, 0)

	for _, domain := range expected {
		ips, ok := parsed[domain]
		if !ok || len(ips) == 0 {
			missing = append(missing, domain)
			continue
		}

		hasIPv4Loopback := false
		hasNonIPv4 := false
		for _, ip := range ips {
			if ip == "127.0.0.1" {
				hasIPv4Loopback = true
			} else {
				hasNonIPv4 = true
			}
		}

		if !hasIPv4Loopback || hasNonIPv4 {
			conflicted = append(conflicted, fmt.Sprintf("%s (%s)", domain, strings.Join(ips, ", ")))
		} else if len(ips) > 1 {
			duplicated = append(duplicated, fmt.Sprintf("%s (%dx)", domain, len(ips)))
		}
	}

	for _, d := range missing {
		item.Details = append(item.Details, fmt.Sprintf("Domain belum tercatat di hosts: %s", d))
	}
	for _, d := range conflicted {
		item.Details = append(item.Details, fmt.Sprintf("Entri hosts untuk %s memerlukan pemetaan IPv4 127.0.0.1", d))
	}
	for _, d := range duplicated {
		item.Details = append(item.Details, fmt.Sprintf("Entri hosts duplikat untuk %s", d))
	}

	if len(missing) > 0 || len(conflicted) > 0 || len(duplicated) > 0 {
		item.Status = StatusWarning
		item.Summary = fmt.Sprintf("File hosts belum sinkron (%d hilang, %d bentrok, %d duplikat)", len(missing), len(conflicted), len(duplicated))
		item.CanSelfHeal = true
		item.SuggestedAction = "Sinkronkan domain proyek ke file hosts lewat havenamp-hosts.exe"
		return item
	}

	item.Status = StatusHealthy
	item.Summary = fmt.Sprintf("Helper valid dan %d domain proyek tersinkron di file hosts", len(expected))
	item.CanSelfHeal = false
	return item
}

// ProbeHostsAndHelper performs read-only filesystem validation of helperPath and hostsPath.
func ProbeHostsAndHelper(helperPath, hostsPath string, expectedDomains []string) CheckItem {
	snap := HostsHelperSnapshot{
		HelperPath:      helperPath,
		HostsPath:       hostsPath,
		ExpectedDomains: expectedDomains,
	}

	if err := ValidatePEBinary(helperPath); err != nil {
		snap.HelperValid = false
		snap.HelperErr = err.Error()
		return EvaluateHostsAndHelper(snap)
	}
	snap.HelperValid = true

	raw, err := os.ReadFile(filepath.Clean(hostsPath))
	if err != nil {
		snap.HostsReadErr = fmt.Sprintf("gagal membaca %s: %v", hostsPath, err)
	} else {
		snap.HostsContent = string(raw)
	}

	return EvaluateHostsAndHelper(snap)
}

func normalizeUniqueDomains(domains []string) []string {
	seen := make(map[string]struct{}, len(domains))
	out := make([]string, 0, len(domains))
	for _, raw := range domains {
		cleaned := strings.ToLower(strings.TrimSpace(raw))
		if cleaned == "" {
			continue
		}
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Strings(out)
	return out
}
