//go:build windows

package dbbackup

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type recordedCall struct {
	Binary           string
	Args             []string
	DefaultsFilePath string
	DefaultsContent  string
	Stdin            string
}

type fakeRunner struct {
	calls   []recordedCall
	handler func(callIdx int, req CommandRequest, defaultsContent string) error
}

func (f *fakeRunner) Run(_ context.Context, req CommandRequest) error {
	var defaultsPath string
	var defaultsContent string
	for _, arg := range req.Args {
		if strings.HasPrefix(arg, "--defaults-extra-file=") {
			defaultsPath = strings.TrimPrefix(arg, "--defaults-extra-file=")
			raw, err := os.ReadFile(defaultsPath)
			if err != nil {
				return err
			}
			defaultsContent = string(raw)
			break
		}
	}

	var stdinStr string
	if req.Stdin != nil {
		b, err := io.ReadAll(req.Stdin)
		if err != nil {
			return err
		}
		stdinStr = string(b)
	}

	idx := len(f.calls)
	f.calls = append(f.calls, recordedCall{
		Binary:           req.Binary,
		Args:             slices.Clone(req.Args),
		DefaultsFilePath: defaultsPath,
		DefaultsContent:  defaultsContent,
		Stdin:            stdinStr,
	})

	if f.handler != nil {
		return f.handler(idx, req, defaultsContent)
	}
	return nil
}

func touchBinaries(t *testing.T, dir string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dir, err)
	}
	for _, name := range names {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}
}

func gunzipFile(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip.NewReader(%s): %v", path, err)
	}
	defer func() { _ = gz.Close() }()

	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("ReadAll(%s): %v", path, err)
	}
	return string(raw)
}

func TestValidateDatabaseName(t *testing.T) {
	cases := []struct {
		name    string
		wantErr bool
	}{
		{name: "laravel_app", wantErr: false},
		{name: "my-app$01", wantErr: false},
		{name: "A1_b2-c3", wantErr: false},
		{name: "", wantErr: true},
		{name: " laravel_app", wantErr: true},
		{name: "laravel_app ", wantErr: true},
		{name: "mysql", wantErr: true},
		{name: "MYSQL", wantErr: true},
		{name: "sys", wantErr: true},
		{name: "information_schema", wantErr: true},
		{name: "performance_schema", wantErr: true},
		{name: "db; DROP DATABASE x", wantErr: true},
		{name: "db name", wantErr: true},
		{name: "`quoted`", wantErr: true},
		{name: "../escape", wantErr: true},
		{name: strings.Repeat("a", 65), wantErr: true},
	}

	for _, tc := range cases {
		err := ValidateDatabaseName(tc.name)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ValidateDatabaseName(%q) err=%v, wantErr=%v", tc.name, err, tc.wantErr)
		}
	}
}

func TestValidateSnapshotFileNameAndPathTraversal(t *testing.T) {
	cases := []struct {
		fileName string
		wantErr  bool
	}{
		{fileName: "app-20261216-110000.sql.gz", wantErr: false},
		{fileName: "my-app-pre-restore-20261216-110000.sql.gz", wantErr: false},
		{fileName: "", wantErr: true},
		{fileName: ".sql.gz", wantErr: true},
		{fileName: "app.sql", wantErr: true},
		{fileName: "../secret.sql.gz", wantErr: true},
		{fileName: `..\secret.sql.gz`, wantErr: true},
		{fileName: "sub/app-20261216-110000.sql.gz", wantErr: true},
		{fileName: `sub\app-20261216-110000.sql.gz`, wantErr: true},
		{fileName: `C:\app-20261216-110000.sql.gz`, wantErr: true},
		{fileName: "app\x00.sql.gz", wantErr: true},
	}

	mgr := NewManager(Config{
		BinDirs:      []string{t.TempDir()},
		SnapshotsDir: filepath.Join(t.TempDir(), "snapshots"),
	})

	for _, tc := range cases {
		err := ValidateSnapshotFileName(tc.fileName)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ValidateSnapshotFileName(%q) err=%v, wantErr=%v", tc.fileName, err, tc.wantErr)
		}
		if tc.wantErr {
			if _, rErr := mgr.RestoreFromSnapshot(context.Background(), tc.fileName, "app_db"); rErr == nil {
				t.Fatalf("RestoreFromSnapshot(%q) should fail", tc.fileName)
			}
			if dErr := mgr.DeleteSnapshot(tc.fileName); dErr == nil {
				t.Fatalf("DeleteSnapshot(%q) should fail", tc.fileName)
			}
		}
	}
}

