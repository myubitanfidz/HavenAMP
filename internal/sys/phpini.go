package sys

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "regexp"
    "sort"
    "strings"

    "havenamp/internal/core"
)

// PHPExtension merangkum status satu ekstensi PHP untuk tombol sakelar di GUI.
type PHPExtension struct {
    Name       string `json:"name"`
    Enabled    bool   `json:"enabled"`
    Zend       bool   `json:"zend"`
    Available  bool   `json:"available"`
    LineNumber int    `json:"lineNumber,omitempty"`
}

const MaxPHPExtensionNameLen = 64

var (
    iniExtensionPattern       = regexp.MustCompile(`(?i)^(\s*)(;?)(\s*)(zend_)?extension\s*=\s*"?([a-zA-Z0-9_.-]+)"?(\s*(?:;.*)?)$`)
    iniDirectivePattern       = regexp.MustCompile(`(?i)^(\s*)(;?)(\s*)([a-zA-Z0-9_.]+)\s*=\s*([^;\r\n]*?)(\s*(?:;.*)?)$`)
    activeExtDirPattern       = regexp.MustCompile(`(?i)^\s*extension_dir\s*=\s*\S+`)
    commentedWinExtDirPattern = regexp.MustCompile(`(?i)^(\s*);(\s*extension_dir\s*=\s*"?ext"?\s*)$`)
)

// IsSafePHPExtensionName validates a canonical PHP extension identifier.
func IsSafePHPExtensionName(name string) bool {
    if len(name) == 0 || len(name) > MaxPHPExtensionNameLen {
        return false
    }
    for i := 0; i < len(name); i++ {
        c := name[i]
        isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
        isDigit := c >= '0' && c <= '9'
        isSeparator := c == '_' || c == '-'
        if i == 0 && !isLetter {
            return false
        }
        if !isLetter && !isDigit && !isSeparator {
            return false
        }
    }
    return true
}

func isZendPHPExtension(name string) bool {
    return name == "opcache" || name == "xdebug"
}

// ParsePHPExtensions membaca daftar ekstensi dari php.ini sekaligus memindai
// folder ext/ untuk mengetahui ketersediaan file php_<nama>.dll pada Windows.
func ParsePHPExtensions(iniPath string, phpDir string) ([]PHPExtension, error) {
    if strings.TrimSpace(iniPath) == "" {
        return nil, errors.New("path php.ini tidak boleh kosong")
    }

    raw, err := os.ReadFile(iniPath)
    if err != nil {
        return nil, fmt.Errorf("gagal membaca php.ini %s: %w", iniPath, err)
    }

    availableDLLs := scanAvailableDLLs(phpDir)
    lines, _ := SplitLinesPreserveEnding(string(raw))

    byName := make(map[string]PHPExtension)
    for idx, line := range lines {
        match := iniExtensionPattern.FindStringSubmatch(line)
        if match == nil {
            continue
        }

        isCommented := match[2] == ";"
        isZend := strings.EqualFold(match[4], "zend_")
        rawToken := match[5]

        name, ok := NormalizePHPExtensionToken(rawToken)
        if !ok {
            continue
        }

        enabled := !isCommented
        _, dllExists := availableDLLs[name]

        existing, found := byName[name]
        if !found {
            byName[name] = PHPExtension{
                Name:       name,
                Enabled:    enabled,
                Zend:       isZend,
                Available:  dllExists,
                LineNumber: idx + 1,
            }
            continue
        }

        // Jika satu ekstensi muncul ganda (misalnya satu dikomentari, satu aktif), status aktif menang.
        if enabled && !existing.Enabled {
            existing.Enabled = true
            existing.LineNumber = idx + 1
        }
        if isZend {
            existing.Zend = true
        }
        byName[name] = existing
    }

    // Tambahkan DLL yang tersedia di folder ext/ walau belum ditulis di php.ini.
    for name := range availableDLLs {
        if _, found := byName[name]; !found {
            byName[name] = PHPExtension{
                Name:      name,
                Enabled:   false,
                Zend:      isZendPHPExtension(name),
                Available: true,
            }
        }
    }

    result := make([]PHPExtension, 0, len(byName))
    for _, ext := range byName {
        result = append(result, ext)
    }
    sort.Slice(result, func(i, j int) bool {
        return result[i].Name < result[j].Name
    })

    return result, nil
}

