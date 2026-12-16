//go:build windows

package main

import (
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"havenamp/internal/dbbackup"
)

type stubDBRunner struct {
	handler func(req dbbackup.CommandRequest) error
}

func (s *stubDBRunner) Run(_ context.Context, req dbbackup.CommandRequest) error {
	if req.Stdin != nil {
		_, _ = io.ReadAll(req.Stdin)
	}
	if s.handler != nil {
		return s.handler(req)
	}
	return nil
}

func TestAppDBBackupBindings(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	binDir := filepath.Join(runtimeRoot, "bin", "mysql", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, bin := range []string{"mysql.exe", "mysqldump.exe"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("stub"), 0o755); err != nil {
			t.Fatalf("WriteFile(%s): %v", bin, err)
		}
	}

	running := false
	runner := &stubDBRunner{
		handler: func(req CommandRequestAlias) error {
			base := filepath.Base(req.Binary)
			if base == "mysql.exe" {
				for _, a := range req.Args {
					if a == "SHOW DATABASES;" {
						_, _ = io.WriteString(req.Stdout, "information_schema\nmysql\nperformance_schema\nsys\napp_one\nblog-db\n")
						return nil
					}
					if strings.Contains(a, "information_schema.SCHEMATA") {
						_, _ = io.WriteString(req.Stdout, "app_one\n")
						return nil
					}
				}
				return nil
			}
			if base == "mysqldump.exe" {
				_, _ = io.WriteString(req.Stdout, "CREATE TABLE items (id INT);\n")
				return nil
			}
			return nil
		},
	}

	app.stateMu.Lock()
	app.dbBackupRunningFn = func() bool { return running }
	app.dbBackupMgr = dbbackup.NewManager(dbbackup.Config{
		BinDirs:      []string{binDir},
		SnapshotsDir: filepath.Join(runtimeRoot, "data", "snapshots"),
		TempDir:      filepath.Join(runtimeRoot, "tmp", "dbbackup"),
		Now:          func() time.Time { return time.Date(2026, 12, 16, 11, 30, 0, 0, time.Local) },
		Runner:       runner,
	})
	app.stateMu.Unlock()

	// When DB service is stopped, ListUserDatabases returns empty slice without error,
	// while Create/Restore fail with clear error.
	stoppedDBs, err := app.ListUserDatabases()
	if err != nil {
		t.Fatalf("ListUserDatabases while stopped error = %v", err)
	}
	if len(stoppedDBs) != 0 {
		t.Fatalf("expected 0 DBs while stopped, got %v", stoppedDBs)
	}
	if _, err := app.CreateDatabaseSnapshot("app_one"); err == nil {
		t.Fatalf("CreateDatabaseSnapshot should fail when DB service stopped")
	}

	// Start service.
	running = true
	dbs, err := app.ListUserDatabases()
	if err != nil {
		t.Fatalf("ListUserDatabases failed: %v", err)
	}
	if !slices.Equal(dbs, []string{"app_one", "blog-db"}) {
		t.Fatalf("ListUserDatabases = %v, want [app_one blog-db]", dbs)
	}

	// Create snapshot.
	snap, err := app.CreateDatabaseSnapshot("app_one")
	if err != nil {
		t.Fatalf("CreateDatabaseSnapshot failed: %v", err)
	}
	if snap.FileName != "app_one-20261216-113000.sql.gz" {
		t.Fatalf("unexpected snap FileName: %+v", snap)
	}

	// List snapshots.
	list, err := app.ListDatabaseSnapshots()
	if err != nil {
		t.Fatalf("ListDatabaseSnapshots failed: %v", err)
	}
	if len(list) != 1 || list[0].FileName != snap.FileName {
		t.Fatalf("unexpected ListDatabaseSnapshots: %+v", list)
	}

	// Restore from snapshot (also creates pre-restore backup).
	restoreRes, err := app.RestoreDatabaseFromSnapshot(snap.FileName, "app_one")
	if err != nil {
		t.Fatalf("RestoreDatabaseFromSnapshot failed: %v", err)
	}
	if !restoreRes.Restored || restoreRes.PreRestoreBackup == nil {
		t.Fatalf("unexpected restoreRes: %+v", restoreRes)
	}

	// SelectAndRestoreDatabaseFile: cancel returns Cancelled=true with nil error.
	app.pickDBRestoreFileFn = func(_ context.Context, _ string) (string, error) {
		return "", nil
	}
	cancelRes, err := app.SelectAndRestoreDatabaseFile("app_one")
	if err != nil {
		t.Fatalf("SelectAndRestoreDatabaseFile cancel returned error: %v", err)
	}
	if !cancelRes.Cancelled || cancelRes.Restored {
		t.Fatalf("unexpected cancelRes: %+v", cancelRes)
	}

	// SelectAndRestoreDatabaseFile: valid .sql.gz restores cleanly.
	extGz := filepath.Join(t.TempDir(), "external.sql.gz")
	f, err := os.Create(extGz)
	if err != nil {
		t.Fatalf("Create extGz: %v", err)
	}
	gzW := gzip.NewWriter(f)
	_, _ = gzW.Write([]byte("SELECT 1;\n"))
	_ = gzW.Close()
	_ = f.Close()

	app.pickDBRestoreFileFn = func(_ context.Context, _ string) (string, error) {
		return extGz, nil
	}
	extRes, err := app.SelectAndRestoreDatabaseFile("app_one")
	if err != nil {
		t.Fatalf("SelectAndRestoreDatabaseFile valid failed: %v", err)
	}
	if !extRes.Restored || extRes.SourceFile != "external.sql.gz" {
		t.Fatalf("unexpected extRes: %+v", extRes)
	}

	// Path traversal rejection.
	if err := app.DeleteDatabaseSnapshot("../evil.sql.gz"); err == nil {
		t.Fatalf("DeleteDatabaseSnapshot should reject path traversal")
	}
	if err := app.DeleteDatabaseSnapshot(snap.FileName); err != nil {
		t.Fatalf("DeleteDatabaseSnapshot valid failed: %v", err)
	}
}

type CommandRequestAlias = dbbackup.CommandRequest