func TestResolveBinaries(t *testing.T) {
	root := t.TempDir()
	mysqlBin := filepath.Join(root, "mysql", "bin")
	mariaBin := filepath.Join(root, "mariadb", "bin")
	touchBinaries(t, mysqlBin, "mysql.exe", "mysqldump.exe")
	touchBinaries(t, mariaBin, "mariadb.exe", "mariadb-dump.exe")

	mgrPreferMaria := NewManager(Config{
		BinDirs: []string{mysqlBin, mariaBin},
	})
	dumpBin, err := mgrPreferMaria.ResolveDumpBinary()
	if err != nil || filepath.Base(dumpBin) != "mariadb-dump.exe" {
		t.Fatalf("ResolveDumpBinary = %q, err=%v; want mariadb-dump.exe", dumpBin, err)
	}
	clientBin, err := mgrPreferMaria.ResolveClientBinary()
	if err != nil || filepath.Base(clientBin) != "mariadb.exe" {
		t.Fatalf("ResolveClientBinary = %q, err=%v; want mariadb.exe", clientBin, err)
	}

	mgrMySQLOnly := NewManager(Config{
		BinDirs: []string{filepath.Join(root, "mysql")},
	})
	dumpBin, err = mgrMySQLOnly.ResolveDumpBinary()
	if err != nil || filepath.Base(dumpBin) != "mysqldump.exe" {
		t.Fatalf("ResolveDumpBinary fallback = %q, err=%v; want mysqldump.exe", dumpBin, err)
	}
	clientBin, err = mgrMySQLOnly.ResolveClientBinary()
	if err != nil || filepath.Base(clientBin) != "mysql.exe" {
		t.Fatalf("ResolveClientBinary fallback = %q, err=%v; want mysql.exe", clientBin, err)
	}

	mgrMissing := NewManager(Config{BinDirs: []string{t.TempDir()}})
	if _, err := mgrMissing.ResolveDumpBinary(); err == nil {
		t.Fatalf("expected error when dump binary missing")
	}
	if _, err := mgrMissing.ResolveClientBinary(); err == nil {
		t.Fatalf("expected error when client binary missing")
	}
}

func TestCreateSnapshotAtomicAndCleanup(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mysqldump.exe", "mysql.exe")

	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	tempDir := filepath.Join(t.TempDir(), "tmp")
	fixedTime := time.Date(2026, 12, 16, 11, 14, 15, 0, time.Local)

	runner := &fakeRunner{
		handler: func(_ int, req CommandRequest, _ string) error {
			_, err := io.WriteString(req.Stdout, "CREATE TABLE t1 (id INT);\nINSERT INTO t1 VALUES (1);\n")
			return err
		},
	}

	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Host:         "127.0.0.1",
		Port:         3307,
		User:         "root",
		Password:     "s3cr3t\"pass",
		Now:          func() time.Time { return fixedTime },
		Runner:       runner,
	})

	info, err := mgr.CreateSnapshot(context.Background(), "app_db")
	if err != nil {
		t.Fatalf("CreateSnapshot failed: %v", err)
	}
	if info.FileName != "app_db-20261216-111415.sql.gz" || info.Kind != KindManual || info.DBName != "app_db" {
		t.Fatalf("unexpected SnapshotInfo: %+v", info)
	}

	archivePath := filepath.Join(snapshotsDir, info.FileName)
	gotSQL := gunzipFile(t, archivePath)
	if !strings.Contains(gotSQL, "CREATE TABLE t1") {
		t.Fatalf("unexpected gunzipped SQL: %q", gotSQL)
	}

	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(runner.calls))
	}
	call := runner.calls[0]
	if !strings.HasPrefix(call.Args[0], "--defaults-extra-file=") {
		t.Fatalf("Args[0] = %q, want --defaults-extra-file=...", call.Args[0])
	}
	for _, flag := range []string{"--single-transaction", "--routines", "--triggers", "--events", "--hex-blob"} {
		if !slices.Contains(call.Args, flag) {
			t.Fatalf("missing required dump flag %q in %v", flag, call.Args)
		}
	}
	for _, arg := range call.Args {
		if strings.Contains(arg, "s3cr3t") {
			t.Fatalf("password leaked into CLI arg %q", arg)
		}
	}
	if !strings.Contains(call.DefaultsContent, `password="s3cr3t\"pass"`) {
		t.Fatalf("defaults file missing escaped password: %q", call.DefaultsContent)
	}
	if _, err := os.Stat(call.DefaultsFilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("defaults-extra-file %q was not cleaned up", call.DefaultsFilePath)
	}
	if _, err := os.Stat(archivePath + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary file should not remain after rename")
	}

	// Failure path: dump fails -> .tmp removed, no .sql.gz created, defaults file removed.
	failRunner := &fakeRunner{
		handler: func(_ int, req CommandRequest, _ string) error {
			_, _ = io.WriteString(req.Stdout, "PARTIAL")
			_, _ = io.WriteString(req.Stderr, "mysqldump: access denied")
			return errors.New("exit status 2")
		},
	}
	mgrFail := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Password:     "s3cr3t",
		Now:          func() time.Time { return fixedTime.Add(10 * time.Second) },
		Runner:       failRunner,
	})
	if _, err := mgrFail.CreateSnapshot(context.Background(), "app_db"); err == nil {
		t.Fatalf("expected CreateSnapshot failure")
	}
	entries, err := os.ReadDir(snapshotsDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("stale .tmp file left behind: %s", e.Name())
		}
	}
	if len(entries) != 1 {
		t.Fatalf("expected only original valid snapshot, got %d files", len(entries))
	}
	if _, err := os.Stat(failRunner.calls[0].DefaultsFilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("defaults-extra-file not removed on failure")
	}
}