// EnsurePHPDevDefaults mengaktifkan extension_dir = "ext" serta menyelaraskan batas
// unggahan dan revalidate_freq OPcache hanya bila masih memakai nilai bawaan PHP.
func EnsurePHPDevDefaults(iniPath string) (bool, error) {
    if err := validateSafePHPIniPath(iniPath, true); err != nil {
        return false, err
    }
    raw, err := os.ReadFile(iniPath)
    if err != nil {
        return false, fmt.Errorf("gagal membaca php.ini %s: %w", iniPath, err)
    }

    lines, sep := SplitLinesPreserveEnding(string(raw))
    lines, changed := EnsurePHPExtensionDirLines(lines)

    defaults := []struct {
        key          string
        stockDefault string
        targetValue  string
    }{
        {key: "upload_max_filesize", stockDefault: "2M", targetValue: "64M"},
        {key: "post_max_size", stockDefault: "8M", targetValue: "64M"},
        {key: "opcache.revalidate_freq", stockDefault: "2", targetValue: "0"},
    }

    for _, item := range defaults {
        var dirChanged bool
        lines, dirChanged = ensureINIDefaultDirective(lines, item.key, item.stockDefault, item.targetValue)
        if dirChanged {
            changed = true
        }
    }

    if !changed {
        return false, nil
    }

    if err := writeTextAtomic(iniPath, strings.Join(lines, sep)); err != nil {
        return false, fmt.Errorf("gagal menyimpan tuning dev pada php.ini: %w", err)
    }
    return true, nil
}

// EnsurePHPExtensionDirLines ensures an active extension_dir directive exists in php.ini lines.
func EnsurePHPExtensionDirLines(lines []string) ([]string, bool) {
    for _, line := range lines {
        if activeExtDirPattern.MatchString(line) {
            return lines, false
        }
    }

    for i, line := range lines {
        if match := commentedWinExtDirPattern.FindStringSubmatch(line); match != nil {
            lines[i] = match[1] + strings.TrimLeft(match[2], " \t")
            return lines, true
        }
    }

    return append(lines, `extension_dir = "ext"`), true
}

// ParseActivePHPExtensions returns the set of active extension names in php.ini lines.
func ParseActivePHPExtensions(lines []string) map[string]bool {
    active := make(map[string]bool)
    for _, line := range lines {
        match := iniExtensionPattern.FindStringSubmatch(line)
        if match == nil || match[2] == ";" {
            continue
        }
        name, ok := NormalizePHPExtensionToken(match[5])
        if !ok {
            continue
        }
        active[name] = true
    }
    return active
}

func ensureINIDefaultDirective(lines []string, key, stockDefault, targetValue string) ([]string, bool) {
    lastActiveIdx := -1
    var lastActiveMatch []string
    firstCommentedIdx := -1
    var firstCommentedMatch []string

    for i, line := range lines {
        match := iniDirectivePattern.FindStringSubmatch(line)
        if match == nil || !strings.EqualFold(match[4], key) {
            continue
        }
        if match[2] == "" {
            lastActiveIdx = i
            lastActiveMatch = match
        } else if firstCommentedIdx == -1 {
            firstCommentedIdx = i
            firstCommentedMatch = match
        }
    }

    if lastActiveIdx >= 0 {
        currentVal := strings.TrimSpace(lastActiveMatch[5])
        if !strings.EqualFold(currentVal, stockDefault) {
            return lines, false
        }
        lines[lastActiveIdx] = fmt.Sprintf("%s%s = %s%s", lastActiveMatch[1], key, targetValue, lastActiveMatch[6])
        return lines, true
    }

    if firstCommentedIdx >= 0 {
        lines[firstCommentedIdx] = fmt.Sprintf("%s%s = %s%s", firstCommentedMatch[1], key, targetValue, firstCommentedMatch[6])
        return lines, true
    }

    return append(lines, fmt.Sprintf("%s = %s", key, targetValue)), true
}

