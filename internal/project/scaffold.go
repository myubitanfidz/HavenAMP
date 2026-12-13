//go:build windows

package project

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"havenamp/internal/composer"
	"havenamp/internal/core"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
)

const (
	createNoWindowFlag uint32 = 0x08000000
	maxScannerToken           = 256 * 1024
)

var (
	validProjectNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	validDBNamePattern      = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

	windowsReservedNames = map[string]struct{}{
		"con": {}, "prn": {}, "aux": {}, "nul": {},
		"com1": {}, "com2": {}, "com3": {}, "com4": {}, "com5": {},
		"com6": {}, "com7": {}, "com8": {}, "com9": {},
		"lpt1": {}, "lpt2": {}, "lpt3": {}, "lpt4": {}, "lpt5": {},
		"lpt6": {}, "lpt7": {}, "lpt8": {}, "lpt9": {},
	}

	systemDatabases = map[string]struct{}{
		"information_schema": {},
		"mysql":              {},
		"performance_schema": {},
		"sys":                {},
	}

	laravelRequiredExtensions = []string{
		"curl",
		"fileinfo",
		"mbstring",
		"openssl",
		"pdo_mysql",
		"zip",
	}
)

// CreateRequest describes user input for scaffolding a new local project.
type CreateRequest struct {
	Name       string `json:"name"`
	Template   string `json:"template"`
	ParentDir  string `json:"parentDir,omitempty"`
	CreateDB   bool   `json:"createDb"`
	DBName     string `json:"dbName,omitempty"`
	RunMigrate bool   `json:"runMigrate"`
}

// CreateProgressEvent reports streaming progress during project creation.
type CreateProgressEvent struct {
	Stage   string `json:"stage"`
	Line    string `json:"line"`
	Percent int    `json:"percent,omitempty"`
}

// CreateResult summarizes the created project, DB/migration outcome, and sync status.
type CreateResult struct {
	Project     vhost.Project   `json:"project"`
	Projects    []vhost.Project `json:"projects"`
	DBCreated   bool            `json:"dbCreated"`
	DBName      string          `json:"dbName,omitempty"`
	Migrated    bool            `json:"migrated"`
	HostsSynced bool            `json:"hostsSynced"`
	NginxReload bool            `json:"nginxReloaded"`
	Warnings    []string        `json:"warnings,omitempty"`
}

// Dependencies injects runtime paths, managers, and hooks required by Create.
type Dependencies struct {
	DefaultParentDir   string
	PHPDir             string
	PHPExePath         string
	PHPIniPath         string
	MySQLBinDir        string
	ComposerDir        string
	HTTPPort           int
	MySQLPort          int
	Registry           *vhost.Registry
	Composer           *composer.Manager
	EnsureMySQLRunning func() error
	CreateDatabase     func(ctx context.Context, dbName string) error
	ReloadPHPIfNeeded  func() error
	SyncProject        func(p vhost.Project) (hostsSynced bool, nginxReloaded bool, warning string)
	OnProgress         func(CreateProgressEvent)
}

// ValidateProjectName normalizes and validates a project slug against hostname and Windows rules.
func ValidateProjectName(name string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "" {
		return "", errors.New("nama proyek tidak boleh kosong")
	}
	if !validProjectNamePattern.MatchString(normalized) {
		return "", fmt.Errorf("nama proyek %q hanya boleh berisi huruf kecil, angka, dan tanda hubung (-), serta diawali dan diakhiri huruf/angka", name)
	}
	if _, reserved := windowsReservedNames[normalized]; reserved {
		return "", fmt.Errorf("nama proyek %q merupakan nama perangkat terlarang di Windows", normalized)
	}
	if domain, err := vhost.NormalizeDomain(normalized); err == nil && vhost.IsReservedDomain(domain) {
		return "", fmt.Errorf("nama proyek %q dicadangkan oleh HavenAMP (domain %s)", normalized, domain)
	}
	return normalized, nil
}

// ValidateDBName validates a MySQL database name and rejects protected system schemas.
func ValidateDBName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", errors.New("nama database tidak boleh kosong")
	}
	if !validDBNamePattern.MatchString(trimmed) {
		return "", fmt.Errorf("nama database %q hanya boleh berisi huruf kecil, angka, dan underscore (_), maksimal 64 karakter", name)
	}
	if _, sysDB := systemDatabases[trimmed]; sysDB {
		return "", fmt.Errorf("nama database sistem %q tidak boleh digunakan", trimmed)
	}
	return trimmed, nil
}

// ValidateTemplate validates and normalizes the requested project template.
func ValidateTemplate(tmpl string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(tmpl))
	switch normalized {
	case "starter", "empty", "laravel":
		return normalized, nil
	default:
		return "", fmt.Errorf("template %q tidak dikenali (pilih: starter, empty, laravel)", tmpl)
	}
}

