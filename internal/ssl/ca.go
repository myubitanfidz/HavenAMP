package ssl

import (
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rand"
    "crypto/x509"
    "crypto/x509/pkix"
    "encoding/pem"
    "errors"
    "fmt"
    "math/big"
    "os"
    "path/filepath"
    "sort"
    "strings"
    "sync"
    "time"
    "unicode"

    "havenamp/internal/sys"
)

const (
    // RootCACommonName adalah identitas unik sertifikat Root CA lokal milik HavenAMP.
    RootCACommonName = "HavenAMP Local Root CA"
    // DefaultRootCACommonName adalah alias kanonik untuk RootCACommonName.
    DefaultRootCACommonName = RootCACommonName

    rootCertFilename = "havenamp-root-ca.crt"
    rootKeyFilename  = "havenamp-root-ca.key"

    rootCAValidity    = 10 * 365 * 24 * time.Hour
    leafCertValidity  = 395 * 24 * time.Hour // Di bawah batas 398 hari browser modern (Chrome/Edge)
    renewBeforeExpiry = 30 * 24 * time.Hour
    clockSkewBuffer   = 10 * time.Minute
    trustCacheTTL     = 30 * time.Second
)

// CertPair menyimpan path file sertifikat publik (.crt) dan kunci privat (.key).
type CertPair struct {
    CertPath string `json:"certPath"`
    KeyPath  string `json:"keyPath"`
}

// Status merangkum status Root CA lokal untuk ditampilkan pada antarmuka Wails.
type Status struct {
    RootExists   bool   `json:"rootExists"`
    RootTrusted  bool   `json:"rootTrusted"`
    RootCertPath string `json:"rootCertPath"`
    CommonName   string `json:"commonName"`
}

// Manager menangani pembuatan dan pembaruan Root CA serta sertifikat domain
// secara native menggunakan crypto/x509 tanpa dependensi OpenSSL atau mkcert.
type Manager struct {
    sslDir         string
    certMu         sync.Mutex
    trustMu        sync.Mutex
    trustCached    bool
    trustValue     bool
    trustExpiresAt time.Time
    checkTrust     func(certPath string) bool
}

// NewManager membuat pengelola sertifikat SSL yang menyimpan file di sslDir.
func NewManager(sslDir string) (*Manager, error) {
    if strings.TrimSpace(sslDir) == "" {
        return nil, errors.New("direktori SSL tidak boleh kosong")
    }
    absDir, err := filepath.Abs(sslDir)
    if err != nil {
        return nil, fmt.Errorf("gagal menyelesaikan path absolut SSL %s: %w", sslDir, err)
    }
    return &Manager{
        sslDir:     absDir,
        checkTrust: IsRootCATrusted,
    }, nil
}

// InvalidateTrustCache menghapus cache status kepercayaan Root CA agar pengecekan berikutnya memeriksa ulang Windows Store.
func (m *Manager) InvalidateTrustCache() {
    m.trustMu.Lock()
    m.trustCached = false
    m.trustExpiresAt = time.Time{}
    m.trustMu.Unlock()
}

func (m *Manager) Dir() string          { return m.sslDir }
func (m *Manager) RootCertPath() string { return filepath.Join(m.sslDir, rootCertFilename) }
func (m *Manager) RootKeyPath() string  { return filepath.Join(m.sslDir, rootKeyFilename) }

// DomainCertPaths mengembalikan lokasi pasangan file .crt dan .key untuk sebuah domain.
func (m *Manager) DomainCertPaths(domain string) CertPair {
    cleaned := strings.ToLower(strings.TrimSpace(domain))
    return CertPair{
        CertPath: filepath.Join(m.sslDir, cleaned+".crt"),
        KeyPath:  filepath.Join(m.sslDir, cleaned+".key"),
    }
}

