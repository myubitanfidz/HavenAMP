package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// LaravelEnvParams defines the environment values patched into a Laravel .env file.
type LaravelEnvParams struct {
	AppURL       string
	DBConnection string
	DBHost       string
	DBPort       int
	DBDatabase   string
	DBUsername   string
	DBPassword   string
}

// FullEnvParams defines APP_URL, DB_*, and MAIL_* values patched into a project .env file.
type FullEnvParams struct {
	AppURL       string
	DBConnection string
	DBHost       string
	DBPort       int
	DBDatabase   string
	DBUsername   string
	DBPassword   string
	MailSMTPPort int
}

type envEntry struct {
	key   string
	value string
}

// PatchLaravelEnv updates APP_URL and DB_* keys in envPath (seeding from sibling .env.example
// when envPath does not exist), uncommenting Laravel 11/12 commented DB_* lines in-place and
// writing atomically while preserving existing comments, blank lines, and line endings.
func PatchLaravelEnv(envPath string, params LaravelEnvParams) error {
	port := params.DBPort
	if port <= 0 {
		port = 3306
	}
	if port > 65535 {
		return fmt.Errorf("port MySQL %d tidak valid", port)
	}

	entries := []envEntry{
		{key: "APP_URL", value: params.AppURL},
		{key: "DB_CONNECTION", value: params.DBConnection},
		{key: "DB_HOST", value: params.DBHost},
		{key: "DB_PORT", value: strconv.Itoa(port)},
		{key: "DB_DATABASE", value: params.DBDatabase},
		{key: "DB_USERNAME", value: params.DBUsername},
		{key: "DB_PASSWORD", value: params.DBPassword},
	}

	return patchEnvKeys(envPath, entries)
}

// PatchProjectFullEnv updates APP_URL, DB_*, and MAIL_* keys in envPath atomically
// while preserving custom keys, comments, blank lines, and line endings.
func PatchProjectFullEnv(envPath string, params FullEnvParams) error {
	dbConn := strings.TrimSpace(params.DBConnection)
	if dbConn == "" {
		dbConn = "mysql"
	}
	dbHost := strings.TrimSpace(params.DBHost)
	if dbHost == "" {
		dbHost = "127.0.0.1"
	}
	dbPort := params.DBPort
	if dbPort <= 0 {
		dbPort = 3306
	}
	if dbPort > 65535 {
		return fmt.Errorf("port MySQL %d tidak valid", dbPort)
	}
	dbUser := strings.TrimSpace(params.DBUsername)
	if dbUser == "" {
		dbUser = "root"
	}

	mailEntries, err := mailEnvEntries(params.MailSMTPPort)
	if err != nil {
		return err
	}

	entries := make([]envEntry, 0, 7+len(mailEntries))
	entries = append(entries,
		envEntry{key: "APP_URL", value: params.AppURL},
		envEntry{key: "DB_CONNECTION", value: dbConn},
		envEntry{key: "DB_HOST", value: dbHost},
		envEntry{key: "DB_PORT", value: strconv.Itoa(dbPort)},
		envEntry{key: "DB_DATABASE", value: params.DBDatabase},
		envEntry{key: "DB_USERNAME", value: dbUser},
		envEntry{key: "DB_PASSWORD", value: params.DBPassword},
	)
	entries = append(entries, mailEntries...)

	return patchEnvKeys(envPath, entries)
}

// PatchProjectMailEnv updates MAIL_* SMTP keys in envPath to point at local Mailpit
// while preserving APP_KEY, DB_* settings, comments, blank lines, and line endings.
func PatchProjectMailEnv(envPath string, smtpPort int) error {
	entries, err := mailEnvEntries(smtpPort)
	if err != nil {
		return err
	}
	return patchEnvKeys(envPath, entries)
}

func mailEnvEntries(smtpPort int) ([]envEntry, error) {
	if smtpPort <= 0 {
		smtpPort = 1025
	}
	if smtpPort > 65535 {
		return nil, fmt.Errorf("port SMTP Mailpit %d tidak valid", smtpPort)
	}

	return []envEntry{
		{key: "MAIL_MAILER", value: "smtp"},
		{key: "MAIL_HOST", value: "127.0.0.1"},
		{key: "MAIL_PORT", value: strconv.Itoa(smtpPort)},
		{key: "MAIL_USERNAME", value: "null"},
		{key: "MAIL_PASSWORD", value: "null"},
		{key: "MAIL_ENCRYPTION", value: "null"},
	}, nil
}

