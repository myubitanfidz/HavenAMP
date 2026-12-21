package vhost

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "regexp"
    "sort"
    "strings"
    "time"

    "havenamp/internal/core"
)

const (
    // DefaultWindowsHostsPath adalah lokasi baku file hosts pada sistem operasi Windows.
    DefaultWindowsHostsPath = `C:\Windows\System32\drivers\etc\hosts`

    // DefaultMailpitDomain adalah domain lokal standar untuk mengakses webmail Mailpit di HavenAMP.
    DefaultMailpitDomain = "mail.test"

    HostsBlockStart = "# Managed by HavenAMP (START)"
    HostsBlockEnd   = "# Managed by HavenAMP (END)"

    defaultDomainSuffix = ".test"
    maxDomainLength     = 253
    hostsWriteRetries   = 3
    hostsRetryDelay     = 250 * time.Millisecond
)

var (
    domainLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
    nonSlugCharPattern = regexp.MustCompile(`[^a-z0-9.-]+`)
    multiDashPattern   = regexp.MustCompile(`-+`)
)

// ValidateDomain memastikan domain hanya memakai karakter hostname yang sah
// untuk mencegah injeksi baris baru atau entri ilegal ke file hosts dan Nginx.
func ValidateDomain(domain string) error {
    trimmed := strings.TrimSpace(domain)
    if trimmed == "" {
        return errors.New("domain tidak boleh kosong")
    }
    if len(trimmed) > maxDomainLength {
        return fmt.Errorf("domain melebihi panjang maksimal %d karakter", maxDomainLength)
    }
    if trimmed != strings.ToLower(trimmed) {
        return fmt.Errorf("domain %q harus menggunakan huruf kecil semua", domain)
    }
    if strings.ContainsAny(trimmed, " \t\r\n/\\:;\"'") {
        return fmt.Errorf("domain %q mengandung karakter tidak valid", domain)
    }
    if !strings.Contains(trimmed, ".") {
        return fmt.Errorf("domain %q harus memiliki akhiran (misalnya .test)", domain)
    }

    labels := strings.Split(trimmed, ".")
    for _, label := range labels {
        if !domainLabelPattern.MatchString(label) {
            return fmt.Errorf("label %q pada domain %q tidak valid", label, domain)
        }
    }

    return nil
}

// NormalizeDomain mengubah nama folder atau input pengguna menjadi domain lokal
// yang valid (menambahkan akhiran .test secara otomatis jika belum bertitik).
func NormalizeDomain(raw string) (string, error) {
    cleaned := strings.ToLower(strings.TrimSpace(raw))
    cleaned = strings.ReplaceAll(cleaned, "_", "-")
    cleaned = strings.ReplaceAll(cleaned, " ", "-")
    cleaned = nonSlugCharPattern.ReplaceAllString(cleaned, "-")
    cleaned = multiDashPattern.ReplaceAllString(cleaned, "-")
    cleaned = strings.Trim(cleaned, ".-")

    if cleaned == "" {
        return "", fmt.Errorf("tidak dapat membentuk domain valid dari %q", raw)
    }
    if !strings.Contains(cleaned, ".") {
        cleaned += defaultDomainSuffix
    }

    if err := ValidateDomain(cleaned); err != nil {
        return "", err
    }
    return cleaned, nil
}

// IsReservedDomain melaporkan domain yang tidak boleh dipakai proyek: db.test milik
// Adminer (login root tanpa password), mail.test milik Mailpit, dan localhost / *.localhost milik loopback.
func IsReservedDomain(domain string) bool {
    d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
    switch d {
    case DefaultAdminerDomain, DefaultMailpitDomain, "localhost", "localhost" + defaultDomainSuffix:
        return true
    }
    return strings.HasSuffix(d, ".localhost")
}

// HasManagedDomain memeriksa secara read-only apakah domain sudah terdaftar ke IPv4 loopback 127.0.0.1 di file hosts Windows.
func HasManagedDomain(hostsPath string, domain string) bool {
    target := strings.ToLower(strings.TrimSpace(domain))
    if target == "" || strings.TrimSpace(hostsPath) == "" {
        return false
    }

    raw, err := os.ReadFile(filepath.Clean(hostsPath))
    if err != nil {
        return false
    }

    lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
    for _, line := range lines {
        trimmed := strings.TrimSpace(line)
        if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
            trimmed = strings.TrimSpace(trimmed[:idx])
        }
        if trimmed == "" {
            continue
        }
        fields := strings.Fields(trimmed)
        if len(fields) < 2 || fields[0] != "127.0.0.1" {
            continue
        }
        for _, host := range fields[1:] {
            if strings.EqualFold(host, target) {
                return true
            }
        }
    }
    return false
}