// Status memeriksa keberadaan file Root CA lokal dan status kepercayaannya di Windows.
func (m *Manager) Status() Status {
    certPath := m.RootCertPath()
    exists := fileExists(certPath) && fileExists(m.RootKeyPath())
    trusted := false
    if !exists {
        m.InvalidateTrustCache()
    } else {
        m.trustMu.Lock()
        if m.trustCached && time.Now().Before(m.trustExpiresAt) {
            trusted = m.trustValue
            m.trustMu.Unlock()
        } else {
            checkFn := m.checkTrust
            m.trustMu.Unlock()
            if checkFn == nil {
                checkFn = IsRootCATrusted
            }
            trusted = checkFn(certPath)
            m.trustMu.Lock()
            m.trustCached = true
            m.trustValue = trusted
            m.trustExpiresAt = time.Now().Add(trustCacheTTL)
            m.trustMu.Unlock()
        }
    }

    return Status{
        RootExists:   exists,
        RootTrusted:  trusted,
        RootCertPath: certPath,
        CommonName:   RootCACommonName,
    }
}

// IsRootCATrusted mengembalikan true bila sertifikat Root CA lokal ada dan dipercaya oleh Windows Root Store.
func (m *Manager) IsRootCATrusted() bool {
    return m.Status().RootTrusted
}

// EnsureRootCA memuat Root CA yang sudah ada atau mencetak pasangan Root CA baru
// bila belum tersedia atau mendekati masa kedaluwarsa.
func (m *Manager) EnsureRootCA() (CertPair, error) {
    m.certMu.Lock()
    defer m.certMu.Unlock()
    return m.ensureRootCALocked()
}

func (m *Manager) ensureRootCALocked() (CertPair, error) {
    pair := CertPair{
        CertPath: m.RootCertPath(),
        KeyPath:  m.RootKeyPath(),
    }

    if cert, _, err := loadCertAndKey(pair.CertPath, pair.KeyPath); err == nil {
        if time.Now().Add(renewBeforeExpiry).Before(cert.NotAfter) {
            return pair, nil
        }
    }

    if err := os.MkdirAll(m.sslDir, 0o755); err != nil {
        return CertPair{}, fmt.Errorf("gagal membuat direktori SSL %s: %w", m.sslDir, err)
    }
    if err := sys.RestrictPathACL(m.sslDir); err != nil {
        return CertPair{}, fmt.Errorf("gagal mengunci ACL direktori SSL %s: %w", m.sslDir, err)
    }

    privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
    if err != nil {
        return CertPair{}, fmt.Errorf("gagal membuat kunci ECDSA Root CA: %w", err)
    }

    serial, err := randomSerialNumber()
    if err != nil {
        return CertPair{}, err
    }

    now := time.Now()
    template := &x509.Certificate{
        SerialNumber: serial,
        Subject: pkix.Name{
            CommonName:   RootCACommonName,
            Organization: []string{"HavenAMP Local Dev"},
        },
        NotBefore:             now.Add(-clockSkewBuffer),
        NotAfter:              now.Add(rootCAValidity),
        KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
        BasicConstraintsValid: true,
        IsCA:                  true,
        MaxPathLen:            1,
    }

    derBytes, err := x509.CreateCertificate(rand.Reader, template, template, &privKey.PublicKey, privKey)
    if err != nil {
        return CertPair{}, fmt.Errorf("gagal mencetak sertifikat Root CA: %w", err)
    }

    if err := writeCertAndKeyPEM(pair, derBytes, privKey); err != nil {
        return CertPair{}, err
    }
    m.InvalidateTrustCache()

    return pair, nil
}

// EnsureDomainCert mencetak atau memakai ulang sertifikat leaf untuk domain dan wildcard-nya
// yang ditandatangani langsung oleh Root CA lokal HavenAMP.
func (m *Manager) EnsureDomainCert(domain string) (CertPair, error) {
    return m.EnsureDomainCertWithSANs(domain, nil)
}

