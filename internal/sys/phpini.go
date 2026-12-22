package sys

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "regexp"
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
    return core.WriteFileAtomic(cleaned, []byte(content), 0o644, core.WithRejectSymlink())
}
