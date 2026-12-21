//go:build windows

package db

import (
    "bytes"
    "context"
    "errors"
    "fmt"
    "io"
    "os"
    "os/exec"
    "path/filepath"
    "regexp"
    "strconv"
    "strings"
    "sync"
    "syscall"
    "time"

    "havenamp/internal/core"
    "havenamp/internal/sys"
)

const (
    createNoWindowFlag uint32 = 0x08000000
    defaultMySQLHost          = "127.0.0.1"
    defaultMySQLPort          = 3306
    defaultMySQLUser          = "root"
    maxDBNameLength           = 64
    dbQueryTimeout         = 15 * time.Second
    sqlImportTimeout       = 10 * time.Minute
    sqlExportTimeout       = 10 * time.Minute
    sqlCloneTimeout        = 10 * time.Minute
    maxCapturedStderrBytes = 64 << 10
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
    TempDir     string
    Host        string
    Port        int
    User        string
    Password    string
}

// MySQLManager mengeksekusi operasi CRUD database dan streaming impor/ekspor SQL
// langsung melalui binary resmi mysql.exe dan mysqldump.exe.
type MySQLManager struct {
    cfg        MySQLManagerConfig
    cmdContext func(ctx context.Context, name string, args ...string) *exec.Cmd
}

func (m *MySQLManager) commandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
    if m != nil && m.cmdContext != nil {
        return m.cmdContext(ctx, name, args...)
    }
    return exec.CommandContext(ctx, name, args...)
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

// ClientConfig mengembalikan konfigurasi koneksi aktif (host, port, user, password)
// agar subsistem impor/backup memakai kredensial yang seragam.
func (m *MySQLManager) ClientConfig() (host string, port int, user string, password string) {
    if m == nil {
        return defaultMySQLHost, defaultMySQLPort, defaultMySQLUser, ""
    }
    return m.cfg.Host, m.cfg.Port, m.cfg.User, m.cfg.Password
}