// SafeTargetDir resolves parentDir + projectName safely, preventing traversal and collisions.
func SafeTargetDir(parentDir, projectName string) (string, error) {
	validName, err := ValidateProjectName(projectName)
	if err != nil {
		return "", err
	}

	cleanedParent := strings.TrimSpace(parentDir)
	if cleanedParent == "" {
		return "", errors.New("direktori induk proyek tidak boleh kosong")
	}

	absParent, err := filepath.Abs(filepath.Clean(cleanedParent))
	if err != nil {
		return "", fmt.Errorf("direktori induk %q tidak valid: %w", parentDir, err)
	}

	target := filepath.Join(absParent, validName)
	if filepath.Dir(target) != absParent {
		return "", fmt.Errorf("jalur proyek %q keluar dari direktori induk", target)
	}

	if _, statErr := os.Stat(target); statErr == nil {
		return "", fmt.Errorf("folder proyek %q sudah ada", target)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", fmt.Errorf("gagal memeriksa folder %q: %w", target, statErr)
	}

	return target, nil
}

// Create scaffolds a new project, optionally creates its MySQL database, registers it, and syncs vhosts.
func Create(ctx context.Context, req CreateRequest, deps Dependencies) (CreateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	validName, err := ValidateProjectName(req.Name)
	if err != nil {
		return CreateResult{}, err
	}
	validTmpl, err := ValidateTemplate(req.Template)
	if err != nil {
		return CreateResult{}, err
	}

	var validDB string
	if req.CreateDB {
		rawDB := strings.TrimSpace(req.DBName)
		if rawDB == "" {
			rawDB = strings.ReplaceAll(validName, "-", "_")
		}
		validDB, err = ValidateDBName(rawDB)
		if err != nil {
			return CreateResult{}, err
		}
	}

	parentDir := strings.TrimSpace(req.ParentDir)
	if parentDir == "" {
		parentDir = strings.TrimSpace(deps.DefaultParentDir)
	}
	targetDir, err := SafeTargetDir(parentDir, validName)
	if err != nil {
		return CreateResult{}, err
	}

	if deps.Registry == nil {
		return CreateResult{}, errors.New("registry proyek belum dikonfigurasi")
	}
	domain := validName + ".test"
	if existing, found := deps.Registry.FindByDomain(domain); found {
		return CreateResult{}, fmt.Errorf("domain %q sudah terdaftar oleh proyek %q", domain, existing.Name)
	}

	emitCreateProgress(deps.OnProgress, CreateProgressEvent{
		Stage:   "validating",
		Line:    fmt.Sprintf("Memvalidasi proyek %s (%s)...", validName, validTmpl),
		Percent: 5,
	})

	switch validTmpl {
	case "empty":
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return CreateResult{}, fmt.Errorf("gagal membuat folder proyek %s: %w", targetDir, err)
		}
		emitCreateProgress(deps.OnProgress, CreateProgressEvent{
			Stage:   "scaffolding",
			Line:    "Folder proyek kosong berhasil dibuat.",
			Percent: 60,
		})

	case "starter":
		if err := scaffoldStarterProject(targetDir, validName, domain); err != nil {
			return CreateResult{}, err
		}
		emitCreateProgress(deps.OnProgress, CreateProgressEvent{
			Stage:   "scaffolding",
			Line:    "Template PHP Starter berhasil dibuat.",
			Percent: 60,
		})

	case "laravel":
		if err := scaffoldLaravelProject(ctx, targetDir, deps); err != nil {
			_ = os.RemoveAll(targetDir)
			return CreateResult{}, err
		}
	}

	result := CreateResult{}

	if req.CreateDB {
		emitCreateProgress(deps.OnProgress, CreateProgressEvent{
			Stage:   "database",
			Line:    fmt.Sprintf("Menyiapkan database MySQL %s...", validDB),
			Percent: 80,
		})
		if dbWarn := createProjectDatabase(ctx, validDB, deps); dbWarn != "" {
			result.Warnings = append(result.Warnings, dbWarn)
		} else {
			result.DBCreated = true
			result.DBName = validDB
		}
	}

	if validTmpl == "laravel" {
		dbForEnv := validDB
		if dbForEnv == "" {
			dbForEnv = strings.ReplaceAll(validName, "-", "_")
		}
		if err := patchCreatedLaravelEnv(targetDir, domain, dbForEnv, deps); err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("Gagal memperbarui .env Laravel: %v", err))
		}

		if req.RunMigrate && result.DBCreated {
			emitCreateProgress(deps.OnProgress, CreateProgressEvent{
				Stage:   "migrate",
				Line:    "Menjalankan php artisan migrate --force...",
				Percent: 90,
			})
			if err := runLaravelMigrate(ctx, targetDir, deps); err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("Migrasi database gagal: %v", err))
			} else {
				result.Migrated = true
			}
		}
	}

	proj, err := deps.Registry.Add(targetDir, domain)
	if err != nil {
		return CreateResult{}, err
	}
	result.Project = proj

	if deps.SyncProject != nil {
		hostsSynced, nginxReloaded, syncWarn := deps.SyncProject(proj)
		result.HostsSynced = hostsSynced
		result.NginxReload = nginxReloaded
		if strings.TrimSpace(syncWarn) != "" {
			result.Warnings = append(result.Warnings, strings.TrimSpace(syncWarn))
		}
	}

	result.Projects = deps.Registry.List()
	emitCreateProgress(deps.OnProgress, CreateProgressEvent{
		Stage:   "done",
		Line:    fmt.Sprintf("Proyek %s siap diakses di http://%s", validName, domain),
		Percent: 100,
	})

	return result, nil
}

