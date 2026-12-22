//go:build windows

package drivers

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

	"havenamp/internal/core"
)

func TestValidateSQLDumpPath(t *testing.T) {
	dir := t.TempDir()
	validSQL := filepath.Join(dir, "dump.sql")
	if err := os.WriteFile(validSQL, []byte("SELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	validGZ := filepath.Join(dir, "dump.SQL.GZ")
	if err := os.WriteFile(validGZ, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptySQL := filepath.Join(dir, "empty.sql")
	if err := os.WriteFile(emptySQL, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bareSQL := filepath.Join(dir, ".sql")
	if err := os.WriteFile(bareSQL, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bareGZ := filepath.Join(dir, ".sql.gz")
	if err := os.WriteFile(bareGZ, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	badExt := filepath.Join(dir, "dump.txt")
	if err := os.WriteFile(badExt, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		path     string
		wantGzip bool
		wantErr  bool
	}{
		{"empty", "   ", false, true},
		{"nul", validSQL + "\x00", false, true},
		{"unc backslash", `\\server\share\dump.sql`, false, true},
		{"unc slash", `//server/share/dump.sql`, false, true},
		{"missing", filepath.Join(dir, "missing.sql"), false, true},
		{"dir", dir, false, true},
		{"empty file", emptySQL, false, true},
		{"bare .sql", bareSQL, false, true},
		{"bare .sql.gz", bareGZ, false, true},
		{"wrong ext", badExt, false, true},
		{"valid sql", validSQL, false, false},
		{"valid sql.gz case insensitive", validGZ, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, isGzip, err := ValidateSQLDumpPath(tc.path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.path)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.path, err)
			}
			if isGzip != tc.wantGzip {
				t.Fatalf("isGzip=%v, want %v", isGzip, tc.wantGzip)
			}
			if info == nil || info.Size() <= 0 {
				t.Fatalf("invalid file info: %+v", info)
			}
		})
	}

	t.Run("symlink rejected", func(t *testing.T) {
		linkPath := filepath.Join(dir, "link.sql")
		if err := os.Symlink(validSQL, linkPath); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		if _, _, err := ValidateSQLDumpPath(linkPath); err == nil {
			t.Fatal("expected symlink SQL path to be rejected")
		}
	})
}

func TestStderrRingBuffer(t *testing.T) {
	rb := core.NewRingBuffer(sqlImportStderrMaxBytes)
	_, _ = rb.Write([]byte("hello "))
	_, _ = rb.Write([]byte("world"))
	if got := rb.String(); got != "hello world" {
		t.Fatalf("got %q, want %q", got, "hello world")
	}

	payload := strings.Repeat("a", sqlImportStderrMaxBytes-10) + "0123456789TAIL"
	_, _ = rb.Write([]byte(payload))
	got := rb.String()
	if len(got) != sqlImportStderrMaxBytes {
		t.Fatalf("len=%d, want %d", len(got), sqlImportStderrMaxBytes)
	}
	want := payload[len(payload)-sqlImportStderrMaxBytes:]
	if got != want {
		t.Fatalf("ring buffer did not keep last %d bytes chronologically", sqlImportStderrMaxBytes)
	}

	// Single write larger than capacity.
	big := "PREFIX-" + strings.Repeat("Z", sqlImportStderrMaxBytes)
	_, _ = rb.Write([]byte(big))
	if rb.String() != big[len(big)-sqlImportStderrMaxBytes:] {
		t.Fatal("oversized write did not retain tail")
	}
}

type fakeSQLImportRunner struct {
	run func(ctx context.Context, req SQLImportCommand) error
}

func (f fakeSQLImportRunner) Run(ctx context.Context, req SQLImportCommand) error {
	return f.run(ctx, req)
}

func TestStreamImportSQLPlainAndArgsEnv(t *testing.T) {
	dir := t.TempDir()
	sqlContent := strings.Repeat("INSERT INTO t VALUES (1);\n", 1024)
	sqlPath := filepath.Join(dir, "app.sql")
	if err := os.WriteFile(sqlPath, []byte(sqlContent), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("mysql_pwd", "stale-secret")

	// Reject system database.
	if _, err := StreamImportSQL(context.Background(), SQLImportConfig{Runner: fakeSQLImportRunner{}}, "mysql", sqlPath, nil); err == nil {
		t.Fatal("expected system database mysql to be rejected")
	}

	var gotReq SQLImportCommand
	var received bytes.Buffer
	var progress []SQLImportProgress

	res, err := StreamImportSQL(context.Background(), SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mysql.exe"),
		Host:         "127.0.0.1",
		Port:         3307,
		User:         "root",
		Password:     "s3cr3t!",
		Runner: fakeSQLImportRunner{run: func(ctx context.Context, req SQLImportCommand) error {
			gotReq = req
			buf := make([]byte, 64*1024)
			_, copyErr := io.CopyBuffer(&received, req.Stdin, buf)
			return copyErr
		}},
	}, "my_app", sqlPath, func(p SQLImportProgress) {
		progress = append(progress, p)
	})
	if err != nil {
		t.Fatalf("StreamImportSQL failed: %v", err)
	}
	if received.String() != sqlContent {
		t.Fatalf("streamed content mismatch: got %d bytes, want %d bytes", received.Len(), len(sqlContent))
	}
	if res.BytesRead != int64(len(sqlContent)) || res.TotalBytes != int64(len(sqlContent)) {
		t.Fatalf("unexpected byte counters: %+v", res)
	}
	if len(progress) == 0 || progress[len(progress)-1].BytesRead != int64(len(sqlContent)) {
		t.Fatalf("progress did not reach TotalBytes: %+v", progress)
	}
	for i := 1; i < len(progress); i++ {
		if progress[i].BytesRead < progress[i-1].BytesRead {
			t.Fatalf("progress not monotonic: %+v", progress)
		}
	}

	wantArgs := []string{"--protocol=tcp", "--ssl-mode=DISABLED", "-h", "127.0.0.1", "-P", "3307", "-u", "root", "--default-character-set=utf8mb4", "my_app"}
	if !slices.Equal(gotReq.Args, wantArgs) {
		t.Fatalf("args=%v, want %v", gotReq.Args, wantArgs)
	}
	for _, arg := range gotReq.Args {
		if strings.HasPrefix(arg, "-p") || strings.Contains(arg, "s3cr3t!") {
			t.Fatalf("password leaked into CLI arg: %q", arg)
		}
	}
	pwdCount := 0
	for _, entry := range gotReq.Env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, "MYSQL_PWD") {
			pwdCount++
			if v != "s3cr3t!" {
				t.Fatalf("unexpected MYSQL_PWD value: %q", v)
			}
		}
	}
	if pwdCount != 1 {
		t.Fatalf("MYSQL_PWD count=%d, want 1", pwdCount)
	}

	// MariaDB omits --ssl-mode=DISABLED and empty password omits MYSQL_PWD entirely.
	_, err = StreamImportSQL(context.Background(), SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mariadb.exe"),
		Runner: fakeSQLImportRunner{run: func(ctx context.Context, req SQLImportCommand) error {
			gotReq = req
			return nil
		}},
	}, "my_app", sqlPath, nil)
	if err != nil {
		t.Fatalf("mariadb StreamImportSQL failed: %v", err)
	}
	if slices.Contains(gotReq.Args, "--ssl-mode=DISABLED") {
		t.Fatalf("mariadb args must omit --ssl-mode=DISABLED: %v", gotReq.Args)
	}
	for _, entry := range gotReq.Env {
		k, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, "MYSQL_PWD") {
			t.Fatalf("empty password must omit MYSQL_PWD, got %q", entry)
		}
	}
}

func TestStreamImportSQLGzipAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	plain := strings.Repeat("SELECT 'havenamp-streaming-test';\n", 4096)
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write([]byte(plain)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	gzPath := filepath.Join(dir, "dump.sql.gz")
	if err := os.WriteFile(gzPath, gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	var got bytes.Buffer
	res, err := StreamImportSQL(context.Background(), SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mysql.exe"),
		Runner: fakeSQLImportRunner{run: func(ctx context.Context, req SQLImportCommand) error {
			buf := make([]byte, 64*1024)
			_, err := io.CopyBuffer(&got, req.Stdin, buf)
			return err
		}},
	}, "app_db", gzPath, nil)
	if err != nil {
		t.Fatalf("gzip import failed: %v", err)
	}
	if !res.IsGzip {
		t.Fatal("expected IsGzip=true")
	}
	if got.String() != plain {
		t.Fatalf("decompressed mismatch: got %d, want %d", got.Len(), len(plain))
	}
	if res.TotalBytes != int64(gzBuf.Len()) || res.BytesRead != int64(gzBuf.Len()) {
		t.Fatalf("expected compressed byte tracking %d, got %+v", gzBuf.Len(), res)
	}

	// Truncate gzip trailer so gz.Close() catches corruption on EOF.
	corruptPath := filepath.Join(dir, "corrupt.sql.gz")
	if err := os.WriteFile(corruptPath, gzBuf.Bytes()[:gzBuf.Len()-4], 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = StreamImportSQL(context.Background(), SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mysql.exe"),
		Runner: fakeSQLImportRunner{run: func(ctx context.Context, req SQLImportCommand) error {
			buf := make([]byte, 64*1024)
			_, err := io.CopyBuffer(io.Discard, req.Stdin, buf)
			return err
		}},
	}, "app_db", corruptPath, nil)
	if err == nil {
		t.Fatal("expected corrupt .sql.gz to return error")
	}
}