func TestRestorePreRestoreGuardAndAbortOnBackupFailure(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mariadb.exe", "mariadb-dump.exe")

	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	tempDir := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	// Create an existing snapshot to restore from.
	srcName := "app-db-20261216-100000.sql.gz"
	srcPath := filepath.Join(snapshotsDir, srcName)
	var gzBuf bytes.Buffer
	gzW := gzip.NewWriter(&gzBuf)
	_, _ = gzW.Write([]byte("INSERT INTO users VALUES (42);\n"))
	_ = gzW.Close()
	if err := os.WriteFile(srcPath, gzBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile src snapshot: %v", err)
	}

	// Case 1: Existing DB -> pre-restore backup fails -> MUST abort before CREATE DATABASE / restore.
	abortRunner := &fakeRunner{
		handler: func(_ int, req CommandRequest, _ string) error {
			base := filepath.Base(req.Binary)
			if base == "mariadb.exe" && slices.Contains(req.Args, "-e") {
				for _, a := range req.Args {
					if strings.Contains(a, "information_schema.SCHEMATA") {
						_, _ = io.WriteString(req.Stdout, "app-db\n")
						return nil
					}
					if strings.Contains(a, "CREATE DATABASE") {
						t.Fatalf("CREATE DATABASE must not run when pre-restore backup fails")
					}
				}
			}
			if base == "mariadb-dump.exe" {
				_, _ = io.WriteString(req.Stderr, "disk full")
				return errors.New("dump failed")
			}
			t.Fatalf("unexpected command after pre-restore failure: %s %v", base, req.Args)
			return nil
		},
	}

	mgrAbort := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Password:     "pw",
		Now:          func() time.Time { return time.Date(2026, 12, 16, 11, 20, 0, 0, time.Local) },
		Runner:       abortRunner,
	})
	if _, err := mgrAbort.RestoreFromSnapshot(context.Background(), srcName, "app-db"); err == nil {
		t.Fatalf("expected restore to abort when pre-restore backup fails")
	}
	if len(abortRunner.calls) != 2 {
		t.Fatalf("expected only schema check + failed dump (2 calls), got %d", len(abortRunner.calls))
	}
	for _, c := range abortRunner.calls {
		if _, err := os.Stat(c.DefaultsFilePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("defaults file leaked: %s", c.DefaultsFilePath)
		}
	}

	// Case 2: Existing DB -> pre-restore succeeds -> CREATE DATABASE IF NOT EXISTS -> restore SQL stdin.
	var steps []string
	var restoredStdin string
	okRunner := &fakeRunner{
		handler: func(_ int, req CommandRequest, _ string) error {
			base := filepath.Base(req.Binary)
			// Verify MariaDB binaries do NOT receive --ssl-mode=DISABLED
			if slices.Contains(req.Args, "--ssl-mode=DISABLED") {
				t.Fatalf("MariaDB binary %s must not receive --ssl-mode=DISABLED", base)
			}
			if base == "mariadb.exe" {
				for _, a := range req.Args {
					if strings.Contains(a, "information_schema.SCHEMATA") {
						steps = append(steps, "check-exists")
						_, _ = io.WriteString(req.Stdout, "app-db\n")
						return nil
					}
					if strings.Contains(a, "CREATE DATABASE IF NOT EXISTS") {
						steps = append(steps, "create-db")
						return nil
					}
				}
				steps = append(steps, "restore")
				return nil
			}
			if base == "mariadb-dump.exe" {
				steps = append(steps, "pre-restore-dump")
				_, _ = io.WriteString(req.Stdout, "-- pre-restore backup\n")
				return nil
			}
			return nil
		},
	}

	mgrOK := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Password:     "pw",
		Now:          func() time.Time { return time.Date(2026, 12, 16, 11, 25, 0, 0, time.Local) },
		Runner:       okRunner,
	})
	res, err := mgrOK.RestoreFromSnapshot(context.Background(), srcName, "app-db")
	if err != nil {
		t.Fatalf("RestoreFromSnapshot failed: %v", err)
	}
	if !res.Restored || res.Cancelled || res.CreatedTargetDB {
		t.Fatalf("unexpected RestoreResult: %+v", res)
	}
	if res.PreRestoreBackup == nil || res.PreRestoreBackup.Kind != KindPreRestore {
		t.Fatalf("expected PreRestoreBackup metadata, got %+v", res.PreRestoreBackup)
	}
	wantSteps := []string{"check-exists", "pre-restore-dump", "create-db", "restore"}
	if !slices.Equal(steps, wantSteps) {
		t.Fatalf("step order = %v, want %v", steps, wantSteps)
	}
	restoredStdin = okRunner.calls[3].Stdin
	if restoredStdin != "INSERT INTO users VALUES (42);\n" {
		t.Fatalf("unexpected stdin streamed to restore: %q", restoredStdin)
	}
	if preSQL := gunzipFile(t, filepath.Join(snapshotsDir, res.PreRestoreBackup.FileName)); preSQL != "-- pre-restore backup\n" {
		t.Fatalf("unexpected pre-restore backup content: %q", preSQL)
	}
	for _, c := range okRunner.calls {
		if _, err := os.Stat(c.DefaultsFilePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("defaults file leaked: %s", c.DefaultsFilePath)
		}
	}

	// Case 3: Target DB does not exist yet -> skips pre-restore, creates DB, restores.
	var freshSteps []string
	freshRunner := &fakeRunner{
		handler: func(_ int, req CommandRequest, _ string) error {
			if filepath.Base(req.Binary) == "mariadb-dump.exe" {
				t.Fatalf("pre-restore dump should be skipped for brand new DB")
			}
			for _, a := range req.Args {
				if strings.Contains(a, "information_schema.SCHEMATA") {
					freshSteps = append(freshSteps, "check-exists")
					return nil
				}
				if strings.Contains(a, "CREATE DATABASE IF NOT EXISTS") {
					freshSteps = append(freshSteps, "create-db")
					return nil
				}
			}
			freshSteps = append(freshSteps, "restore")
			return nil
		},
	}
	mgrFresh := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Runner:       freshRunner,
	})
	freshRes, err := mgrFresh.RestoreFromSnapshot(context.Background(), srcName, "fresh_db")
	if err != nil {
		t.Fatalf("fresh RestoreFromSnapshot failed: %v", err)
	}
	if !freshRes.CreatedTargetDB || freshRes.PreRestoreBackup != nil {
		t.Fatalf("unexpected fresh RestoreResult: %+v", freshRes)
	}
	if !slices.Equal(freshSteps, []string{"check-exists", "create-db", "restore"}) {
		t.Fatalf("fresh steps = %v", freshSteps)
	}
}