func scaffoldStarterProject(targetDir, projectName, domain string) error {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("gagal membuat folder proyek %s: %w", targetDir, err)
	}

	escapedName := html.EscapeString(projectName)
	escapedDomain := html.EscapeString(domain)
	indexContent := fmt.Sprintf(`<?php
declare(strict_types=1);
?><!doctype html>
<html lang="id">
<head>
  <meta charset="utf-8">
  <title>%s — Siap</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 3rem auto; max-width: 640px; padding: 0 1.25rem; color: #0f172a; }
    .badge { display: inline-block; padding: 0.2rem 0.6rem; border-radius: 999px; background: #dcfce7; color: #166534; font-size: 0.85rem; font-weight: 600; }
    code { background: #f1f5f9; padding: 0.15rem 0.4rem; border-radius: 4px; }
  </style>
</head>
<body>
  <span class="badge">Siap</span>
  <h1>Proyek %s</h1>
  <p>Domain lokal: <code>%s</code></p>
  <p>Versi PHP aktif: <code><?= htmlspecialchars(phpversion(), ENT_QUOTES, 'UTF-8') ?></code></p>
</body>
</html>
`, escapedName, escapedName, escapedDomain)

	if err := writeFileAtomic(filepath.Join(targetDir, "index.php"), []byte(indexContent)); err != nil {
		return fmt.Errorf("gagal menulis index.php starter: %w", err)
	}
	return nil
}

