package updater

import (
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
	"sync"
	"testing"
)

func sha256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestValidateZipEntryPathAndPEHeader_Table(t *testing.T) {
	zipCases := []struct {
		name    string
		raw     string
		isDir   bool
		wantErr bool
	}{
		{name: "valid file", raw: "HavenAMP.exe", isDir: false, wantErr: false},
		{name: "valid nested file", raw: "runtime/bin/nginx/nginx.exe", isDir: false, wantErr: false},
		{name: "valid dir", raw: "runtime/bin/", isDir: true, wantErr: false},
		{name: "parent traversal", raw: "../evil.exe", isDir: false, wantErr: true},
		{name: "nested traversal", raw: "runtime/../../evil.exe", isDir: false, wantErr: true},
		{name: "backslash traversal", raw: `runtime\..\evil.exe`, isDir: false, wantErr: true},
		{name: "absolute unix", raw: "/Windows/System32/cmd.exe", isDir: false, wantErr: true},
		{name: "absolute unc", raw: `\\attacker\share\evil.exe`, isDir: false, wantErr: true},
		{name: "drive prefix", raw: `C:\evil.exe`, isDir: false, wantErr: true},
		{name: "nul byte", raw: "HavenAMP.exe\x00.txt", isDir: false, wantErr: true},
		{name: "windows reserved CON", raw: "runtime/CON.exe", isDir: false, wantErr: true},
	}

	for _, tc := range zipCases {
		t.Run("zip/"+tc.name, func(t *testing.T) {
			_, err := ValidateZipEntryPath(tc.raw, tc.isDir)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateZipEntryPath(%q, %v) err=%v, wantErr=%v", tc.raw, tc.isDir, err, tc.wantErr)
			}
		})
	}

	peCases := []struct {
		name    string
		header  []byte
		wantErr bool
	}{
		{name: "valid MZ 64B", header: makeValidPEBytes("TEST"), wantErr: false},
		{name: "empty", header: nil, wantErr: true},
		{name: "too short", header: []byte{'M', 'Z', 0x90, 0x00}, wantErr: true},
		{name: "ELF magic", header: append([]byte{0x7f, 'E', 'L', 'F'}, bytes.Repeat([]byte{0}, 64)...), wantErr: true},
		{name: "ZIP PK magic", header: append([]byte{'P', 'K', 3, 4}, bytes.Repeat([]byte{0}, 64)...), wantErr: true},
	}

	for _, tc := range peCases {
		t.Run("pe/"+tc.name, func(t *testing.T) {
			err := ValidatePEHeader(tc.header)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidatePEHeader err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestStageAndValidateZip_CoreBinariesAndZeroByteReject(t *testing.T) {
	t.Run("stages both core binaries with sha256 hashes", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "HavenAMP-v1.6.2-core-windows-amd64.zip")
		mainPE := makeValidPEBytes("HAVENAMP-1.6.2")
		hostsPE := makeValidPEBytes("HOSTS-1.6.2")

		buildTestZip(t, zp, []zipEntrySpec{
			{name: "HavenAMP.exe", data: mainPE},
			{name: "havenamp-hosts.exe", data: hostsPE},
		})

		staged, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil)
		if err != nil {
			t.Fatalf("StageAndValidateZip error: %v", err)
		}
		if !staged.HasCoreExe || staged.Kind != PackageKindCore {
			t.Fatalf("unexpected staged package: %+v", staged)
		}
		if staged.CoreHashes["HavenAMP.exe"] != sha256Bytes(mainPE) {
			t.Fatalf("HavenAMP.exe hash mismatch: got %q", staged.CoreHashes["HavenAMP.exe"])
		}
		if staged.CoreHashes["havenamp-hosts.exe"] != sha256Bytes(hostsPE) {
			t.Fatalf("havenamp-hosts.exe hash mismatch: got %q", staged.CoreHashes["havenamp-hosts.exe"])
		}
	})

	t.Run("rejects empty zero-byte exe", func(t *testing.T) {
		tmp := t.TempDir()
		zp := filepath.Join(tmp, "empty-exe.zip")
		buildTestZip(t, zp, []zipEntrySpec{
			{name: "HavenAMP.exe", data: makeValidPEBytes("OK")},
			{name: "havenamp-hosts.exe", data: []byte{}},
		})
		if _, err := StageAndValidateZip(zp, filepath.Join(tmp, "work"), nil); err == nil {
			t.Fatal("expected zero-byte exe to be rejected")
		}
	})
}