// EnsureDomainCertWithSANs mencetak atau memakai ulang sertifikat leaf untuk domain, wildcard-nya,
// dan daftar DNS SAN tambahan (misalnya domain sslip.io untuk akses LAN).
func (m *Manager) EnsureDomainCertWithSANs(domain string, extraDNSNames []string) (CertPair, error) {
    cleaned, err := validateCertDNSName(domain)
    if err != nil {
        return CertPair{}, fmt.Errorf("domain %q tidak valid untuk pembuatan sertifikat SSL: %w", domain, err)
    }

    dnsNames, err := buildLeafDNSNames(cleaned, extraDNSNames)
    if err != nil {
        return CertPair{}, err
    }

    m.certMu.Lock()
    defer m.certMu.Unlock()

    rootPair, err := m.ensureRootCALocked()
    if err != nil {
        return CertPair{}, err
    }
    caCert, caKey, err := loadCertAndKey(rootPair.CertPath, rootPair.KeyPath)
    if err != nil {
        return CertPair{}, fmt.Errorf("gagal memuat Root CA untuk penandatanganan: %w", err)
    }

    pair := m.DomainCertPaths(cleaned)
    if existingCert, _, err := loadCertAndKey(pair.CertPath, pair.KeyPath); err == nil {
        if isLeafValidForCA(existingCert, caCert, cleaned) && hasExactDNSSANs(existingCert, dnsNames) {
            return pair, nil
        }
    }

    leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
    if err != nil {
        return CertPair{}, fmt.Errorf("gagal membuat kunci ECDSA untuk %s: %w", cleaned, err)
    }

    serial, err := randomSerialNumber()
    if err != nil {
        return CertPair{}, err
    }

    now := time.Now()
    template := &x509.Certificate{
        SerialNumber: serial,
        Subject: pkix.Name{
            CommonName:   cleaned,
            Organization: []string{"HavenAMP Local Dev"},
        },
        DNSNames:              dnsNames,
        NotBefore:             now.Add(-clockSkewBuffer),
        NotAfter:              now.Add(leafCertValidity),
        KeyUsage:              x509.KeyUsageDigitalSignature,
        ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
        BasicConstraintsValid: true,
        IsCA:                  false,
    }

    derBytes, err := x509.CreateCertificate(rand.Reader, template, caCert, &leafKey.PublicKey, caKey)
    if err != nil {
        return CertPair{}, fmt.Errorf("gagal mencetak sertifikat domain %s: %w", cleaned, err)
    }

    if err := writeCertAndKeyPEM(pair, derBytes, leafKey); err != nil {
        return CertPair{}, err
    }

    return pair, nil
}

func validateCertDNSName(raw string) (string, error) {
    cleaned := strings.ToLower(strings.TrimSpace(raw))
    if cleaned == "" {
        return "", errors.New("nama DNS kosong")
    }
    if len(cleaned) > 253 {
        return "", errors.New("nama DNS melebihi 253 karakter")
    }
    for _, r := range cleaned {
        if unicode.IsControl(r) || unicode.IsSpace(r) {
            return "", errors.New("mengandung whitespace atau karakter kontrol")
        }
    }
    if strings.ContainsAny(cleaned, "/\\:;\"'{}$#,") {
        return "", errors.New("mengandung karakter tidak valid")
    }
    return cleaned, nil
}

func buildLeafDNSNames(primary string, extraDNSNames []string) ([]string, error) {
    wildcard := "*." + primary
    seen := map[string]struct{}{
        primary:  {},
        wildcard: {},
    }
    extras := make([]string, 0, len(extraDNSNames))
    for _, raw := range extraDNSNames {
        if strings.TrimSpace(raw) == "" {
            continue
        }
        cleaned, err := validateCertDNSName(raw)
        if err != nil {
            return nil, fmt.Errorf("SAN tambahan %q tidak valid untuk sertifikat SSL: %w", raw, err)
        }
        if _, dup := seen[cleaned]; dup {
            continue
        }
        seen[cleaned] = struct{}{}
        extras = append(extras, cleaned)
    }
    sort.Strings(extras)

    result := make([]string, 0, 2+len(extras))
    result = append(result, primary, wildcard)
    result = append(result, extras...)
    return result, nil
}

func hasExactDNSSANs(cert *x509.Certificate, want []string) bool {
    gotSet := normalizeUniqueSortedDNS(cert.DNSNames)
    wantSet := normalizeUniqueSortedDNS(want)
    if len(gotSet) != len(wantSet) {
        return false
    }
    for i := range wantSet {
        if gotSet[i] != wantSet[i] {
            return false
        }
    }
    return true
}

