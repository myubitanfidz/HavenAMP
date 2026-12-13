package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type zipEntrySpec struct {
	name string
	data []byte
	mode os.FileMode
}

func makeValidPEBytes(tag string) []byte {
	buf := make([]byte, 128)
	buf[0] = 'M'
	buf[1] = 'Z'
	copy(buf[2:], tag)
	return buf
}

func buildTestZip(t *testing.T, zipPath string, entries []zipEntrySpec) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil {
		t.Fatalf("mkdir zip parent: %v", err)
	}
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer func() {
		_ = f.Close()
	}()

	zw := zip.NewWriter(f)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.name,
			Method: zip.Deflate,
		}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		} else {
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("write zip entry %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
}

func TestCompareSemver(t *testing.T) {
	if got := CompareSemver("1.10.0", "1.2.0"); got != 1 {
		t.Fatalf("CompareSemver(1.10.0, 1.2.0) = %d, want 1", got)
	}
	if got := CompareSemver("v1.2.0", "1.2.0"); got != 0 {
		t.Fatalf("CompareSemver(v1.2.0, 1.2.0) = %d, want 0", got)
	}
	if got := CompareSemver("1.2.0", "1.2.0-rc.1"); got != 1 {
		t.Fatalf("CompareSemver(1.2.0, 1.2.0-rc.1) = %d, want 1", got)
	}
	if !IsNewerVersion("1.2.0", "v1.10.0") {
		t.Fatal("expected IsNewerVersion(1.2.0, v1.10.0) = true")
	}
	if IsNewerVersion("1.2.0", "v1.2.0") {
		t.Fatal("expected IsNewerVersion(1.2.0, v1.2.0) = false")
	}
}

func TestClassifyAssetName(t *testing.T) {
	cases := []struct {
		name string
		kind PackageKind
		comp ComponentKind
	}{
		{"HavenAMP-core-v1.3.0.zip", PackageKindCore, ComponentNone},
		{"HavenAMP-lite-v1.3.0.zip", PackageKindCore, ComponentNone},
		{"HavenAMP-full-v1.3.0.zip", PackageKindFull, ComponentNone},
		{"HavenAMP-nginx-1.28.0.zip", PackageKindComponent, ComponentNginx},
		{"HavenAMP-php-8.3.10.zip", PackageKindComponent, ComponentPHP},
		{"HavenAMP-mysql-8.4.0.zip", PackageKindComponent, ComponentMySQL},
		{"HavenAMP-adminer-5.1.0.zip", PackageKindComponent, ComponentAdminer},
	}

	for _, tc := range cases {
		kind, comp, _ := ClassifyAssetName(tc.name)
		if kind != tc.kind || comp != tc.comp {
			t.Errorf("ClassifyAssetName(%q) = (%q, %q), want (%q, %q)", tc.name, kind, comp, tc.kind, tc.comp)
		}
	}
}

func TestValidateDownloadURL(t *testing.T) {
	allowed := DefaultAllowedHosts()
	validURLs := []string{
		"https://github.com/myubitanfidz/HavenAMP/releases/download/v1.3.0/HavenAMP-core.zip",
		"https://objects.githubusercontent.com/github-production-release-asset/foo.zip",
		"https://release-assets.githubusercontent.com/github-production-release-asset/bar.zip",
	}
	for _, raw := range validURLs {
		if err := ValidateDownloadURL(raw, allowed, false); err != nil {
			t.Errorf("ValidateDownloadURL(%q) unexpected error: %v", raw, err)
		}
	}

	invalidURLs := []string{
		"http://github.com/myubitanfidz/HavenAMP/releases/download/v1.3.0/HavenAMP-core.zip",
		"https://evil.com/HavenAMP-core.zip",
		"https://github.com.evil.com/HavenAMP-core.zip",
		"https://user@github.com/myubitanfidz/HavenAMP/releases/download/v1.3.0/HavenAMP-core.zip",
	}
	for _, raw := range invalidURLs {
		if err := ValidateDownloadURL(raw, allowed, false); err == nil {
			t.Errorf("ValidateDownloadURL(%q) expected error, got nil", raw)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.com/malicious.zip", http.StatusFound)
	}))
	defer srv.Close()

	client := NewClient("1.2.0")
	client.AllowHTTP = true
	client.AllowedHosts = []string{"127.0.0.1"}

	dest := filepath.Join(t.TempDir(), "out.zip")
	dummyHash := strings.Repeat("a", 64)
	err := client.DownloadAsset(context.Background(), srv.URL+"/asset.zip", dest, dummyHash, nil)
	if err == nil || !strings.Contains(err.Error(), "redirect blocked") {
		t.Fatalf("expected redirect blocked error, got: %v", err)
	}
}