// SyncHostsContent memperbarui blok terkelola HavenAMP dan membersihkan entri loopback
// duplikat di luar blok untuk domain yang sedang disinkronkan, tanpa menyentuh komentar,
// localhost, maupun entri manual lain.
func SyncHostsContent(existing string, domains []string) (string, error) {
    uniqueDomains, err := sanitizeDomainList(domains)
    if err != nil {
        return "", err
    }

    lineEnding := detectLineEnding(existing)
    normalized := strings.ReplaceAll(existing, "\r\n", "\n")
    lines := stripLegacyHostsBlocks(strings.Split(normalized, "\n"))

    startIdx := -1
    endIdx := -1
    for i, line := range lines {
        trimmed := strings.TrimSpace(line)
        if trimmed == HostsBlockStart && startIdx == -1 {
            startIdx = i
            continue
        }
        if trimmed == HostsBlockEnd {
            endIdx = i
            break
        }
    }

    if (startIdx == -1 && endIdx != -1) || (startIdx != -1 && endIdx == -1) || (startIdx != -1 && endIdx < startIdx) {
        return "", errors.New("penanda blok HavenAMP pada file hosts tidak berpasangan; periksa file hosts secara manual")
    }

    var managedLines []string
    if len(uniqueDomains) > 0 {
        managedLines = make([]string, 0, len(uniqueDomains)+2)
        managedLines = append(managedLines, HostsBlockStart)
        for _, domain := range uniqueDomains {
            managedLines = append(managedLines, fmt.Sprintf("127.0.0.1   %s", domain))
        }
        managedLines = append(managedLines, HostsBlockEnd)
    }

    var updatedLines []string
    if startIdx != -1 {
        before := deduplicateUnmanagedHostsLines(lines[:startIdx], uniqueDomains)
        after := deduplicateUnmanagedHostsLines(lines[endIdx+1:], uniqueDomains)
        updatedLines = append(updatedLines, before...)
        updatedLines = append(updatedLines, managedLines...)
        updatedLines = append(updatedLines, after...)
    } else {
        updatedLines = append(updatedLines, deduplicateUnmanagedHostsLines(lines, uniqueDomains)...)
        if len(managedLines) > 0 {
            for len(updatedLines) > 0 && strings.TrimSpace(updatedLines[len(updatedLines)-1]) == "" {
                updatedLines = updatedLines[:len(updatedLines)-1]
            }
            if len(updatedLines) > 0 {
                updatedLines = append(updatedLines, "")
            }
            updatedLines = append(updatedLines, managedLines...)
        }
    }

    result := strings.TrimRight(strings.Join(updatedLines, lineEnding), "\r\n")
    if result != "" {
        result += lineEnding
    }
    return result, nil
}

func detectLineEnding(existing string) string {
    if strings.Contains(existing, "\r\n") {
        return "\r\n"
    }
    if strings.Contains(existing, "\n") {
        return "\n"
    }
    return "\r\n"
}

func deduplicateUnmanagedHostsLines(lines []string, managedDomains []string) []string {
    if len(managedDomains) == 0 {
        return lines
    }
    managedSet := make(map[string]struct{}, len(managedDomains))
    for _, d := range managedDomains {
        lower := strings.ToLower(strings.TrimSpace(d))
        if lower == "" || lower == "localhost" {
            continue
        }
        managedSet[lower] = struct{}{}
    }
    if len(managedSet) == 0 {
        return lines
    }

    out := make([]string, 0, len(lines))
    for _, line := range lines {
        if cleaned, keep := deduplicateUnmanagedHostsLine(line, managedSet); keep {
            out = append(out, cleaned)
        }
    }
    return out
}

func deduplicateUnmanagedHostsLine(line string, managedSet map[string]struct{}) (string, bool) {
    trimmed := strings.TrimSpace(line)
    if trimmed == "" || strings.HasPrefix(trimmed, "#") {
        return line, true
    }

    codePart := line
    commentPart := ""
    if idx := strings.IndexByte(line, '#'); idx >= 0 {
        codePart = line[:idx]
        commentPart = strings.TrimSpace(line[idx:])
    }

    fields := strings.Fields(codePart)
    if len(fields) < 2 {
        return line, true
    }

    ip := fields[0]
    if ip != "127.0.0.1" && ip != "::1" {
        return line, true
    }

    kept := make([]string, 0, len(fields)-1)
    removed := false
    for _, host := range fields[1:] {
        lower := strings.ToLower(host)
        if lower != "localhost" {
            if _, match := managedSet[lower]; match {
                removed = true
                continue
            }
        }
        kept = append(kept, host)
    }

    if !removed {
        return line, true
    }
    if len(kept) == 0 {
        return "", false
    }

    rebuilt := ip + "   " + strings.Join(kept, " ")
    if commentPart != "" {
        rebuilt += " " + commentPart
    }
    return rebuilt, true
}

