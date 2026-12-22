package core

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const (
	// CreateNoWindowFlag is the Win32 CREATE_NO_WINDOW creation flag for hiding helper consoles.
	CreateNoWindowFlag uint32 = 0x08000000

	// MaxDatabaseNameLen is MySQL's maximum identifier length for schema names.
	MaxDatabaseNameLen = 64
)

// DBNameMode controls which characters are permitted by ValidateDatabaseName.
type DBNameMode uint8

const (
	// DBNameModeGeneral permits existing MySQL user schema names using [a-zA-Z0-9_$-].
	DBNameModeGeneral DBNameMode = iota
	// DBNameModeStrictSlug permits lowercase snake_case schema names using [a-z0-9_] for scaffolding.
	DBNameModeStrictSlug
)

var (
	generalDBNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_$-]{1,64}$`)
	strictDBNamePattern  = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

	systemDatabases = map[string]struct{}{
		"information_schema": {},
		"mysql":              {},
		"performance_schema": {},
		"sys":                {},
	}
)

// FileExists reports whether path exists and is not a directory.
func FileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// IsSystemDatabase reports whether name matches a protected MySQL system schema (case-insensitive).
func IsSystemDatabase(name string) bool {
	_, ok := systemDatabases[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// ValidateDatabaseName checks name against mode rules and rejects protected MySQL system schemas.
func ValidateDatabaseName(name string, mode DBNameMode) error {
	if name == "" {
		return errors.New("nama database tidak boleh kosong")
	}
	if len(name) > MaxDatabaseNameLen {
		return fmt.Errorf("nama database melebihi batas %d karakter", MaxDatabaseNameLen)
	}
	switch mode {
	case DBNameModeGeneral:
		if !generalDBNamePattern.MatchString(name) {
			return fmt.Errorf("nama database %q hanya boleh berisi huruf, angka, '_', '$', atau '-'", name)
		}
	case DBNameModeStrictSlug:
		if !strictDBNamePattern.MatchString(name) {
			return fmt.Errorf("nama database %q hanya boleh berisi huruf kecil, angka, dan underscore (_), maksimal %d karakter", name, MaxDatabaseNameLen)
		}
	default:
		return fmt.Errorf("mode validasi database tidak dikenal: %d", mode)
	}
	if IsSystemDatabase(name) {
		return fmt.Errorf("database sistem %q dilindungi dan tidak diizinkan", name)
	}
	return nil
}
