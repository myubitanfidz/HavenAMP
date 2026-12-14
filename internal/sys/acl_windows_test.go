//go:build windows

package sys

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

type inspectedACL struct {
	protected bool
	sids      []*windows.SID
	aces      []*windows.ACCESS_ALLOWED_ACE
}

func inspectPathDACL(t *testing.T, path string) inspectedACL {
	t.Helper()

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s) gagal: %v", path, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(%s) gagal: %v", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("sd.DACL(%s) gagal atau kosong: dacl=%v err=%v", path, dacl, err)
	}

	out := inspectedACL{
		protected: ctrl&windows.SE_DACL_PROTECTED != 0,
		sids:      make([]*windows.SID, 0, dacl.AceCount),
		aces:      make([]*windows.ACCESS_ALLOWED_ACE, 0, dacl.AceCount),
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatalf("GetAce(%s, %d) gagal: %v", path, i, err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		sidCopy, err := sid.Copy()
		if err != nil {
			t.Fatalf("sid.Copy() gagal: %v", err)
		}
		out.sids = append(out.sids, sidCopy)
		out.aces = append(out.aces, ace)
	}
	return out
}

func assertHardenedDACL(t *testing.T, path string, expectDirInherit bool) inspectedACL {
	t.Helper()

	got := inspectPathDACL(t, path)
	if !got.protected {
		t.Fatalf("path %s seharusnya memiliki SE_DACL_PROTECTED (non-inherited)", path)
	}

	expectedSIDs, err := resolveRestrictedSIDs()
	if err != nil {
		t.Fatalf("resolveRestrictedSIDs gagal: %v", err)
	}
	if len(got.sids) != len(expectedSIDs) {
		t.Fatalf("jumlah ACE pada %s = %d, ingin %d", path, len(got.sids), len(expectedSIDs))
	}

	forbiddenTypes := []windows.WELL_KNOWN_SID_TYPE{
		windows.WinBuiltinUsersSid,
		windows.WinWorldSid,
		windows.WinAuthenticatedUserSid,
	}
	for _, ft := range forbiddenTypes {
		forbidSID, err := windows.CreateWellKnownSid(ft)
		if err != nil {
			t.Fatalf("CreateWellKnownSid(%v): %v", ft, err)
		}
		for _, actual := range got.sids {
			if actual.Equals(forbidSID) {
				t.Fatalf("path %s masih mengizinkan principal terlarang %s", path, forbidSID.String())
			}
		}
	}

	for _, exp := range expectedSIDs {
		found := false
		for idx, actual := range got.sids {
			if actual.Equals(exp.sid) {
				found = true
				if expectDirInherit {
					wantFlags := uint8(windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE)
					if got.aces[idx].Header.AceFlags&wantFlags != wantFlags {
						t.Fatalf("ACE direktori %s untuk %s belum memasang OI|CI flags (got=0x%x)", path, exp.sid.String(), got.aces[idx].Header.AceFlags)
					}
				}
				break
			}
		}
		if !found {
			t.Fatalf("SID wajib %s tidak ditemukan pada DACL %s", exp.sid.String(), path)
		}
	}
	return got
}

func grantEveryoneReadForTest(t *testing.T, path string) {
	t.Helper()

	worldSID, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatalf("CreateWellKnownSid(WinWorldSid): %v", err)
	}
	usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatalf("CreateWellKnownSid(WinBuiltinUsersSid): %v", err)
	}
	allowed, err := resolveRestrictedSIDs()
	if err != nil {
		t.Fatalf("resolveRestrictedSIDs: %v", err)
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()

	entries := make([]windows.EXPLICIT_ACCESS, 0, len(allowed)+2)
	for _, item := range allowed {
		pinner.Pin(item.sid)
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  item.trusteeType,
				TrusteeValue: windows.TrusteeValueFromSID(item.sid),
			},
		})
	}
	for _, extra := range []*windows.SID{worldSID, usersSID} {
		pinner.Pin(extra)
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_READ,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
				TrusteeValue: windows.TrusteeValueFromSID(extra),
			},
		})
	}

	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		t.Fatalf("ACLFromEntries permissive: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatalf("SetNamedSecurityInfo permissive(%s): %v", path, err)
	}
}

