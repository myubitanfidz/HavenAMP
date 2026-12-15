package diagnostics

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

func buildTestCACert(t *testing.T, notBefore, notAfter time.Time, isCA bool) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1001),
		Subject: pkix.Name{
			CommonName: "HavenAMP Test Root CA",
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate CA: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate CA: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, key, pemBytes
}

func buildTestLeafCert(t *testing.T, domain string, ca *x509.Certificate, caKey *ecdsa.PrivateKey, notBefore, notAfter time.Time) []byte {
	t.Helper()

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey leaf: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2002),
		Subject: pkix.Name{
			CommonName: domain,
		},
		DNSNames:              []string{domain, "*." + domain},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate leaf: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestEvaluateSSL(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	caValid, caKeyValid, caValidPEM := buildTestCACert(t, now.Add(-24*time.Hour), now.Add(365*24*time.Hour), true)
	_, _, caSoonPEM := buildTestCACert(t, now.Add(-350*24*time.Hour), now.Add(15*24*time.Hour), true)
	_, _, caExpiredPEM := buildTestCACert(t, now.Add(-400*24*time.Hour), now.Add(-5*24*time.Hour), true)
	leafValidPEM := buildTestLeafCert(t, "portal.test", caValid, caKeyValid, now.Add(-1*time.Hour), now.Add(90*24*time.Hour))
	leafSoonPEM := buildTestLeafCert(t, "soon.test", caValid, caKeyValid, now.Add(-1*time.Hour), now.Add(10*24*time.Hour))
	otherCA, otherKey, _ := buildTestCACert(t, now.Add(-24*time.Hour), now.Add(365*24*time.Hour), true)
	leafWrongCAPEM := buildTestLeafCert(t, "wrong.test", otherCA, otherKey, now.Add(-1*time.Hour), now.Add(90*24*time.Hour))

	tests := []struct {
		name            string
		snap            SSLSnapshot
		wantStatus      Status
		wantCanSelfHeal bool
	}{
		{
			name: "sisa lebih dari 30 hari dan dipercaya Trust Store",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    caValidPEM,
				TrustedInStore: true,
				LeafCerts: []LeafCertSnapshot{
					{Domain: "portal.test", CertPEM: leafValidPEM},
				},
			},
			wantStatus:      StatusHealthy,
			wantCanSelfHeal: false,
		},
		{
			name: "Root CA sisa 15 hari",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    caSoonPEM,
				TrustedInStore: true,
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: true,
		},
		{
			name: "leaf cert sisa 10 hari",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    caValidPEM,
				TrustedInStore: true,
				LeafCerts: []LeafCertSnapshot{
					{Domain: "soon.test", CertPEM: leafSoonPEM},
				},
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: true,
		},
		{
			name: "Root CA kedaluwarsa",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    caExpiredPEM,
				TrustedInStore: true,
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
		},
		{
			name: "Root CA valid tapi belum di Trust Store",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    caValidPEM,
				TrustedInStore: false,
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
		},
		{
			name: "PEM korup",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    []byte("-----BEGIN CERTIFICATE-----\nnot-valid-base64\n-----END CERTIFICATE-----"),
				TrustedInStore: true,
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
		},
		{
			name: "rantai leaf tidak cocok dengan Root CA",
			snap: SSLSnapshot{
				RootCertPath:   "ca.crt",
				RootKeyPath:    "ca.key",
				RootCertPEM:    caValidPEM,
				TrustedInStore: true,
				LeafCerts: []LeafCertSnapshot{
					{Domain: "wrong.test", CertPEM: leafWrongCAPEM},
				},
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := EvaluateSSL(now, tc.snap)
			if got.ID != CheckIDSSLRootCA {
				t.Errorf("ID = %q, want %q", got.ID, CheckIDSSLRootCA)
			}
			if !got.RequiresAdmin {
				t.Errorf("RequiresAdmin = false, want true")
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q (summary=%q details=%v)", got.Status, tc.wantStatus, got.Summary, got.Details)
			}
			if got.CanSelfHeal != tc.wantCanSelfHeal {
				t.Errorf("CanSelfHeal = %v, want %v", got.CanSelfHeal, tc.wantCanSelfHeal)
			}
			if got.Details == nil {
				t.Errorf("Details must never be nil")
			}
		})
	}
}
