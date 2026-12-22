//go:build windows

package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"havenamp/internal/composer"
	"havenamp/internal/drivers"
	"havenamp/internal/vhost"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("HAVENAMP_FAKE_PHP_MODE"); mode != "" {
		runFakePHPHelper(mode)
		return
	}
	os.Exit(m.Run())
}

func runFakePHPHelper(mode string) {
	if mode == "child-hold-stdout" {
		fmt.Fprintln(os.Stdout, "CHILD_HOLDING_PIPE")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if mode == "spawn-hanging-child" {
		self, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(self, "child")
		child.Env = append(os.Environ(), "HAVENAMP_FAKE_PHP_MODE=child-hold-stdout")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	args := os.Args[1:]
	if len(args) >= 4 && args[1] == "create-project" && args[2] == "laravel/laravel" {
		targetDir := args[3]
		if mode == "fail-create" {
			fmt.Fprintln(os.Stderr, "simulated composer create-project failure")
			_ = os.MkdirAll(targetDir, 0o755)
			_ = os.WriteFile(filepath.Join(targetDir, "partial.txt"), []byte("partial"), 0o644)
			os.Exit(1)
		}

		fmt.Fprintln(os.Stdout, "Creating a \"laravel/laravel\" project")
		fmt.Fprintln(os.Stdout, "Installing laravel/laravel (v12.0.0)")
		if err := os.MkdirAll(filepath.Join(targetDir, "public"), 0o755); err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join(targetDir, "artisan"), []byte("#!/usr/bin/env php\n"), 0o644); err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join(targetDir, "public", "index.php"), []byte("<?php echo 'laravel';\n"), 0o644); err != nil {
			os.Exit(2)
		}
		envExample := "APP_NAME=Laravel\r\nAPP_URL=http://localhost\r\n\r\nDB_CONNECTION=sqlite\r\n# DB_HOST=127.0.0.1\r\n# DB_PORT=3306\r\n# DB_DATABASE=laravel\r\n# DB_USERNAME=root\r\n# DB_PASSWORD=\r\n"
		if err := os.WriteFile(filepath.Join(targetDir, ".env.example"), []byte(envExample), 0o644); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}

	if len(args) >= 2 && args[0] == "artisan" && args[1] == "migrate" {
		if mode == "fail-migrate" {
			fmt.Fprintln(os.Stderr, "SQLSTATE[HY000]: migration error")
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, "INFO  Running migrations.")
		fmt.Fprintln(os.Stdout, "0001_01_01_000000_create_users_table .... DONE")
		os.Exit(0)
	}

	fmt.Fprintf(os.Stderr, "unexpected fake php args: %v\n", args)
	os.Exit(3)
}