func scaffoldLaravelProject(ctx context.Context, targetDir string, deps Dependencies) error {
	if strings.TrimSpace(deps.PHPExePath) == "" {
		return errors.New("path php.exe belum dikonfigurasi")
	}
	if deps.Composer == nil {
		return errors.New("composer manager belum dikonfigurasi")
	}

	emitCreateProgress(deps.OnProgress, CreateProgressEvent{
		Stage:   "php-extensions",
		Line:    "Memeriksa dan mengaktifkan ekstensi PHP wajib Laravel...",
		Percent: 10,
	})

	enabled, err := sys.EnableAvailableExtensions(deps.PHPIniPath, deps.PHPDir, laravelRequiredExtensions)
	if err != nil {
		return fmt.Errorf("gagal menyiapkan ekstensi PHP Laravel: %w", err)
	}
	if missing := findMissingExtensions(laravelRequiredExtensions, enabled); len(missing) > 0 {
		return fmt.Errorf("ekstensi PHP wajib Laravel tidak tersedia di %s: %s", deps.PHPDir, strings.Join(missing, ", "))
	}

	if deps.ReloadPHPIfNeeded != nil {
		if err := deps.ReloadPHPIfNeeded(); err != nil {
			return fmt.Errorf("gagal memuat ulang layanan PHP: %w", err)
		}
	}

	pharPath, err := deps.Composer.Ensure(ctx, func(p composer.Progress) {
		emitCreateProgress(deps.OnProgress, CreateProgressEvent{
			Stage:   "composer",
			Line:    fmt.Sprintf("Menyiapkan Composer (%d%%)...", p.Percent),
			Percent: p.Percent,
		})
	})
	if err != nil {
		return fmt.Errorf("gagal menyiapkan Composer: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		return fmt.Errorf("gagal membuat direktori induk %s: %w", filepath.Dir(targetDir), err)
	}

	emitCreateProgress(deps.OnProgress, CreateProgressEvent{
		Stage:   "composer-create",
		Line:    "Menjalankan composer create-project laravel/laravel...",
		Percent: 25,
	})

	args := []string{
		pharPath,
		"create-project",
		"laravel/laravel",
		targetDir,
		"--no-interaction",
		"--prefer-dist",
	}
	if err := runStreamingCommand(ctx, deps.PHPExePath, args, "", "composer-create", deps); err != nil {
		return fmt.Errorf("composer create-project laravel/laravel gagal: %w", err)
	}

	return nil
}

func findMissingExtensions(required []string, enabled []string) []string {
	enabledSet := make(map[string]struct{}, len(enabled))
	for _, ext := range enabled {
		enabledSet[strings.ToLower(strings.TrimSpace(ext))] = struct{}{}
	}
	var missing []string
	for _, req := range required {
		if _, ok := enabledSet[strings.ToLower(req)]; !ok {
			missing = append(missing, req)
		}
	}
	return missing
}

func createProjectDatabase(ctx context.Context, dbName string, deps Dependencies) string {
	if deps.EnsureMySQLRunning != nil {
		if err := deps.EnsureMySQLRunning(); err != nil {
			return fmt.Sprintf("Database %s tidak dibuat karena MySQL gagal dijalankan: %v", dbName, err)
		}
	}
	if deps.CreateDatabase == nil {
		return fmt.Sprintf("Database %s tidak dibuat karena pengelola MySQL belum dikonfigurasi", dbName)
	}
	if err := deps.CreateDatabase(ctx, dbName); err != nil {
		return fmt.Sprintf("Database %s gagal dibuat: %v", dbName, err)
	}
	return ""
}

func patchCreatedLaravelEnv(targetDir, domain, dbName string, deps Dependencies) error {
	httpPort := deps.HTTPPort
	if httpPort <= 0 {
		httpPort = 80
	}
	appURL := "http://" + domain
	if httpPort != 80 {
		appURL = fmt.Sprintf("http://%s:%d", domain, httpPort)
	}

	mysqlPort := deps.MySQLPort
	if mysqlPort <= 0 {
		mysqlPort = 3306
	}

	return PatchLaravelEnv(filepath.Join(targetDir, ".env"), LaravelEnvParams{
		AppURL:       appURL,
		DBConnection: "mysql",
		DBHost:       "127.0.0.1",
		DBPort:       mysqlPort,
		DBDatabase:   dbName,
		DBUsername:   "root",
		DBPassword:   "",
	})
}

func runLaravelMigrate(ctx context.Context, targetDir string, deps Dependencies) error {
	if strings.TrimSpace(deps.PHPExePath) == "" {
		return errors.New("path php.exe belum dikonfigurasi")
	}
	return runStreamingCommand(ctx, deps.PHPExePath, []string{"artisan", "migrate", "--force"}, targetDir, "migrate", deps)
}

func runStreamingCommand(ctx context.Context, exePath string, args []string, workDir string, stage string, deps Dependencies) error {
	cmd := exec.CommandContext(ctx, exePath, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindowFlag,
	}
	cmd.Env = buildCommandEnv(deps.PHPDir, deps.MySQLBinDir, deps.ComposerDir)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return core.KillProcessTree(cmd.Process.Pid)
	}
	cmd.WaitDelay = 3 * time.Second

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("membuka pipe output: %w", err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("menjalankan perintah: %w", err)
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerToken)

	var tail []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		tail = append(tail, line)
		if len(tail) > 8 {
			tail = tail[len(tail)-8:]
		}
		emitCreateProgress(deps.OnProgress, CreateProgressEvent{
			Stage: stage,
			Line:  line,
		})
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()

	if waitErr != nil {
		if len(tail) > 0 {
			return fmt.Errorf("%w (%s)", waitErr, strings.Join(tail, " | "))
		}
		return waitErr
	}
	if scanErr != nil {
		return fmt.Errorf("membaca output proses: %w", scanErr)
	}
	return nil
}

func buildCommandEnv(dirs ...string) []string {
	var prepended []string
	for _, d := range dirs {
		cleaned := strings.TrimSpace(d)
		if cleaned != "" {
			prepended = append(prepended, filepath.Clean(cleaned))
		}
	}

	env := os.Environ()
	if len(prepended) == 0 {
		return env
	}

	prefix := strings.Join(prepended, string(os.PathListSeparator))
	out := make([]string, 0, len(env)+1)
	foundPath := false
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx > 0 && strings.EqualFold(entry[:idx], "PATH") {
			existing := entry[idx+1:]
			if existing != "" {
				out = append(out, entry[:idx]+"="+prefix+string(os.PathListSeparator)+existing)
			} else {
				out = append(out, entry[:idx]+"="+prefix)
			}
			foundPath = true
			continue
		}
		out = append(out, entry)
	}
	if !foundPath {
		out = append(out, "PATH="+prefix)
	}
	return out
}

func emitCreateProgress(cb func(CreateProgressEvent), ev CreateProgressEvent) {
	if cb != nil {
		cb(ev)
	}
}