// SetPHPExtension menyalakan atau mematikan satu ekstensi pada php.ini tanpa merusak
// komentar dan struktur bagian lain dari file konfigurasi.
func SetPHPExtension(iniPath string, extName string, enabled bool) error {
    normalized, err := validateExtensionName(extName)
    if err != nil {
        return err
    }
    if err := validateSafePHPIniPath(iniPath, true); err != nil {
        return err
    }

    raw, err := os.ReadFile(iniPath)
    if err != nil {
        return fmt.Errorf("gagal membaca php.ini %s: %w", iniPath, err)
    }

    lines, sep := SplitLinesPreserveEnding(string(raw))
    changed := false
    if enabled {
        lines, changed = EnsurePHPExtensionDirLines(lines)
    }

    lines, extChanged := MutatePHPExtensionLine(lines, normalized, enabled)
    if extChanged {
        changed = true
    }

    if !changed {
        return nil
    }

    if err := writeTextAtomic(iniPath, strings.Join(lines, sep)); err != nil {
        return fmt.Errorf("gagal menyimpan perubahan ekstensi %q ke php.ini: %w", normalized, err)
    }
    return nil
}

// EnableAvailableExtensions menyalakan daftar ekstensi standar hanya untuk ekstensi
// yang file DLL-nya benar-benar tersedia di folder ext/ dalam 1x baca dan 1x tulis atomik.
func EnableAvailableExtensions(iniPath string, phpDir string, names []string) ([]string, error) {
    if err := validateSafePHPIniPath(iniPath, true); err != nil {
        return nil, err
    }
    raw, err := os.ReadFile(iniPath)
    if err != nil {
        return nil, fmt.Errorf("gagal membaca php.ini %s: %w", iniPath, err)
    }

    lines, sep := SplitLinesPreserveEnding(string(raw))
    lines, changed := EnsurePHPExtensionDirLines(lines)

    available := scanAvailableDLLs(phpDir)
    enabledList := make([]string, 0, len(names))
    for _, name := range names {
        normalized := strings.ToLower(strings.TrimSpace(name))
        if _, ok := available[normalized]; !ok {
            continue
        }
        validName, err := validateExtensionName(normalized)
        if err != nil {
            return enabledList, err
        }
        var extChanged bool
        lines, extChanged = MutatePHPExtensionLine(lines, validName, true)
        if extChanged {
            changed = true
        }
        enabledList = append(enabledList, validName)
    }

    if !changed {
        return enabledList, nil
    }

    if err := writeTextAtomic(iniPath, strings.Join(lines, sep)); err != nil {
        return enabledList, fmt.Errorf("gagal menyimpan ekstensi php.ini: %w", err)
    }
    return enabledList, nil
}

// MutatePHPExtensionLine enables or disables one normalized PHP extension directive in lines,
// inserting new directives after the last extension line and forcing zend_extension for opcache/xdebug.
func MutatePHPExtensionLine(lines []string, normalized string, enabled bool) ([]string, bool) {
    matchedIndices := make([]int, 0, 2)
    hasValidActive := false
    firstWrongDirectiveActiveIdx := -1
    lastExtLineIdx := -1

    for i, line := range lines {
        match := iniExtensionPattern.FindStringSubmatch(line)
        if match == nil {
            continue
        }
        lastExtLineIdx = i
        name, ok := NormalizePHPExtensionToken(match[5])
        if !ok || name != normalized {
            continue
        }
        matchedIndices = append(matchedIndices, i)
        if match[2] == "" {
            if !isZendPHPExtension(normalized) || strings.EqualFold(match[4], "zend_") {
                hasValidActive = true
            } else if firstWrongDirectiveActiveIdx == -1 {
                firstWrongDirectiveActiveIdx = i
            }
        }
    }

    if enabled {
        if hasValidActive {
            return lines, false
        }
        if firstWrongDirectiveActiveIdx >= 0 {
            match := iniExtensionPattern.FindStringSubmatch(lines[firstWrongDirectiveActiveIdx])
            lines[firstWrongDirectiveActiveIdx] = fmt.Sprintf("%s%s=%s%s", match[1], "zend_extension", match[5], match[6])
            return lines, true
        }
        if len(matchedIndices) > 0 {
            idx := matchedIndices[0]
            match := iniExtensionPattern.FindStringSubmatch(lines[idx])
            directive := "extension"
            if strings.EqualFold(match[4], "zend_") || isZendPHPExtension(normalized) {
                directive = "zend_extension"
            }
            lines[idx] = fmt.Sprintf("%s%s=%s%s", match[1], directive, match[5], match[6])
            return lines, true
        }

        directive := "extension"
        if isZendPHPExtension(normalized) {
            directive = "zend_extension"
        }
        newLine := fmt.Sprintf("%s=%s", directive, normalized)
        if lastExtLineIdx >= 0 {
            out := make([]string, 0, len(lines)+1)
            out = append(out, lines[:lastExtLineIdx+1]...)
            out = append(out, newLine)
            out = append(out, lines[lastExtLineIdx+1:]...)
            return out, true
        }
        return append(lines, newLine), true
    }

    changed := false
    for _, idx := range matchedIndices {
        match := iniExtensionPattern.FindStringSubmatch(lines[idx])
        if match[2] == ";" {
            continue
        }
        directive := "extension"
        if strings.EqualFold(match[4], "zend_") {
            directive = "zend_extension"
        }
        lines[idx] = fmt.Sprintf("%s;%s=%s%s", match[1], directive, match[5], match[6])
        changed = true
    }
    return lines, changed
}