func TestRestorePlainSQLAndGzipSQLValidation(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mysql.exe", "mysqldump.exe")
	extDir := t.TempDir()

	plainSQL := filepath.Join(extDir, "dump.sql")
	if err := os.WriteFile(plainSQL, []byte("CREATE TABLE plain_ok (id INT);\n"), 0o644); err != nil {
		t.Fatalf("WriteFile plain.sql: %v", err)
	}

	emptySQL := filepath.Join(extDir, "empty.sql")
	if err := os.WriteFile(emptySQL, []byte{}, 0o644); err != nil {
		t.Fatalf("WriteFile empty.sql: %v", err)
	}

	fakeGz := filepath.Join(extDir, "bad.sql.gz")
	if err := os.WriteFile(fakeGz, []byte("not-a-gzip-stream"), 0o644); err != nil {
		t.Fatalf("WriteFile bad.sql.gz: %v", err)
	}

	wrongExt := filepath.Join(extDir, "notes.txt")
	if err := os.WriteFile(wrongExt, []byte("SELECT 1;"), 0o644); err != nil {
		t.Fatalf("WriteFile notes.txt: %v", err)
	}

	runner := &fakeRunner{}
	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: filepath.Join(t.TempDir(), "snapshots"),
		TempDir:      filepath.Join(t.TempDir(), "tmp"),
		Password:     "topsecret",
		Runner:       runner,
	})

	for _, bad := range []string{"", `\\server\share\a.sql`, extDir, emptySQL, fakeGz, wrongExt} {
		if _, err := mgr.RestoreFromExternalFile(context.Background(), bad, "new_db"); err == nil {
			t.Fatalf("expected RestoreFromExternalFile(%q) to fail", bad)
		}
	}

	res, err := mgr.RestoreFromExternalFile(context.Background(), plainSQL, "new_db")
	if err != nil {
		t.Fatalf("RestoreFromExternalFile(plain.sql) failed: %v", err)
	}
	if !res.Restored || res.SourceFile != "dump.sql" {
		t.Fatalf("unexpected RestoreResult: %+v", res)
	}
	last := runner.calls[len(runner.calls)-1]
	if last.Stdin != "CREATE TABLE plain_ok (id INT);\n" {
		t.Fatalf("unexpected plain SQL stdin: %q", last.Stdin)
	}
	for _, c := range runner.calls {
		if _, err := os.Stat(c.DefaultsFilePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("defaults file leaked: %s", c.DefaultsFilePath)
		}
	}
}