func TestExecuteCoreSwap_RollbackRestoresOriginalHashes(t *testing.T) {
	cases := []struct {
		name           string
		injectCopyErr  bool
		corruptDst     bool
		injectProbeErr bool
		wantErr        bool
		wantFinalNew   bool
		wantRelaunch   int
	}{
		{
			name:         "happy path updates both binaries and logs completion",
			wantErr:      false,
			wantFinalNew: true,
			wantRelaunch: 1,
		},
		{
			name:          "swap-time copy failure restores identical original hashes",
			injectCopyErr: true,
			wantErr:       true,
			wantFinalNew:  false,
			wantRelaunch:  1,
		},
		{
			name:         "swap-time hash mismatch restores identical original hashes",
			corruptDst:   true,
			wantErr:      true,
			wantFinalNew: false,
			wantRelaunch: 1,
		},
		{
			name:           "startup-time probe failure restores identical original hashes",
			injectProbeErr: true,
			wantErr:        true,
			wantFinalNew:   false,
			wantRelaunch:   2, // initial launch + relaunch old after startup rollback
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			appDir := filepath.Join(root, "app")
			stageDir := filepath.Join(root, "havenamp-update-1.6.2-a1b2c3d4")
			backupDir := filepath.Join(root, "havenamp-backup-1.6.2-a1b2c3d4")
			logPath := filepath.Join(root, "logs", UpdaterLogFileName)

			oldMain := makeValidPEBytes("OLD-MAIN-1.6.1")
			oldHosts := makeValidPEBytes("OLD-HOSTS-1.6.1")
			newMain := makeValidPEBytes("NEW-MAIN-1.6.2")
			newHosts := makeValidPEBytes("NEW-HOSTS-1.6.2")

			if err := os.MkdirAll(appDir, 0o755); err != nil {
				t.Fatalf("mkdir appDir: %v", err)
			}
			if err := os.MkdirAll(stageDir, 0o755); err != nil {
				t.Fatalf("mkdir stageDir: %v", err)
			}

			mainTarget := filepath.Join(appDir, "HavenAMP.exe")
			hostsTarget := filepath.Join(appDir, "havenamp-hosts.exe")
			if err := os.WriteFile(mainTarget, oldMain, 0o644); err != nil {
				t.Fatalf("write old main: %v", err)
			}
			if err := os.WriteFile(hostsTarget, oldHosts, 0o644); err != nil {
				t.Fatalf("write old hosts: %v", err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "HavenAMP.exe"), newMain, 0o644); err != nil {
				t.Fatalf("write new main: %v", err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "havenamp-hosts.exe"), newHosts, 0o644); err != nil {
				t.Fatalf("write new hosts: %v", err)
			}

			origMainHash := sha256Bytes(oldMain)
			origHostsHash := sha256Bytes(oldHosts)
			newMainHash := sha256Bytes(newMain)
			newHostsHash := sha256Bytes(newHosts)

			plan, err := BuildSwapPlan(appDir, mainTarget, stageDir, backupDir, logPath, DefaultCoreBinaries())
			if err != nil {
				t.Fatalf("BuildSwapPlan error: %v", err)
			}

			launchCount := 0
			hooks := SwapHooks{
				LaunchExe: func(exePath, dir string) error {
					launchCount++
					if exePath != mainTarget || dir != appDir {
						return errors.New("unexpected launch args")
					}
					return nil
				},
			}

			if tc.injectCopyErr {
				calls := 0
				hooks.CopyFile = func(src, dst string) error {
					calls++
					if calls == 2 {
						return errors.New("simulated disk write failure on havenamp-hosts.exe")
					}
					return copyFileAtomic(src, dst)
				}
			}
			if tc.corruptDst {
				calls := 0
				hooks.CopyFile = func(src, dst string) error {
					calls++
					if err := copyFileAtomic(src, dst); err != nil {
						return err
					}
					if calls == 2 {
						return os.WriteFile(dst, makeValidPEBytes("CORRUPTED"), 0o644)
					}
					return nil
				}
			}
			if tc.injectProbeErr {
				hooks.ProbeStart = func() error {
					return errors.New("exit status 1")
				}
			}

			err = ExecuteCoreSwap(plan, hooks)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ExecuteCoreSwap err=%v, wantErr=%v", err, tc.wantErr)
			}

			gotMainHash, hashErr := FileSHA256(mainTarget)
			if hashErr != nil {
				t.Fatalf("FileSHA256 main: %v", hashErr)
			}
			gotHostsHash, hashErr := FileSHA256(hostsTarget)
			if hashErr != nil {
				t.Fatalf("FileSHA256 hosts: %v", hashErr)
			}

			if tc.wantFinalNew {
				if gotMainHash != newMainHash || gotHostsHash != newHostsHash {
					t.Fatalf("expected updated hashes, got main=%s hosts=%s", gotMainHash, gotHostsHash)
				}
			} else {
				if gotMainHash != origMainHash {
					t.Fatalf("HavenAMP.exe hash not restored: got %s, want %s", gotMainHash, origMainHash)
				}
				if gotHostsHash != origHostsHash {
					t.Fatalf("havenamp-hosts.exe hash not restored: got %s, want %s", gotHostsHash, origHostsHash)
				}
			}

			if launchCount != tc.wantRelaunch {
				t.Fatalf("launchCount = %d, want %d", launchCount, tc.wantRelaunch)
			}

			logData, logErr := os.ReadFile(logPath)
			if logErr != nil || len(logData) == 0 {
				t.Fatalf("expected non-empty transaction log at %s: err=%v", logPath, logErr)
			}
		})
	}
}

