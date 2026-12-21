//go:build windows

package main

import (
    "bufio"
    "context"
    "crypto/ecdsa"
    "crypto/rsa"
    "crypto/x509"
    "encoding/pem"
    "errors"
    "flag"
    "fmt"
    "io"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "syscall"
    "time"

    "golang.org/x/sys/windows"

	"havenamp/internal/core"
	"havenamp/internal/ssl"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
)

const (
    createNoWindowFlag   uint32 = 0x08000000
    dnsFlushTimeout             = 5 * time.Second
    defaultHelperTimeout        = 20 * time.Second
    maxDomainsFileBytes         = 512 * 1024
    maxDomainsLines             = 2000
    maxTrustCertBytes           = 64 * 1024
)

var (
    isProcessElevated = func() bool {
        return windows.GetCurrentProcessToken().IsElevated()
    }
    trustCAFn   = ssl.TrustCertInWindowsStore
    untrustCAFn = ssl.UntrustCertInWindowsStore
)

func main() {
    action := flag.String("action", "sync", "aksi yang dijalankan (sync | trust-ca | untrust-ca | harden-acl)")
    domainsFile := flag.String("domains-file", "", "path file teks berisi daftar domain (satu per baris)")
    hostsFile := flag.String("hosts-file", vhost.DefaultWindowsHostsPath, "path target file hosts Windows")
    certFile := flag.String("cert-file", "", "path file sertifikat Root CA (.crt) untuk dipasang ke Windows Root Store")
    caName := flag.String("ca-name", ssl.RootCACommonName, "CommonName Root CA untuk penghapusan dari Windows Root Store")
    runtimeRoot := flag.String("runtime-root", "", "path direktori runtime HavenAMP untuk hardening ACL")
    skipFlush := flag.Bool("skip-flush", false, "lewati pembersihan cache DNS (untuk pengujian)")
    timeout := flag.Duration("timeout", defaultHelperTimeout, "batas waktu eksekusi internal helper (mis. 20s)")
    flag.Parse()

    if err := runWithTimeout(*timeout, func(ctx context.Context) error {
        return runWithContext(ctx, *action, *domainsFile, *hostsFile, *certFile, *caName, *runtimeRoot, *skipFlush)
    }); err != nil {
        fmt.Fprintf(os.Stderr, "havenamp-hosts error: %v\n", err)
        os.Exit(1)
    }
}

func runWithTimeout(timeout time.Duration, fn func(ctx context.Context) error) error {
    if timeout <= 0 {
        timeout = defaultHelperTimeout
    }
    ctx, cancel := context.WithTimeout(context.Background(), timeout)
    defer cancel()

    errCh := make(chan error, 1)
    go func() {
        errCh <- fn(ctx)
    }()

    select {
    case err := <-errCh:
        return err
    case <-ctx.Done():
        return fmt.Errorf("havenamp-hosts melewati batas waktu internal (%s): %w", timeout, ctx.Err())
    }
}

func run(action, domainsFile, hostsFile, certFile, caName, runtimeRoot string, skipFlush bool) error {
    return runWithContext(context.Background(), action, domainsFile, hostsFile, certFile, caName, runtimeRoot, skipFlush)
}

func runWithContext(ctx context.Context, action, domainsFile, hostsFile, certFile, caName, runtimeRoot string, skipFlush bool) error {
    if ctx == nil {
        ctx = context.Background()
    }
    if err := ctx.Err(); err != nil {
        return err
    }

    switch action {
    case "sync":
        if strings.TrimSpace(domainsFile) == "" {
            return errors.New("flag -domains-file wajib diisi")
        }
        if isProcessElevated() && !isDefaultWindowsHostsPath(hostsFile) {
            return fmt.Errorf("flag -hosts-file tidak boleh diubah saat berelevasi; hanya %s yang diizinkan", vhost.DefaultWindowsHostsPath)
        }
        domains, err := readDomainsFile(domainsFile)
        if err != nil {
            return err
        }
        if err := vhost.SyncHostsFile(hostsFile, domains); err != nil {
            return err
        }
        if !skipFlush {
            if err := flushWindowsDNSWithContext(ctx); err != nil {
                return fmt.Errorf("file hosts diperbarui tetapi flush DNS gagal: %w", err)
            }
        }
        return nil

    case "trust-ca":
        validatedCert, err := validateTrustCertPath(certFile)
        if err != nil {
            return err
        }
        return trustCAFn(validatedCert)

    case "untrust-ca":
        validatedCA, err := validateUntrustCAName(caName)
        if err != nil {
            return err
        }
        return untrustCAFn(validatedCA)

    case "harden-acl":
        validatedRoot, err := validateHardenACLRuntimeRoot(runtimeRoot)
        if err != nil {
            return err
        }
        return sys.HardenSensitiveRuntimePaths(validatedRoot)

    default:
        return fmt.Errorf("aksi %q tidak dikenali", action)
    }
}