func TestListAndDeleteSnapshots(t *testing.T) {
	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	files := map[string]string{
		"my-app-20261216-090000.sql.gz":             "a",
		"my-app-pre-restore-20261216-100000.sql.gz": "bb",
		"other_db-20261216-110000.sql.gz":           "ccc",
		"in-progress.sql.gz.tmp":                    "ignored",
		"readme.txt":                                "ignored",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(snapshotsDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
	}

	mgr := NewManager(Config{
		BinDirs:      []string{t.TempDir()},
		SnapshotsDir: snapshotsDir,
	})

	list, err := mgr.ListSnapshots()
	if err != nil {
		t.Fatalf("ListSnapshots: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("len(list) = %d, want 3 (%+v)", len(list), list)
	}
	if list[0].FileName != "other_db-20261216-110000.sql.gz" || list[0].Kind != KindManual || list[0].SizeBytes != 3 {
		t.Fatalf("list[0] = %+v", list[0])
	}
	if list[1].FileName != "my-app-pre-restore-20261216-100000.sql.gz" || list[1].DBName != "my-app" || list[1].Kind != KindPreRestore {
		t.Fatalf("list[1] = %+v", list[1])
	}
	if list[2].FileName != "my-app-20261216-090000.sql.gz" || list[2].DBName != "my-app" || list[2].Kind != KindManual {
		t.Fatalf("list[2] = %+v", list[2])
	}

	if err := mgr.DeleteSnapshot("my-app-20261216-090000.sql.gz"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	after, err := mgr.ListSnapshots()
	if err != nil {
		t.Fatalf("ListSnapshots after delete: %v", err)
	}
	if len(after) != 2 {
		t.Fatalf("len(after) = %d, want 2", len(after))
	}
}

func writeGzipSnapshot(t *testing.T, path, sql string) {
	t.Helper()
	var gzBuf bytes.Buffer
	gzW := gzip.NewWriter(&gzBuf)
	if _, err := gzW.Write([]byte(sql)); err != nil {
		t.Fatalf("gzip Write(%s): %v", path, err)
	}
	if err := gzW.Close(); err != nil {
		t.Fatalf("gzip Close(%s): %v", path, err)
	}
	if err := os.WriteFile(path, gzBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func newRestoreStubRunner(failRestore bool) *fakeRunner {
	return &fakeRunner{
		handler: func(_ int, req CommandRequest, _ string) error {
			base := filepath.Base(req.Binary)
			if base == "mariadb-dump.exe" || base == "mysqldump.exe" {
				_, err := io.WriteString(req.Stdout, "-- pre-restore backup\n")
				return err
			}
			for _, a := range req.Args {
				if strings.Contains(a, "information_schema.SCHEMATA") {
					_, err := io.WriteString(req.Stdout, "app_db\n")
					return err
				}
				if strings.Contains(a, "CREATE DATABASE") {
					return nil
				}
			}
			if failRestore {
				_, _ = io.WriteString(req.Stderr, "simulated SQL failure")
				return errors.New("exit status 1")
			}
			return nil
		},
	}
}

func TestRestoreAutoPrunesPreRestoreSnapshots(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mariadb.exe", "mariadb-dump.exe")

	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	tempDir := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	srcName := "app_db-20261216-010000.sql.gz"
	writeGzipSnapshot(t, filepath.Join(snapshotsDir, srcName), "SELECT 1;\n")
	otherPre := "other_db-pre-restore-20261216-010000.sql.gz"
	writeGzipSnapshot(t, filepath.Join(snapshotsDir, otherPre), "SELECT 2;\n")
	tmpFile := "app_db-pre-restore-20261216-000000.sql.gz.tmp"
	if err := os.WriteFile(filepath.Join(snapshotsDir, tmpFile), []byte("tmp"), 0o644); err != nil {
		t.Fatalf("WriteFile tmp: %v", err)
	}
	fakeDir := "app_db-pre-restore-20261216-000001.sql.gz"
	if err := os.MkdirAll(filepath.Join(snapshotsDir, fakeDir), 0o755); err != nil {
		t.Fatalf("MkdirAll fakeDir: %v", err)
	}

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)
	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Now:          func() time.Time { return now },
		Runner:       newRestoreStubRunner(false),
	})

	createdPre := make([]string, 0, 7)
	for i := 0; i < 7; i++ {
		res, err := mgr.RestoreFromSnapshot(context.Background(), srcName, "app_db")
		if err != nil {
			t.Fatalf("restore #%d failed: %v", i+1, err)
		}
		if res.PreRestoreBackup == nil {
			t.Fatalf("restore #%d missing PreRestoreBackup", i+1)
		}
		createdPre = append(createdPre, res.PreRestoreBackup.FileName)
		now = now.Add(time.Minute)
	}

	for _, deleted := range createdPre[:2] {
		if _, err := os.Stat(filepath.Join(snapshotsDir, deleted)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("oldest pre-restore %s should be pruned, stat err=%v", deleted, err)
		}
	}
	for _, kept := range createdPre[2:] {
		if _, err := os.Stat(filepath.Join(snapshotsDir, kept)); err != nil {
			t.Fatalf("newest pre-restore %s should be kept: %v", kept, err)
		}
	}
	for _, preserved := range []string{srcName, otherPre, tmpFile, fakeDir} {
		if _, err := os.Stat(filepath.Join(snapshotsDir, preserved)); err != nil {
			t.Fatalf("preserved entry %s missing: %v", preserved, err)
		}
	}
}

func TestRestoreFromOldestPreRestoreSnapshotSucceeds(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mariadb.exe", "mariadb-dump.exe")

	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	oldest := "app_db-pre-restore-20261216-010000.sql.gz"
	secondOldest := "app_db-pre-restore-20261216-020000.sql.gz"
	writeGzipSnapshot(t, filepath.Join(snapshotsDir, oldest), "-- restore-from-oldest\n")
	for _, name := range []string{
		secondOldest,
		"app_db-pre-restore-20261216-030000.sql.gz",
		"app_db-pre-restore-20261216-040000.sql.gz",
		"app_db-pre-restore-20261216-050000.sql.gz",
		"app_db-pre-restore-20261216-060000.sql.gz",
	} {
		writeGzipSnapshot(t, filepath.Join(snapshotsDir, name), "-- other\n")
	}

	runner := newRestoreStubRunner(false)
	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      t.TempDir(),
		Now:          func() time.Time { return time.Date(2026, 12, 16, 7, 0, 0, 0, time.Local) },
		Runner:       runner,
	})

	res, err := mgr.RestoreFromSnapshot(context.Background(), oldest, "app_db")
	if err != nil {
		t.Fatalf("RestoreFromSnapshot(oldest) failed: %v", err)
	}
	if !res.Restored {
		t.Fatalf("expected Restored=true, got %+v", res)
	}
	if lastCall := runner.calls[len(runner.calls)-1]; lastCall.Stdin != "-- restore-from-oldest\n" {
		t.Fatalf("unexpected stdin = %q", lastCall.Stdin)
	}
	if _, err := os.Stat(filepath.Join(snapshotsDir, oldest)); err != nil {
		t.Fatalf("excludeFile source %s should not be removed during its own restore: %v", oldest, err)
	}
	if _, err := os.Stat(filepath.Join(snapshotsDir, secondOldest)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("excess non-source %s should be pruned, err=%v", secondOldest, err)
	}
}

