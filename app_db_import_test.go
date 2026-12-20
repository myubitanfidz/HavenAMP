//go:build windows

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"havenamp/internal/drivers"
)

type stubSQLImportRunner struct {
	fn func(ctx context.Context, req drivers.SQLImportCommand) error
}

func (s stubSQLImportRunner) Run(ctx context.Context, req drivers.SQLImportCommand) error {
	return s.fn(ctx, req)
}

func newDBImportTestApp(t *testing.T) (*App, string) {
	t.Helper()
	root := t.TempDir()
	app := newAppWithRuntimeRoot(root)
	app.ctx = context.Background()
	app.mysqlRunningFn = func(s appSnapshot) bool { return true }
	sqlPath := filepath.Join(root, "dump.sql")
	if err := os.WriteFile(sqlPath, []byte("SELECT 1;\nSELECT 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return app, sqlPath
}

func TestPickSQLDumpFile(t *testing.T) {
	app, sqlPath := newDBImportTestApp(t)

	// Guard against concurrent open dialog.
	app.sqlDialogOpen.Store(true)
	if res := app.PickSQLDumpFile(); res.Success || res.Message == "" {
		t.Fatalf("expected busy guard error, got %+v", res)
	}
	app.sqlDialogOpen.Store(false)

	// Empty cancel returns Success: false, Message: "".
	app.pickSQLFileFn = func(ctx context.Context) (string, error) { return "", nil }
	if res := app.PickSQLDumpFile(); res.Success || res.Message != "" {
		t.Fatalf("expected quiet cancel, got %+v", res)
	}

	// Invalid extension rejected.
	bad := filepath.Join(app.runtimeRoot, "bad.txt")
	_ = os.WriteFile(bad, []byte("x"), 0o644)
	app.pickSQLFileFn = func(ctx context.Context) (string, error) { return bad, nil }
	if res := app.PickSQLDumpFile(); res.Success || res.Message == "" {
		t.Fatalf("expected invalid extension error, got %+v", res)
	}

	// Valid .sql returned in Data.
	app.pickSQLFileFn = func(ctx context.Context) (string, error) { return sqlPath, nil }
	res := app.PickSQLDumpFile()
	if !res.Success || res.Data != filepath.Clean(sqlPath) {
		t.Fatalf("unexpected pick result: %+v", res)
	}
}

func TestImportDatabaseSQLSuccessConcurrencyAndValidation(t *testing.T) {
	app, sqlPath := newDBImportTestApp(t)
	wantBytes := int64(len("SELECT 1;\nSELECT 2;\n"))

	// Reject system DB and stopped MySQL.
	if res := app.ImportDatabaseSQL("mysql", sqlPath); res.Success {
		t.Fatalf("expected system DB rejected: %+v", res)
	}
	app.mysqlRunningFn = func(s appSnapshot) bool { return false }
	if res := app.ImportDatabaseSQL("app_db", sqlPath); res.Success {
		t.Fatalf("expected stopped MySQL rejected: %+v", res)
	}
	app.mysqlRunningFn = func(s appSnapshot) bool { return true }

	started := make(chan struct{})
	release := make(chan struct{})
	app.dbImportRunner = stubSQLImportRunner{fn: func(ctx context.Context, req drivers.SQLImportCommand) error {
		_, _ = io.Copy(io.Discard, req.Stdin)
		close(started)
		<-release
		return nil
	}}

	done := make(chan ActionResult, 1)
	go func() {
		done <- app.ImportDatabaseSQL("app_db", sqlPath)
	}()

	<-started

	// Live in-memory status shows running with BytesRead populated.
	live := app.GetDatabaseImportStatus()
	if !live.Running || live.Database != "app_db" || live.TotalBytes != wantBytes || live.BytesRead != wantBytes {
		t.Fatalf("unexpected live status: %+v", live)
	}

	// Second concurrent import must be rejected.
	if res := app.ImportDatabaseSQL("other_db", sqlPath); res.Success || !strings.Contains(res.Message, "sedang berjalan") {
		t.Fatalf("expected concurrent import rejected, got %+v", res)
	}

	close(release)
	res := <-done
	if !res.Success {
		t.Fatalf("expected success, got %+v", res)
	}

	final := app.GetDatabaseImportStatus()
	if final.Running || !final.Completed || final.Cancelled || final.Error != "" || final.BytesRead != wantBytes {
		t.Fatalf("unexpected final status: %+v", final)
	}
}

func TestCancelDatabaseImportAndShutdown(t *testing.T) {
	app, sqlPath := newDBImportTestApp(t)

	if res := app.CancelDatabaseImport(); res.Success {
		t.Fatalf("expected cancel with no active import to fail: %+v", res)
	}

	started := make(chan struct{})
	app.dbImportRunner = stubSQLImportRunner{fn: func(ctx context.Context, req drivers.SQLImportCommand) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}

	done := make(chan ActionResult, 1)
	go func() {
		done <- app.ImportDatabaseSQL("app_db", sqlPath)
	}()

	<-started
	cancelRes := app.CancelDatabaseImport()
	if !cancelRes.Success {
		t.Fatalf("expected cancel success, got %+v", cancelRes)
	}

	select {
	case res := <-done:
		if res.Success {
			t.Fatalf("cancelled import should not succeed: %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancelled import")
	}

	st := app.GetDatabaseImportStatus()
	if st.Running || !st.Cancelled || st.Completed {
		t.Fatalf("unexpected cancelled status: %+v", st)
	}

	// Shutdown cancels active import cleanly.
	started2 := make(chan struct{})
	app.dbImportRunner = stubSQLImportRunner{fn: func(ctx context.Context, req drivers.SQLImportCommand) error {
		close(started2)
		<-ctx.Done()
		return ctx.Err()
	}}
	done2 := make(chan ActionResult, 1)
	go func() {
		done2 <- app.ImportDatabaseSQL("app_db", sqlPath)
	}()
	<-started2
	app.shutdown(context.Background())

	select {
	case <-done2:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not cancel active import")
	}
}
