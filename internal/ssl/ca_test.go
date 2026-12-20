package ssl

import (
    "encoding/pem"
    "os"
    "path/filepath"
    "slices"
    "testing"
    "unsafe"

    "golang.org/x/sys/windows"
)

func TestManagerIsRootCATrusted(t *testing.T) {
    mgr, err := NewManager(t.TempDir())
    if err != nil {
        t.Fatalf("NewManager gagal: %v", err)
    }

    calls := 0
    trusted := true
    mgr.checkTrust = func(certPath string) bool {
        calls++
        if certPath != mgr.RootCertPath() {
            t.Fatalf("certPath salah: dapat %q, ingin %q", certPath, mgr.RootCertPath())
        }
        return trusted
    }

    if mgr.IsRootCATrusted() {
        t.Fatalf("IsRootCATrusted seharusnya false saat file Root CA belum ada")
    }
    if calls != 0 {
        t.Fatalf("checkTrust seharusnya tidak dipanggil bila Root CA belum ada, calls=%d", calls)
    }

    if _, err := mgr.EnsureRootCA(); err != nil {
        t.Fatalf("EnsureRootCA gagal: %v", err)
    }

    if !mgr.IsRootCATrusted() {
        t.Fatalf("IsRootCATrusted seharusnya true saat Root CA ada dan dipercaya")
    }
    if calls != 1 {
        t.Fatalf("checkTrust seharusnya dipanggil 1 kali, calls=%d", calls)
    }

    trusted = false
    mgr.InvalidateTrustCache()
    if mgr.IsRootCATrusted() {
        t.Fatalf("IsRootCATrusted seharusnya false setelah cache diinvalidasi dan store tidak mempercayai CA")
    }
    if calls != 2 {
        t.Fatalf("checkTrust seharusnya dipanggil ulang setelah invalidasi cache, calls=%d", calls)
    }
}

func TestWin32CertOpenSystemStoreDERMatching(t *testing.T) {
    tmpDir := t.TempDir()
    mgr, err := NewManager(tmpDir)
    if err != nil {
        t.Fatalf("NewManager gagal: %v", err)
    }
    pair, err := mgr.EnsureRootCA()
    if err != nil {
        t.Fatalf("EnsureRootCA gagal: %v", err)
    }

    // Sertifikat lokal baru yang belum dipasang ke store ROOT harus false (tanpa false-positive CN).
    if IsRootCATrusted(pair.CertPath) {
        t.Fatalf("IsRootCATrusted seharusnya false untuk CA lokal baru yang belum ada di Windows ROOT store")
    }
    if IsRootCATrusted(filepath.Join(tmpDir, "missing.crt")) {
        t.Fatalf("IsRootCATrusted seharusnya false untuk file yang tidak ada")
    }

    // Ambil satu sertifikat asli dari Windows ROOT store, simpan sebagai PEM sementara, dan pastikan cocok exact DER.
    storeName, err := windows.UTF16PtrFromString("ROOT")
    if err != nil {
        t.Fatalf("UTF16PtrFromString: %v", err)
    }
    store, err := windows.CertOpenSystemStore(0, storeName)
    if err != nil || store == 0 {
        t.Fatalf("CertOpenSystemStore(ROOT) gagal: %v", err)
    }
    defer func() {
        _ = windows.CertCloseStore(store, 0)
    }()

    certCtx, err := windows.CertEnumCertificatesInStore(store, nil)
    if err != nil || certCtx == nil || certCtx.EncodedCert == nil || certCtx.Length == 0 {
        t.Skip("Windows ROOT store kosong pada lingkungan uji ini")
    }
    rawDER := append([]byte(nil), unsafe.Slice(certCtx.EncodedCert, int(certCtx.Length))...)
    _ = windows.CertFreeCertificateContext(certCtx)

    pemBytes := pem.EncodeToMemory(&pem.Block{
        Type:  "CERTIFICATE",
        Bytes: rawDER,
    })
    trustedCertPath := filepath.Join(tmpDir, "system-root.crt")
    if err := os.WriteFile(trustedCertPath, pemBytes, 0o644); err != nil {
        t.Fatalf("WriteFile system-root.crt: %v", err)
    }

    if !IsRootCATrusted(trustedCertPath) {
        t.Fatalf("IsRootCATrusted seharusnya true untuk sertifikat DER yang berasal dari Windows ROOT store")
    }
}

