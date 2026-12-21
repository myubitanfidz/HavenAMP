//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"havenamp/internal/core"
)

func TestGetLogDiskUsageAndClearHavenAMPLogs(t *testing.T) {
	root := t.TempDir()
	app := newAppWithRuntimeRoot(root)

	mustWrite := func(p string, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	logsDir := app.paths.LogsDir
	mustWrite(filepath.Join(logsDir, "nginx-error.log"), "1111")
	mustWrite(filepath.Join(logsDir, "nginx", "extra.log"), "2222")
	mustWrite(filepath.Join(app.paths.NginxDir(), "logs", "access.log"), "3333")
	mustWrite(filepath.Join(logsDir, "php-cgi.log"), "44444")
	mustWrite(filepath.Join(logsDir, "mysql-error.log"), "55")
	mustWrite(filepath.Join(logsDir, "mariadb.err"), "66")
	mustWrite(filepath.Join(logsDir, "cloudflared.log"), "777")
	mustWrite(filepath.Join(logsDir, "app", "havenamp.log"), "888")
	mustWrite(filepath.Join(logsDir, "my.ini"), "keep-ini")
	mustWrite(filepath.Join(logsDir, "app.json"), "{}")

	report := app.GetLogDiskUsage()
	if len(report.Categories) != 4 {
		t.Fatalf("expected 4 categories, got %d", len(report.Categories))
	}
	wantCounts := map[string]int{
		core.LogCategoryNginx: 3,
		core.LogCategoryPHP:   1,
		core.LogCategoryMySQL: 2,
		core.LogCategoryApp:   2,
	}
	wantBytes := map[string]int64{
		core.LogCategoryNginx: 12,
		core.LogCategoryPHP:   5,
		core.LogCategoryMySQL: 4,
		core.LogCategoryApp:   6,
	}
	for _, cat := range report.Categories {
		if cat.FileCount != wantCounts[cat.Category] || cat.SizeBytes != wantBytes[cat.Category] {
			t.Fatalf("category %s got (%d files, %d bytes), want (%d, %d)",
				cat.Category, cat.FileCount, cat.SizeBytes, wantCounts[cat.Category], wantBytes[cat.Category])
		}
	}

	// Invalid category fails cleanly.
	bad := app.ClearHavenAMPLogs([]string{"invalid"})
	if bad.Success || bad.Categories == nil {
		t.Fatalf("expected invalid category failure: %+v", bad)
	}

	// Clear only nginx and mysql.
	res := app.ClearHavenAMPLogs([]string{core.LogCategoryNginx, core.LogCategoryMySQL})
	if !res.Success || res.CleanedFiles != 5 || res.FreedBytes != 16 {
		t.Fatalf("unexpected clear result: %+v", res)
	}
	// PHP, app, and disallowed files remain untouched.
	if info, err := os.Stat(filepath.Join(logsDir, "php-cgi.log")); err != nil || info.Size() != 5 {
		t.Fatalf("php log should be untouched: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(logsDir, "cloudflared.log")); err != nil || info.Size() != 3 {
		t.Fatalf("app log should be untouched: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(logsDir, "my.ini")); err != nil || info.Size() == 0 {
		t.Fatalf("my.ini must be untouched: %v %v", info, err)
	}

	// Quitting rejects cleanup.
	app.quitting.Store(true)
	quitRes := app.ClearHavenAMPLogs([]string{core.LogCategoryPHP})
	if quitRes.Success || quitRes.Categories == nil {
		t.Fatalf("expected quitting guard rejection: %+v", quitRes)
	}

	// ClearHavenAMPLogs must not block on opMu.
	app.quitting.Store(false)
	app.opMu.Lock()
	done := make(chan core.LogCleanResult, 1)
	go func() {
		done <- app.ClearHavenAMPLogs([]string{})
	}()
	allRes := <-done
	app.opMu.Unlock()
	if !allRes.Success || allRes.CleanedFiles != 3 || allRes.FreedBytes != 11 {
		t.Fatalf("expected empty slice to clear remaining php+app logs, got %+v", allRes)
	}
	if info, err := os.Stat(filepath.Join(logsDir, "php-cgi.log")); err != nil || info.Size() != 0 {
		t.Fatalf("php log should be truncated: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(logsDir, "cloudflared.log")); err != nil || info.Size() != 0 {
		t.Fatalf("app log should be truncated: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(logsDir, "app.json")); err != nil || info.Size() == 0 {
		t.Fatalf("app.json must stay untouched: %v %v", info, err)
	}
}
