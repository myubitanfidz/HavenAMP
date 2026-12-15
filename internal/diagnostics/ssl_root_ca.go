package diagnostics

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

// SSLExpiryWarningThreshold warns when a Root CA or leaf certificate expires within 30 days.
const SSLExpiryWarningThreshold = 30 * 24 * time.Hour

// LeafCertSnapshot captures a project's SSL certificate file state for pure evaluation.
type LeafCertSnapshot struct {
	Domain   string
	CertPath string
	CertPEM  []byte
	Missing  bool
	ReadErr  string
}

// SSLSnapshot captures Root CA, leaf certificate, and trust store state without OS side effects.
type SSLSnapshot struct {
	RootCertPath    string
	RootKeyPath     string
	RootCertPEM     []byte
	RootCertMissing bool
	RootKeyMissing  bool
	RootReadErr     string
	TrustedInStore  bool
	StoreReadErr    string
	LeafCerts       []LeafCertSnapshot
}

// CertSHA256Thumbprint returns the lowercase SHA-256 hex digest of a parsed X.509 certificate.
func CertSHA256Thumbprint(cert *x509.Certificate) string {
	if cert == nil || len(cert.Raw) == 0 {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// ParsePEMCertificate decodes the first CERTIFICATE PEM block and parses the X.509 certificate.
func ParsePEMCertificate(raw []byte) (*x509.Certificate, error) {
	rest := raw
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" && len(block.Bytes) > 0 {
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("sertifikat X.509 rusak: %w", err)
			}
			return cert, nil
		}
	}
	return nil, errors.New("blok PEM CERTIFICATE tidak ditemukan atau rusak")
}

