//go:build windows

package db

import (
    "bytes"
    "context"
    "errors"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "regexp"
    "strconv"
    "strings"
    "syscall"
    "time"
)

const (
    createNoWindowFlag uint32 = 0x08000000
    defaultMySQLHost          = "127.0.0.1"
    defaultMySQLPort          = 3306
    defaultMySQLUser          = "root"
    maxDBNameLength           = 64
    dbQueryTimeout            = 15 * time.Second
    sqlImportTimeout          = 10 * time.Minute
    sqlExportTimeout          = 10 * time.Minute
)

var (
    validDBNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{1,64}$`)
    systemDatabases    = map[string]struct{}{
        "information_schema": {},
        "mysql":              {},
        "performance_schema": {},
        "sys":                {},
    }
)

// DatabaseInfo merangkum identitas dan ukuran satu database pengguna pada MySQL lokal.
type DatabaseInfo struct {
    Name   string  `json:"name"`
    Tables int     `json:"tables"`
    SizeMB float64 `json:"sizeMb"`
}

// MySQLManagerConfig mengatur lokasi binary CLI MySQL serta kredensial koneksi lokal.
type MySQLManagerConfig struct {
    MySQLBinDir string
    Host        string
    Port        int
    User        string
    Password    string
}

// MySQLManager mengeksekusi operasi CRUD database dan streaming impor/ekspor SQL
// langsung melalui binary resmi mysql.exe dan mysqldump.exe.
type MySQLManager struct {
    cfg MySQLManagerConfig
}

// NewMySQLManager membuat pengelola database MySQL dengan nilai bawaan aman untuk lokal.
func NewMySQLManager(cfg MySQLManagerConfig) *MySQLManager {
    if strings.TrimSpace(cfg.Host) == "" {
        cfg.Host = defaultMySQLHost
    }
    if cfg.Port <= 0 {
        cfg.Port = defaultMySQLPort
    }
    if strings.TrimSpace(cfg.User) == "" {
        cfg.User = defaultMySQLUser
    }
    return &MySQLManager{cfg: cfg}
}

// ValidateDatabaseName memastikan nama database hanya memakai huruf, angka, dan underscore
// serta menolak nama database sistem internal MySQL.
func ValidateDatabaseName(name string) error {
    trimmed := strings.TrimSpace(name)
    if trimmed == "" {
        return errors.New("nama database tidak boleh kosong")
    }
    if len(trimmed) > maxDBNameLength {
        return fmt.Errorf("nama database melebihi batas %d karakter", maxDBNameLength)
    }
    if !validDBNamePattern.MatchString(trimmed) {
        return fmt.Errorf("nama database %q hanya boleh berisi huruf, angka, dan underscore (_)", name)
    }
    if _, isSystem := systemDatabases[strings.ToLower(trimmed)]; isSystem {
        return fmt.Errorf("database sistem %q dilindungi dan tidak boleh diubah", trimmed)
    }
    return nil
}

// ListDatabases mengembalikan daftar seluruh database buatan pengguna beserta jumlah tabel dan ukurannya.
func (m *MySQLManager) ListDatabases(ctx context.Context) ([]DatabaseInfo, error) {
    query := `SELECT s.SCHEMA_NAME, COUNT(t.TABLE_NAME), ROUND(COALESCE(SUM(t.DATA_LENGTH + t.INDEX_LENGTH), 0) / 1048576, 2) ` +
        `FROM information_schema.SCHEMATA s ` +
        `LEFT JOIN information_schema.TABLES t ON s.SCHEMA_NAME = t.TABLE_SCHEMA ` +
        `WHERE s.SCHEMA_NAME NOT IN ('information_schema','mysql','performance_schema','sys') ` +
        `GROUP BY s.SCHEMA_NAME ORDER BY s.SCHEMA_NAME ASC;`

    runCtx, cancel := ensureTimeout(ctx, dbQueryTimeout)
    defer cancel()

    args := append(m.baseClientArgs(), "--batch", "--skip-column-names", "-e", query)
    stdout, stderr, err := m.runCLI(runCtx, m.mysqlExe(), args...)
    if err != nil {
        return nil, fmt.Errorf("gagal membaca daftar database (%s): %w", friendlyMySQLError(stderr), err)
    }

    return parseDatabaseListOutput(stdout), nil
}

// CreateDatabase membuat database baru dengan charset utf8mb4_unicode_ci (standar Laravel).
func (m *MySQLManager) CreateDatabase(ctx context.Context, name string) error {
    return m.createDatabase(ctx, name, false)
}

// CreateDatabaseIfNotExists membuat database baru secara idempoten dengan charset utf8mb4_unicode_ci.
func (m *MySQLManager) CreateDatabaseIfNotExists(ctx context.Context, name string) error {
    return m.createDatabase(ctx, name, true)
}

func (m *MySQLManager) createDatabase(ctx context.Context, name string, ifNotExists bool) error {
    if err := ValidateDatabaseName(name); err != nil {
        return err
    }

    runCtx, cancel := ensureTimeout(ctx, dbQueryTimeout)
    defer cancel()

    clause := ""
    if ifNotExists {
        clause = "IF NOT EXISTS "
    }
    sqlStmt := fmt.Sprintf("CREATE DATABASE %s`%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", clause, strings.TrimSpace(name))
    args := append(m.baseClientArgs(), "-e", sqlStmt)
    _, stderr, err := m.runCLI(runCtx, m.mysqlExe(), args...)
    if err != nil {
        return fmt.Errorf("gagal membuat database %q (%s): %w", name, friendlyMySQLError(stderr), err)
    }
    return nil
}