func normalizeUniqueSortedDNS(names []string) []string {
    seen := make(map[string]struct{}, len(names))
    out := make([]string, 0, len(names))
    for _, name := range names {
        norm := strings.ToLower(strings.TrimSpace(name))
        if norm == "" {
            continue
        }
        if _, dup := seen[norm]; dup {
            continue
        }
        seen[norm] = struct{}{}
        out = append(out, norm)
    }
    sort.Strings(out)
    return out
}

func isLeafValidForCA(leaf *x509.Certificate, ca *x509.Certificate, domain string) bool {
    if time.Now().Add(renewBeforeExpiry).After(leaf.NotAfter) {
        return false
    }

    roots := x509.NewCertPool()
    roots.AddCert(ca)
    _, err := leaf.Verify(x509.VerifyOptions{
        DNSName: domain,
        Roots:   roots,
        KeyUsages: []x509.ExtKeyUsage{
            x509.ExtKeyUsageServerAuth,
        },
    })
    return err == nil
}

func loadCertAndKey(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
    certRaw, err := os.ReadFile(certPath)
    if err != nil {
        return nil, nil, err
    }
    keyRaw, err := os.ReadFile(keyPath)
    if err != nil {
        return nil, nil, err
    }

    certBlock, _ := pem.Decode(certRaw)
    if certBlock == nil {
        return nil, nil, errors.New("blok PEM sertifikat tidak valid")
    }
    cert, err := x509.ParseCertificate(certBlock.Bytes)
    if err != nil {
        return nil, nil, err
    }

    keyBlock, _ := pem.Decode(keyRaw)
    if keyBlock == nil {
        return nil, nil, errors.New("blok PEM kunci privat tidak valid")
    }
    privKey, err := x509.ParseECPrivateKey(keyBlock.Bytes)
    if err != nil {
        return nil, nil, err
    }

    return cert, privKey, nil
}

func writeCertAndKeyPEM(pair CertPair, certDER []byte, privKey *ecdsa.PrivateKey) error {
    keyDER, err := x509.MarshalECPrivateKey(privKey)
    if err != nil {
        return fmt.Errorf("gagal mengemas kunci privat ECDSA: %w", err)
    }

    certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
    keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

    if err := writeFileAtomic(pair.CertPath, certPEM, 0o644); err != nil {
        return fmt.Errorf("gagal menulis sertifikat %s: %w", pair.CertPath, err)
    }
    if err := writeFileAtomic(pair.KeyPath, keyPEM, 0o600); err != nil {
        return fmt.Errorf("gagal menulis kunci privat %s: %w", pair.KeyPath, err)
    }
    return nil
}

func randomSerialNumber() (*big.Int, error) {
    limit := new(big.Int).Lsh(big.NewInt(1), 128)
    serial, err := rand.Int(rand.Reader, limit)
    if err != nil {
        return nil, fmt.Errorf("gagal membuat nomor seri acak sertifikat: %w", err)
    }
    if serial.Sign() <= 0 {
        return big.NewInt(1), nil
    }
    return serial, nil
}

func writeFileAtomic(targetPath string, content []byte, perm os.FileMode) error {
    tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".ssl-*.tmp")
    if err != nil {
        return err
    }
    tmpPath := tmpFile.Name()
    if _, err := tmpFile.Write(content); err != nil {
        _ = tmpFile.Close()
        _ = os.Remove(tmpPath)
        return err
    }
    if err := tmpFile.Close(); err != nil {
        _ = os.Remove(tmpPath)
        return err
    }
    _ = os.Chmod(tmpPath, perm)
    if perm&0o077 == 0 {
        if err := sys.RestrictPathACL(tmpPath); err != nil {
            _ = os.Remove(tmpPath)
            return fmt.Errorf("gagal mengunci ACL file sensitif %s: %w", targetPath, err)
        }
    }
    if err := os.Rename(tmpPath, targetPath); err != nil {
        _ = os.Remove(tmpPath)
        return err
    }
    return nil
}

func fileExists(path string) bool {
    info, err := os.Stat(path)
    return err == nil && !info.IsDir()
}