func TestRestoreFailureDoesNotPruneExistingPreRestoreSnapshots(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mariadb.exe", "mariadb-dump.exe")

	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	srcName := "app_db-20261216-000500.sql.gz"
	writeGzipSnapshot(t, filepath.Join(snapshotsDir, srcName), "SELECT 1;\n")

	existing := []string{
		"app_db-pre-restore-20261216-010000.sql.gz",
		"app_db-pre-restore-20261216-020000.sql.gz",
		"app_db-pre-restore-20261216-030000.sql.gz",
		"app_db-pre-restore-20261216-040000.sql.gz",
		"app_db-pre-restore-20261216-050000.sql.gz",
		"app_db-pre-restore-20261216-060000.sql.gz",
	}
	for _, name := range existing {
		writeGzipSnapshot(t, filepath.Join(snapshotsDir, name), "-- keep\n")
	}

	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      t.TempDir(),
		Now:          func() time.Time { return time.Date(2026, 12, 16, 7, 0, 0, 0, time.Local) },
		Runner:       newRestoreStubRunner(true),
	})

	if _, err := mgr.RestoreFromSnapshot(context.Background(), srcName, "app_db"); err == nil {
		t.Fatalf("expected RestoreFromSnapshot failure")
	}

	for _, name := range existing {
		if _, err := os.Stat(filepath.Join(snapshotsDir, name)); err != nil {
			t.Fatalf("existing pre-restore %s must remain after failed restore: %v", name, err)
		}
	}
	newPre := "app_db-pre-restore-20261216-070000.sql.gz"
	if _, err := os.Stat(filepath.Join(snapshotsDir, newPre)); err != nil {
		t.Fatalf("newly created pre-restore %s must remain after failed restore: %v", newPre, err)
	}
}