func TestCheckLatest_HTTPTest(t *testing.T) {
	var seenUserAgent string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v1.10.0",
			"name":         "HavenAMP v1.10.0",
			"html_url":     "https://github.com/myubitanfidz/HavenAMP/releases/tag/v1.10.0",
			"body":         "- Perbaikan bug\n- Pembaruan Nginx",
			"published_at": "2026-12-10T00:00:00Z",
			"assets": []map[string]any{
				{
					"name":                 "HavenAMP-core-v1.10.0.zip",
					"browser_download_url": srv.URL + "/HavenAMP-core-v1.10.0.zip",
					"size":                 1024,
				},
				{
					"name":                 "HavenAMP-nginx-1.28.0.zip",
					"browser_download_url": srv.URL + "/HavenAMP-nginx-1.28.0.zip",
					"size":                 2048,
				},
				{
					"name":                 "checksums.sha256",
					"browser_download_url": srv.URL + "/checksums.sha256",
					"size":                 64,
				},
				{
					"name":                 "rogue.zip",
					"browser_download_url": "https://evil.com/rogue.zip",
					"size":                 512,
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient("1.2.0")
	client.ReleaseAPIURL = srv.URL
	client.AllowHTTP = true
	client.AllowedHosts = []string{"127.0.0.1"}

	res, err := client.CheckLatest(context.Background())
	if err != nil {
		t.Fatalf("CheckLatest error: %v", err)
	}

	if seenUserAgent != "HavenAMP-updater/1.2.0" {
		t.Fatalf("User-Agent = %q, want %q", seenUserAgent, "HavenAMP-updater/1.2.0")
	}
	if !res.UpdateAvailable {
		t.Fatal("expected UpdateAvailable = true")
	}
	if res.LatestVersion != "1.10.0" {
		t.Fatalf("LatestVersion = %q, want 1.10.0", res.LatestVersion)
	}
	if !strings.Contains(res.ReleaseNotes, "Pembaruan Nginx") {
		t.Fatalf("unexpected ReleaseNotes: %q", res.ReleaseNotes)
	}
	if len(res.Assets) != 2 {
		t.Fatalf("len(Assets) = %d, want 2 (.zip on allowed host only)", len(res.Assets))
	}
	if res.ChecksumsURL != srv.URL+"/checksums.sha256" {
		t.Fatalf("ChecksumsURL = %q, want %q", res.ChecksumsURL, srv.URL+"/checksums.sha256")
	}
	if res.Assets[0].Kind != PackageKindCore || res.Assets[1].Component != ComponentNginx {
		t.Fatalf("unexpected classified assets: %+v", res.Assets)
	}
}

func TestCheckLatest_PrioritizesCoreAsset(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v1.4.0",
			"assets": []map[string]any{
				{
					"name":                 "HavenAMP-v1.4.0-adminer-windows-amd64.zip",
					"browser_download_url": srv.URL + "/HavenAMP-v1.4.0-adminer-windows-amd64.zip",
					"size":                 100,
				},
				{
					"name":                 "HavenAMP-v1.4.0-full-windows-amd64.zip",
					"browser_download_url": srv.URL + "/HavenAMP-v1.4.0-full-windows-amd64.zip",
					"size":                 200,
				},
				{
					"name":                 "HavenAMP-v1.4.0-core-windows-amd64.zip",
					"browser_download_url": srv.URL + "/HavenAMP-v1.4.0-core-windows-amd64.zip",
					"size":                 300,
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient("1.3.0")
	client.ReleaseAPIURL = srv.URL
	client.AllowHTTP = true
	client.AllowedHosts = []string{"127.0.0.1"}

	res, err := client.CheckLatest(context.Background())
	if err != nil {
		t.Fatalf("CheckLatest error: %v", err)
	}
	if len(res.Assets) != 3 {
		t.Fatalf("len(Assets) = %d, want 3", len(res.Assets))
	}
	if res.Assets[0].Kind != PackageKindCore || res.Assets[0].Name != "HavenAMP-v1.4.0-core-windows-amd64.zip" {
		t.Fatalf("Assets[0] = %+v, want core asset first", res.Assets[0])
	}
	if res.Assets[1].Component != ComponentAdminer || res.Assets[2].Kind != PackageKindFull {
		t.Fatalf("non-core asset order not preserved: %+v", res.Assets)
	}
}

func TestStageAndValidateZip_Security(t *testing.T) {
	t.Run("rejects zip-slip", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "slip.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: "../evil.txt", data: []byte("pwn")},
		})
		if _, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil); err == nil {
			t.Fatal("expected zip-slip archive to be rejected")
		}
	})

	t.Run("rejects symlink entry", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "symlink.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: "runtime/bin/nginx/link", data: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777},
		})
		if _, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil); err == nil {
			t.Fatal("expected symlink archive to be rejected")
		}
	})

	t.Run("rejects exe without MZ header", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "bad-exe.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: "HavenAMP.exe", data: bytes.Repeat([]byte("X"), 128)},
		})
		if _, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil); err == nil {
			t.Fatal("expected non-MZ exe to be rejected")
		}
	})

	t.Run("accepts valid MZ PE binary", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "core.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: "HavenAMP.exe", data: makeValidPEBytes("CORE")},
		})
		staged, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil)
		if err != nil {
			t.Fatalf("StageAndValidateZip valid core zip error: %v", err)
		}
		if !staged.HasCoreExe || staged.Kind != PackageKindCore {
			t.Fatalf("unexpected staged metadata: %+v", staged)
		}
	})

	t.Run("accepts windows backslash directory entries with zero size", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "win-compress-archive.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: `runtime\`, data: nil},
			{name: `runtime\bin\`, data: nil},
			{name: `runtime\bin\nginx\`, data: nil},
			{name: `HavenAMP.exe`, data: makeValidPEBytes("CORE")},
			{name: `runtime\bin\nginx\nginx.exe`, data: makeValidPEBytes("NGINX")},
		})
		staged, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil)
		if err != nil {
			t.Fatalf("expected Windows backslash dir entries to succeed, got: %v", err)
		}
		if !staged.HasCoreExe || staged.Kind != PackageKindFull {
			t.Fatalf("unexpected staged metadata: %+v", staged)
		}
	})

	t.Run("rejects backslash-terminated entry with non-zero payload", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "bad-slash-payload.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: `runtime\bin\`, data: []byte("unexpected-payload")},
			{name: `HavenAMP.exe`, data: makeValidPEBytes("CORE")},
		})
		if _, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil); err == nil {
			t.Fatal("expected backslash-terminated entry with payload > 0 to be rejected")
		}
	})

	t.Run("rejects backslash path traversal entries", func(t *testing.T) {
		for _, evil := range []string{`..\evil.txt`, `runtime\..\..\evil.txt`, `runtime\..\..\`} {
			tmp := t.TempDir()
			zp := filepath.Join(tmp, "bs-slip.zip")
			buildTestZip(t, zp, []zipEntrySpec{
				{name: evil, data: nil},
				{name: `HavenAMP.exe`, data: makeValidPEBytes("CORE")},
			})
			if _, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil); err == nil {
				t.Fatalf("expected backslash traversal entry %q to be rejected", evil)
			}
		}
	})
}

func TestApplyRuntimeComponents_ProtectsUserDataAndAdminer(t *testing.T) {
	tmp := t.TempDir()
	appRoot := filepath.Join(tmp, "app")
	runtimeRoot := filepath.Join(appRoot, "runtime")

	protectedFiles := map[string]string{
		filepath.Join(runtimeRoot, "data", "mysql", "ibdata1"): "mysql-user-data",
		filepath.Join(runtimeRoot, "etc", "nginx", "nginx.conf"): "user-nginx-conf",
		filepath.Join(runtimeRoot, "etc", "ssl", "ca.crt"):       "user-root-ca",
		filepath.Join(appRoot, "www", "index.php"):               "<?php echo 'user site';",
		filepath.Join(runtimeRoot, "bin", "adminer", "index.php"): "<?php // wrapper",
	}
	for path, content := range protectedFiles {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	oldNginx := filepath.Join(runtimeRoot, "bin", "nginx", "nginx.exe")
	if err := os.MkdirAll(filepath.Dir(oldNginx), 0o755); err != nil {
		t.Fatalf("mkdir old nginx: %v", err)
	}
	if err := os.WriteFile(oldNginx, makeValidPEBytes("OLD-NGINX"), 0o644); err != nil {
		t.Fatalf("write old nginx: %v", err)
	}

	zipPath := filepath.Join(tmp, "HavenAMP-full-v1.3.0.zip")
	newNginxBytes := makeValidPEBytes("NEW-NGINX")
	newAdminerBytes := []byte("<?php // Adminer 5.1.0\n")
	buildTestZip(t, zipPath, []zipEntrySpec{
		{name: "HavenAMP.exe", data: makeValidPEBytes("CORE")},
		{name: "runtime/bin/nginx/nginx.exe", data: newNginxBytes},
		{name: "runtime/bin/adminer/adminer.php", data: newAdminerBytes},
		{name: "runtime/data/mysql/ibdata1", data: []byte("OVERWRITTEN")},
		{name: "runtime/etc/nginx/nginx.conf", data: []byte("OVERWRITTEN")},
		{name: "runtime/etc/ssl/ca.crt", data: []byte("OVERWRITTEN")},
		{name: "www/index.php", data: []byte("OVERWRITTEN")},
		{name: "runtime/bin/adminer/index.php", data: []byte("OVERWRITTEN")},
	})

	staged, err := StageAndValidateZip(zipPath, filepath.Join(tmp, "work"), nil)
	if err != nil {
		t.Fatalf("StageAndValidateZip error: %v", err)
	}

	ensureCalled := false
	applied, err := ApplyRuntimeComponents(staged, appRoot, runtimeRoot, func(adminerDir string) (bool, error) {
		ensureCalled = true
		wantDir := filepath.Join(runtimeRoot, "bin", "adminer")
		if adminerDir != wantDir {
			t.Errorf("ensureAdminer dir = %q, want %q", adminerDir, wantDir)
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("ApplyRuntimeComponents error: %v", err)
	}
	if !ensureCalled {
		t.Fatal("expected ensureAdminer callback to be invoked")
	}
	if len(applied) != 2 {
		t.Fatalf("applied = %v, want 2 entries (nginx.exe, adminer.php)", applied)
	}

	for path, want := range protectedFiles {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read protected %s: %v", path, err)
		}
		if string(got) != want {
			t.Errorf("protected file %s modified: got %q, want %q", path, string(got), want)
		}
	}

	gotNginx, err := os.ReadFile(oldNginx)
	if err != nil || !bytes.Equal(gotNginx, newNginxBytes) {
		t.Fatalf("expected nginx.exe to be updated, err=%v", err)
	}
	gotAdminer, err := os.ReadFile(filepath.Join(runtimeRoot, "bin", "adminer", "adminer.php"))
	if err != nil || !bytes.Equal(gotAdminer, newAdminerBytes) {
		t.Fatalf("expected adminer.php to be updated, err=%v", err)
	}
}

func TestApplyRuntimeComponents_RollbackOnFailure(t *testing.T) {
	tmp := t.TempDir()
	appRoot := filepath.Join(tmp, "app")
	runtimeRoot := filepath.Join(appRoot, "runtime")

	firstTarget := filepath.Join(runtimeRoot, "bin", "nginx", "nginx.exe")
	origFirst := makeValidPEBytes("ORIG-NGINX")
	if err := os.MkdirAll(filepath.Dir(firstTarget), 0o755); err != nil {
		t.Fatalf("mkdir nginx: %v", err)
	}
	if err := os.WriteFile(firstTarget, origFirst, 0o644); err != nil {
		t.Fatalf("write orig nginx: %v", err)
	}

	zipPath := filepath.Join(tmp, "HavenAMP-nginx-1.28.0.zip")
	buildTestZip(t, zipPath, []zipEntrySpec{
		{name: "nginx.exe", data: makeValidPEBytes("NEW-NGINX")},
		{name: "conf/mime.types", data: []byte("types { text/html html; }")},
	})

	staged, err := StageAndValidateZip(zipPath, filepath.Join(tmp, "work"), nil)
	if err != nil {
		t.Fatalf("StageAndValidateZip error: %v", err)
	}

	writeCalls := 0
	applyBeforeWriteHook = func(relTarget string) error {
		writeCalls++
		if writeCalls == 2 {
			return errors.New("simulated write failure on second file")
		}
		return nil
	}
	defer func() {
		applyBeforeWriteHook = nil
	}()

	_, err = ApplyRuntimeComponents(staged, appRoot, runtimeRoot, nil)
	if err == nil {
		t.Fatal("expected ApplyRuntimeComponents to fail on second file")
	}

	gotFirst, readErr := os.ReadFile(firstTarget)
	if readErr != nil {
		t.Fatalf("read rolled back nginx.exe: %v", readErr)
	}
	if !bytes.Equal(gotFirst, origFirst) {
		t.Fatal("expected nginx.exe content to be restored from .bak after rollback")
	}
	if _, statErr := os.Stat(firstTarget + ".bak"); !os.IsNotExist(statErr) {
		t.Fatalf("expected .bak file to be cleaned up on rollback, statErr=%v", statErr)
	}
}

func TestWriteUpdateHelper_NoCommandInjection(t *testing.T) {
	tmp := t.TempDir()
	trickyDir := filepath.Join(tmp, "dir'$(calc)[test]")
	workDir := filepath.Join(trickyDir, "work")
	appDir := filepath.Join(trickyDir, "app")
	exePath := filepath.Join(appDir, "HavenAMP.exe")
	coreStageDir := filepath.Join(workDir, "core")

	scriptPath, manifestPath, err := WriteUpdateHelper(workDir, appDir, exePath, coreStageDir, 12345)
	if err != nil {
		t.Fatalf("WriteUpdateHelper error: %v", err)
	}

	scriptBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read script: %v", err)
	}
	script := string(scriptBytes)

	if !strings.Contains(script, "-LiteralPath $ManifestPath") {
		t.Fatal("expected update-helper.ps1 to read manifest with -LiteralPath $ManifestPath")
	}
	if strings.Contains(script, "$(calc)") || strings.Contains(script, "[test]") || strings.Contains(script, trickyDir) {
		t.Fatal("dangerous path must not be interpolated into update-helper.ps1")
	}

	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var parsed updateHelperManifest
	if err := json.Unmarshal(manifestBytes, &parsed); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if parsed.AppDir != appDir || parsed.ExePath != exePath || parsed.CoreStageDir != coreStageDir || parsed.TargetPID != 12345 {
		t.Fatalf("unexpected manifest fields: %+v", parsed)
	}
}

func TestParseChecksumsManifest(t *testing.T) {
	hashCore := strings.Repeat("a", 64)
	hashFull := strings.Repeat("B", 64)

	manifest := "\r\n" +
		hashCore + "  HavenAMP-v1.3.0-core-windows-amd64.zip\r\n" +
		"\n" +
		hashFull + " *HavenAMP-v1.3.0-full-windows-amd64.zip\n"

	parsed, err := ParseChecksumsManifest([]byte(manifest))
	if err != nil {
		t.Fatalf("ParseChecksumsManifest valid error: %v", err)
	}
	if parsed["HavenAMP-v1.3.0-core-windows-amd64.zip"] != hashCore {
		t.Fatalf("core hash = %q, want %q", parsed["HavenAMP-v1.3.0-core-windows-amd64.zip"], hashCore)
	}
	if parsed["HavenAMP-v1.3.0-full-windows-amd64.zip"] != strings.ToLower(hashFull) {
		t.Fatalf("full hash = %q, want lowercase %q", parsed["HavenAMP-v1.3.0-full-windows-amd64.zip"], strings.ToLower(hashFull))
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"empty", "  \r\n\n"},
		{"short hash", "abcd1234  HavenAMP-v1.3.0-core-windows-amd64.zip\n"},
		{"long hash", strings.Repeat("a", 65) + "  HavenAMP-v1.3.0-core-windows-amd64.zip\n"},
		{"non-hex hash", strings.Repeat("z", 64) + "  HavenAMP-v1.3.0-core-windows-amd64.zip\n"},
		{"single space separator", hashCore + " HavenAMP-v1.3.0-core-windows-amd64.zip\n"},
		{"missing filename", hashCore + "  \n"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseChecksumsManifest([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for malformed manifest (%s)", tc.name)
			}
		})
	}
}

func TestDownloadAsset_SHA256Verification(t *testing.T) {
	payload := []byte("havenamp-release-zip-payload")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])
	wrongHash := strings.Repeat("0", 64)

	manifestBody := validHash + "  HavenAMP-v1.4.0-core-windows-amd64.zip\n"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release-with-checksums":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.4.0",
				"assets": []map[string]any{
					{
						"name":                 "HavenAMP-v1.4.0-core-windows-amd64.zip",
						"browser_download_url": srv.URL + "/HavenAMP-v1.4.0-core-windows-amd64.zip",
						"size":                 len(payload),
					},
					{
						"name":                 "CHECKSUMS.SHA256",
						"browser_download_url": srv.URL + "/checksums.sha256",
						"size":                 len(manifestBody),
					},
				},
			})
		case "/release-without-checksums":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.4.0",
				"assets": []map[string]any{
					{
						"name":                 "HavenAMP-v1.4.0-core-windows-amd64.zip",
						"browser_download_url": srv.URL + "/HavenAMP-v1.4.0-core-windows-amd64.zip",
						"size":                 len(payload),
					},
				},
			})
		case "/checksums.sha256":
			_, _ = w.Write([]byte(manifestBody))
		case "/oversized-checksums.sha256":
			_, _ = w.Write(bytes.Repeat([]byte("a"), int(DefaultMaxChecksumsBytes)+16))
		case "/HavenAMP-v1.4.0-core-windows-amd64.zip":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	newTestClient := func(apiPath string) *Client {
		c := NewClient("1.3.0")
		c.ReleaseAPIURL = srv.URL + apiPath
		c.AllowHTTP = true
		c.AllowedHosts = []string{"127.0.0.1"}
		return c
	}

	t.Run("valid manifest and matching hash", func(t *testing.T) {
		c := newTestClient("/release-with-checksums")
		rel, err := c.CheckLatest(context.Background())
		if err != nil {
			t.Fatalf("CheckLatest error: %v", err)
		}
		if rel.ChecksumsURL == "" {
			t.Fatal("expected ChecksumsURL to be detected case-insensitively")
		}
		checksums, err := c.FetchChecksums(context.Background(), rel.ChecksumsURL)
		if err != nil {
			t.Fatalf("FetchChecksums error: %v", err)
		}
		expected, err := LookupChecksum(checksums, rel.Assets[0].Name)
		if err != nil {
			t.Fatalf("LookupChecksum error: %v", err)
		}
		dest := filepath.Join(t.TempDir(), rel.Assets[0].Name)
		if err := c.DownloadAsset(context.Background(), rel.Assets[0].DownloadURL, dest, expected, nil); err != nil {
			t.Fatalf("DownloadAsset valid error: %v", err)
		}
		got, err := os.ReadFile(dest)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("downloaded file mismatch: err=%v", err)
		}
		if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
			t.Fatalf("expected .part file to be removed, stat err=%v", err)
		}
	})

	t.Run("hash mismatch removes temp file and fails", func(t *testing.T) {
		c := newTestClient("/release-with-checksums")
		dest := filepath.Join(t.TempDir(), "HavenAMP-v1.4.0-core-windows-amd64.zip")
		err := c.DownloadAsset(context.Background(), srv.URL+"/HavenAMP-v1.4.0-core-windows-amd64.zip", dest, wrongHash, nil)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "checksum") {
			t.Fatalf("expected checksum mismatch error, got: %v", err)
		}
		if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
			t.Fatalf("dest file must not exist on checksum mismatch, statErr=%v", statErr)
		}
		if _, statErr := os.Stat(dest + ".part"); !os.IsNotExist(statErr) {
			t.Fatalf("temp .part file must be deleted on checksum mismatch, statErr=%v", statErr)
		}
	})

	t.Run("asset missing from manifest fails closed", func(t *testing.T) {
		c := newTestClient("/release-with-checksums")
		checksums, err := c.FetchChecksums(context.Background(), srv.URL+"/checksums.sha256")
		if err != nil {
			t.Fatalf("FetchChecksums error: %v", err)
		}
		if _, err := LookupChecksum(checksums, "HavenAMP-v1.4.0-full-windows-amd64.zip"); err == nil {
			t.Fatal("expected error when asset is missing from manifest")
		}
	})

	t.Run("release without checksums fails closed", func(t *testing.T) {
		c := newTestClient("/release-without-checksums")
		rel, err := c.CheckLatest(context.Background())
		if err != nil {
			t.Fatalf("CheckLatest error: %v", err)
		}
		if rel.ChecksumsURL != "" {
			t.Fatalf("expected empty ChecksumsURL, got %q", rel.ChecksumsURL)
		}
		if _, err := c.FetchChecksums(context.Background(), rel.ChecksumsURL); err == nil {
			t.Fatal("expected fail-closed error when checksums URL is empty")
		}
	})

	t.Run("oversized manifest rejected", func(t *testing.T) {
		c := newTestClient("/release-with-checksums")
		if _, err := c.FetchChecksums(context.Background(), srv.URL+"/oversized-checksums.sha256"); err == nil {
			t.Fatal("expected error for checksums manifest exceeding 64 KiB")
		}
	})
}

func TestUpdateHelperScriptCleansTempWorkDirInFinallyOnException(t *testing.T) {
	baseDir := t.TempDir()
	workDir := filepath.Join(baseDir, "update-work")
	appDir := filepath.Join(baseDir, "app")
	stageDir := filepath.Join(workDir, "core-stage")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir appDir: %v", err)
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatalf("mkdir stageDir: %v", err)
	}

	// Gunakan PID tinggi yang sudah mati agar loop wait segera lanjut, lalu picu exception pada allowedFiles.
	const deadPID = 999991
	scriptPath, manifestPath, err := WriteUpdateHelper(workDir, appDir, filepath.Join(appDir, "HavenAMP.exe"), stageDir, deadPID)
	if err != nil {
		t.Fatalf("WriteUpdateHelper: %v", err)
	}

	scriptRaw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("ReadFile script: %v", err)
	}
	if !strings.Contains(string(scriptRaw), "} finally {") {
		t.Fatalf("update-helper.ps1 harus memiliki blok finally untuk pembersihan tempWorkDir")
	}

	// Suntikkan file tidak diizinkan pada manifest agar blok try melempar exception sebelum Start-Process.
	badManifest := updateHelperManifest{
		AppDir:       appDir,
		ExePath:      filepath.Join(appDir, "HavenAMP.exe"),
		CoreStageDir: stageDir,
		TempWorkDir:  workDir,
		TargetPID:    deadPID,
		AllowedFiles: []string{"evil.exe"},
	}
	manifestBytes, err := json.Marshal(badManifest)
	if err != nil {
		t.Fatalf("Marshal badManifest: %v", err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		t.Fatalf("WriteFile badManifest: %v", err)
	}

	// Salin skrip ke luar workDir agar PowerShell dapat mengeksekusinya dan menghapus workDir sepenuhnya.
	externalScript := filepath.Join(baseDir, "runner.ps1")
	if err := os.WriteFile(externalScript, scriptRaw, 0o644); err != nil {
		t.Fatalf("WriteFile externalScript: %v", err)
	}

	cmd := exec.Command(
		"powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-File", externalScript,
		"-TargetPid", strconv.Itoa(deadPID),
		"-ManifestPath", manifestPath,
	)
	if err := cmd.Run(); err == nil {
		t.Fatalf("update-helper.ps1 seharusnya gagal saat allowedFiles mengandung file terlarang")
	}

	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("tempWorkDir seharusnya tetap dibersihkan oleh blok finally meski terjadi exception, statErr=%v", statErr)
	}
}