func (m *MySQLManager) resolveJobSpec(ctx context.Context, binary string, args []string) core.JobProcessSpec {
    if m != nil && m.cmdContext != nil {
        cmd := m.cmdContext(ctx, binary, args...)
        var cmdArgs []string
        if len(cmd.Args) > 1 {
            cmdArgs = cmd.Args[1:]
        }
        return core.JobProcessSpec{
            Binary:  cmd.Path,
            Args:    cmdArgs,
            WorkDir: cmd.Dir,
            Env:     cmd.Env,
        }
    }
    return core.JobProcessSpec{
        Binary:  binary,
        Args:    args,
        WorkDir: filepath.Dir(binary),
    }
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

    mysqlBin := m.mysqlExe()
    if !fileExists(mysqlBin) {
        return nil, fmt.Errorf("binary %s tidak ditemukan", mysqlBin)
    }
    cnfPath, cleanup, err := m.writeTempDefaultsFile()
    if err != nil {
        return nil, err
    }
    defer cleanup()

    args := m.clientArgs(cnfPath, "--batch", "--skip-column-names", "-e", query)
    stdout, stderr, err := m.runCLI(runCtx, mysqlBin, args...)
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

    mysqlBin := m.mysqlExe()
    if !fileExists(mysqlBin) {
        return fmt.Errorf("binary %s tidak ditemukan", mysqlBin)
    }
    cnfPath, cleanup, err := m.writeTempDefaultsFile()
    if err != nil {
        return err
    }
    defer cleanup()

    clause := ""
    if ifNotExists {
        clause = "IF NOT EXISTS "
    }
    sqlStmt := fmt.Sprintf("CREATE DATABASE %s`%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", clause, strings.TrimSpace(name))
    args := m.clientArgs(cnfPath, "-e", sqlStmt)
    _, stderr, err := m.runCLI(runCtx, mysqlBin, args...)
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

    mysqlBin := m.mysqlExe()
    if !fileExists(mysqlBin) {
        return fmt.Errorf("binary %s tidak ditemukan", mysqlBin)
    }
    cnfPath, cleanup, err := m.writeTempDefaultsFile()
    if err != nil {
        return err
    }
    defer cleanup()

    sqlStmt := fmt.Sprintf("DROP DATABASE `%s`;", strings.TrimSpace(name))
    args := m.clientArgs(cnfPath, "-e", sqlStmt)
    _, stderr, err := m.runCLI(runCtx, mysqlBin, args...)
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

    cnfPath, cleanup, err := m.writeTempDefaultsFile()
    if err != nil {
        return err
    }
    defer cleanup()

    args := m.clientArgs(cnfPath, "--default-character-set=utf8mb4", strings.TrimSpace(dbName))
    cmd := m.commandContext(runCtx, mysqlBin, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    cmd.Stdin = sqlFile

    stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
    cmd.Stderr = stderrBuf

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

    cnfPath, cleanup, err := m.writeTempDefaultsFile()
    if err != nil {
        _ = outFile.Close()
        _ = os.Remove(tmpPath)
        return err
    }
    defer cleanup()

    args := m.clientArgs(
        cnfPath,
        "--single-transaction",
        "--routines",
        "--triggers",
        "--hex-blob",
        "--default-character-set=utf8mb4",
        strings.TrimSpace(dbName),
    )
    cmd := m.commandContext(runCtx, dumpBin, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    cmd.Stdout = outFile

    stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
    cmd.Stderr = stderrBuf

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

// CloneDatabaseStreaming menggandakan database secara streaming dari stdout mysqldump langsung
// ke stdin mysql tanpa menulis berkas .sql sementara ke disk. Jika gagal di tengah aliran,
// database target dibersihkan kembali lewat DROP DATABASE IF EXISTS.
func (m *MySQLManager) CloneDatabaseStreaming(ctx context.Context, sourceDB string, targetDB string) error {
    source := strings.TrimSpace(sourceDB)
    target := strings.TrimSpace(targetDB)
    if err := ValidateDatabaseName(source); err != nil {
        return fmt.Errorf("database sumber tidak valid: %w", err)
    }
    if err := ValidateDatabaseName(target); err != nil {
        return fmt.Errorf("database target tidak valid: %w", err)
    }
    if strings.EqualFold(source, target) {
        return fmt.Errorf("database target %q tidak boleh sama dengan database sumber %q", target, source)
    }

    mysqlBin := m.mysqlExe()
    if !fileExists(mysqlBin) {
        return fmt.Errorf("binary mysql.exe tidak ditemukan di %s", mysqlBin)
    }
    dumpBin := m.mysqldumpExe()
    if !fileExists(dumpBin) {
        return fmt.Errorf("binary mysqldump.exe tidak ditemukan di %s", dumpBin)
    }

    cnfPath, cleanup, err := m.writeTempDefaultsFile()
    if err != nil {
        return err
    }
    defer cleanup()

    charset, collation, err := m.inspectCloneSourceAndTarget(ctx, cnfPath, source, target)
    if err != nil {
        return err
    }

    createCtx, cancelCreate := ensureTimeout(ctx, dbQueryTimeout)
    createSQL := fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET %s COLLATE %s;", target, charset, collation)
    createArgs := m.clientArgs(cnfPath, "-e", createSQL)
    _, createStderr, createErr := m.runCLI(createCtx, mysqlBin, createArgs...)
    cancelCreate()
    if createErr != nil {
        return fmt.Errorf("gagal membuat database target %q (%s): %w", target, friendlyMySQLError(createStderr), createErr)
    }

    rollbackTarget := func() error {
        rbCtx, cancelRB := context.WithTimeout(context.Background(), dbQueryTimeout)
        defer cancelRB()
        dropSQL := fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", target)
        dropArgs := m.clientArgs(cnfPath, "-e", dropSQL)
        _, dropStderr, dropErr := m.runCLI(rbCtx, mysqlBin, dropArgs...)
        if dropErr != nil {
            return fmt.Errorf("%s: %w", friendlyMySQLError(dropStderr), dropErr)
        }
        return nil
    }

    runCtx, cancelRun := ensureTimeout(ctx, sqlCloneTimeout)
    defer cancelRun()
    pipeCtx, cancelPipe := context.WithCancel(runCtx)
    defer cancelPipe()

    dumpArgs := m.clientArgsForBinary(
        dumpBin,
        cnfPath,
        "--single-transaction",
        "--routines",
        "--triggers",
        "--events",
        "--hex-blob",
        "--no-create-db",
        "--default-character-set=utf8mb4",
        source,
    )
    mysqlArgs := m.clientArgsForBinary(mysqlBin, cnfPath, "--default-character-set=utf8mb4", target)

    dumpStderr := &limitedBuffer{max: maxCapturedStderrBytes}
    dumpSpec := m.resolveJobSpec(pipeCtx, dumpBin, dumpArgs)
    dumpSpec.StdoutPipe = true
    dumpSpec.Stderr = dumpStderr

    dumpProc, err := core.StartCommandInJob(pipeCtx, dumpSpec)
    if err != nil {
        rbErr := rollbackTarget()
        return joinRollbackErr(fmt.Errorf("gagal menjalankan mysqldump untuk %q: %w", source, err), rbErr)
    }
    defer func() {
        _ = dumpProc.Close()
    }()

    mysqlStderr := &limitedBuffer{max: maxCapturedStderrBytes}
    mysqlSpec := m.resolveJobSpec(pipeCtx, mysqlBin, mysqlArgs)
    mysqlSpec.StdinPipe = true
    mysqlSpec.Stderr = mysqlStderr

    mysqlProc, err := core.StartCommandInJob(pipeCtx, mysqlSpec)
    if err != nil {
        cancelPipe()
        _ = dumpProc.Close()
        _ = dumpProc.Wait()
        rbErr := rollbackTarget()
        return joinRollbackErr(fmt.Errorf("gagal menjalankan mysql untuk %q: %w", target, err), rbErr)
    }
    defer func() {
        _ = mysqlProc.Close()
    }()

    pipeCopyDone := make(chan struct{})
    go func() {
        defer close(pipeCopyDone)
        dumpOut := dumpProc.StdoutPipe()
        mysqlIn := mysqlProc.StdinPipe()
        defer func() {
            if mysqlIn != nil {
                _ = mysqlIn.Close()
            }
            if dumpOut != nil {
                _ = dumpOut.Close()
            }
        }()
        if dumpOut != nil && mysqlIn != nil {
            buf := make([]byte, 64*1024)
            _, _ = io.CopyBuffer(mysqlIn, dumpOut, buf)
        }
    }()

    dumpDone := make(chan error, 1)
    mysqlDone := make(chan error, 1)
    go func() { dumpDone <- dumpProc.Wait() }()
    go func() { mysqlDone <- mysqlProc.Wait() }()

    var dumpErr, mysqlErr error
    mysqlFailedFirst := false
    select {
    case dumpErr = <-dumpDone:
        if dumpErr != nil {
            cancelPipe()
            _ = mysqlProc.Close()
        }
        mysqlErr = <-mysqlDone
    case mysqlErr = <-mysqlDone:
        if mysqlErr != nil {
            mysqlFailedFirst = true
            cancelPipe()
            _ = dumpProc.Close()
        }
        dumpErr = <-dumpDone
    }

    _ = dumpProc.Close()
    _ = mysqlProc.Close()
    <-pipeCopyDone

    if dumpErr != nil || mysqlErr != nil {
        var baseErr error
        if mysqlFailedFirst && mysqlErr != nil {
            baseErr = fmt.Errorf("impor streaming ke %q gagal (%s): %w", target, friendlyMySQLError(mysqlStderr.String()), mysqlErr)
        } else if dumpErr != nil {
            baseErr = fmt.Errorf("ekspor streaming %q gagal (%s): %w", source, friendlyMySQLError(dumpStderr.String()), dumpErr)
        } else {
            baseErr = fmt.Errorf("impor streaming ke %q gagal (%s): %w", target, friendlyMySQLError(mysqlStderr.String()), mysqlErr)
        }
        rbErr := rollbackTarget()
        return joinRollbackErr(baseErr, rbErr)
    }

    return nil
}

func (m *MySQLManager) inspectCloneSourceAndTarget(ctx context.Context, cnfPath string, source string, target string) (string, string, error) {
    queryCtx, cancel := ensureTimeout(ctx, dbQueryTimeout)
    defer cancel()

    query := fmt.Sprintf(
        "SELECT SCHEMA_NAME, DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME "+
            "FROM information_schema.SCHEMATA "+
            "WHERE LOWER(SCHEMA_NAME) IN ('%s', '%s');",
        strings.ToLower(source),
        strings.ToLower(target),
    )
    args := m.clientArgs(cnfPath, "--batch", "--skip-column-names", "-e", query)
    stdout, stderr, err := m.runCLI(queryCtx, m.mysqlExe(), args...)
    if err != nil {
        return "", "", fmt.Errorf("gagal memeriksa skema database (%s): %w", friendlyMySQLError(stderr), err)
    }

    sourceFound := false
    charset := "utf8mb4"
    collation := "utf8mb4_unicode_ci"

    normalized := strings.ReplaceAll(stdout, "\r\n", "\n")
    for _, line := range strings.Split(strings.TrimSpace(normalized), "\n") {
        trimmed := strings.TrimSpace(line)
        if trimmed == "" {
            continue
        }
        cols := strings.Split(trimmed, "\t")
        rowName := strings.TrimSpace(cols[0])
        if strings.EqualFold(rowName, target) {
            return "", "", fmt.Errorf("database target %q sudah ada", target)
        }
        if strings.EqualFold(rowName, source) {
            sourceFound = true
            if len(cols) >= 2 {
                if cs := strings.TrimSpace(cols[1]); validDBNamePattern.MatchString(cs) {
                    charset = cs
                }
            }
            if len(cols) >= 3 {
                if col := strings.TrimSpace(cols[2]); validDBNamePattern.MatchString(col) {
                    collation = col
                }
            }
        }
    }

    if !sourceFound {
        return "", "", fmt.Errorf("database sumber %q tidak ditemukan", source)
    }
    return charset, collation, nil
}

func joinRollbackErr(baseErr error, rbErr error) error {
    if rbErr == nil {
        return baseErr
    }
    return fmt.Errorf("%w (rollback DROP DATABASE gagal: %v)", baseErr, rbErr)
}

type limitedBuffer struct {
    mu  sync.Mutex
    buf bytes.Buffer
    max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
    if b.max <= 0 {
        return len(p), nil
    }
    b.mu.Lock()
    rem := b.max - b.buf.Len()
    if rem > 0 {
        if len(p) <= rem {
            _, _ = b.buf.Write(p)
        } else {
            _, _ = b.buf.Write(p[:rem])
        }
    }
    b.mu.Unlock()
    return len(p), nil
}

func (b *limitedBuffer) String() string {
    b.mu.Lock()
    defer b.mu.Unlock()
    return b.buf.String()
}

func (m *MySQLManager) mysqlExe() string {
    for _, name := range []string{"mysql.exe", "mariadb.exe"} {
        candidate := filepath.Join(m.cfg.MySQLBinDir, name)
        if fileExists(candidate) {
            return candidate
        }
    }
    return filepath.Join(m.cfg.MySQLBinDir, "mysql.exe")
}

func (m *MySQLManager) mysqldumpExe() string {
    for _, name := range []string{"mysqldump.exe", "mariadb-dump.exe"} {
        candidate := filepath.Join(m.cfg.MySQLBinDir, name)
        if fileExists(candidate) {
            return candidate
        }
    }
    return filepath.Join(m.cfg.MySQLBinDir, "mysqldump.exe")
}

func isMariaDBClientBinary(binaryPath string) bool {
    return strings.HasPrefix(strings.ToLower(filepath.Base(binaryPath)), "mariadb")
}

func (m *MySQLManager) baseClientArgs() []string {
    return []string{
        "--protocol=tcp",
        "--ssl-mode=DISABLED",
        "-h", m.cfg.Host,
        "-P", strconv.Itoa(m.cfg.Port),
        "-u", m.cfg.User,
    }
}

func (m *MySQLManager) clientArgs(defaultsExtraFile string, extra ...string) []string {
    return m.clientArgsForBinary(m.mysqlExe(), defaultsExtraFile, extra...)
}

func (m *MySQLManager) clientArgsForBinary(binaryPath string, defaultsExtraFile string, extra ...string) []string {
    base := m.baseClientArgs()
    args := make([]string, 0, 1+len(base)+len(extra))
    args = append(args, "--defaults-extra-file="+defaultsExtraFile)
    for _, arg := range base {
        if arg == "--ssl-mode=DISABLED" && isMariaDBClientBinary(binaryPath) {
            continue
        }
        args = append(args, arg)
    }
    args = append(args, extra...)
    return args
}

func (m *MySQLManager) writeTempDefaultsFile() (string, func(), error) {
    if containsControlChars(m.cfg.Host) || containsControlChars(m.cfg.User) || containsControlChars(m.cfg.Password) {
        return "", nil, errors.New("kredensial koneksi MySQL mengandung karakter kontrol terlarang")
    }

    tempDir := strings.TrimSpace(m.cfg.TempDir)
    if tempDir == "" {
        tempDir = os.TempDir()
    }
    if err := os.MkdirAll(tempDir, 0o700); err != nil {
        return "", nil, fmt.Errorf("gagal membuat direktori sementara kredensial MySQL: %w", err)
    }

    f, err := os.CreateTemp(tempDir, "havenamp-mysql-*.cnf")
    if err != nil {
        return "", nil, fmt.Errorf("gagal membuat file sementara kredensial MySQL: %w", err)
    }
    cnfPath := f.Name()
    cleanup := func() {
        _ = os.Remove(cnfPath)
    }

    content := fmt.Sprintf(
        "[client]\nhost=\"%s\"\nport=%s\nuser=\"%s\"\npassword=\"%s\"\nprotocol=tcp\n",
        escapeINIValue(m.cfg.Host),
        strconv.Itoa(m.cfg.Port),
        escapeINIValue(m.cfg.User),
        escapeINIValue(m.cfg.Password),
    )

    _, writeErr := f.WriteString(content)
    closeErr := f.Close()
    if writeErr != nil {
        cleanup()
        return "", nil, fmt.Errorf("gagal menulis kredensial sementara MySQL: %w", writeErr)
    }
    if closeErr != nil {
        cleanup()
        return "", nil, fmt.Errorf("gagal menutup file kredensial sementara MySQL: %w", closeErr)
    }
    if err := os.Chmod(cnfPath, 0o600); err != nil {
        cleanup()
        return "", nil, fmt.Errorf("gagal mengatur izin file kredensial sementara MySQL: %w", err)
    }
    if err := sys.RestrictPathACL(cnfPath); err != nil {
        cleanup()
        return "", nil, fmt.Errorf("gagal mengunci ACL file kredensial sementara MySQL: %w", err)
    }

    return cnfPath, cleanup, nil
}

func containsControlChars(s string) bool {
    return strings.ContainsAny(s, "\r\n\x00")
}

func escapeINIValue(s string) string {
    s = strings.ReplaceAll(s, `\`, `\\`)
    s = strings.ReplaceAll(s, `"`, `\"`)
    return s
}

func (m *MySQLManager) runCLI(ctx context.Context, binary string, args ...string) (string, string, error) {
    if !fileExists(binary) {
        return "", "", fmt.Errorf("binary %s tidak ditemukan", binary)
    }

    cmd := m.commandContext(ctx, binary, args...)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }

    var stdoutBuf bytes.Buffer
    stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
    cmd.Stdout = &stdoutBuf
    cmd.Stderr = stderrBuf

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