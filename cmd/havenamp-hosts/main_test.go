//go:build windows

package main

import (
    "context"
    "crypto"
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rand"
    "crypto/rsa"
    "crypto/x509"
    "crypto/x509/pkix"
    "encoding/pem"
    "errors"
    "math/big"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"
    "time"

    "havenamp/internal/ssl"
    "havenamp/internal/vhost"
)

func generateTestCertPEM(t *testing.T, cn string, isCA bool, key crypto.Signer, notAfter time.Time) []byte {
    t.Helper()
    tpl := &x509.Certificate{
        SerialNumber:          big.NewInt(1),
        Subject:               pkix.Name{CommonName: cn},
        NotBefore:             time.Now().Add(-time.Hour),
        NotAfter:              notAfter,
        IsCA:                  isCA,
        BasicConstraintsValid: true,
        KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
    }
    der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
    if err != nil {
        t.Fatalf("CreateCertificate: %v", err)
    }
    return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestHostsHelperTrustCARejectsNonHavenAMPCertAndSymlink(t *testing.T) {
    origTrust := trustCAFn
    t.Cleanup(func() { trustCAFn = origTrust })

    var calledWith string
    trustCAFn = func(certPath string) error {
        calledWith = certPath
        return nil
    }

    tmp := t.TempDir()
    sslDir := filepath.Join(tmp, "runtime", "etc", "ssl")
    if err := os.MkdirAll(sslDir, 0o755); err != nil {
        t.Fatal(err)
    }

    ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
    if err != nil {
        t.Fatal(err)
    }
    rsa2048Key, err := rsa.GenerateKey(rand.Reader, 2048)
    if err != nil {
        t.Fatal(err)
    }
    rsa1024Key, err := rsa.GenerateKey(rand.Reader, 1024)
    if err != nil {
        t.Fatal(err)
    }
    ec224Key, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
    if err != nil {
        t.Fatal(err)
    }

    future := time.Now().Add(365 * 24 * time.Hour)
    validECPEM := generateTestCertPEM(t, ssl.DefaultRootCACommonName, true, ecKey, future)
    validRSAPEM := generateTestCertPEM(t, ssl.DefaultRootCACommonName, true, rsa2048Key, future)
    foreignCNPEM := generateTestCertPEM(t, "Evil Root CA", true, ecKey, future)
    leafPEM := generateTestCertPEM(t, ssl.DefaultRootCACommonName, false, ecKey, future)
    weakRSAPEM := generateTestCertPEM(t, ssl.DefaultRootCACommonName, true, rsa1024Key, future)
    weakECPEM := generateTestCertPEM(t, ssl.DefaultRootCACommonName, true, ec224Key, future)
    expiredPEM := generateTestCertPEM(t, ssl.DefaultRootCACommonName, true, ecKey, time.Now().Add(-time.Hour))

    validECPath := filepath.Join(tmp, "havenamp-root-ca.crt")
    if err := os.WriteFile(validECPath, validECPEM, 0o644); err != nil {
        t.Fatal(err)
    }
    if err := run("trust-ca", "", "", validECPath, "", "", true); err != nil {
        t.Fatalf("valid ECDSA P-256 Root CA rejected: %v", err)
    }
    if calledWith != filepath.Clean(validECPath) {
        t.Fatalf("trustCAFn called with %q, want %q", calledWith, filepath.Clean(validECPath))
    }

    validRSAPath := filepath.Join(sslDir, "custom-ca.crt")
    if err := os.WriteFile(validRSAPath, validRSAPEM, 0o644); err != nil {
        t.Fatal(err)
    }
    calledWith = ""
    if err := run("trust-ca", "", "", validRSAPath, "", "", true); err != nil {
        t.Fatalf("valid RSA-2048 Root CA in runtime\\etc\\ssl rejected: %v", err)
    }
    if calledWith != filepath.Clean(validRSAPath) {
        t.Fatalf("trustCAFn called with %q, want %q", calledWith, filepath.Clean(validRSAPath))
    }

    keyDER, err := x509.MarshalECPrivateKey(ecKey)
    if err != nil {
        t.Fatal(err)
    }
    bundledKeyPEM := append(append([]byte(nil), validECPEM...), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})...)

    writeCase := func(name string, data []byte) string {
        p := filepath.Join(tmp, name)
        if err := os.WriteFile(p, data, 0o644); err != nil {
            t.Fatal(err)
        }
        return p
    }
    // Use unique subdirs for files that need the havenamp-root-ca.crt basename.
    writeNamed := func(sub string, data []byte) string {
        d := filepath.Join(tmp, sub)
        if err := os.MkdirAll(d, 0o755); err != nil {
            t.Fatal(err)
        }
        p := filepath.Join(d, "havenamp-root-ca.crt")
        if err := os.WriteFile(p, data, 0o644); err != nil {
            t.Fatal(err)
        }
        return p
    }

    rejectCases := []struct {
        name string
        path string
    }{
        {"empty", ""},
        {"unc", `\\127.0.0.1\c$\havenamp-root-ca.crt`},
        {"wrong filename outside runtime etc ssl", writeCase("evil.crt", validECPEM)},
        {"wrong ext", writeCase("havenamp-root-ca.pem", validECPEM)},
        {"foreign CN", writeNamed("foreign", foreignCNPEM)},
        {"non-CA leaf", writeNamed("leaf", leafPEM)},
        {"weak RSA 1024", writeNamed("weak-rsa", weakRSAPEM)},
        {"weak ECDSA P-224", writeNamed("weak-ec", weakECPEM)},
        {"expired", writeNamed("expired", expiredPEM)},
        {"bundled private key", writeNamed("privkey", bundledKeyPEM)},
        {"directory", tmp},
    }
    for _, tc := range rejectCases {
        t.Run(tc.name, func(t *testing.T) {
            calledWith = ""
            if err := run("trust-ca", "", "", tc.path, "", "", true); err == nil {
                t.Fatalf("expected trust-ca to reject %s (%q)", tc.name, tc.path)
            }
            if calledWith != "" {
                t.Fatalf("trustCAFn must not be called on invalid cert (%s)", tc.name)
            }
        })
    }

    t.Run("symlink", func(t *testing.T) {
        linkPath := filepath.Join(tmp, "symdir")
        if err := os.MkdirAll(linkPath, 0o755); err != nil {
            t.Fatal(err)
        }
        symCert := filepath.Join(linkPath, "havenamp-root-ca.crt")
        if err := os.Symlink(validECPath, symCert); err != nil {
            t.Skipf("file symlink privilege unavailable: %v", err)
        }
        calledWith = ""
        if err := run("trust-ca", "", "", symCert, "", "", true); err == nil {
            t.Fatalf("expected trust-ca to reject symlink %q", symCert)
        }
        if calledWith != "" {
            t.Fatal("trustCAFn must not be called for symlink")
        }
    })

    t.Run("junction target", func(t *testing.T) {
        juncPath := filepath.Join(tmp, "havenamp-root-ca-dir")
        cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", juncPath, sslDir)
        if out, err := cmd.CombinedOutput(); err != nil {
            t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
        }
        if err := run("trust-ca", "", "", filepath.Join(juncPath, "havenamp-root-ca.crt"), "", "", true); err == nil {
            t.Fatal("expected junction non-runtime path rejected")
        }
        // Also ensure a junction directly named havenamp-root-ca.crt is rejected by IsReparsePoint.
        juncNamed := filepath.Join(tmp, "jwrap", "havenamp-root-ca.crt")
        if err := os.MkdirAll(filepath.Dir(juncNamed), 0o755); err != nil {
            t.Fatal(err)
        }
        cmd2 := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", juncNamed, sslDir)
        if out, err := cmd2.CombinedOutput(); err != nil {
            t.Fatalf("mklink /J named failed: %v (%s)", err, string(out))
        }
        calledWith = ""
        if err := run("trust-ca", "", "", juncNamed, "", "", true); err == nil {
            t.Fatal("expected reparse-point junction named havenamp-root-ca.crt to be rejected")
        }
        if calledWith != "" {
            t.Fatal("trustCAFn must not be called for reparse point")
        }
    })
}