func TestUpdateHelperScript_SwapFailureTriggersRollbackAndRestoresHashes(t *testing.T) {
	baseDir := t.TempDir()
	workDir := filepath.Join(baseDir, "havenamp-update-1.6.2-deadbeef")
	backupDir := filepath.Join(baseDir, "havenamp-backup-1.6.2-deadbeef")
	appDir := filepath.Join(baseDir, "app")
	stageDir := filepath.Join(workDir, "core")
	logPath := filepath.Join(baseDir, "logs", UpdaterLogFileName)

	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir appDir: %v", err)
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatalf("mkdir stageDir: %v", err)
	}

	oldMain := makeValidPEBytes("OLD-MAIN-PS")
	oldHosts := makeValidPEBytes("OLD-HOSTS-PS")
	newMain := makeValidPEBytes("NEW-MAIN-PS")
	newHosts := makeValidPEBytes("NEW-HOSTS-PS")

	// Gunakan nama non-executable untuk exePath agar Start-Process relaunch tidak mengeksekusi GUI stub,
	// sekaligus membuktikan rollback PowerShell mengembalikan HavenAMP.exe dan havenamp-hosts.exe persis.
	mainTarget := filepath.Join(appDir, "HavenAMP.exe")
	hostsTarget := filepath.Join(appDir, "havenamp-hosts.exe")
	if err := os.WriteFile(mainTarget, oldMain, 0o644); err != nil {
		t.Fatalf("write oldMain: %v", err)
	}
	if err := os.WriteFile(hostsTarget, oldHosts, 0o644); err != nil {
		t.Fatalf("write oldHosts: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "HavenAMP.exe"), newMain, 0o644); err != nil {
		t.Fatalf("write newMain: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "havenamp-hosts.exe"), newHosts, 0o644); err != nil {
		t.Fatalf("write newHosts: %v", err)
	}

	origMainHash := sha256Bytes(oldMain)
	origHostsHash := sha256Bytes(oldHosts)

	plan, err := BuildSwapPlan(appDir, filepath.Join(appDir, "missing-relaunch-stub.exe"), stageDir, backupDir, logPath, DefaultCoreBinaries())
	if err != nil {
		t.Fatalf("BuildSwapPlan: %v", err)
	}
	if _, err := BackupCoreBinaries(plan); err != nil {
		t.Fatalf("BackupCoreBinaries: %v", err)
	}
	// Simulasikan mismatch SHA-256 pasca-salin pada biner kedua (havenamp-hosts.exe) di manifest.
	plan.Files[1].ExpectedSHA256 = strings.Repeat("0", 64)

	const deadPID = 999992
	scriptPath, manifestPath, err := WriteUpdateHelperWithPlan(workDir, plan, deadPID)
	if err != nil {
		t.Fatalf("WriteUpdateHelperWithPlan: %v", err)
	}

	scriptRaw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read helper script: %v", err)
	}
	externalScript := filepath.Join(baseDir, "run-helper.ps1")
	externalManifest := filepath.Join(baseDir, "update-manifest.json")
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := os.WriteFile(externalScript, scriptRaw, 0o644); err != nil {
		t.Fatalf("write external script: %v", err)
	}
	if err := os.WriteFile(externalManifest, manifestRaw, 0o644); err != nil {
		t.Fatalf("write external manifest: %v", err)
	}

	cmd := exec.Command(
		"powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-File", externalScript,
		"-TargetPid", strconv.Itoa(deadPID),
		"-ManifestPath", externalManifest,
	)
	if err := cmd.Run(); err == nil {
		t.Fatal("expected powershell helper to fail on post-copy SHA-256 mismatch")
	}

	gotMainHash, err := FileSHA256(mainTarget)
	if err != nil {
		t.Fatalf("hash rolled back HavenAMP.exe: %v", err)
	}
	gotHostsHash, err := FileSHA256(hostsTarget)
	if err != nil {
		t.Fatalf("hash rolled back havenamp-hosts.exe: %v", err)
	}
	if gotMainHash != origMainHash {
		t.Fatalf("HavenAMP.exe hash mismatch after PS rollback: got %s, want %s", gotMainHash, origMainHash)
	}
	if gotHostsHash != origHostsHash {
		t.Fatalf("havenamp-hosts.exe hash mismatch after PS rollback: got %s, want %s", gotHostsHash, origHostsHash)
	}

	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected staging workDir %s to be cleaned in finally, statErr=%v", workDir, statErr)
	}
	logRaw, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(logRaw), `"stage":"rollback"`) {
		t.Fatalf("expected rollback record in %s, err=%v content=%s", logPath, err, string(logRaw))
	}
}