func TestStreamImportSQLCancelAndStderrRedaction(t *testing.T) {
	dir := t.TempDir()
	sqlPath := filepath.Join(dir, "big.sql")
	if err := os.WriteFile(sqlPath, bytes.Repeat([]byte("SELECT 1;\n"), 10000), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	_, err := StreamImportSQL(ctx, SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mysql.exe"),
		Runner: fakeSQLImportRunner{run: func(runCtx context.Context, req SQLImportCommand) error {
			buf := make([]byte, 16)
			_, _ = req.Stdin.Read(buf)
			cancel()
			time.Sleep(10 * time.Millisecond)
			_, err := req.Stdin.Read(buf)
			return err
		}},
	}, "app_db", sqlPath, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	_, err = StreamImportSQL(context.Background(), SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mysql.exe"),
		Password:     "topsecret",
		Runner: fakeSQLImportRunner{run: func(runCtx context.Context, req SQLImportCommand) error {
			_, _ = io.WriteString(req.Stderr, "ERROR 1045 access denied for topsecret")
			return errors.New("exit status 1")
		}},
	}, "app_db", sqlPath, nil)
	if err == nil {
		t.Fatal("expected runner error")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("password leaked in error message: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("expected redacted stderr in error message: %v", err)
	}

	// Missing binary rejected when using default runner.
	emptyBinDir := t.TempDir()
	if _, err := StreamImportSQL(context.Background(), SQLImportConfig{MySQLBinDir: emptyBinDir}, "app_db", sqlPath, nil); err == nil {
		t.Fatal("expected missing mysql.exe/mariadb.exe error")
	}

	// DeadlineExceeded wrapped properly.
	dCtx, dCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer dCancel()
	if _, err := StreamImportSQL(dCtx, SQLImportConfig{
		MySQLBinPath: filepath.Join(dir, "mysql.exe"),
		Runner: fakeSQLImportRunner{run: func(runCtx context.Context, req SQLImportCommand) error {
			return runCtx.Err()
		}},
	}, "app_db", sqlPath, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}
