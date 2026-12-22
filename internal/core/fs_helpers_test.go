package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(file, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !FileExists(file) {
		t.Fatalf("FileExists(%q) = false, want true", file)
	}
	if FileExists(dir) {
		t.Fatalf("FileExists(dir) = true, want false")
	}
	if FileExists(filepath.Join(dir, "missing.txt")) {
		t.Fatalf("FileExists(missing) = true, want false")
	}
}

func TestValidateDatabaseNameModes(t *testing.T) {
	generalValid := []string{"laravel_app", "toko-dev", "my-app$01", "A1_b2-c3", strings.Repeat("a", 64)}
	for _, name := range generalValid {
		if err := ValidateDatabaseName(name, DBNameModeGeneral); err != nil {
			t.Fatalf("general valid %q failed: %v", name, err)
		}
	}
	generalInvalid := []string{"", " lead", "trail ", "db name", "db.dot", "db;DROP", "../x", "mysql", "MYSQL", "sys", "information_schema", "performance_schema", strings.Repeat("a", 65)}
	for _, name := range generalInvalid {
		if err := ValidateDatabaseName(name, DBNameModeGeneral); err == nil {
			t.Fatalf("general invalid %q should fail", name)
		}
	}

	strictValid := []string{"app_db_1", "toko_baru", strings.Repeat("a", 64)}
	for _, name := range strictValid {
		if err := ValidateDatabaseName(name, DBNameModeStrictSlug); err != nil {
			t.Fatalf("strict valid %q failed: %v", name, err)
		}
	}
	strictInvalid := []string{"", "UpperCase", "has-dash", "has$dollar", "mysql", "SYS", strings.Repeat("a", 65)}
	for _, name := range strictInvalid {
		if err := ValidateDatabaseName(name, DBNameModeStrictSlug); err == nil {
			t.Fatalf("strict invalid %q should fail", name)
		}
	}
}