func TestValidatorsAndSafeTargetDir(t *testing.T) {
	validNames := []struct {
		in   string
		want string
	}{
		{"a", "a"},
		{"my-app", "my-app"},
		{"  My-App-2  ", "my-app-2"},
	}
	for _, tc := range validNames {
		got, err := ValidateProjectName(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ValidateProjectName(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	invalidNames := []string{
		"",
		"   ",
		"-leading",
		"trailing-",
		"under_score",
		"has space",
		"../escape",
		strings.Repeat("a", 64),
		"con",
		"PRN",
		"aux",
		"nul",
		"com1",
		"lpt9",
		"db",
		"DB",
		"localhost",
	}
	for _, name := range invalidNames {
		if _, err := ValidateProjectName(name); err == nil {
			t.Fatalf("ValidateProjectName(%q) should fail", name)
		}
	}

	if got, err := ValidateDBName("app_db_1"); err != nil || got != "app_db_1" {
		t.Fatalf("ValidateDBName valid failed: (%q, %v)", got, err)
	}
	for _, badDB := range []string{"", "UpperCase", "has-dash", "information_schema", "mysql", "performance_schema", "sys", strings.Repeat("a", 65)} {
		if _, err := ValidateDBName(badDB); err == nil {
			t.Fatalf("ValidateDBName(%q) should fail", badDB)
		}
	}

	for _, tmpl := range []string{"starter", "EMPTY", " Laravel "} {
		if _, err := ValidateTemplate(tmpl); err != nil {
			t.Fatalf("ValidateTemplate(%q) failed: %v", tmpl, err)
		}
	}
	if _, err := ValidateTemplate("wordpress"); err == nil {
		t.Fatalf("ValidateTemplate(wordpress) should fail")
	}

	parent := t.TempDir()
	target, err := SafeTargetDir(parent, "new-site")
	if err != nil {
		t.Fatalf("SafeTargetDir failed: %v", err)
	}
	if target != filepath.Join(parent, "new-site") {
		t.Fatalf("unexpected target dir: %q", target)
	}

	existing := filepath.Join(parent, "taken")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if _, err := SafeTargetDir(parent, "taken"); err == nil {
		t.Fatalf("SafeTargetDir should reject existing directory")
	}
	if _, err := SafeTargetDir(parent, "../escape"); err == nil {
		t.Fatalf("SafeTargetDir should reject traversal")
	}
}

func TestPatchLaravelEnvUncommentsLaravel11ExampleAndPreservesCRLF(t *testing.T) {
	dir := t.TempDir()
	example := strings.Join([]string{
		"APP_NAME=Laravel",
		"APP_ENV=local",
		"APP_URL=http://localhost",
		"",
		"# Database defaults",
		"DB_CONNECTION=sqlite",
		"# DB_HOST=127.0.0.1",
		"# DB_PORT=3306",
		"# DB_DATABASE=laravel",
		"# DB_USERNAME=root",
		"# DB_PASSWORD=",
		"",
	}, "\r\n")
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte(example), 0o644); err != nil {
		t.Fatalf("write .env.example: %v", err)
	}

	envPath := filepath.Join(dir, ".env")
	err := PatchLaravelEnv(envPath, LaravelEnvParams{
		AppURL:       "http://toko-kita.test",
		DBConnection: "mysql",
		DBHost:       "127.0.0.1",
		DBPort:       3307,
		DBDatabase:   "toko_kita",
		DBUsername:   "root",
		DBPassword:   "",
	})
	if err != nil {
		t.Fatalf("PatchLaravelEnv failed: %v", err)
	}

	gotRaw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	got := string(gotRaw)
	if !strings.Contains(got, "\r\n") {
		t.Fatalf("expected CRLF line endings preserved:\n%q", got)
	}
	for _, wantLine := range []string{
		"APP_NAME=Laravel",
		"# Database defaults",
		"APP_URL=http://toko-kita.test",
		"DB_CONNECTION=mysql",
		"DB_HOST=127.0.0.1",
		"DB_PORT=3307",
		"DB_DATABASE=toko_kita",
		"DB_USERNAME=root",
		"DB_PASSWORD=",
	} {
		if !strings.Contains(got, wantLine) {
			t.Fatalf("patched .env missing %q:\n%s", wantLine, got)
		}
	}
	if strings.Contains(got, "# DB_HOST=") || strings.Contains(got, "# DB_DATABASE=") {
		t.Fatalf("commented DB_* lines should have been uncommented:\n%s", got)
	}

	// Reject newline injection in params.
	err = PatchLaravelEnv(envPath, LaravelEnvParams{
		AppURL: "http://good.test\nEVIL=1",
	})
	if err == nil {
		t.Fatalf("PatchLaravelEnv should reject newline in params")
	}

	// Appends missing keys when starting from empty file.
	emptyEnv := filepath.Join(t.TempDir(), ".env")
	if err := PatchLaravelEnv(emptyEnv, LaravelEnvParams{
		AppURL:       "http://blank.test",
		DBConnection: "mysql",
		DBHost:       "127.0.0.1",
		DBPort:       3306,
		DBDatabase:   "blank_db",
		DBUsername:   "root",
		DBPassword:   "secret#1",
	}); err != nil {
		t.Fatalf("PatchLaravelEnv on empty env failed: %v", err)
	}
	emptyGot, err := os.ReadFile(emptyEnv)
	if err != nil {
		t.Fatalf("read empty env: %v", err)
	}
	if !strings.Contains(string(emptyGot), "DB_DATABASE=blank_db") || !strings.Contains(string(emptyGot), `DB_PASSWORD="secret#1"`) {
		t.Fatalf("expected missing keys appended:\n%s", string(emptyGot))
	}
}

func TestCreateStarterEmptyDomainCollisionAndDBFailureNonFatal(t *testing.T) {
	base := t.TempDir()
	reg, err := vhost.NewRegistry(filepath.Join(base, "config", "projects.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	projectsRoot := filepath.Join(base, "www")

	// 1. Starter project + DB failure must NOT abort project creation.
	var synced bool
	res, err := Create(context.Background(), CreateRequest{
		Name:      "toko-baru",
		Template:  "starter",
		ParentDir: projectsRoot,
		CreateDB:  true,
	}, Dependencies{
		Registry: reg,
		EnsureMySQLRunning: func() error {
			return errors.New("mysql port busy")
		},
		SyncProject: func(p vhost.Project) (bool, bool, string) {
			synced = true
			return true, true, ""
		},
	})
	if err != nil {
		t.Fatalf("Create starter failed: %v", err)
	}
	if !synced || !res.HostsSynced || !res.NginxReload {
		t.Fatalf("expected SyncProject flags true, got %+v", res)
	}
	if res.DBCreated {
		t.Fatalf("DBCreated should be false when EnsureMySQLRunning fails")
	}
	if len(res.Warnings) == 0 {
		t.Fatalf("expected honest warning when DB creation fails")
	}
	indexBytes, err := os.ReadFile(filepath.Join(projectsRoot, "toko-baru", "index.php"))
	if err != nil {
		t.Fatalf("starter index.php missing: %v", err)
	}
	if !strings.Contains(string(indexBytes), "toko-baru.test") || !strings.Contains(string(indexBytes), "phpversion()") {
		t.Fatalf("starter index.php content unexpected:\n%s", string(indexBytes))
	}

	// 2. Duplicate domain rejected BEFORE touching disk (when folder doesn't exist yet).
	otherParent := filepath.Join(base, "www2")
	_, err = Create(context.Background(), CreateRequest{
		Name:      "toko-baru",
		Template:  "empty",
		ParentDir: otherParent,
	}, Dependencies{Registry: reg})
	if err == nil {
		t.Fatalf("expected duplicate domain error")
	}
	if _, statErr := os.Stat(filepath.Join(otherParent, "toko-baru")); !os.IsNotExist(statErr) {
		t.Fatalf("directory should not be created when domain already exists in registry")
	}

	// 3. Empty template + auto DB success.
	var createdDBName string
	emptyRes, err := Create(context.Background(), CreateRequest{
		Name:      "api-v1",
		Template:  "empty",
		ParentDir: projectsRoot,
		CreateDB:  true,
	}, Dependencies{
		Registry: reg,
		CreateDatabase: func(ctx context.Context, dbName string) error {
			createdDBName = dbName
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Create empty failed: %v", err)
	}
	if !emptyRes.DBCreated || emptyRes.DBName != "api_v1" || createdDBName != "api_v1" {
		t.Fatalf("unexpected DB result: %+v (called=%q)", emptyRes, createdDBName)
	}
}

func TestCreateLaravelFlowAndCleanup(t *testing.T) {
	setupFakeLaravelRuntime := func(t *testing.T, includeAllDLLs bool) (Dependencies, *vhost.Registry, string) {
		t.Helper()
		root := t.TempDir()
		phpDir := filepath.Join(root, "php")
		extDir := filepath.Join(phpDir, "ext")
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			t.Fatalf("mkdir ext: %v", err)
		}

		dlls := []string{"curl", "fileinfo", "mbstring", "openssl", "pdo_mysql", "zip"}
		if !includeAllDLLs {
			dlls = dlls[:4] // omit pdo_mysql and zip
		}
		for _, ext := range dlls {
			if err := os.WriteFile(filepath.Join(extDir, "php_"+ext+".dll"), []byte("dll"), 0o644); err != nil {
				t.Fatalf("write fake dll: %v", err)
			}
		}

		phpIniPath := filepath.Join(phpDir, "php.ini")
		iniContent := ";extension_dir = \"ext\"\r\n;extension=curl\r\n;extension=fileinfo\r\n;extension=mbstring\r\n;extension=openssl\r\n;extension=pdo_mysql\r\n;extension=zip\r\n"
		if err := os.WriteFile(phpIniPath, []byte(iniContent), 0o644); err != nil {
			t.Fatalf("write php.ini: %v", err)
		}

		phpExePath := filepath.Join(phpDir, "php.exe")
		copySelfAsExe(t, phpExePath)

		composerDir := filepath.Join(root, "composer")
		if err := os.MkdirAll(composerDir, 0o755); err != nil {
			t.Fatalf("mkdir composer: %v", err)
		}
		validPhar := "#!/usr/bin/env php\n<?php\nPhar::mapPhar('composer.phar');\n__HALT_COMPILER(); ?>\n"
		if err := os.WriteFile(filepath.Join(composerDir, "composer.phar"), []byte(validPhar), 0o644); err != nil {
			t.Fatalf("write fake composer.phar: %v", err)
		}

		reg, err := vhost.NewRegistry(filepath.Join(root, "config", "projects.json"))
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}

		wwwDir := filepath.Join(root, "www")
		deps := Dependencies{
			DefaultParentDir: wwwDir,
			PHPDir:           phpDir,
			PHPExePath:       phpExePath,
			PHPIniPath:       phpIniPath,
			MySQLBinDir:      filepath.Join(root, "mysql", "bin"),
			ComposerDir:      composerDir,
			HTTPPort:         8080,
			MySQLPort:        3307,
			Registry:         reg,
			Composer:         composer.NewManager(composerDir, phpExePath),
			CreateDatabase: func(ctx context.Context, dbName string) error {
				return nil
			},
		}
		return deps, reg, wwwDir
	}

	t.Run("missing php extension aborts cleanly", func(t *testing.T) {
		deps, _, _ := setupFakeLaravelRuntime(t, false)
		_, err := Create(context.Background(), CreateRequest{
			Name:     "missing-ext",
			Template: "laravel",
		}, deps)
		if err == nil || !strings.Contains(err.Error(), "pdo_mysql") || !strings.Contains(err.Error(), "zip") {
			t.Fatalf("expected error listing missing pdo_mysql and zip, got: %v", err)
		}
	})

	t.Run("composer create-project failure cleans partial dir", func(t *testing.T) {
		t.Setenv("HAVENAMP_FAKE_PHP_MODE", "fail-create")
		deps, reg, wwwDir := setupFakeLaravelRuntime(t, true)
		_, err := Create(context.Background(), CreateRequest{
			Name:     "broken-app",
			Template: "laravel",
		}, deps)
		if err == nil {
			t.Fatalf("expected Create to fail when composer create-project fails")
		}
		if _, statErr := os.Stat(filepath.Join(wwwDir, "broken-app")); !os.IsNotExist(statErr) {
			t.Fatalf("partial target directory should have been removed on failure")
		}
		if len(reg.List()) != 0 {
			t.Fatalf("registry should remain untouched on failure")
		}
	})

	t.Run("laravel full success with extensions, env patch, and migrate", func(t *testing.T) {
		t.Setenv("HAVENAMP_FAKE_PHP_MODE", "ok")
		deps, _, wwwDir := setupFakeLaravelRuntime(t, true)
		var reloaded bool
		var events []CreateProgressEvent
		deps.ReloadPHPIfNeeded = func() error {
			reloaded = true
			return nil
		}
		deps.OnProgress = func(ev CreateProgressEvent) {
			events = append(events, ev)
		}

		res, err := Create(context.Background(), CreateRequest{
			Name:       "my-laravel",
			Template:   "laravel",
			CreateDB:   true,
			RunMigrate: true,
		}, deps)
		if err != nil {
			t.Fatalf("Create laravel failed: %v", err)
		}
		if !reloaded {
			t.Fatalf("expected ReloadPHPIfNeeded to be called")
		}
		if !res.DBCreated || res.DBName != "my_laravel" || !res.Migrated {
			t.Fatalf("unexpected DB/Migrate flags: %+v", res)
		}
		if res.Project.Framework != vhost.FrameworkLaravel {
			t.Fatalf("expected FrameworkLaravel, got %q", res.Project.Framework)
		}
		if filepath.Base(res.Project.DocumentRoot) != "public" {
			t.Fatalf("expected public DocumentRoot, got %q", res.Project.DocumentRoot)
		}

		// Check php.ini extensions enabled.
		report, err := drivers.InspectPHPExtensions(deps.PHPDir)
		if err != nil {
			t.Fatalf("InspectPHPExtensions: %v", err)
		}
		enabledCount := 0
		for _, st := range report.Extensions {
			if st.Enabled {
				enabledCount++
			}
		}
		if enabledCount != 6 {
			t.Fatalf("expected all 6 Laravel extensions enabled, got %d (%+v)", enabledCount, report.Extensions)
		}

		// Check .env patched.
		envBytes, err := os.ReadFile(filepath.Join(wwwDir, "my-laravel", ".env"))
		if err != nil {
			t.Fatalf("read .env: %v", err)
		}
		envStr := string(envBytes)
		for _, want := range []string{
			"APP_URL=http://my-laravel.test:8080",
			"DB_CONNECTION=mysql",
			"DB_HOST=127.0.0.1",
			"DB_PORT=3307",
			"DB_DATABASE=my_laravel",
			"DB_USERNAME=root",
			"DB_PASSWORD=",
		} {
			if !strings.Contains(envStr, want) {
				t.Fatalf(".env missing %q:\n%s", want, envStr)
			}
		}

		// Verify streaming progress captured command stdout.
		var sawMigrateOut bool
		for _, ev := range events {
			if ev.Stage == "migrate" && strings.Contains(ev.Line, "DONE") {
				sawMigrateOut = true
			}
		}
		if !sawMigrateOut {
			t.Fatalf("expected streamed migrate output in progress events, got %+v", events)
		}
	})

	t.Run("migrate failure produces warning without failing project creation", func(t *testing.T) {
		t.Setenv("HAVENAMP_FAKE_PHP_MODE", "fail-migrate")
		deps, reg, _ := setupFakeLaravelRuntime(t, true)
		res, err := Create(context.Background(), CreateRequest{
			Name:       "migrate-warn",
			Template:   "laravel",
			CreateDB:   true,
			RunMigrate: true,
		}, deps)
		if err != nil {
			t.Fatalf("Create should succeed even if migrate fails: %v", err)
		}
		if res.Migrated {
			t.Fatalf("Migrated should be false when migrate fails")
		}
		if len(res.Warnings) == 0 {
			t.Fatalf("expected warning when migrate fails")
		}
		if len(reg.List()) != 1 {
			t.Fatalf("project should still be registered")
		}
	})
}

func copySelfAsExe(t *testing.T, destPath string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatalf("open self exe: %v", err)
	}
	defer func() { _ = src.Close() }()

	dst, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("create fake exe: %v", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatalf("copy fake exe: %v", err)
	}
	if err := dst.Close(); err != nil {
		t.Fatalf("close fake exe: %v", err)
	}
}

func TestRunStreamingCommandCancelKillsChildHoldingStdoutPipe(t *testing.T) {
	t.Setenv("HAVENAMP_FAKE_PHP_MODE", "spawn-hanging-child")
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	childReady := make(chan struct{})
	var sawReady bool
	deps := Dependencies{
		OnProgress: func(ev CreateProgressEvent) {
			if strings.Contains(ev.Line, "CHILD_HOLDING_PIPE") && !sawReady {
				sawReady = true
				close(childReady)
			}
		},
	}

	done := make(chan error, 1)
	go func() {
		done <- runStreamingCommand(ctx, selfExe, []string{"hang"}, "", "composer-create", deps)
	}()

	select {
	case <-childReady:
	case <-time.After(5 * time.Second):
		t.Fatal("child process tidak sempat menulis ke StdoutPipe")
	}

	startCancel := time.Now()
	cancel()

	select {
	case runErr := <-done:
		if runErr == nil {
			t.Fatal("runStreamingCommand seharusnya mengembalikan error saat dibatalkan")
		}
		if elapsed := time.Since(startCancel); elapsed > 6*time.Second {
			t.Fatalf("pembatalan terlalu lambat (%v), seharusnya selesai cepat lewat KillProcessTree", elapsed)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("runStreamingCommand menggantung saat subproses anak menahan StdoutPipe")
	}
}
