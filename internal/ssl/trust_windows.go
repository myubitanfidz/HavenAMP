//go:build windows

package ssl

import (
    "bytes"
    "context"
    "crypto/x509"
    "encoding/pem"
    "errors"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "syscall"
    "time"
    "unsafe"

    "golang.org/x/sys/windows"
)

const (
    createNoWindowFlag uint32 = 0x08000000
    certutilTimeout           = 10 * time.Second
)

// IsRootCATrusted memeriksa apakah sertifikat Root CA lokal pada certPath sudah terpasang
// di Windows Root Store secara in-process lewat Win32 CertOpenSystemStore ("ROOT")
// dengan pencocokan langsung byte DER sertifikat tanpa subprocess certutil.exe.
func IsRootCATrusted(certPath string) bool {
    targetDER, err := readCertDER(certPath)
    if err != nil {
        return false
    }

    storeName, err := windows.UTF16PtrFromString("ROOT")
    if err != nil {
        return false
    }
    store, err := windows.CertOpenSystemStore(0, storeName)
    if err != nil || store == 0 {
        return false
    }
    defer func() {
        _ = windows.CertCloseStore(store, 0)
    }()

    return isCertDERInStore(store, targetDER)
}

func readCertDER(certPath string) ([]byte, error) {
    trimmed := strings.TrimSpace(certPath)
    if trimmed == "" {
        return nil, errors.New("path sertifikat kosong")
    }
    raw, err := os.ReadFile(filepath.Clean(trimmed))
    if err != nil {
        return nil, err
    }

    rest := raw
    for len(rest) > 0 {
        var block *pem.Block
        block, rest = pem.Decode(rest)
        if block == nil {
            break
        }
        if block.Type == "CERTIFICATE" && len(block.Bytes) > 0 {
            if _, err := x509.ParseCertificate(block.Bytes); err == nil {
                return block.Bytes, nil
            }
        }
    }

    if cert, err := x509.ParseCertificate(raw); err == nil && len(cert.Raw) > 0 {
        return cert.Raw, nil
    }
    return nil, errors.New("format sertifikat DER/PEM tidak valid")
}

func isCertDERInStore(store windows.Handle, targetDER []byte) bool {
    if store == 0 || len(targetDER) == 0 {
        return false
    }

    var prev *windows.CertContext
    for {
        certCtx, err := windows.CertEnumCertificatesInStore(store, prev)
        if err != nil || certCtx == nil {
            return false
        }
        if certCtx.EncodedCert != nil && int(certCtx.Length) == len(targetDER) {
            der := unsafe.Slice(certCtx.EncodedCert, int(certCtx.Length))
            if bytes.Equal(der, targetDER) {
                _ = windows.CertFreeCertificateContext(certCtx)
                return true
            }
        }
        prev = certCtx
    }
}

// TrustCertInWindowsStore memasang sertifikat .crt ke Windows Local Machine Trusted Root Store.
// Fungsi ini wajib dipanggil dari proses berelevasi Administrator (havenamp-hosts.exe).
func TrustCertInWindowsStore(certPath string) error {
    cleaned := filepath.Clean(strings.TrimSpace(certPath))
    if cleaned == "" || !fileExists(cleaned) {
        return fmt.Errorf("file sertifikat Root CA tidak ditemukan di %s", certPath)
    }
    ext := strings.ToLower(filepath.Ext(cleaned))
    if ext != ".crt" && ext != ".cer" && ext != ".pem" {
        return fmt.Errorf("ekstensi file sertifikat %q tidak diizinkan", ext)
    }

    ctx, cancel := context.WithTimeout(context.Background(), certutilTimeout)
    defer cancel()

    cmd := newHiddenCertutil(ctx, "-addstore", "-f", "Root", cleaned)
    output, err := cmd.CombinedOutput()
    if err != nil {
        return fmt.Errorf("certutil gagal memasang Root CA (%s): %w", strings.TrimSpace(string(output)), err)
    }
    return nil
}

// UntrustCertInWindowsStore menghapus sertifikat Root CA dari Windows Trusted Root Store.
func UntrustCertInWindowsStore(commonName string) error {
    trimmed := strings.TrimSpace(commonName)
    if trimmed == "" {
        return errors.New("nama CommonName Root CA tidak boleh kosong")
    }

    ctx, cancel := context.WithTimeout(context.Background(), certutilTimeout)
    defer cancel()

    cmd := newHiddenCertutil(ctx, "-delstore", "Root", trimmed)
    output, err := cmd.CombinedOutput()
    if err != nil {
        return fmt.Errorf("certutil gagal menghapus Root CA (%s): %w", strings.TrimSpace(string(output)), err)
    }
    return nil
}

func newHiddenCertutil(ctx context.Context, args ...string) *exec.Cmd {
    cmd := exec.CommandContext(ctx, system32ExePath("certutil.exe"), args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    return cmd
}

func system32ExePath(name string) string {
    root := strings.TrimSpace(os.Getenv("SystemRoot"))
    if root == "" {
        root = `C:\Windows`
    }
    return filepath.Join(root, "System32", name)
}