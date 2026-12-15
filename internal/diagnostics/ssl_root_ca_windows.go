//go:build windows

package diagnostics

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IsThumbprintTrustedInWindowsRootStore checks read-only whether a certificate with the given
// lowercase/uppercase SHA-256 hex thumbprint exists in the Windows ROOT store.
func IsThumbprintTrustedInWindowsRootStore(thumbprintHex string) (bool, error) {
	want := strings.ToLower(strings.TrimSpace(thumbprintHex))
	if want == "" {
		return false, nil
	}

	storeName, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return false, fmt.Errorf("konversi nama store ROOT gagal: %w", err)
	}
	store, err := windows.CertOpenSystemStore(0, storeName)
	if err != nil || store == 0 {
		return false, fmt.Errorf("gagal membuka Windows ROOT store: %w", err)
	}
	defer func() {
		_ = windows.CertCloseStore(store, 0)
	}()

	var prev *windows.CertContext
	for {
		certCtx, enumErr := windows.CertEnumCertificatesInStore(store, prev)
		if enumErr != nil || certCtx == nil {
			return false, nil
		}
		if certCtx.EncodedCert != nil && certCtx.Length > 0 {
			der := unsafe.Slice(certCtx.EncodedCert, int(certCtx.Length))
			sum := sha256.Sum256(der)
			if hex.EncodeToString(sum[:]) == want {
				_ = windows.CertFreeCertificateContext(certCtx)
				return true, nil
			}
		}
		prev = certCtx
	}
}

// ProbeSSLWindows collects the Root CA PEM, trust store membership, and enabled project leaf certificates read-only.
func ProbeSSLWindows(
	rootCertPath string,
	rootKeyPath string,
	sslDomains []string,
	domainCertPathFn func(domain string) string,
) SSLSnapshot {
	snap := SSLSnapshot{
		RootCertPath: rootCertPath,
		RootKeyPath:  rootKeyPath,
	}

	if _, err := os.Stat(rootKeyPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			snap.RootKeyMissing = true
		} else {
			snap.RootReadErr = fmt.Sprintf("gagal memeriksa kunci Root CA %s: %v", rootKeyPath, err)
			return snap
		}
	}

	certPEM, err := os.ReadFile(rootCertPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			snap.RootCertMissing = true
		} else {
			snap.RootReadErr = fmt.Sprintf("gagal membaca Root CA %s: %v", rootCertPath, err)
		}
		return snap
	}
	snap.RootCertPEM = certPEM

	if rootCert, parseErr := ParsePEMCertificate(certPEM); parseErr == nil {
		thumbprint := CertSHA256Thumbprint(rootCert)
		trusted, storeErr := IsThumbprintTrustedInWindowsRootStore(thumbprint)
		snap.TrustedInStore = trusted
		if storeErr != nil {
			snap.StoreReadErr = storeErr.Error()
		}
	}

	if domainCertPathFn != nil && len(sslDomains) > 0 {
		snap.LeafCerts = make([]LeafCertSnapshot, 0, len(sslDomains))
		for _, domain := range sslDomains {
			certPath := domainCertPathFn(domain)
			leaf := LeafCertSnapshot{
				Domain:   domain,
				CertPath: certPath,
			}
			raw, readErr := os.ReadFile(certPath)
			if readErr != nil {
				if errors.Is(readErr, os.ErrNotExist) {
					leaf.Missing = true
				} else {
					leaf.ReadErr = readErr.Error()
				}
			} else {
				leaf.CertPEM = raw
			}
			snap.LeafCerts = append(snap.LeafCerts, leaf)
		}
	}

	return snap
}