func scanAvailableDLLs(phpDir string) map[string]struct{} {
    available := make(map[string]struct{})
    if strings.TrimSpace(phpDir) == "" {
        return available
    }

    entries, err := os.ReadDir(filepath.Join(phpDir, "ext"))
    if err != nil {
        return available
    }

    for _, entry := range entries {
        if entry.IsDir() {
            continue
        }
        lower := strings.ToLower(entry.Name())
        if !strings.HasSuffix(lower, ".dll") {
            continue
        }
        name, ok := NormalizePHPExtensionToken(lower)
        if ok {
            available[name] = struct{}{}
        }
    }
    return available
}

// NormalizePHPExtensionToken normalizes an extension token or DLL filename and validates it.
func NormalizePHPExtensionToken(raw string) (string, bool) {
    lower := strings.ToLower(strings.TrimSpace(raw))
    if lower == "" || lower == "modulename" || strings.HasSuffix(lower, ".so") {
        return "", false
    }
    lower = strings.TrimSuffix(lower, ".dll")
    lower = strings.TrimPrefix(lower, "php_")
    if !IsSafePHPExtensionName(lower) {
        return "", false
    }
    return lower, true
}

func validateExtensionName(name string) (string, error) {
    normalized, ok := NormalizePHPExtensionToken(name)
    if !ok {
        return "", fmt.Errorf("nama ekstensi PHP %q tidak valid", name)
    }
    return normalized, nil
}

// SplitLinesPreserveEnding splits text into lines while detecting CRLF vs LF endings.
func SplitLinesPreserveEnding(content string) ([]string, string) {
    sep := "\n"
    if strings.Contains(content, "\r\n") {
        sep = "\r\n"
    }
    normalized := strings.ReplaceAll(content, "\r\n", "\n")
    return strings.Split(normalized, "\n"), sep
}

func validateSafePHPIniPath(targetPath string, mustExist bool) error {
    cleaned := filepath.Clean(strings.TrimSpace(targetPath))
    if cleaned == "" || cleaned == "." {
        return errors.New("path php.ini tidak boleh kosong")
    }
    info, err := os.Lstat(cleaned)
    if err != nil {
        if !mustExist && errors.Is(err, os.ErrNotExist) {
            return nil
        }
        return fmt.Errorf("gagal memeriksa php.ini %s: %w", cleaned, err)
    }
    if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleaned, info) || !info.Mode().IsRegular() {
        return fmt.Errorf("php.ini %s tidak valid (symlink, reparse point, atau bukan file reguler)", cleaned)
    }
    return nil
}

func writeTextAtomic(targetPath string, content string) error {
    cleaned := filepath.Clean(strings.TrimSpace(targetPath))
    if err := validateSafePHPIniPath(cleaned, false); err != nil {
        return err
    }
    tmpFile, err := os.CreateTemp(filepath.Dir(cleaned), ".php.ini.*.tmp")
    if err != nil {
        return err
    }
    tmpPath := tmpFile.Name()
    cleanup := func() {
        _ = os.Remove(tmpPath)
    }
    if _, err := tmpFile.WriteString(content); err != nil {
        _ = tmpFile.Close()
        cleanup()
        return err
    }
    if err := tmpFile.Sync(); err != nil {
        _ = tmpFile.Close()
        cleanup()
        return err
    }
    if err := tmpFile.Close(); err != nil {
        cleanup()
        return err
    }
    if err := os.Chmod(tmpPath, 0o644); err != nil {
        cleanup()
        return err
    }
    if err := os.Rename(tmpPath, cleaned); err != nil {
        cleanup()
        return err
    }
    return nil
}