func TestHostsHelperUntrustCARejectsForeignCA(t *testing.T) {
    origUntrust := untrustCAFn
    t.Cleanup(func() { untrustCAFn = origUntrust })

    var calledWith string
    untrustCAFn = func(name string) error {
        calledWith = name
        return nil
    }

    if err := run("untrust-ca", "", "", "", "", "", true); err != nil {
        t.Fatalf("empty caName should default to HavenAMP Root CA, got: %v", err)
    }
    if calledWith != ssl.DefaultRootCACommonName {
        t.Fatalf("untrustCAFn got %q, want %q", calledWith, ssl.DefaultRootCACommonName)
    }

    calledWith = ""
    if err := run("untrust-ca", "", "", "", ssl.DefaultRootCACommonName, "", true); err != nil {
        t.Fatalf("exact HavenAMP Root CA rejected: %v", err)
    }
    if calledWith != ssl.DefaultRootCACommonName {
        t.Fatalf("untrustCAFn got %q, want %q", calledWith, ssl.DefaultRootCACommonName)
    }

    for _, bad := range []string{
        "DigiCert Global Root CA",
        "Microsoft Root Authority",
        strings.ToLower(ssl.DefaultRootCACommonName),
        ssl.DefaultRootCACommonName + " Evil",
        "*",
    } {
        calledWith = ""
        if err := run("untrust-ca", "", "", "", bad, "", true); err == nil {
            t.Fatalf("expected untrust-ca to reject foreign CA %q", bad)
        }
        if calledWith != "" {
            t.Fatalf("untrustCAFn must not be called for %q", bad)
        }
    }
}