func rejectReparseOrNonRegular(path string) error {
    info, err := os.Lstat(path)
    if err != nil {
        if errors.Is(err, os.ErrNotExist) {
            return nil
        }
        return fmt.Errorf("gagal memeriksa %s: %w", path, err)
    }
    if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(path, info) {
        return fmt.Errorf("menolak operasi pada symlink atau reparse point %s", path)
    }
    if !info.Mode().IsRegular() {
        return fmt.Errorf("target %s bukan file reguler", path)
    }
    return nil
}

// SyncHostsFile membaca file hosts, membuat cadangan singkat (.havenamp.bak),
// melepas atribut read-only bila perlu, lalu menulis ulang dengan mekanisme retry.
func SyncHostsFile(hostsPath string, domains []string) error {
    if strings.TrimSpace(hostsPath) == "" {
        return errors.New("path file hosts tidak boleh kosong")
    }
    hostsPath = filepath.Clean(hostsPath)
    if err := rejectReparseOrNonRegular(hostsPath); err != nil {
        return err
    }

    raw, err := os.ReadFile(hostsPath)
    if err != nil && !errors.Is(err, os.ErrNotExist) {
        return fmt.Errorf("gagal membaca file hosts %s: %w", hostsPath, err)
    }

    updated, err := SyncHostsContent(string(raw), domains)
    if err != nil {
        return err
    }

    if string(raw) == updated {
        return nil
    }

    backupPath := hostsPath + ".havenamp.bak"
    if err := rejectReparseOrNonRegular(backupPath); err != nil {
        return fmt.Errorf("file cadangan hosts tidak aman: %w", err)
    }

    backupWritten := false
    if len(raw) > 0 {
        if err := os.WriteFile(backupPath, raw, 0o644); err == nil {
            backupWritten = true
        }
    }

    var writeErr error
    for attempt := 0; attempt < hostsWriteRetries; attempt++ {
        _ = os.Chmod(hostsPath, 0o644)
        writeErr = os.WriteFile(hostsPath, []byte(updated), 0o644)
        if writeErr == nil {
            return nil
        }
        time.Sleep(hostsRetryDelay)
    }

    if backupWritten {
        return fmt.Errorf("gagal menulis file hosts %s setelah %d percobaan (cadangan: %s): %w", hostsPath, hostsWriteRetries, backupPath, writeErr)
    }
    return fmt.Errorf("gagal menulis file hosts %s setelah %d percobaan (lokasi cadangan: %s): %w", hostsPath, hostsWriteRetries, backupPath, writeErr)
}

func sanitizeDomainList(domains []string) ([]string, error) {
    seen := make(map[string]struct{}, len(domains))
    result := make([]string, 0, len(domains))

    for _, domain := range domains {
        cleaned := strings.TrimSpace(domain)
        if cleaned == "" {
            continue
        }
        if err := ValidateDomain(cleaned); err != nil {
            return nil, err
        }
        if _, exists := seen[cleaned]; exists {
            continue
        }
        seen[cleaned] = struct{}{}
        result = append(result, cleaned)
    }

    sort.Strings(result)
    return result, nil
}

func isLegacyHostsStart(trimmed string) bool {
    if trimmed == "# >>> LIPL_MANAGED_START" {
        return true
    }
    lower := strings.ToLower(trimmed)
    return strings.HasPrefix(lower, "# managed by lipl") && strings.Contains(lower, "start")
}

func isLegacyHostsEnd(trimmed string) bool {
    if trimmed == "# <<< LIPL_MANAGED_END" {
        return true
    }
    lower := strings.ToLower(trimmed)
    return strings.HasPrefix(lower, "# managed by lipl") && strings.Contains(lower, "end")
}

func stripLegacyHostsBlocks(lines []string) []string {
    out := make([]string, 0, len(lines))
    for i := 0; i < len(lines); i++ {
        trimmed := strings.TrimSpace(lines[i])
        if isLegacyHostsStart(trimmed) {
            end := -1
            for j := i + 1; j < len(lines); j++ {
                if isLegacyHostsEnd(strings.TrimSpace(lines[j])) {
                    end = j
                    break
                }
            }
            if end != -1 {
                i = end
                continue
            }
        }
        out = append(out, lines[i])
    }
    return out
}