// DropDatabase menghapus database pengguna secara permanen.
func (m *MySQLManager) DropDatabase(ctx context.Context, name string) error {
    if err := ValidateDatabaseName(name); err != nil {
        return err
    }

    runCtx, cancel := ensureTimeout(ctx, dbQueryTimeout)
    defer cancel()

    sqlStmt := fmt.Sprintf("DROP DATABASE `%s`;", strings.TrimSpace(name))
    args := append(m.baseClientArgs(), "-e", sqlStmt)
    _, stderr, err := m.runCLI(runCtx, m.mysqlExe(), args...)
    if err != nil {
        return fmt.Errorf("gagal menghapus database %q (%s): %w", name, friendlyMySQLError(stderr), err)
    }
    return nil
}

// ImportSQL mengalirkan file .sql langsung ke stdin mysql.exe agar impor file besar tetap hemat RAM.
func (m *MySQLManager) ImportSQL(ctx context.Context, dbName string, sqlFilePath string) error {
    if err := ValidateDatabaseName(dbName); err != nil {
        return err
    }

    cleanedPath := filepath.Clean(strings.TrimSpace(sqlFilePath))
    info, err := os.Stat(cleanedPath)
    if err != nil {
        return fmt.Errorf("file SQL %q tidak ditemukan: %w", sqlFilePath, err)
    }
    if info.IsDir() {
        return fmt.Errorf("path %q adalah folder, bukan file .sql", sqlFilePath)
    }
    if !strings.EqualFold(filepath.Ext(cleanedPath), ".sql") {
        return fmt.Errorf("format file %q tidak didukung, pilih file berakhiran .sql", filepath.Base(cleanedPath))
    }

    mysqlBin := m.mysqlExe()
    if !fileExists(mysqlBin) {
        return fmt.Errorf("binary mysql.exe tidak ditemukan di %s", mysqlBin)
    }

    sqlFile, err := os.Open(cleanedPath)
    if err != nil {
        return fmt.Errorf("gagal membuka file SQL %s: %w", cleanedPath, err)
    }
    defer func() {
        _ = sqlFile.Close()
    }()

    runCtx, cancel := ensureTimeout(ctx, sqlImportTimeout)
    defer cancel()

    args := append(m.baseClientArgs(), "--default-character-set=utf8mb4", strings.TrimSpace(dbName))
    cmd := exec.CommandContext(runCtx, mysqlBin, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    cmd.Stdin = sqlFile

    var stderrBuf bytes.Buffer
    cmd.Stderr = &stderrBuf

    if err := cmd.Run(); err != nil {
        return fmt.Errorf("impor SQL ke %q gagal (%s): %w", dbName, friendlyMySQLError(stderrBuf.String()), err)
    }
    return nil
}

// ExportSQL mengekspor satu database ke file .sql secara atomik melalui mysqldump.exe.
func (m *MySQLManager) ExportSQL(ctx context.Context, dbName string, outFilePath string) error {
    if err := ValidateDatabaseName(dbName); err != nil {
        return err
    }
    cleanedOut := filepath.Clean(strings.TrimSpace(outFilePath))
    if cleanedOut == "" || cleanedOut == "." {
        return errors.New("path file tujuan ekspor SQL tidak boleh kosong")
    }
    if !strings.EqualFold(filepath.Ext(cleanedOut), ".sql") {
        return fmt.Errorf("format file ekspor %q tidak didukung, gunakan akhiran .sql", filepath.Base(cleanedOut))
    }

    dumpBin := m.mysqldumpExe()
    if !fileExists(dumpBin) {
        return fmt.Errorf("binary mysqldump.exe tidak ditemukan di %s", dumpBin)
    }

    if err := os.MkdirAll(filepath.Dir(cleanedOut), 0o755); err != nil {
        return fmt.Errorf("gagal membuat direktori tujuan ekspor: %w", err)
    }

    tmpPath := cleanedOut + ".tmp"
    outFile, err := os.Create(tmpPath)
    if err != nil {
        return fmt.Errorf("gagal membuat file sementara ekspor %s: %w", tmpPath, err)
    }

    runCtx, cancel := ensureTimeout(ctx, sqlExportTimeout)
    defer cancel()

    args := append(
        m.baseClientArgs(),
        "--single-transaction",
        "--routines",
        "--triggers",
        "--hex-blob",
        "--default-character-set=utf8mb4",
        strings.TrimSpace(dbName),
    )
    cmd := exec.CommandContext(runCtx, dumpBin, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    cmd.Stdout = outFile

    var stderrBuf bytes.Buffer
    cmd.Stderr = &stderrBuf

    runErr := cmd.Run()
    closeErr := outFile.Close()
    if runErr != nil {
        _ = os.Remove(tmpPath)
        return fmt.Errorf("ekspor database %q gagal (%s): %w", dbName, friendlyMySQLError(stderrBuf.String()), runErr)
    }
    if closeErr != nil {
        _ = os.Remove(tmpPath)
        return fmt.Errorf("gagal menutup file hasil ekspor: %w", closeErr)
    }

    if err := os.Rename(tmpPath, cleanedOut); err != nil {
        _ = os.Remove(tmpPath)
        return fmt.Errorf("gagal menyimpan file ekspor %s: %w", cleanedOut, err)
    }
    return nil
}

func (m *MySQLManager) mysqlExe() string {
    return filepath.Join(m.cfg.MySQLBinDir, "mysql.exe")
}

func (m *MySQLManager) mysqldumpExe() string {
    return filepath.Join(m.cfg.MySQLBinDir, "mysqldump.exe")
}

func (m *MySQLManager) baseClientArgs() []string {
    args := []string{
        "--protocol=tcp",
        "--ssl-mode=DISABLED",
        "-h", m.cfg.Host,
        "-P", strconv.Itoa(m.cfg.Port),
        "-u", m.cfg.User,
    }
    if m.cfg.Password != "" {
        args = append(args, "-p"+m.cfg.Password)
    }
    return args
}

func (m *MySQLManager) runCLI(ctx context.Context, binary string, args ...string) (string, string, error) {
    if !fileExists(binary) {
        return "", "", fmt.Errorf("binary %s tidak ditemukan", binary)
    }

    cmd := exec.CommandContext(ctx, binary, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }

    var stdoutBuf, stderrBuf bytes.Buffer
    cmd.Stdout = &stdoutBuf
    cmd.Stderr = &stderrBuf

    err := cmd.Run()
    return stdoutBuf.String(), stderrBuf.String(), err
}

func parseDatabaseListOutput(raw string) []DatabaseInfo {
    normalized := strings.ReplaceAll(raw, "\r\n", "\n")
    lines := strings.Split(strings.TrimSpace(normalized), "\n")

    result := make([]DatabaseInfo, 0, len(lines))
    for _, line := range lines {
        trimmed := strings.TrimSpace(line)
        if trimmed == "" {
            continue
        }
        cols := strings.Split(trimmed, "\t")
        name := strings.TrimSpace(cols[0])
        if name == "" {
            continue
        }

        info := DatabaseInfo{Name: name}
        if len(cols) >= 2 {
            if tables, err := strconv.Atoi(strings.TrimSpace(cols[1])); err == nil {
                info.Tables = tables
            }
        }
        if len(cols) >= 3 {
            if sizeMB, err := strconv.ParseFloat(strings.TrimSpace(cols[2]), 64); err == nil {
                info.SizeMB = sizeMB
            }
        }
        result = append(result, info)
    }
    return result
}

func friendlyMySQLError(stderr string) string {
    cleaned := strings.TrimSpace(stderr)
    if cleaned == "" {
        return "pastikan layanan MySQL sedang berjalan"
    }
    return cleaned
}

func ensureTimeout(ctx context.Context, fallback time.Duration) (context.Context, context.CancelFunc) {
    if ctx == nil {
        return context.WithTimeout(context.Background(), fallback)
    }
    if _, hasDeadline := ctx.Deadline(); hasDeadline {
        return ctx, func() {}
    }
    return context.WithTimeout(ctx, fallback)
}

func fileExists(path string) bool {
    info, err := os.Stat(path)
    return err == nil && !info.IsDir()
}