func TestReadDomainsFileLimitsAndSymlink(t *testing.T) {
    tmp := t.TempDir()

    valid := filepath.Join(tmp, "valid.txt")
    if err := os.WriteFile(valid, []byte("# comment\napp.test\n\napi.test\n"), 0o644); err != nil {
        t.Fatal(err)
    }
    got, err := readDomainsFile(valid)
    if err != nil || len(got) != 2 || got[0] != "app.test" || got[1] != "api.test" {
        t.Fatalf("readDomainsFile valid = (%v, %v)", got, err)
    }

    oversized := filepath.Join(tmp, "big.txt")
    if err := os.WriteFile(oversized, []byte(strings.Repeat("a", maxDomainsFileBytes+1)), 0o644); err != nil {
        t.Fatal(err)
    }
    if _, err := readDomainsFile(oversized); err == nil {
        t.Fatal("expected >512 KB domains file rejected")
    }

    tooManyLines := filepath.Join(tmp, "many.txt")
    if err := os.WriteFile(tooManyLines, []byte(strings.Repeat("app.test\n", maxDomainsLines+1)), 0o644); err != nil {
        t.Fatal(err)
    }
    if _, err := readDomainsFile(tooManyLines); err == nil {
        t.Fatal("expected >2000 lines domains file rejected")
    }

    if _, err := readDomainsFile(tmp); err == nil {
        t.Fatal("expected directory domains path rejected")
    }
    if _, err := readDomainsFile(`\\127.0.0.1\c$\domains.txt`); err == nil {
        t.Fatal("expected UNC domains path rejected")
    }

    t.Run("symlink", func(t *testing.T) {
        sym := filepath.Join(tmp, "sym-domains.txt")
        if err := os.Symlink(valid, sym); err != nil {
            t.Skipf("file symlink privilege unavailable: %v", err)
        }
        if _, err := readDomainsFile(sym); err == nil {
            t.Fatal("expected symlink domains file rejected")
        }
    })
}

func TestHostsHelperInternalTimeout(t *testing.T) {
    if err := runWithTimeout(200*time.Millisecond, func(ctx context.Context) error {
        return nil
    }); err != nil {
        t.Fatalf("fast helper run should succeed, got: %v", err)
    }

    start := time.Now()
    err := runWithTimeout(60*time.Millisecond, func(ctx context.Context) error {
        <-ctx.Done()
        time.Sleep(500 * time.Millisecond)
        return ctx.Err()
    })
    elapsed := time.Since(start)
    if !errors.Is(err, context.DeadlineExceeded) {
        t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
    }
    if elapsed > 400*time.Millisecond {
        t.Fatalf("runWithTimeout did not abort promptly: %s", elapsed)
    }
}

func TestRunRejectsCustomHostsFileWhenElevated(t *testing.T) {
    orig := isProcessElevated
    t.Cleanup(func() { isProcessElevated = orig })
    isProcessElevated = func() bool { return true }

    tmp := t.TempDir()
    domainsFile := filepath.Join(tmp, "domains.txt")
    if err := os.WriteFile(domainsFile, []byte("app.test\n"), 0o644); err != nil {
        t.Fatalf("gagal menulis domains.txt: %v", err)
    }

    customHosts := filepath.Join(tmp, "hosts")
    if err := run("sync", domainsFile, customHosts, "", "", "", true); err == nil {
        t.Fatalf("run seharusnya menolak -hosts-file kustom saat proses berelevasi")
    }

    if !isDefaultWindowsHostsPath(vhost.DefaultWindowsHostsPath) {
        t.Fatalf("isDefaultWindowsHostsPath seharusnya menerima DefaultWindowsHostsPath")
    }
    if isDefaultWindowsHostsPath(customHosts) {
        t.Fatalf("isDefaultWindowsHostsPath seharusnya menolak path kustom")
    }
}

func TestRunHardenACLAllowlistValidation(t *testing.T) {
    tmp := t.TempDir()
    badNamedDir := filepath.Join(tmp, "not-runtime")
    if err := os.MkdirAll(badNamedDir, 0o755); err != nil {
        t.Fatalf("MkdirAll badNamedDir: %v", err)
    }

    for _, badRoot := range []string{
        "",
        "   ",
        "runtime",
        `\\127.0.0.1\c$\runtime`,
        `//127.0.0.1/c$/runtime`,
        `C:\`,
        `C:\Windows\runtime`,
        badNamedDir,
        filepath.Join(tmp, "missing", "runtime"),
    } {
        if err := run("harden-acl", "", "", "", "", badRoot, true); err == nil {
            t.Fatalf("run(harden-acl, %q) seharusnya ditolak", badRoot)
        }
    }

    validRuntime := filepath.Join(tmp, "runtime")
    configDir := filepath.Join(validRuntime, "config")
    if err := os.MkdirAll(configDir, 0o755); err != nil {
        t.Fatalf("MkdirAll configDir: %v", err)
    }
    if err := run("harden-acl", "", "", "", "", validRuntime, true); err != nil {
        t.Fatalf("run(harden-acl) pada direktori runtime valid gagal: %v", err)
    }
}