func TestPrunePreRestoreSnapshotsSymlinkAndRemoveErrorNonFatal(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	touchBinaries(t, binDir, "mariadb.exe", "mariadb-dump.exe")

	snapshotsDir := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	srcName := "app_db-20261216-000500.sql.gz"
	writeGzipSnapshot(t, filepath.Join(snapshotsDir, srcName), "SELECT 1;\n")

	lockedName := "app_db-pre-restore-20261216-010000.sql.gz"
	prunedName := "app_db-pre-restore-20261216-020000.sql.gz"
	for _, name := range []string{
		lockedName,
		prunedName,
		"app_db-pre-restore-20261216-030000.sql.gz",
		"app_db-pre-restore-20261216-040000.sql.gz",
		"app_db-pre-restore-20261216-050000.sql.gz",
		"app_db-pre-restore-20261216-060000.sql.gz",
	} {
		writeGzipSnapshot(t, filepath.Join(snapshotsDir, name), "-- old\n")
	}

	// Keep oldest file open on Windows so os.Remove returns sharing violation.
	lockedFile, err := os.OpenFile(filepath.Join(snapshotsDir, lockedName), os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("OpenFile locked: %v", err)
	}
	lockedClosed := false
	defer func() {
		if !lockedClosed {
			_ = lockedFile.Close()
		}
	}()

	extTarget := filepath.Join(t.TempDir(), "outside.sql.gz")
	if err := os.WriteFile(extTarget, []byte("outside"), 0o644); err != nil {
		t.Fatalf("WriteFile extTarget: %v", err)
	}
	symlinkName := "app_db-pre-restore-20261216-005000.sql.gz"
	symlinkPath := filepath.Join(snapshotsDir, symlinkName)
	symlinkCreated := os.Symlink(extTarget, symlinkPath) == nil

	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      t.TempDir(),
		Now:          func() time.Time { return time.Date(2026, 12, 16, 7, 0, 0, 0, time.Local) },
		Runner:       newRestoreStubRunner(false),
	})

	res, err := mgr.RestoreFromSnapshot(context.Background(), srcName, "app_db")
	if err != nil {
		t.Fatalf("RestoreFromSnapshot must not fail when prune hits locked/error file: %v", err)
	}
	if !res.Restored {
		t.Fatalf("expected Restored=true, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(snapshotsDir, prunedName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlocked excess snapshot %s should be pruned, err=%v", prunedName, err)
	}
	if symlinkCreated {
		if _, err := os.Lstat(symlinkPath); err != nil {
			t.Fatalf("symlink %s should be skipped by prune: %v", symlinkName, err)
		}
		if _, err := os.Stat(extTarget); err != nil {
			t.Fatalf("symlink target %s must remain untouched: %v", extTarget, err)
		}
	}

	_ = lockedFile.Close()
	lockedClosed = true
	mgr.opMu.Lock()
	pruneErr := mgr.prunePreRestoreSnapshotsLocked("app_db", maxPreRestoreSnapshotsPerDB, "")
	mgr.opMu.Unlock()
	if pruneErr != nil {
		t.Fatalf("prunePreRestoreSnapshotsLocked after unlock failed: %v", pruneErr)
	}
	if _, err := os.Stat(filepath.Join(snapshotsDir, lockedName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previously locked snapshot %s should now be pruned, err=%v", lockedName, err)
	}
}

type benchRunner struct {
	handler func(req CommandRequest) error
}

func (r benchRunner) Run(_ context.Context, req CommandRequest) error {
	return r.handler(req)
}

func build4MBSQLPayload() []byte {
	line := []byte("INSERT INTO items (id, name, payload) VALUES (1, 'havenamp-benchmark', '0123456789abcdef0123456789abcdef0123456789abcdef');\n")
	target := 4 * 1024 * 1024
	buf := make([]byte, 0, target+len(line))
	for len(buf) < target {
		buf = append(buf, line...)
	}
	return buf[:target]
}