func TestCleanupStaleStagingDirs_StrictPrefixValidation(t *testing.T) {
	baseDir := t.TempDir()

	shouldRemove := []string{
		filepath.Join(baseDir, "havenamp-update-1.6.1-aabbccdd"),
		filepath.Join(baseDir, "havenamp-backup-1.6.1-aabbccdd"),
	}
	shouldKeepDirs := []string{
		filepath.Join(baseDir, "havenamp-winres-12345"),
		filepath.Join(baseDir, "havenamp-other"),
		filepath.Join(baseDir, "unrelated-folder"),
		filepath.Join(baseDir, "havenamp-update-"),
		filepath.Join(baseDir, "havenamp-backup-"),
	}
	for _, d := range append(append([]string{}, shouldRemove...), shouldKeepDirs...) {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
		if err := os.WriteFile(filepath.Join(d, "marker.txt"), []byte("x"), 0o644); err != nil {
			t.Fatalf("write marker %s: %v", d, err)
		}
	}
	fileWithPrefix := filepath.Join(baseDir, "havenamp-update-file.txt")
	if err := os.WriteFile(fileWithPrefix, []byte("keep-file"), 0o644); err != nil {
		t.Fatalf("write fileWithPrefix: %v", err)
	}

	removed, err := CleanupStaleStagingDirs(baseDir)
	if err != nil {
		t.Fatalf("CleanupStaleStagingDirs error: %v", err)
	}
	if len(removed) != len(shouldRemove) {
		t.Fatalf("removed = %v, want %d items", removed, len(shouldRemove))
	}

	for _, d := range shouldRemove {
		if _, statErr := os.Stat(d); !os.IsNotExist(statErr) {
			t.Fatalf("expected %s to be deleted, statErr=%v", d, statErr)
		}
	}
	for _, d := range shouldKeepDirs {
		if _, statErr := os.Stat(d); statErr != nil {
			t.Fatalf("unrelated dir %s must NOT be deleted: %v", d, statErr)
		}
	}
	if _, statErr := os.Stat(fileWithPrefix); statErr != nil {
		t.Fatalf("regular file %s must NOT be deleted: %v", fileWithPrefix, statErr)
	}

	validationCases := []struct {
		name    string
		base    string
		target  string
		wantErr bool
	}{
		{name: "valid staging", base: baseDir, target: filepath.Join(baseDir, "havenamp-update-1.6.2-abcd"), wantErr: false},
		{name: "valid backup", base: baseDir, target: filepath.Join(baseDir, "havenamp-backup-1.6.2-abcd"), wantErr: false},
		{name: "relative base", base: "temp", target: filepath.Join("temp", "havenamp-update-1"), wantErr: true},
		{name: "root base", base: filepath.VolumeName(baseDir) + `\`, target: filepath.Join(filepath.VolumeName(baseDir)+`\`, "havenamp-update-1"), wantErr: true},
		{name: "equals base", base: baseDir, target: baseDir, wantErr: true},
		{name: "parent traversal", base: baseDir, target: filepath.Join(baseDir, "..", "havenamp-update-1"), wantErr: true},
		{name: "nested subdir", base: baseDir, target: filepath.Join(baseDir, "havenamp-update-1", "sub"), wantErr: true},
		{name: "wrong prefix", base: baseDir, target: filepath.Join(baseDir, "other-123"), wantErr: true},
		{name: "empty suffix", base: baseDir, target: filepath.Join(baseDir, "havenamp-update-"), wantErr: true},
		{name: "nul byte", base: baseDir, target: filepath.Join(baseDir, "havenamp-update-1\x00"), wantErr: true},
	}

	for _, tc := range validationCases {
		t.Run("validate/"+tc.name, func(t *testing.T) {
			err := ValidateCleanupTarget(tc.base, tc.target)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateCleanupTarget(%q, %q) err=%v, wantErr=%v", tc.base, tc.target, err, tc.wantErr)
			}
		})
	}
}

func TestCheckLatest_PopulatesAssetSizeAndSanitizesReleaseURL(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v1.6.2",
			"name":         "HavenAMP v1.6.2",
			"html_url":     "javascript:alert(1)",
			"body":         "## Changelog\n- Safe preview",
			"published_at": "2026-12-15T00:00:00Z",
			"assets": []map[string]any{
				{
					"name":                 "HavenAMP-v1.6.2-core-windows-amd64.zip",
					"browser_download_url": srv.URL + "/HavenAMP-v1.6.2-core-windows-amd64.zip",
					"size":                 123456,
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient("1.6.1")
	client.ReleaseAPIURL = srv.URL
	client.AllowHTTP = true
	client.AllowedHosts = []string{"127.0.0.1"}

	res, err := client.CheckLatest(context.Background())
	if err != nil {
		t.Fatalf("CheckLatest error: %v", err)
	}
	if res.AssetSize != 123456 {
		t.Fatalf("AssetSize = %d, want 123456", res.AssetSize)
	}
	if res.ReleaseURL != "" {
		t.Fatalf("unsafe ReleaseURL must be cleared, got %q", res.ReleaseURL)
	}
}

func TestWriteUpdateHelperGuardsNullExitCode(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	appDir := t.TempDir()
	stageDir := t.TempDir()
	exePath := filepath.Join(appDir, "HavenAMP.exe")

	scriptPath, _, err := WriteUpdateHelper(workDir, appDir, exePath, stageDir, 12345)
	if err != nil {
		t.Fatalf("WriteUpdateHelper returned unexpected error: %v", err)
	}

	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read generated helper script: %v", err)
	}

	script := string(raw)
	requiredSnippets := []string{
		"$exitCode = $launched.ExitCode",
		"if ($null -ne $exitCode -and $exitCode -ne 0)",
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(script, snippet) {
			t.Errorf("generated update-helper.ps1 missing null-safe exit code guard %q", snippet)
		}
	}
}

func assertValidUpdaterJSONL(t *testing.T, logPath, expectedLastMessage string) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", logPath, err)
	}
	if int64(len(raw)) > MaxUpdaterLogBytes {
		t.Fatalf("log size %d exceeds MaxUpdaterLogBytes %d", len(raw), MaxUpdaterLogBytes)
	}
	trimmed := strings.TrimSuffix(string(raw), "\n")
	if trimmed == "" {
		t.Fatalf("log %s is unexpectedly empty", logPath)
	}
	lines := strings.Split(trimmed, "\n")
	var last transactionLogEntry
	for i, line := range lines {
		var entry transactionLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("line %d is invalid JSON (%q): %v", i, line, err)
		}
		last = entry
	}
	if expectedLastMessage != "" && last.Message != expectedLastMessage {
		t.Fatalf("last entry message = %q, want %q", last.Message, expectedLastMessage)
	}
}

func assertNoTempUpdaterLogFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "updater-log-") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temp log file found: %s", entry.Name())
		}
	}
}

func seedUpdaterLogToSize(t *testing.T, logPath string, minBytes int64) {
	t.Helper()
	sample, err := json.Marshal(transactionLogEntry{
		Time:    "2026-12-16T00:00:00Z",
		Level:   "info",
		Stage:   "seed",
		Message: strings.Repeat("x", 120),
	})
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	line := append(sample, '\n')
	var buf bytes.Buffer
	buf.Grow(int(minBytes) + len(line))
	for int64(buf.Len()) < minBytes {
		buf.Write(line)
	}
	if err := os.WriteFile(logPath, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile seed: %v", err)
	}
}

func TestAppendTransactionLog_BoundsTrimAtomicAndTargetChecks(t *testing.T) {
	t.Run("normal append under limit leaves file removable", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, UpdaterLogFileName)
		if err := AppendTransactionLog(logPath, "info", "init", "first entry"); err != nil {
			t.Fatalf("AppendTransactionLog: %v", err)
		}
		assertValidUpdaterJSONL(t, logPath, "first entry")
		assertNoTempUpdaterLogFiles(t, dir)
		if err := os.Remove(logPath); err != nil {
			t.Fatalf("expected immediate os.Remove to succeed: %v", err)
		}
	})

	t.Run("trims atomically when crossing 512 KB", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, UpdaterLogFileName)
		seedUpdaterLogToSize(t, logPath, MaxUpdaterLogBytes-120)

		latestMsg := "latest-after-512kb-" + strings.Repeat("a", 64)
		if err := AppendTransactionLog(logPath, "info", "rotate", latestMsg); err != nil {
			t.Fatalf("AppendTransactionLog trim: %v", err)
		}
		assertValidUpdaterJSONL(t, logPath, latestMsg)
		assertNoTempUpdaterLogFiles(t, dir)

		info, err := os.Stat(logPath)
		if err != nil {
			t.Fatalf("Stat %s: %v", logPath, err)
		}
		if info.Size() > updaterLogRetainBytes {
			t.Fatalf("trimmed log size %d exceeds retain target %d", info.Size(), updaterLogRetainBytes)
		}
		if err := os.Remove(logPath); err != nil {
			t.Fatalf("expected immediate os.Remove after trim to succeed (no handle leak): %v", err)
		}
	})

	t.Run("trims oversized 1.2 MB initial log", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, UpdaterLogFileName)
		seedUpdaterLogToSize(t, logPath, 1200*1024)

		if err := AppendTransactionLog(logPath, "warn", "oversized", "latest-from-1.2mb"); err != nil {
			t.Fatalf("AppendTransactionLog oversized: %v", err)
		}
		assertValidUpdaterJSONL(t, logPath, "latest-from-1.2mb")
		assertNoTempUpdaterLogFiles(t, dir)
		if err := os.Remove(logPath); err != nil {
			t.Fatalf("expected immediate os.Remove after oversized trim to succeed: %v", err)
		}
	})

	t.Run("rejects directory target", func(t *testing.T) {
		dirTarget := filepath.Join(t.TempDir(), UpdaterLogFileName)
		if err := os.MkdirAll(dirTarget, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := AppendTransactionLog(dirTarget, "info", "test", "msg"); err == nil {
			t.Fatal("expected directory target to be rejected")
		}
	})

	t.Run("rejects symlink target", func(t *testing.T) {
		dir := t.TempDir()
		realFile := filepath.Join(dir, "real.log")
		if err := os.WriteFile(realFile, []byte("original\n"), 0o644); err != nil {
			t.Fatalf("WriteFile realFile: %v", err)
		}
		linkPath := filepath.Join(dir, UpdaterLogFileName)
		if err := os.Symlink(realFile, linkPath); err != nil {
			t.Skipf("symlinks unavailable without privilege on this Windows host: %v", err)
		}
		if err := AppendTransactionLog(linkPath, "info", "test", "msg"); err == nil {
			t.Fatal("expected symlink target to be rejected")
		}
		got, err := os.ReadFile(realFile)
		if err != nil || string(got) != "original\n" {
			t.Fatalf("realFile must remain untouched, got %q (%v)", string(got), err)
		}
	})

	t.Run("concurrent appends across trim threshold stay valid", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, UpdaterLogFileName)
		seedUpdaterLogToSize(t, logPath, MaxUpdaterLogBytes-64)

		var wg sync.WaitGroup
		errCh := make(chan error, 16)
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 4; i++ {
					if err := AppendTransactionLog(logPath, "info", "concurrent", "g"+strconv.Itoa(id)+"-"+strconv.Itoa(i)); err != nil {
						errCh <- err
					}
				}
			}(g)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent AppendTransactionLog error: %v", err)
		}
		assertValidUpdaterJSONL(t, logPath, "")
		assertNoTempUpdaterLogFiles(t, dir)
	})
}