// ReadEnvKey reads the last active (uncommented) value for key from envPath
// (falling back to sibling .env.example if envPath does not exist).
func ReadEnvKey(envPath string, key string) (string, bool, error) {
	trimmedPath := strings.TrimSpace(envPath)
	if trimmedPath == "" {
		return "", false, errors.New("path file .env tidak boleh kosong")
	}
	targetKey := strings.TrimSpace(key)
	if targetKey == "" {
		return "", false, errors.New("nama kunci .env tidak boleh kosong")
	}

	raw, err := readEnvSeed(trimmedPath)
	if err != nil {
		return "", false, err
	}
	if raw == "" {
		return "", false, nil
	}

	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	var (
		foundVal string
		found    bool
	)
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eqIdx := strings.IndexByte(trimmed, '=')
		if eqIdx <= 0 {
			continue
		}
		k := strings.TrimSpace(trimmed[:eqIdx])
		if k != targetKey {
			continue
		}
		val := strings.TrimSpace(trimmed[eqIdx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		foundVal = val
		found = true
	}
	return foundVal, found, nil
}

func patchEnvKeys(envPath string, entries []envEntry) error {
	trimmedPath := strings.TrimSpace(envPath)
	if trimmedPath == "" {
		return errors.New("path file .env tidak boleh kosong")
	}

	targetMap := make(map[string]string, len(entries))
	for _, e := range entries {
		if strings.ContainsAny(e.key, "\r\n") || strings.ContainsAny(e.value, "\r\n") {
			return errors.New("nilai parameter .env tidak boleh mengandung newline")
		}
		targetMap[e.key] = e.value
	}

	raw, err := readEnvSeed(trimmedPath)
	if err != nil {
		return err
	}

	sep := "\n"
	if strings.Contains(raw, "\r\n") {
		sep = "\r\n"
	}

	var lines []string
	hasTrailingNewline := false
	if raw != "" {
		normalized := strings.ReplaceAll(raw, "\r\n", "\n")
		if strings.HasSuffix(normalized, "\n") {
			hasTrailingNewline = true
			normalized = strings.TrimSuffix(normalized, "\n")
		}
		if normalized != "" {
			lines = strings.Split(normalized, "\n")
		}
	} else {
		hasTrailingNewline = true
	}

	activeKeys := make(map[string]bool, len(entries))
	for _, line := range lines {
		if key, matched := matchActiveEnvKeyLine(line, targetMap); matched {
			activeKeys[key] = true
		}
	}

	seen := make(map[string]bool, len(entries))
	for i, line := range lines {
		key, commented, matched := matchEnvKeyLineStatus(line, targetMap)
		if !matched {
			continue
		}
		if commented && activeKeys[key] {
			continue
		}
		lines[i] = formatEnvAssignment(key, targetMap[key])
		seen[key] = true
	}

	for _, e := range entries {
		if !seen[e.key] {
			lines = append(lines, formatEnvAssignment(e.key, e.value))
		}
	}

	output := strings.Join(lines, sep)
	if hasTrailingNewline && output != "" {
		output += sep
	}

	return writeFileAtomic(trimmedPath, []byte(output))
}

func readEnvSeed(envPath string) (string, error) {
	raw, err := os.ReadFile(envPath)
	if err == nil {
		return string(raw), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("gagal membaca %s: %w", envPath, err)
	}

	examplePath := filepath.Join(filepath.Dir(envPath), ".env.example")
	exampleRaw, exErr := os.ReadFile(examplePath)
	if exErr == nil {
		return string(exampleRaw), nil
	}
	if errors.Is(exErr, os.ErrNotExist) {
		return "", nil
	}
	return "", fmt.Errorf("gagal membaca %s: %w", examplePath, exErr)
}

func matchActiveEnvKeyLine(line string, targets map[string]string) (string, bool) {
	key, commented, matched := matchEnvKeyLineStatus(line, targets)
	if !matched || commented {
		return "", false
	}
	return key, true
}

func matchEnvKeyLineStatus(line string, targets map[string]string) (string, bool, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", false, false
	}

	commented := false
	candidate := trimmed
	if strings.HasPrefix(candidate, "#") {
		commented = true
		candidate = strings.TrimSpace(strings.TrimPrefix(candidate, "#"))
	}

	eqIdx := strings.IndexByte(candidate, '=')
	if eqIdx <= 0 {
		return "", false, false
	}

	key := strings.TrimSpace(candidate[:eqIdx])
	if _, ok := targets[key]; !ok {
		return "", false, false
	}
	return key, commented, true
}

func formatEnvAssignment(key, value string) string {
	if value == "" {
		return key + "="
	}
	if strings.ContainsAny(value, " \t#\"'$") {
		escaped := strings.ReplaceAll(value, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		return fmt.Sprintf("%s=%q", key, escaped)
	}
	return key + "=" + value
}

func writeFileAtomic(targetPath string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	tmpPath := targetPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
