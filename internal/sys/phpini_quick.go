package sys

import (
    "errors"
    "fmt"
    "os"
    "regexp"
    "strings"
)

// PHPQuickConfig merangkum empat pengaturan php.ini yang paling sering diubah lewat UI.
type PHPQuickConfig struct {
    UploadMaxFilesize string `json:"uploadMaxFilesize"`
    PostMaxSize       string `json:"postMaxSize"`
    MemoryLimit       string `json:"memoryLimit"`
    DisplayErrors     bool   `json:"displayErrors"`
}

var (
    validUploadSizePattern  = regexp.MustCompile(`^[1-9][0-9]{0,4}[KMG]?$`)
    validMemoryLimitPattern = regexp.MustCompile(`^(-1|[1-9][0-9]{0,4}[KMG]?)$`)
)

// DefaultPHPQuickConfig mengembalikan nilai preset bawaan HavenAMP di memori tanpa menulis ke disk.
func DefaultPHPQuickConfig() PHPQuickConfig {
    return PHPQuickConfig{
        UploadMaxFilesize: "64M",
        PostMaxSize:       "64M",
        MemoryLimit:       "256M",
        DisplayErrors:     false,
    }
}

// ReadPHPQuickConfig membaca nilai aktif upload_max_filesize, post_max_size,
// memory_limit, dan display_errors dari php.ini dengan fallback default aman.
func ReadPHPQuickConfig(iniPath string) (PHPQuickConfig, error) {
    if strings.TrimSpace(iniPath) == "" {
        return PHPQuickConfig{}, errors.New("path php.ini tidak boleh kosong")
    }

    if err := validateSafePHPIniPath(iniPath, true); err != nil {
        return PHPQuickConfig{}, err
    }

    raw, err := os.ReadFile(iniPath)
    if err != nil {
        return PHPQuickConfig{}, fmt.Errorf("gagal membaca php.ini %s: %w", iniPath, err)
    }

    cfg := DefaultPHPQuickConfig()

    lines, _ := SplitLinesPreserveEnding(string(raw))
    for _, line := range lines {
        match := iniDirectivePattern.FindStringSubmatch(line)
        if match == nil || match[2] != "" {
            continue
        }
        val := strings.TrimSpace(match[5])
        switch strings.ToLower(match[4]) {
        case "upload_max_filesize":
            if val != "" {
                cfg.UploadMaxFilesize = val
            }
        case "post_max_size":
            if val != "" {
                cfg.PostMaxSize = val
            }
        case "memory_limit":
            if val != "" {
                cfg.MemoryLimit = val
            }
        case "display_errors":
            cfg.DisplayErrors = parsePHPErrorBool(val)
        }
    }

    return cfg, nil
}

// UpdatePHPQuickConfig memvalidasi, menormalisasi, dan menulis pengaturan cepat php.ini
// secara atomik sambil mempertahankan komentar dan akhiran baris asli.
func UpdatePHPQuickConfig(iniPath string, cfg PHPQuickConfig) (PHPQuickConfig, error) {
    if strings.TrimSpace(iniPath) == "" {
        return PHPQuickConfig{}, errors.New("path php.ini tidak boleh kosong")
    }

    cfg.UploadMaxFilesize = strings.ToUpper(strings.TrimSpace(cfg.UploadMaxFilesize))
    cfg.MemoryLimit = strings.ToUpper(strings.TrimSpace(cfg.MemoryLimit))

    if !validUploadSizePattern.MatchString(cfg.UploadMaxFilesize) {
        return PHPQuickConfig{}, fmt.Errorf("nilai upload_max_filesize tidak valid: %q", cfg.UploadMaxFilesize)
    }
    if !validMemoryLimitPattern.MatchString(cfg.MemoryLimit) {
        return PHPQuickConfig{}, fmt.Errorf("nilai memory_limit tidak valid: %q", cfg.MemoryLimit)
    }

    cfg.PostMaxSize = cfg.UploadMaxFilesize

    displayVal := "Off"
    if cfg.DisplayErrors {
        displayVal = "On"
    }

    if err := validateSafePHPIniPath(iniPath, true); err != nil {
        return PHPQuickConfig{}, err
    }

    raw, err := os.ReadFile(iniPath)
    if err != nil {
        return PHPQuickConfig{}, fmt.Errorf("gagal membaca php.ini %s: %w", iniPath, err)
    }

    lines, sep := SplitLinesPreserveEnding(string(raw))
    changed := false

    updates := []struct {
        key string
        val string
    }{
        {key: "upload_max_filesize", val: cfg.UploadMaxFilesize},
        {key: "post_max_size", val: cfg.PostMaxSize},
        {key: "memory_limit", val: cfg.MemoryLimit},
        {key: "display_errors", val: displayVal},
    }

    for _, item := range updates {
        var stepChanged bool
        lines, stepChanged = upsertINIDirectiveLine(lines, item.key, item.val)
        if stepChanged {
            changed = true
        }
    }

    if changed {
        if err := writeTextAtomic(iniPath, strings.Join(lines, sep)); err != nil {
            return PHPQuickConfig{}, fmt.Errorf("gagal menyimpan konfigurasi php.ini %s: %w", iniPath, err)
        }
    }

    return cfg, nil
}

func upsertINIDirectiveLine(lines []string, key, targetValue string) ([]string, bool) {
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
        formatted := fmt.Sprintf("%s%s = %s%s", lastActiveMatch[1], key, targetValue, lastActiveMatch[6])
        if lines[lastActiveIdx] == formatted {
            return lines, false
        }
        lines[lastActiveIdx] = formatted
        return lines, true
    }

    if firstCommentedIdx >= 0 {
        lines[firstCommentedIdx] = fmt.Sprintf("%s%s = %s%s", firstCommentedMatch[1], key, targetValue, firstCommentedMatch[6])
        return lines, true
    }

    newLine := fmt.Sprintf("%s = %s", key, targetValue)
    if len(lines) > 0 && lines[len(lines)-1] == "" {
        lines = append(lines, "")
        copy(lines[len(lines)-1:], []string{newLine, ""})
        return lines, true
    }
    return append(lines, newLine), true
}

func parsePHPErrorBool(val string) bool {
    cleaned := strings.TrimSpace(strings.Trim(val, `"'`))
    switch strings.ToLower(cleaned) {
    case "on", "1", "true", "yes":
        return true
    default:
        return false
    }
}