func BenchmarkCreateSnapshot4MB(b *testing.B) {
	binDir := filepath.Join(b.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"mysqldump.exe", "mysql.exe"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("stub"), 0o755); err != nil {
			b.Fatalf("WriteFile: %v", err)
		}
	}
	snapshotsDir := filepath.Join(b.TempDir(), "snapshots")
	tempDir := filepath.Join(b.TempDir(), "tmp")
	sqlPayload := build4MBSQLPayload()
	fixedNow := time.Date(2026, 12, 16, 11, 14, 15, 0, time.Local)

	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Password:     "bench-secret",
		Now:          func() time.Time { return fixedNow },
		Runner: benchRunner{
			handler: func(req CommandRequest) error {
				_, err := req.Stdout.Write(sqlPayload)
				return err
			},
		},
	})

	b.ReportAllocs()
	b.SetBytes(int64(len(sqlPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		info, err := mgr.CreateSnapshot(context.Background(), "app_db")
		if err != nil {
			b.Fatalf("CreateSnapshot: %v", err)
		}
		b.StopTimer()
		_ = os.Remove(filepath.Join(snapshotsDir, info.FileName))
		b.StartTimer()
	}
}

func BenchmarkRestoreFromSnapshot4MB(b *testing.B) {
	binDir := filepath.Join(b.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"mariadb.exe", "mariadb-dump.exe"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("stub"), 0o755); err != nil {
			b.Fatalf("WriteFile: %v", err)
		}
	}
	snapshotsDir := filepath.Join(b.TempDir(), "snapshots")
	tempDir := filepath.Join(b.TempDir(), "tmp")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}

	sqlPayload := build4MBSQLPayload()
	preRestorePayload := sqlPayload[:512*1024]
	srcName := "app_db-20261216-100000.sql.gz"
	srcPath := filepath.Join(snapshotsDir, srcName)
	var gzBuf bytes.Buffer
	gzW := gzip.NewWriter(&gzBuf)
	if _, err := gzW.Write(sqlPayload); err != nil {
		b.Fatalf("gzip Write: %v", err)
	}
	if err := gzW.Close(); err != nil {
		b.Fatalf("gzip Close: %v", err)
	}
	if err := os.WriteFile(srcPath, gzBuf.Bytes(), 0o644); err != nil {
		b.Fatalf("WriteFile src: %v", err)
	}

	fixedNow := time.Date(2026, 12, 16, 11, 25, 0, 0, time.Local)
	mgr := NewManager(Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: snapshotsDir,
		TempDir:      tempDir,
		Password:     "bench-secret",
		Now:          func() time.Time { return fixedNow },
		Runner: benchRunner{
			handler: func(req CommandRequest) error {
				base := filepath.Base(req.Binary)
				if base == "mariadb-dump.exe" {
					_, err := req.Stdout.Write(preRestorePayload)
					return err
				}
				for _, a := range req.Args {
					if strings.Contains(a, "information_schema.SCHEMATA") {
						_, err := io.WriteString(req.Stdout, "app_db\n")
						return err
					}
					if strings.Contains(a, "CREATE DATABASE") {
						return nil
					}
				}
				if req.Stdin != nil {
					_, err := io.Copy(io.Discard, req.Stdin)
					return err
				}
				return nil
			},
		},
	})

	b.ReportAllocs()
	b.SetBytes(int64(len(sqlPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := mgr.RestoreFromSnapshot(context.Background(), srcName, "app_db")
		if err != nil {
			b.Fatalf("RestoreFromSnapshot: %v", err)
		}
		b.StopTimer()
		if res.PreRestoreBackup != nil {
			_ = os.Remove(filepath.Join(snapshotsDir, res.PreRestoreBackup.FileName))
		}
		b.StartTimer()
	}
}

func BenchmarkListSnapshots100(b *testing.B) {
	snapshotsDir := filepath.Join(b.TempDir(), "snapshots")
	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	for i := 0; i < 100; i++ {
		ts := base.Add(time.Duration(i) * time.Minute).Format("20060102-150405")
		name := "app_db-" + ts + ".sql.gz"
		if err := os.WriteFile(filepath.Join(snapshotsDir, name), []byte("gz"), 0o644); err != nil {
			b.Fatalf("WriteFile: %v", err)
		}
	}

	mgr := NewManager(Config{
		BinDirs:      []string{b.TempDir()},
		SnapshotsDir: snapshotsDir,
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		items, err := mgr.ListSnapshots()
		if err != nil || len(items) != 100 {
			b.Fatalf("ListSnapshots = (%d, %v)", len(items), err)
		}
	}
}