// EvaluateSSL evaluates Root CA PEM validity, trust store membership, and optional leaf chains.
func EvaluateSSL(now time.Time, snap SSLSnapshot) CheckItem {
	item := CheckItem{
		ID:            CheckIDSSLRootCA,
		Title:         "SSL & Root CA",
		Details:       []string{},
		RequiresAdmin: true,
	}

	if snap.RootReadErr != "" {
		item.Status = StatusCritical
		item.Summary = "Berkas Root CA tidak dapat dibaca"
		item.Details = append(item.Details, snap.RootReadErr)
		item.CanSelfHeal = true
		item.SuggestedAction = "Buat ulang dan pasang Root CA melalui havenamp-hosts.exe"
		return item
	}

	if snap.RootCertMissing || snap.RootKeyMissing {
		item.Status = StatusCritical
		item.Summary = "Sertifikat atau kunci privat Root CA belum tersedia"
		if snap.RootCertMissing {
			item.Details = append(item.Details, fmt.Sprintf("File Root CA tidak ditemukan: %s", snap.RootCertPath))
		}
		if snap.RootKeyMissing {
			item.Details = append(item.Details, fmt.Sprintf("Kunci privat Root CA tidak ditemukan: %s", snap.RootKeyPath))
		}
		item.CanSelfHeal = true
		item.SuggestedAction = "Cetak dan pasang Root CA ke Windows Root Trust Store"
		return item
	}

	rootCert, err := ParsePEMCertificate(snap.RootCertPEM)
	if err != nil {
		item.Status = StatusCritical
		item.Summary = "Berkas PEM Root CA rusak atau tidak valid"
		item.Details = append(item.Details, err.Error())
		item.CanSelfHeal = true
		item.SuggestedAction = "Regenerasi Root CA dan pasang ulang ke Windows Root Trust Store"
		return item
	}

	if !rootCert.IsCA {
		item.Status = StatusCritical
		item.Summary = "Sertifikat Root CA tidak memiliki flag BasicConstraints IsCA"
		item.Details = append(item.Details, fmt.Sprintf("Subject %q bukan sertifikat CA", rootCert.Subject.CommonName))
		item.CanSelfHeal = true
		item.SuggestedAction = "Regenerasi Root CA dan pasang ulang ke Windows Root Trust Store"
		return item
	}

	thumbprint := CertSHA256Thumbprint(rootCert)
	item.Details = append(item.Details, fmt.Sprintf("SHA-256 Thumbprint: %s", thumbprint))

	hasCritical := false
	hasWarning := false

	if now.After(rootCert.NotAfter) {
		hasCritical = true
		item.Details = append(item.Details, fmt.Sprintf("Root CA kedaluwarsa pada %s", rootCert.NotAfter.UTC().Format("2006-01-02")))
	} else if now.Before(rootCert.NotBefore) {
		hasCritical = true
		item.Details = append(item.Details, fmt.Sprintf("Root CA belum berlaku sebelum %s", rootCert.NotBefore.UTC().Format("2006-01-02")))
	} else {
		remaining := rootCert.NotAfter.Sub(now)
		daysLeft := int(remaining / (24 * time.Hour))
		if remaining <= SSLExpiryWarningThreshold {
			hasWarning = true
			item.Details = append(item.Details, fmt.Sprintf("Root CA akan kedaluwarsa dalam %d hari (%s)", daysLeft, rootCert.NotAfter.UTC().Format("2006-01-02")))
		} else {
			item.Details = append(item.Details, fmt.Sprintf("Root CA berlaku %d hari lagi (hingga %s)", daysLeft, rootCert.NotAfter.UTC().Format("2006-01-02")))
		}
	}

	if snap.StoreReadErr != "" {
		hasCritical = true
		item.Details = append(item.Details, fmt.Sprintf("Gagal memeriksa Windows Root Store: %s", snap.StoreReadErr))
	} else if !snap.TrustedInStore {
		hasCritical = true
		item.Details = append(item.Details, "Root CA belum dipercaya oleh Windows Trusted Root Certification Authorities")
	} else {
		item.Details = append(item.Details, "Root CA terverifikasi di Windows Root Trust Store")
	}

	roots := x509.NewCertPool()
	roots.AddCert(rootCert)
	for _, leafSnap := range snap.LeafCerts {
		if leafSnap.ReadErr != "" {
			hasCritical = true
			item.Details = append(item.Details, fmt.Sprintf("Sertifikat %s gagal dibaca: %s", leafSnap.Domain, leafSnap.ReadErr))
			continue
		}
		if leafSnap.Missing {
			hasCritical = true
			item.Details = append(item.Details, fmt.Sprintf("Sertifikat HTTPS untuk %s belum tersedia", leafSnap.Domain))
			continue
		}
		leafCert, leafErr := ParsePEMCertificate(leafSnap.CertPEM)
		if leafErr != nil {
			hasCritical = true
			item.Details = append(item.Details, fmt.Sprintf("Sertifikat HTTPS %s rusak: %v", leafSnap.Domain, leafErr))
			continue
		}
		if _, verifyErr := leafCert.Verify(x509.VerifyOptions{
			DNSName:     leafSnap.Domain,
			Roots:       roots,
			CurrentTime: now,
			KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); verifyErr != nil {
			hasCritical = true
			item.Details = append(item.Details, fmt.Sprintf("Rantai sertifikat %s tidak valid terhadap Root CA: %v", leafSnap.Domain, verifyErr))
			continue
		}
		if leafCert.NotAfter.Sub(now) <= SSLExpiryWarningThreshold {
			hasWarning = true
			daysLeft := int(leafCert.NotAfter.Sub(now) / (24 * time.Hour))
			item.Details = append(item.Details, fmt.Sprintf("Sertifikat %s akan kedaluwarsa dalam %d hari", leafSnap.Domain, daysLeft))
		}
	}

	switch {
	case hasCritical:
		item.Status = StatusCritical
		item.Summary = "Root CA atau sertifikat SSL bermasalah dan belum dipercaya sistem"
		item.CanSelfHeal = true
		item.SuggestedAction = "Pasang ulang Root CA dan perbarui sertifikat lokal via havenamp-hosts.exe"
	case hasWarning:
		item.Status = StatusWarning
		item.Summary = "Sertifikat SSL mendekati masa kedaluwarsa (<= 30 hari)"
		item.CanSelfHeal = true
		item.SuggestedAction = "Perbarui sertifikat SSL dan pasang ulang Root CA ke Trust Store"
	default:
		item.Status = StatusHealthy
		item.Summary = "Root CA valid, dipercaya Windows Root Store, dan masa berlaku aman"
		item.CanSelfHeal = false
	}

	return item
}
