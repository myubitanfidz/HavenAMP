//go:build windows

package db

import (
    "context"
    "io"
    "os"
    "path/filepath"
    "strings"
    "testing"
)

func TestMain(m *testing.M) {
    if outPath := os.Getenv("HAVENAMP_MYSQL_HELPER_ARGS_FILE"); outPath != "" {
        _ = os.WriteFile(outPath, []byte(strings.Join(os.Args[1:], "\n")), 0o644)
        os.Exit(0)
    }
    os.Exit(m.Run())
}

func TestValidateDatabaseNameSafety(t *testing.T) {
    validNames := []string{"laravel_havenamp", "uks_digital_2026", "app1"}
    for _, name := range validNames {
        if err := ValidateDatabaseName(name); err != nil {
            t.Fatalf("nama database valid %q seharusnya lolos, dapat: %v", name, err)
        }
    }

    invalidNames := []string{
        "",
        "mysql",
        "information_schema",
        "performance_schema",
        "sys",
        "db-pakai-dash",
        "db; DROP DATABASE other;",
        "spasi nama",
        "`quoted`",
    }
    for _, name := range invalidNames {
        if err := ValidateDatabaseName(name); err == nil {
            t.Fatalf("nama database tidak aman/sistem %q seharusnya ditolak", name)
        }
    }
}

func TestParseDatabaseListOutput(t *testing.T) {
    sample := "laravel_app\t14\t2.45\r\nuks_digital\t0\t0.00\r\n"
    parsed := parseDatabaseListOutput(sample)

    if len(parsed) != 2 {
        t.Fatalf("jumlah database seharusnya 2, dapat %d", len(parsed))
    }
    if parsed[0].Name != "laravel_app" || parsed[0].Tables != 14 || parsed[0].SizeMB != 2.45 {
        t.Fatalf("baris 1 tidak sesuai: %+v", parsed[0])
    }
    if parsed[1].Name != "uks_digital" || parsed[1].Tables != 0 || parsed[1].SizeMB != 0 {
        t.Fatalf("baris 2 tidak sesuai: %+v", parsed[1])
    }
}

func TestImportSQLValidatesInputBeforeRunningBinary(t *testing.T) {
    mgr := NewMySQLManager(MySQLManagerConfig{MySQLBinDir: t.TempDir()})

    txtFile := filepath.Join(t.TempDir(), "notes.txt")
    if err := os.WriteFile(txtFile, []byte("SELECT 1;"), 0o644); err != nil {
        t.Fatalf("gagal membuat file uji: %v", err)
    }

    if err := mgr.ImportSQL(context.Background(), "laravel_app", txtFile); err == nil {
        t.Fatalf("ImportSQL seharusnya menolak ekstensi selain .sql")
    }
    if err := mgr.ImportSQL(context.Background(), "mysql", txtFile); err == nil {
        t.Fatalf("ImportSQL seharusnya menolak database sistem mysql")
    }

    for _, badOut := range []string{"", "   ", filepath.Join(t.TempDir(), "dump.txt"), filepath.Join(t.TempDir(), "payload.exe")} {
        if err := mgr.ExportSQL(context.Background(), "laravel_app", badOut); err == nil {
            t.Fatalf("ExportSQL seharusnya menolak path ekspor %q", badOut)
        }
    }
}

func TestCreateDatabaseIfNotExists(t *testing.T) {
    binDir := t.TempDir()
    mgr := NewMySQLManager(MySQLManagerConfig{MySQLBinDir: binDir})

    for _, invalid := range []string{"", "mysql", "information_schema", "bad-name", "app; DROP TABLE x"} {
        if err := mgr.CreateDatabaseIfNotExists(context.Background(), invalid); err == nil {
            t.Fatalf("CreateDatabaseIfNotExists seharusnya menolak nama %q", invalid)
        }
    }

    // Without mysql.exe, should return missing binary error.
    if err := mgr.CreateDatabaseIfNotExists(context.Background(), "laravel_app"); err == nil {
        t.Fatalf("seharusnya gagal jika mysql.exe tidak ada")
    }

    // Copy current test executable as fake mysql.exe to verify exact CLI args.
    selfExe, err := os.Executable()
    if err != nil {
        t.Fatalf("os.Executable gagal: %v", err)
    }
    src, err := os.Open(selfExe)
    if err != nil {
        t.Fatalf("buka executable gagal: %v", err)
    }
    defer func() { _ = src.Close() }()

    fakeMySQL := filepath.Join(binDir, "mysql.exe")
    dst, err := os.OpenFile(fakeMySQL, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
    if err != nil {
        t.Fatalf("buat fake mysql.exe gagal: %v", err)
    }
    if _, err := io.Copy(dst, src); err != nil {
        _ = dst.Close()
        t.Fatalf("salin fake mysql.exe gagal: %v", err)
    }
    if err := dst.Close(); err != nil {
        t.Fatalf("tutup fake mysql.exe gagal: %v", err)
    }

    argsOut := filepath.Join(t.TempDir(), "args.txt")
    t.Setenv("HAVENAMP_MYSQL_HELPER_ARGS_FILE", argsOut)

    if err := mgr.CreateDatabaseIfNotExists(context.Background(), "toko_online"); err != nil {
        t.Fatalf("CreateDatabaseIfNotExists gagal: %v", err)
    }

    rawArgs, err := os.ReadFile(argsOut)
    if err != nil {
        t.Fatalf("gagal membaca output argumen helper: %v", err)
    }
    wantSQL := "CREATE DATABASE IF NOT EXISTS `toko_online` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"
    if !strings.Contains(string(rawArgs), wantSQL) {
        t.Fatalf("argumen SQL tidak sesuai.\ndapat:\n%s\nharap memuat:\n%s", string(rawArgs), wantSQL)
    }
    if !strings.Contains(string(rawArgs), "--ssl-mode=DISABLED") {
        t.Fatalf("argumen CLI MySQL seharusnya menyertakan --ssl-mode=DISABLED, dapat:\n%s", string(rawArgs))
    }
}