//go:build windows

package vhost

import (
    "context"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "syscall"

    "havenamp/internal/core"
)

// ErrUACCancelled menandakan pengguna menolak dialog persetujuan Administrator Windows.
var ErrUACCancelled = core.ErrUACCancelled

// RunHostsHelperElevated menjalankan binary havenamp-hosts.exe dengan elevasi UAC
// untuk memperbarui file hosts Windows dan membersihkan cache DNS.
func RunHostsHelperElevated(ctx context.Context, helperExePath string, tmpDir string, domains []string) error {
    validated, err := sanitizeDomainList(domains)
    if err != nil {
        return err
    }

    if err := os.MkdirAll(tmpDir, 0o755); err != nil {
        return fmt.Errorf("gagal membuat folder sementara %s: %w", tmpDir, err)
    }

    tmpFile, err := os.CreateTemp(tmpDir, "havenamp-hosts-*.txt")
    if err != nil {
        return fmt.Errorf("gagal membuat file daftar domain sementara: %w", err)
    }
    tmpPath := tmpFile.Name()
    defer func() {
        _ = os.Remove(tmpPath)
    }()

    payload := strings.Join(validated, "\n")
    if payload != "" {
        payload += "\n"
    }
    if _, err := tmpFile.WriteString(payload); err != nil {
        _ = tmpFile.Close()
        return fmt.Errorf("gagal menulis daftar domain sementara: %w", err)
    }
    if err := tmpFile.Close(); err != nil {
        return fmt.Errorf("gagal menutup file daftar domain sementara: %w", err)
    }

    return runHelperElevated(ctx, helperExePath, []string{"-action", "sync", "-domains-file", tmpPath})
}

// RunTrustCAElevated memasang sertifikat Root CA lokal ke Windows Trusted Root Store via UAC.
func RunTrustCAElevated(ctx context.Context, helperExePath string, certPath string) error {
    if !core.FileExists(certPath) {
        return fmt.Errorf("file sertifikat Root CA tidak ditemukan di %s", certPath)
    }
    absCert, err := filepath.Abs(certPath)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path absolut sertifikat: %w", err)
    }

    return runHelperElevated(ctx, helperExePath, []string{"-action", "trust-ca", "-cert-file", absCert})
}

// RunHardenACLElevated mengunci ACL direktori sensitif runtime HavenAMP via helper berelevasi UAC.
func RunHardenACLElevated(ctx context.Context, helperExePath string, runtimeRoot string) error {
    trimmed := strings.TrimSpace(runtimeRoot)
    if trimmed == "" {
        return errors.New("path runtimeRoot tidak boleh kosong")
    }
    absRoot, err := filepath.Abs(trimmed)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path absolut runtimeRoot: %w", err)
    }
    info, statErr := os.Stat(absRoot)
    if statErr != nil || !info.IsDir() {
        return fmt.Errorf("direktori runtime tidak ditemukan di %s", absRoot)
    }

    return runHelperElevated(ctx, helperExePath, []string{"-action", "harden-acl", "-runtime-root", absRoot})
}

func runHelperElevated(ctx context.Context, helperExePath string, args []string) error {
    if !core.FileExists(helperExePath) {
        return fmt.Errorf("binary helper hosts tidak ditemukan di %s", helperExePath)
    }

    absHelper, err := filepath.Abs(helperExePath)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path absolut helper: %w", err)
    }

    return core.RunElevatedProcess(ctx, absHelper, formatWin32CommandLine(args), filepath.Dir(absHelper), "havenamp-hosts")
}

func formatWin32CommandLine(args []string) string {
    quoted := make([]string, 0, len(args))
    for _, arg := range args {
        quoted = append(quoted, syscall.EscapeArg(arg))
    }
    return strings.Join(quoted, " ")
}