func validateHardenACLRuntimeRoot(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("flag -runtime-root wajib diisi untuk aksi harden-acl")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return "", fmt.Errorf("path jaringan UNC tidak diizinkan untuk harden-acl: %s", trimmed)
	}
	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("flag -runtime-root harus berupa path absolut: %s", cleaned)
	}
	if filepath.Dir(cleaned) == cleaned {
		return "", fmt.Errorf("flag -runtime-root tidak boleh berupa root drive: %s", cleaned)
	}
	if !strings.EqualFold(filepath.Base(cleaned), "runtime") {
		return "", fmt.Errorf("flag -runtime-root harus menunjuk ke direktori bernama runtime: %s", cleaned)
	}

	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	cleanSysRoot := strings.ToLower(strings.TrimRight(filepath.Clean(sysRoot), `\/`))
	lowerCleaned := strings.ToLower(cleaned)
	if lowerCleaned == cleanSysRoot || strings.HasPrefix(lowerCleaned, cleanSysRoot+`\`) {
		return "", fmt.Errorf("flag -runtime-root tidak boleh berada di dalam direktori sistem %s", sysRoot)
	}

	info, err := os.Lstat(cleaned)
	if err != nil {
		return "", fmt.Errorf("direktori runtime %s tidak dapat diakses: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("menolak harden-acl pada symlink %s", cleaned)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("target -runtime-root %s bukan direktori", cleaned)
	}
	return cleaned, nil
}

func validateTrustCertPath(raw string) (string, error) {
    trimmed := strings.TrimSpace(raw)
    if trimmed == "" {
        return "", errors.New("flag -cert-file wajib diisi untuk aksi trust-ca")
    }
    if hasControlChars(trimmed) {
        return "", errors.New("flag -cert-file mengandung karakter kontrol terlarang")
    }
    if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
        return "", fmt.Errorf("path jaringan UNC tidak diizinkan untuk trust-ca: %s", trimmed)
    }
    if hasRawDotDotSegment(trimmed) {
        return "", fmt.Errorf("segmen traversal '..' tidak diizinkan untuk trust-ca: %s", trimmed)
    }

    cleaned := filepath.Clean(trimmed)
    if !filepath.IsAbs(cleaned) {
        return "", fmt.Errorf("flag -cert-file harus berupa path absolut: %s", cleaned)
    }
    if !strings.EqualFold(filepath.Ext(cleaned), ".crt") {
        return "", fmt.Errorf("flag -cert-file harus berakhiran .crt: %s", cleaned)
    }
    if !strings.EqualFold(filepath.Base(cleaned), "havenamp-root-ca.crt") && !isUnderRuntimeEtcSSL(cleaned) {
        return "", fmt.Errorf("file sertifikat %s bukan havenamp-root-ca.crt dan tidak berada di bawah runtime\\etc\\ssl", cleaned)
    }

    lstatInfo, err := os.Lstat(cleaned)
    if err != nil {
        return "", fmt.Errorf("file sertifikat %s tidak dapat diakses: %w", cleaned, err)
    }
    if lstatInfo.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleaned, lstatInfo) {
        return "", fmt.Errorf("menolak trust-ca pada symlink atau reparse point %s", cleaned)
    }
    if !lstatInfo.Mode().IsRegular() {
        return "", fmt.Errorf("target -cert-file %s bukan file reguler", cleaned)
    }
    if lstatInfo.Size() > maxTrustCertBytes {
        return "", fmt.Errorf("ukuran file sertifikat %s melebihi batas %d byte", cleaned, maxTrustCertBytes)
    }

    f, err := os.Open(cleaned)
    if err != nil {
        return "", fmt.Errorf("gagal membuka file sertifikat %s: %w", cleaned, err)
    }
    defer func() {
        _ = f.Close()
    }()

    fdInfo, err := f.Stat()
    if err != nil {
        return "", fmt.Errorf("gagal memeriksa metadata file sertifikat %s: %w", cleaned, err)
    }
    if !fdInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fdInfo) {
        return "", fmt.Errorf("file sertifikat %s berubah saat dibuka", cleaned)
    }

    rawBytes, err := io.ReadAll(io.LimitReader(f, maxTrustCertBytes+1))
    if err != nil {
        return "", fmt.Errorf("gagal membaca file sertifikat %s: %w", cleaned, err)
    }
    if len(rawBytes) > maxTrustCertBytes {
        return "", fmt.Errorf("ukuran file sertifikat %s melebihi batas %d byte", cleaned, maxTrustCertBytes)
    }

    var certBlock *pem.Block
    rest := rawBytes
    for len(strings.TrimSpace(string(rest))) > 0 {
        block, rem := pem.Decode(rest)
        if block == nil {
            return "", errors.New("file sertifikat memuat data non-PEM yang tidak valid")
        }
        upperType := strings.ToUpper(block.Type)
        if strings.Contains(upperType, "PRIVATE KEY") {
            return "", errors.New("file sertifikat tidak boleh mengandung PRIVATE KEY")
        }
        if block.Type != "CERTIFICATE" {
            return "", fmt.Errorf("blok PEM %q tidak diizinkan untuk trust-ca", block.Type)
        }
        if certBlock != nil {
            return "", errors.New("file sertifikat harus berisi tepat satu blok PEM CERTIFICATE")
        }
        certBlock = block
        rest = rem
    }
    if certBlock == nil {
        return "", errors.New("file sertifikat tidak mengandung blok PEM CERTIFICATE valid")
    }

    cert, err := x509.ParseCertificate(certBlock.Bytes)
    if err != nil {
        return "", fmt.Errorf("sertifikat X.509 tidak valid: %w", err)
    }
    if !cert.IsCA {
        return "", errors.New("sertifikat bukan CA (IsCA=false)")
    }
    if !strings.EqualFold(strings.TrimSpace(cert.Subject.CommonName), ssl.DefaultRootCACommonName) {
        return "", fmt.Errorf("CommonName sertifikat %q bukan milik HavenAMP (%q)", cert.Subject.CommonName, ssl.DefaultRootCACommonName)
    }
    if time.Now().After(cert.NotAfter) {
        return "", fmt.Errorf("sertifikat Root CA sudah kedaluwarsa (%s)", cert.NotAfter.Format(time.RFC3339))
    }

    switch pub := cert.PublicKey.(type) {
    case *rsa.PublicKey:
        if pub.N == nil || pub.N.BitLen() < 2048 {
            return "", errors.New("kunci RSA Root CA minimal harus 2048 bit")
        }
    case *ecdsa.PublicKey:
        if pub.Curve == nil || pub.Curve.Params().BitSize < 256 {
            return "", errors.New("kunci ECDSA Root CA minimal harus P-256 (256 bit)")
        }
    default:
        return "", fmt.Errorf("tipe kunci publik Root CA %T tidak didukung (wajib RSA >= 2048 atau ECDSA >= P-256)", cert.PublicKey)
    }

    return cleaned, nil
}

func validateUntrustCAName(raw string) (string, error) {
    trimmed := strings.TrimSpace(raw)
    if trimmed == "" {
        return ssl.DefaultRootCACommonName, nil
    }
    allowlist := []string{ssl.DefaultRootCACommonName}
    for _, allowed := range allowlist {
        if trimmed == allowed {
            return allowed, nil
        }
    }
    return "", fmt.Errorf("CommonName CA %q tidak ada dalam allowlist resmi HavenAMP", trimmed)
}

func isUnderRuntimeEtcSSL(cleaned string) bool {
    sslDir := filepath.Dir(cleaned)
    if !strings.EqualFold(filepath.Base(sslDir), "ssl") {
        return false
    }
    etcDir := filepath.Dir(sslDir)
    if !strings.EqualFold(filepath.Base(etcDir), "etc") {
        return false
    }
    runtimeDir := filepath.Dir(etcDir)
    return strings.EqualFold(filepath.Base(runtimeDir), "runtime")
}

func hasControlChars(s string) bool {
    for _, r := range s {
        if r < 0x20 || r == 0x7f {
            return true
        }
    }
    return false
}

func hasRawDotDotSegment(raw string) bool {
    for _, seg := range strings.FieldsFunc(raw, func(r rune) bool {
        return r == '\\' || r == '/'
    }) {
        if seg == ".." {
            return true
        }
    }
    return false
}

func readDomainsFile(path string) ([]string, error) {
    trimmed := strings.TrimSpace(path)
    if trimmed == "" {
        return nil, errors.New("path file daftar domain tidak boleh kosong")
    }
    if strings.ContainsRune(trimmed, 0) {
        return nil, errors.New("path file daftar domain mengandung karakter NUL")
    }
    if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
        return nil, fmt.Errorf("path jaringan UNC tidak diizinkan untuk file domain: %s", trimmed)
    }

    cleaned := filepath.Clean(trimmed)
    lstatInfo, err := os.Lstat(cleaned)
    if err != nil {
        return nil, fmt.Errorf("gagal memeriksa file daftar domain %s: %w", cleaned, err)
    }
    if lstatInfo.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleaned, lstatInfo) {
        return nil, fmt.Errorf("menolak membaca file daftar domain berupa symlink atau reparse point: %s", cleaned)
    }
    if !lstatInfo.Mode().IsRegular() {
        return nil, fmt.Errorf("file daftar domain %s bukan file reguler", cleaned)
    }
    if lstatInfo.Size() > maxDomainsFileBytes {
        return nil, fmt.Errorf("ukuran file daftar domain %s melebihi batas %d byte", cleaned, maxDomainsFileBytes)
    }

    file, err := os.Open(cleaned)
    if err != nil {
        return nil, fmt.Errorf("gagal membuka file daftar domain %s: %w", cleaned, err)
    }
    defer func() {
        _ = file.Close()
    }()

    fdInfo, err := file.Stat()
    if err != nil {
        return nil, fmt.Errorf("gagal memeriksa metadata file daftar domain %s: %w", cleaned, err)
    }
    if !fdInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fdInfo) {
        return nil, fmt.Errorf("file daftar domain %s berubah saat dibuka", cleaned)
    }

    lr := &io.LimitedReader{R: file, N: maxDomainsFileBytes + 1}
    domains := make([]string, 0)
    lineCount := 0
    scanner := bufio.NewScanner(lr)
    for scanner.Scan() {
        lineCount++
        if lineCount > maxDomainsLines {
            return nil, fmt.Errorf("jumlah baris file daftar domain %s melebihi batas %d baris", cleaned, maxDomainsLines)
        }
        line := strings.TrimSpace(scanner.Text())
        if line == "" || strings.HasPrefix(line, "#") {
            continue
        }
        domains = append(domains, line)
    }
    if err := scanner.Err(); err != nil {
        return nil, fmt.Errorf("gagal membaca file daftar domain %s: %w", cleaned, err)
    }
    if lr.N <= 0 {
        return nil, fmt.Errorf("ukuran file daftar domain %s melebihi batas %d byte", cleaned, maxDomainsFileBytes)
    }
    return domains, nil
}

func flushWindowsDNSWithContext(parent context.Context) error {
    if parent == nil {
        parent = context.Background()
    }
    if err := parent.Err(); err != nil {
        return err
    }

    dnsapi := windows.NewLazySystemDLL("dnsapi.dll")
    proc := dnsapi.NewProc("DnsFlushResolverCache")
    if err := proc.Find(); err == nil {
        ret, _, _ := proc.Call()
        if ret != 0 {
            return nil
        }
    }

    ctx, cancel := context.WithTimeout(parent, dnsFlushTimeout)
    defer cancel()

    cmd := exec.CommandContext(ctx, system32ExePath("ipconfig.exe"), "/flushdns")
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    output, err := cmd.CombinedOutput()
    if err != nil {
        return fmt.Errorf("ipconfig /flushdns gagal (%s): %w", strings.TrimSpace(string(output)), err)
    }
    return nil
}

func isDefaultWindowsHostsPath(path string) bool {
    cleaned := filepath.Clean(strings.TrimSpace(path))
    expected := filepath.Clean(vhost.DefaultWindowsHostsPath)
    return strings.EqualFold(cleaned, expected)
}

func system32ExePath(name string) string {
    root := strings.TrimSpace(os.Getenv("SystemRoot"))
    if root == "" {
        root = `C:\Windows`
    }
    return filepath.Join(root, "System32", name)
}