func TestEnsureRootCAHardensPrivateKeyACL(t *testing.T) {
    mgr, err := NewManager(filepath.Join(t.TempDir(), "ssl"))
    if err != nil {
        t.Fatalf("NewManager gagal: %v", err)
    }
    pair, err := mgr.EnsureRootCA()
    if err != nil {
        t.Fatalf("EnsureRootCA gagal: %v", err)
    }

    sd, err := windows.GetNamedSecurityInfo(pair.KeyPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
    if err != nil {
        t.Fatalf("GetNamedSecurityInfo(%s) gagal: %v", pair.KeyPath, err)
    }
    ctrl, _, err := sd.Control()
    if err != nil {
        t.Fatalf("sd.Control gagal: %v", err)
    }
    if ctrl&windows.SE_DACL_PROTECTED == 0 {
        t.Fatalf("kunci privat Root CA %s wajib memiliki SE_DACL_PROTECTED", pair.KeyPath)
    }
    dacl, _, err := sd.DACL()
    if err != nil || dacl == nil {
        t.Fatalf("sd.DACL gagal: dacl=%v err=%v", dacl, err)
    }

    usersSID, _ := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
    worldSID, _ := windows.CreateWellKnownSid(windows.WinWorldSid)
    for i := uint32(0); i < uint32(dacl.AceCount); i++ {
        var ace *windows.ACCESS_ALLOWED_ACE
        if err := windows.GetAce(dacl, i, &ace); err != nil {
            t.Fatalf("GetAce(%d) gagal: %v", i, err)
        }
        sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
        if sid.Equals(usersSID) || sid.Equals(worldSID) {
            t.Fatalf("kunci privat Root CA tidak boleh mengizinkan %s", sid.String())
        }
    }
}

func TestEnsureDomainCertWithSANsCachesAndRegenerates(t *testing.T) {
    mgr, err := NewManager(filepath.Join(t.TempDir(), "ssl"))
    if err != nil {
        t.Fatalf("NewManager gagal: %v", err)
    }

    lanSAN1 := "toko.192.168.1.10.sslip.io"
    pair1, err := mgr.EnsureDomainCertWithSANs("toko.test", []string{lanSAN1, "  ", "TOKO.192.168.1.10.sslip.io"})
    if err != nil {
        t.Fatalf("EnsureDomainCertWithSANs pertama gagal: %v", err)
    }
    cert1, _, err := loadCertAndKey(pair1.CertPath, pair1.KeyPath)
    if err != nil {
        t.Fatalf("loadCertAndKey cert1 gagal: %v", err)
    }
    want1 := []string{"toko.test", "*.toko.test", lanSAN1}
    if !slices.Equal(cert1.DNSNames, want1) {
        t.Fatalf("DNSNames cert1 = %v, ingin %v", cert1.DNSNames, want1)
    }

    // Pemanggilan ulang dengan SAN identik wajib memakai ulang sertifikat cache (serial sama).
    pairReused, err := mgr.EnsureDomainCertWithSANs("toko.test", []string{lanSAN1})
    if err != nil {
        t.Fatalf("EnsureDomainCertWithSANs reuse gagal: %v", err)
    }
    certReused, _, err := loadCertAndKey(pairReused.CertPath, pairReused.KeyPath)
    if err != nil {
        t.Fatalf("loadCertAndKey certReused gagal: %v", err)
    }
    if cert1.SerialNumber.Cmp(certReused.SerialNumber) != 0 {
        t.Fatalf("sertifikat seharusnya di-reuse saat SAN sama")
    }

    // Perubahan IP sslip.io wajib mencetak ulang sertifikat baru.
    lanSAN2 := "toko.192.168.1.99.sslip.io"
    pair2, err := mgr.EnsureDomainCertWithSANs("toko.test", []string{lanSAN2})
    if err != nil {
        t.Fatalf("EnsureDomainCertWithSANs update gagal: %v", err)
    }
    cert2, _, err := loadCertAndKey(pair2.CertPath, pair2.KeyPath)
    if err != nil {
        t.Fatalf("loadCertAndKey cert2 gagal: %v", err)
    }
    want2 := []string{"toko.test", "*.toko.test", lanSAN2}
    if !slices.Equal(cert2.DNSNames, want2) {
        t.Fatalf("DNSNames cert2 = %v, ingin %v", cert2.DNSNames, want2)
    }
    if cert1.SerialNumber.Cmp(cert2.SerialNumber) == 0 {
        t.Fatalf("sertifikat seharusnya dicetak ulang saat SAN sslip.io berubah")
    }

    // Menghapus SAN via EnsureDomainCert wajib mencetak ulang menjadi domain + wildcard saja.
    pairBase, err := mgr.EnsureDomainCert("toko.test")
    if err != nil {
        t.Fatalf("EnsureDomainCert base gagal: %v", err)
    }
    certBase, _, err := loadCertAndKey(pairBase.CertPath, pairBase.KeyPath)
    if err != nil {
        t.Fatalf("loadCertAndKey certBase gagal: %v", err)
    }
    wantBase := []string{"toko.test", "*.toko.test"}
    if !slices.Equal(certBase.DNSNames, wantBase) {
        t.Fatalf("DNSNames certBase = %v, ingin %v", certBase.DNSNames, wantBase)
    }

    if _, err := mgr.EnsureDomainCertWithSANs("toko.test", []string{"bad;san.sslip.io"}); err == nil {
        t.Fatalf("SAN dengan karakter tidak aman seharusnya ditolak")
    }
}