func TestRestrictPathACLFileAndDirectory(t *testing.T) {
	baseDir := t.TempDir()
	sslDir := filepath.Join(baseDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o755); err != nil {
		t.Fatalf("MkdirAll ssl: %v", err)
	}
	if err := RestrictPathACL(sslDir); err != nil {
		t.Fatalf("RestrictPathACL(dir) gagal: %v", err)
	}
	assertHardenedDACL(t, sslDir, true)

	keyFile := filepath.Join(sslDir, "havenamp-root-ca.key")
	if err := os.WriteFile(keyFile, []byte("secret-key-material"), 0o600); err != nil {
		t.Fatalf("WriteFile keyFile: %v", err)
	}
	if err := RestrictPathACL(keyFile); err != nil {
		t.Fatalf("RestrictPathACL(file) gagal: %v", err)
	}
	assertHardenedDACL(t, keyFile, false)

	// Pastikan proses user aktif tetap dapat membaca dan menulis ulang tanpa Access Denied.
	raw, err := os.ReadFile(keyFile)
	if err != nil || string(raw) != "secret-key-material" {
		t.Fatalf("ReadFile setelah RestrictPathACL gagal: err=%v raw=%q", err, string(raw))
	}
	if err := os.WriteFile(keyFile, []byte("rotated-key"), 0o600); err != nil {
		t.Fatalf("WriteFile ulang setelah RestrictPathACL gagal: %v", err)
	}
}

func TestHardenSensitiveRuntimePathsUpgradeAndIdempotency(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	configDir := filepath.Join(runtimeRoot, "config")
	sslDir := filepath.Join(runtimeRoot, "etc", "ssl")
	ngrokDir := filepath.Join(runtimeRoot, "etc", "ngrok")
	for _, dir := range []string{configDir, sslDir, ngrokDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", dir, err)
		}
	}

	appJSON := filepath.Join(configDir, "app.json")
	rootKey := filepath.Join(sslDir, "havenamp-root-ca.key")
	ngrokYML := filepath.Join(ngrokDir, "ngrok.yml")
	for _, f := range []string{appJSON, rootKey, ngrokYML} {
		if err := os.WriteFile(f, []byte("sensitive"), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", f, err)
		}
		// Simulasikan file eksisting dari instalasi v1.5.0 dengan izin Users/Everyone terbuka.
		grantEveryoneReadForTest(t, f)
	}

	// Jalankan dua kali untuk memastikan hasil identik dan idempoten.
	if err := HardenSensitiveRuntimePaths(runtimeRoot); err != nil {
		t.Fatalf("HardenSensitiveRuntimePaths(1) gagal: %v", err)
	}
	firstKeyACL := assertHardenedDACL(t, rootKey, false)
	assertHardenedDACL(t, appJSON, false)
	assertHardenedDACL(t, ngrokYML, false)
	assertHardenedDACL(t, configDir, true)
	assertHardenedDACL(t, sslDir, true)
	assertHardenedDACL(t, ngrokDir, true)

	if err := HardenSensitiveRuntimePaths(runtimeRoot); err != nil {
		t.Fatalf("HardenSensitiveRuntimePaths(2) gagal: %v", err)
	}
	secondKeyACL := assertHardenedDACL(t, rootKey, false)
	if len(firstKeyACL.sids) != len(secondKeyACL.sids) {
		t.Fatalf("idempotensi gagal: jumlah SID berubah %d -> %d", len(firstKeyACL.sids), len(secondKeyACL.sids))
	}
}

func TestRestrictPathACLRejectsInvalidPathsAndFreshInstallSafe(t *testing.T) {
	tmpDir := t.TempDir()
	missingPath := filepath.Join(tmpDir, "does-not-exist.key")
	regularFile := filepath.Join(tmpDir, "file.txt")
	if err := os.WriteFile(regularFile, []byte("ok"), 0o600); err != nil {
		t.Fatalf("WriteFile regularFile: %v", err)
	}

	for _, bad := range []string{
		"",
		"   ",
		missingPath,
		`\\127.0.0.1\c$\Windows\win.ini`,
		`//127.0.0.1/c$/Windows/win.ini`,
	} {
		if err := RestrictPathACL(bad); err == nil {
			t.Fatalf("RestrictPathACL(%q) seharusnya gagal", bad)
		}
	}

	if err := RestrictTreeACL(regularFile); err == nil {
		t.Fatalf("RestrictTreeACL pada file biasa seharusnya gagal")
	}

	for _, badRoot := range []string{"", "  ", `\\127.0.0.1\share\runtime`} {
		if err := HardenSensitiveRuntimePaths(badRoot); err == nil {
			t.Fatalf("HardenSensitiveRuntimePaths(%q) seharusnya gagal", badRoot)
		}
	}

	// Fresh install kosong (folder config/ssl/ngrok belum dibuat) tidak boleh error atau membuat folder kosong.
	freshRoot := filepath.Join(tmpDir, "fresh-runtime")
	if err := os.MkdirAll(freshRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll freshRoot: %v", err)
	}
	if err := HardenSensitiveRuntimePaths(freshRoot); err != nil {
		t.Fatalf("HardenSensitiveRuntimePaths pada fresh root kosong seharusnya sukses, dapat: %v", err)
	}
	if _, err := os.Stat(filepath.Join(freshRoot, "etc", "ngrok")); !os.IsNotExist(err) {
		t.Fatalf("HardenSensitiveRuntimePaths tidak boleh membuat direktori etc/ngrok yang belum ada")
	}
}
