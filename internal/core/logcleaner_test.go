//go:build windows

package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestValidAndValidateLogCategories(t *testing.T) {
	want := []string{"nginx", "php", "mysql", "app"}
	if got := ValidLogCategories(); !slices.Equal(got, want) {
		t.Fatalf("ValidLogCategories=%v, want %v", got, want)
	}

	got, err := ValidateLogCategories([]string{" APP ", "nginx", "NGINX", "mysql"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(got, []string{"nginx", "mysql", "app"}) {
		t.Fatalf("normalized=%v", got)
	}

	all, err := ValidateLogCategories(nil)
	if err != nil {
		t.Fatalf("unexpected error for nil categories: %v", err)
	}
	if !slices.Equal(all, want) {
		t.Fatalf("nil categories=%v, want %v", all, want)
	}
	allEmpty, err := ValidateLogCategories([]string{})
	if err != nil || !slices.Equal(allEmpty, want) {
		t.Fatalf("empty categories=%v err=%v, want %v", allEmpty, err, want)
	}
	if _, err := ValidateLogCategories([]string{"nginx", "apache"}); err == nil {
		t.Fatal("expected error for unknown category")
	}
}

func TestIsAllowedLogFile(t *testing.T) {
	allowed := []string{
		"nginx-error.log",
		"mysql-error.err",
		"php-cgi.log.1",
		"mysql.err.12",
		"nginx-access.log.old",
		"mysql-error.err.old",
	}
	for _, name := range allowed {
		if !IsAllowedLogFile(name) {
			t.Errorf("expected %q to be allowed", name)
		}
	}

	denied := []string{
		"",
		".log",
		".err",
		".old",
		".log.1",
		".log.old",
		"../nginx.log",
		`sub\nginx.log`,
		"a..b.log",
		"auto.cnf",
		"auto.cnf.old",
		"ibdata1",
		"ib_logfile0",
		"ibtmp1",
		"#innodb_temp",
		"undo_001",
		"binlog.000001",
		"users.ibd",
		"table.ibd.old",
		"users.frm",
		"users.myd",
		"users.myi",
		"users.sdi",
		"nginx.pid",
		"nginx.pid.1",
		"my.ini",
		"my.ini.old",
		"cert.key.old",
		"rootCA.crt.old",
		"backup.bak.old",
		"ib_buffer_pool",
		"ib_buffer_pool.old",
		"mysql-bin.000001",
		"mysql-bin.000001.old",
		"mariadb-bin.000001",
		"aria_log.00000001",
		"users.mad",
		"users.mai",
		"triggers.trg",
		"backup.sqlite",
		"secret.env",
		"updater.old",
		"nginx.conf",
		"my.cnf",
		"backup.sql",
		"backup.sql.gz",
		"archive.zip",
		"nginx.exe",
		"lib.dll",
		"mailpit.db",
		"app.json",
		"error.log.abc",
	}
	for _, name := range denied {
		if IsAllowedLogFile(name) {
			t.Errorf("expected %q to be denied", name)
		}
	}
}

func TestScanAndCleanLogs(t *testing.T) {
	base := t.TempDir()
	logsDir := filepath.Join(base, "logs")
	subDir := filepath.Join(logsDir, "nginx")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(path string, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	nginxErr := filepath.Join(logsDir, "nginx-error.log")
	nginxRot := filepath.Join(logsDir, "nginx-error.log.1")
	nginxEmpty := filepath.Join(logsDir, "nginx-access.log")
	nginxSub := filepath.Join(subDir, "extra.log")
	phpLog := filepath.Join(logsDir, "php-cgi.log")
	mysqlErr := filepath.Join(logsDir, "mysql-error.err")
	appLog := filepath.Join(logsDir, "cloudflared.log")
	disallowed := filepath.Join(logsDir, "my.ini.old")

	write(nginxErr, "1234567890")
	write(nginxRot, "rot12345")
	write(nginxEmpty, "")
	write(nginxSub, "sub123")
	write(phpLog, "php1234")
	write(mysqlErr, "sql12")
	write(appLog, "app1")
	write(disallowed, "keep-me")

	// Warm ReadLogTail cache so CleanLogs must invalidate it.
	lines, err := ReadLogTail(nginxErr, 10)
	if err != nil || len(lines) != 1 || lines[0] != "1234567890" {
		t.Fatalf("unexpected tail preload: %v (%v)", lines, err)
	}

	roots := []LogCategoryRoot{
		{Category: LogCategoryApp, Label: "App", Dir: logsDir, NonRecursive: true, ExcludePrefix: []string{"nginx", "php", "mysql", "mariadb"}},
		{Category: LogCategoryNginx, Label: "Nginx", Dir: logsDir, NonRecursive: true, IncludePrefix: []string{"nginx"}},
		{Category: LogCategoryNginx, Label: "Nginx", Dir: subDir},
		{Category: LogCategoryNginx, Label: "Nginx", Dir: subDir}, // duplicate root should dedup
		{Category: LogCategoryPHP, Label: "PHP", Dir: logsDir, NonRecursive: true, IncludePrefix: []string{"php"}},
		{Category: LogCategoryMySQL, Label: "MySQL", Dir: logsDir, NonRecursive: true, IncludePrefix: []string{"mysql", "mariadb"}},
		// Raw traversal (avoid filepath.Join which cleans "..") and UNC roots must be rejected cleanly.
		{Category: LogCategoryNginx, Dir: logsDir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "logs"},
		{Category: LogCategoryNginx, Dir: `\\server\share\logs`},
	}

	report := ScanLogDiskUsage(roots)
	if len(report.Categories) != 4 {
		t.Fatalf("categories len=%d, want 4", len(report.Categories))
	}
	if _, err := time.Parse(time.RFC3339, report.ScannedAt); err != nil {
		t.Fatalf("invalid ScannedAt %q: %v", report.ScannedAt, err)
	}
	wantCats := []string{"nginx", "php", "mysql", "app"}
	for i, c := range report.Categories {
		if c.Category != wantCats[i] {
			t.Fatalf("category[%d]=%q, want %q", i, c.Category, wantCats[i])
		}
	}
	// nginx: nginxErr (10) + nginxRot (8) + nginxEmpty (0) + nginxSub (6) = 4 files, 24 bytes
	if report.Categories[0].FileCount != 4 || report.Categories[0].SizeBytes != 24 {
		t.Fatalf("unexpected nginx usage: %+v", report.Categories[0])
	}
	if report.TotalFiles != 7 || report.TotalBytes != 24+7+5+4 {
		t.Fatalf("unexpected total usage: %+v", report)
	}

	// Invalid category.
	badRes := CleanLogs(roots, []string{"bogus"})
	if badRes.Success || badRes.Categories == nil || len(badRes.Categories) != 0 {
		t.Fatalf("unexpected invalid category result: %+v", badRes)
	}

	// Clean nginx only (raw .. root must still be ignored cleanly).
	res := CleanLogs(roots, []string{LogCategoryNginx})
	if !res.Success {
		t.Fatalf("CleanLogs failed: %+v", res)
	}
	if res.CleanedFiles != 3 || res.FreedBytes != 24 || res.SkippedFiles != 0 {
		t.Fatalf("unexpected nginx clean result: %+v", res)
	}
	if _, err := os.Stat(nginxRot); !os.IsNotExist(err) {
		t.Fatalf("rotated log should be removed, stat err=%v", err)
	}
	if info, err := os.Stat(nginxErr); err != nil || info.Size() != 0 {
		t.Fatalf("active log should be truncated to 0, info=%v err=%v", info, err)
	}
	if tailAfter, err := ReadLogTail(nginxErr, 10); err != nil || len(tailAfter) != 0 {
		t.Fatalf("log tail cache was not invalidated: %v (%v)", tailAfter, err)
	}
	// Disallowed & unselected files stay untouched.
	for _, untouched := range []string{phpLog, mysqlErr, appLog, disallowed} {
		if info, err := os.Stat(untouched); err != nil || info.Size() == 0 {
			t.Fatalf("expected %s untouched, info=%v err=%v", untouched, info, err)
		}
	}
}

func TestCleanLogsLockedFileAndTraversalAndSymlink(t *testing.T) {
	base := t.TempDir()
	logsDir := filepath.Join(base, "logs")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	activeLocked := filepath.Join(logsDir, "locked.log")
	rotatedLocked := filepath.Join(logsDir, "locked.log.1")
	unlocked := filepath.Join(logsDir, "free.log")
	outsideLog := filepath.Join(outsideDir, "outside.log")

	for p, content := range map[string]string{
		activeLocked:  "active-data",
		rotatedLocked: "rotated-data",
		unlocked:      "free-data",
		outsideLog:    "do-not-touch",
	} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	lockFile := func(path string) windows.Handle {
		t.Helper()
		ptr, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		// Exclusively deny FILE_SHARE_WRITE and FILE_SHARE_DELETE.
		h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatalf("CreateFile lock failed on %s: %v", path, err)
		}
		return h
	}
	h1 := lockFile(activeLocked)
	defer func() { _ = windows.CloseHandle(h1) }()
	h2 := lockFile(rotatedLocked)
	defer func() { _ = windows.CloseHandle(h2) }()

	// Raw traversal root must be ignored completely (must not touch unlocked).
	traversalRoot := logsDir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "logs"
	trRes := CleanLogs([]LogCategoryRoot{{Category: LogCategoryApp, Dir: traversalRoot}}, []string{LogCategoryApp})
	if trRes.CleanedFiles != 0 || trRes.FreedBytes != 0 {
		t.Fatalf("raw .. root should have been rejected: %+v", trRes)
	}
	if info, err := os.Stat(unlocked); err != nil || info.Size() == 0 {
		t.Fatalf("unlocked file should not be modified via .. root")
	}

	// Clean with locked files: free.log succeeds, locked files are skipped with warnings.
	res := CleanLogs([]LogCategoryRoot{{Category: LogCategoryApp, Dir: logsDir}}, []string{LogCategoryApp})
	if !res.Success {
		t.Fatalf("expected partial success, got %+v", res)
	}
	if res.CleanedFiles != 1 || res.SkippedFiles != 2 || len(res.Warnings) != 2 {
		t.Fatalf("unexpected locked clean result: %+v", res)
	}

	// Symlink test (skips gracefully if OS denies symlink privilege).
	t.Run("symlink skipped", func(t *testing.T) {
		symFile := filepath.Join(logsDir, "escape.log")
		if err := os.Symlink(outsideLog, symFile); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		symDir := filepath.Join(logsDir, "escape-dir")
		if err := os.Symlink(outsideDir, symDir); err != nil {
			t.Skipf("dir symlink creation unavailable: %v", err)
		}
		report := ScanLogDiskUsage([]LogCategoryRoot{{Category: LogCategoryApp, Dir: logsDir}})
		for _, c := range report.Categories {
			if c.Category == LogCategoryApp && c.FileCount != 3 {
				t.Fatalf("expected symlinks excluded from scan, got count=%d", c.FileCount)
			}
		}
		_ = CleanLogs([]LogCategoryRoot{{Category: LogCategoryApp, Dir: logsDir}}, []string{LogCategoryApp})
		if info, err := os.Stat(outsideLog); err != nil || info.Size() != int64(len("do-not-touch")) {
			t.Fatalf("outside symlink target was modified: info=%v err=%v", info, err)
		}
	})

	t.Run("parent junction and runtimeRoot containment", func(t *testing.T) {
		rtRoot := filepath.Join(base, "runtime")
		realLogs := filepath.Join(outsideDir, "real-logs")
		if err := os.MkdirAll(rtRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(realLogs, 0o755); err != nil {
			t.Fatal(err)
		}
		targetFile := filepath.Join(realLogs, "via-junc.log")
		if err := os.WriteFile(targetFile, []byte("keep-me-safe"), 0o644); err != nil {
			t.Fatal(err)
		}
		parentJunc := filepath.Join(base, "junc-parent")
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", parentJunc, outsideDir).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
		// Child directory under a junction parent must be rejected by EvalSymlinks check.
		res := CleanLogs([]LogCategoryRoot{{
			Category:    LogCategoryApp,
			Dir:         filepath.Join(parentJunc, "real-logs"),
			RuntimeRoot: rtRoot,
		}}, []string{LogCategoryApp})
		if res.CleanedFiles != 0 {
			t.Fatalf("expected junction parent root rejected, got: %+v", res)
		}
		// Direct real folder outside RuntimeRoot must also be rejected.
		resOutside := CleanLogs([]LogCategoryRoot{{
			Category:    LogCategoryApp,
			Dir:         realLogs,
			RuntimeRoot: rtRoot,
		}}, []string{LogCategoryApp})
		if resOutside.CleanedFiles != 0 {
			t.Fatalf("expected root outside RuntimeRoot rejected, got: %+v", resOutside)
		}
		if info, err := os.Stat(targetFile); err != nil || info.Size() != int64(len("keep-me-safe")) {
			t.Fatalf("protected file was modified: info=%v err=%v", info, err)
		}
	})
}
