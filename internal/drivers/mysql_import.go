//go:build windows

package drivers

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"havenamp/internal/core"
	"havenamp/internal/db"
)

const (
	defaultSQLImportHost      = "127.0.0.1"
	defaultSQLImportPort      = 3306
	defaultSQLImportUser      = "root"
	defaultSQLImportTimeout   = 30 * time.Minute
	sqlImportBufferSize       = 64 * 1024
	sqlImportStderrMaxBytes   = 4096
	sqlImportProgressInterval = 64 * time.Millisecond
	sqlImportProgressByteStep = 512 * 1024
)

// SQLImportConfig configures a streaming SQL or SQL.gz import into MySQL/MariaDB.
type SQLImportConfig struct {
	MySQLBinDir  string
	MySQLBinPath string
	Host         string
	Port         int
	User         string
	Password     string
	Timeout      time.Duration
	Runner       SQLImportRunner
}

// SQLImportProgress reports raw file bytes streamed so far.
type SQLImportProgress struct {
	BytesRead  int64
	TotalBytes int64
	IsGzip     bool
}

// SQLImportResult summarizes a completed streaming SQL import.
type SQLImportResult struct {
	Database   string
	FilePath   string
	FileName   string
	IsGzip     bool
	BytesRead  int64
	TotalBytes int64
	Duration   time.Duration
}

// SQLImportCommand describes the subprocess invocation passed to SQLImportRunner.
type SQLImportCommand struct {
	Binary string
	Args   []string
	Env    []string
	Stdin  io.Reader
	Stderr io.Writer
}

// SQLImportRunner executes the streaming SQL client command.
type SQLImportRunner interface {
	Run(ctx context.Context, req SQLImportCommand) error
}

// ValidateSQLDumpPath verifies that path points to a readable, non-empty, regular .sql or .sql.gz file.
func ValidateSQLDumpPath(path string) (os.FileInfo, bool, error) {
	f, stat, isGzip, err := openValidatedSQLDump(path)
	if err != nil {
		return nil, false, err
	}
	_ = f.Close()
	return stat, isGzip, nil
}

func openValidatedSQLDump(path string) (*os.File, os.FileInfo, bool, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, nil, false, errors.New("path file SQL tidak boleh kosong")
	}
	if strings.ContainsRune(trimmed, 0) {
		return nil, nil, false, errors.New("path file SQL mengandung karakter tidak valid")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return nil, nil, false, errors.New("path jaringan UNC tidak diizinkan")
	}

	cleanPath := filepath.Clean(trimmed)
	if strings.HasPrefix(cleanPath, `\\`) || strings.HasPrefix(cleanPath, `//`) {
		return nil, nil, false, errors.New("path jaringan UNC tidak diizinkan")
	}

	isGzip, ok := parseSQLDumpExtension(filepath.Base(cleanPath))
	if !ok {
		return nil, nil, false, fmt.Errorf("format file %q tidak didukung, pilih file .sql atau .sql.gz", filepath.Base(cleanPath))
	}

	lstatInfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, nil, false, fmt.Errorf("file SQL %q tidak dapat diakses: %w", cleanPath, err)
	}
	if lstatInfo.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleanPath, lstatInfo) {
		return nil, nil, false, fmt.Errorf("file SQL %q tidak boleh berupa symlink atau reparse point", cleanPath)
	}
	if lstatInfo.IsDir() {
		return nil, nil, false, fmt.Errorf("path %q adalah direktori, bukan file SQL", cleanPath)
	}
	if !lstatInfo.Mode().IsRegular() {
		return nil, nil, false, fmt.Errorf("file SQL %q bukan file reguler", cleanPath)
	}
	if lstatInfo.Size() <= 0 {
		return nil, nil, false, fmt.Errorf("file SQL %q kosong", cleanPath)
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, nil, false, fmt.Errorf("file SQL %q tidak dapat dibaca: %w", cleanPath, err)
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, false, fmt.Errorf("gagal membaca metadata file SQL %q: %w", cleanPath, err)
	}
	if !os.SameFile(lstatInfo, stat) || !stat.Mode().IsRegular() || stat.Size() <= 0 {
		_ = f.Close()
		return nil, nil, false, fmt.Errorf("file SQL %q berubah atau tidak valid", cleanPath)
	}

	return f, stat, isGzip, nil
}

func parseSQLDumpExtension(baseName string) (isGzip bool, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(baseName))
	var stem string
	switch {
	case strings.HasSuffix(lower, ".sql.gz"):
		stem = strings.TrimSuffix(lower, ".sql.gz")
		isGzip = true
	case strings.HasSuffix(lower, ".sql"):
		stem = strings.TrimSuffix(lower, ".sql")
	default:
		return false, false
	}
	if stem == "" || stem == "." || stem == ".." {
		return false, false
	}
	return isGzip, true
}

type stderrRingBuffer struct {
	mu   sync.Mutex
	buf  [sqlImportStderrMaxBytes]byte
	pos  int
	full bool
}

func (b *stderrRingBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(p) >= len(b.buf) {
		copy(b.buf[:], p[len(p)-len(b.buf):])
		b.pos = 0
		b.full = true
		return len(p), nil
	}

	n := copy(b.buf[b.pos:], p)
	if n < len(p) {
		copy(b.buf[:], p[n:])
		b.pos = len(p) - n
		b.full = true
		return len(p), nil
	}
	b.pos += n
	if b.pos == len(b.buf) {
		b.pos = 0
		b.full = true
	}
	return len(p), nil
}

func (b *stderrRingBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.full {
		return string(b.buf[:b.pos])
	}
	out := make([]byte, len(b.buf))
	n := copy(out, b.buf[b.pos:])
	copy(out[n:], b.buf[:b.pos])
	return string(out)
}

type countingProgressReader struct {
	ctx        context.Context
	src        io.Reader
	totalBytes int64
	isGzip     bool
	bytesRead  atomic.Int64
	onProgress func(SQLImportProgress)

	emitMu      sync.Mutex
	lastEmitted int64
	lastEmitAt  time.Time
}

func (r *countingProgressReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p)
	if n > 0 {
		total := r.bytesRead.Add(int64(n))
		r.maybeEmit(total, err == io.EOF)
	} else if err == io.EOF {
		r.maybeEmit(r.bytesRead.Load(), true)
	}
	return n, err
}

func (r *countingProgressReader) maybeEmit(current int64, force bool) {
	if r.onProgress == nil {
		return
	}
	if current > r.totalBytes && r.totalBytes > 0 {
		current = r.totalBytes
	}
	now := time.Now()
	r.emitMu.Lock()
	shouldEmit := force ||
		r.lastEmitAt.IsZero() ||
		current-r.lastEmitted >= sqlImportProgressByteStep ||
		now.Sub(r.lastEmitAt) >= sqlImportProgressInterval
	if shouldEmit {
		r.lastEmitted = current
		r.lastEmitAt = now
	}
	r.emitMu.Unlock()

	if shouldEmit {
		r.onProgress(SQLImportProgress{
			BytesRead:  current,
			TotalBytes: r.totalBytes,
			IsGzip:     r.isGzip,
		})
	}
}

type gzipStreamReader struct {
	ctx    context.Context
	gz     *gzip.Reader
	closed bool
}

func (r *gzipStreamReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.gz.Read(p)
	if err == io.EOF && !r.closed {
		r.closed = true
		if closeErr := r.gz.Close(); closeErr != nil {
			return n, fmt.Errorf("validasi file gzip SQL gagal: %w", closeErr)
		}
	}
	return n, err
}

func (r *gzipStreamReader) close() {
	if !r.closed {
		r.closed = true
		_ = r.gz.Close()
	}
}

// StreamImportSQL streams a .sql or .sql.gz file directly into mysql.exe or mariadb.exe stdin
// without writing temporary files or exposing passwords in CLI arguments.
func StreamImportSQL(
	ctx context.Context,
	cfg SQLImportConfig,
	dbName string,
	filePath string,
	onProgress func(SQLImportProgress),
) (SQLImportResult, error) {
	trimmedDB := strings.TrimSpace(dbName)
	if err := db.ValidateDatabaseName(trimmedDB); err != nil {
		return SQLImportResult{}, fmt.Errorf("nama database tidak valid: %w", err)
	}

	sqlFile, stat, isGzip, err := openValidatedSQLDump(filePath)
	if err != nil {
		return SQLImportResult{}, err
	}
	defer func() {
		_ = sqlFile.Close()
	}()
	cleanPath := filepath.Clean(strings.TrimSpace(filePath))

	binary, err := resolveMySQLImportBinary(cfg)
	if err != nil {
		return SQLImportResult{}, err
	}
	totalBytes := stat.Size()

	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		host = defaultSQLImportHost
	}
	port := cfg.Port
	if port <= 0 {
		port = defaultSQLImportPort
	}
	user := strings.TrimSpace(cfg.User)
	if user == "" {
		user = defaultSQLImportUser
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultSQLImportTimeout
	}

	runCtx := ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	var cancel context.CancelFunc = func() {}
	if _, hasDeadline := runCtx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(runCtx, timeout)
	}
	defer cancel()

	counter := &countingProgressReader{
		ctx:        runCtx,
		src:        sqlFile,
		totalBytes: totalBytes,
		isGzip:     isGzip,
		onProgress: onProgress,
	}

	var stdinReader io.Reader = counter
	var gzReader *gzipStreamReader
	if isGzip {
		gz, err := gzip.NewReader(counter)
		if err != nil {
			return SQLImportResult{}, fmt.Errorf("file gzip SQL %q tidak valid: %w", cleanPath, err)
		}
		gzReader = &gzipStreamReader{ctx: runCtx, gz: gz}
		defer gzReader.close()
		stdinReader = gzReader
	}

	args := buildSQLImportArgs(binary, host, port, user, trimmedDB)
	env := buildSQLImportEnv(os.Environ(), cfg.Password)
	stderrBuf := &stderrRingBuffer{}

	runner := cfg.Runner
	if runner == nil {
		runner = defaultSQLImportRunner{}
	}

	startedAt := time.Now()
	runErr := runner.Run(runCtx, SQLImportCommand{
		Binary: binary,
		Args:   args,
		Env:    env,
		Stdin:  stdinReader,
		Stderr: stderrBuf,
	})
	duration := time.Since(startedAt)

	bytesRead := counter.bytesRead.Load()
	if bytesRead > totalBytes {
		bytesRead = totalBytes
	}

	result := SQLImportResult{
		Database:   trimmedDB,
		FilePath:   cleanPath,
		FileName:   filepath.Base(cleanPath),
		IsGzip:     isGzip,
		BytesRead:  bytesRead,
		TotalBytes: totalBytes,
		Duration:   duration,
	}

	if runErr != nil {
		if errors.Is(runErr, context.Canceled) {
			return result, fmt.Errorf("impor database %q dibatalkan: %w", trimmedDB, runErr)
		}
		if errors.Is(runErr, context.DeadlineExceeded) {
			return result, fmt.Errorf("impor database %q melebihi batas waktu: %w", trimmedDB, runErr)
		}
		stderrMsg := sanitizeSQLImportStderr(stderrBuf.String(), cfg.Password)
		if stderrMsg != "" {
			return result, fmt.Errorf("impor SQL ke %q gagal (%s): %w", trimmedDB, stderrMsg, runErr)
		}
		return result, fmt.Errorf("impor SQL ke %q gagal: %w", trimmedDB, runErr)
	}

	counter.maybeEmit(bytesRead, true)
	return result, nil
}

func resolveMySQLImportBinary(cfg SQLImportConfig) (string, error) {
	if explicit := strings.TrimSpace(cfg.MySQLBinPath); explicit != "" {
		clean := filepath.Clean(explicit)
		if cfg.Runner == nil && !fileExists(clean) {
			return "", fmt.Errorf("binary klien SQL tidak ditemukan di %s", clean)
		}
		return clean, nil
	}

	binDir := strings.TrimSpace(cfg.MySQLBinDir)
	candidates := []string{"mysql.exe", "mariadb.exe"}
	for _, name := range candidates {
		candidate := name
		if binDir != "" {
			candidate = filepath.Join(binDir, name)
		}
		if fileExists(candidate) {
			return candidate, nil
		}
	}

	fallback := "mysql.exe"
	if binDir != "" {
		fallback = filepath.Join(binDir, "mysql.exe")
	}
	if cfg.Runner == nil {
		return "", fmt.Errorf("binary mysql.exe atau mariadb.exe tidak ditemukan di %s", binDir)
	}
	return fallback, nil
}

func buildSQLImportArgs(binary string, host string, port int, user string, dbName string) []string {
	args := []string{"--protocol=tcp"}
	if !strings.EqualFold(filepath.Base(binary), "mariadb.exe") {
		args = append(args, "--ssl-mode=DISABLED")
	}
	args = append(args,
		"-h", host,
		"-P", strconv.Itoa(port),
		"-u", user,
		"--default-character-set=utf8mb4",
		dbName,
	)
	return args
}

func buildSQLImportEnv(baseEnv []string, password string) []string {
	env := make([]string, 0, len(baseEnv)+1)
	for _, entry := range baseEnv {
		key, _, hasEq := strings.Cut(entry, "=")
		if hasEq && strings.EqualFold(key, "MYSQL_PWD") {
			continue
		}
		env = append(env, entry)
	}
	if password != "" {
		env = append(env, "MYSQL_PWD="+password)
	}
	return env
}

func sanitizeSQLImportStderr(raw string, password string) string {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return ""
	}
	if password != "" {
		msg = strings.ReplaceAll(msg, password, "***")
	}
	msg = strings.ReplaceAll(msg, "\r\n", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	return strings.TrimSpace(msg)
}

type defaultSQLImportRunner struct{}

func (defaultSQLImportRunner) Run(ctx context.Context, req SQLImportCommand) error {
	if strings.TrimSpace(req.Binary) == "" {
		return errors.New("binary klien SQL tidak boleh kosong")
	}

	cmd := exec.CommandContext(ctx, req.Binary, req.Args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = req.Env
	cmd.Dir = filepath.Dir(req.Binary)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindowFlag,
	}
	cmd.Stderr = req.Stderr

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("gagal membuka stdin proses SQL: %w", err)
	}
	var closeStdinOnce sync.Once
	closeStdin := func() {
		closeStdinOnce.Do(func() {
			_ = stdinPipe.Close()
		})
	}

	job, err := core.NewKillOnCloseJob()
	if err != nil {
		closeStdin()
		return fmt.Errorf("gagal membuat Job Object impor SQL: %w", err)
	}
	defer func() {
		_ = job.Close()
	}()

	if err := cmd.Start(); err != nil {
		closeStdin()
		return fmt.Errorf("gagal menjalankan %s: %w", filepath.Base(req.Binary), err)
	}

	if err := job.AssignPID(cmd.Process.Pid); err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			closeStdin()
			waitErr := cmd.Wait()
			if waitErr != nil {
				return fmt.Errorf("proses %s berhenti sebelum diikat ke Job Object: %w", filepath.Base(req.Binary), waitErr)
			}
			return nil
		}
		_ = cmd.Process.Kill()
		closeStdin()
		_ = cmd.Wait()
		return fmt.Errorf("gagal mengikat proses impor SQL ke Job Object: %w", err)
	}

	done := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = job.Close()
			closeStdin()
		case <-done:
		}
	}()

	copyErrCh := make(chan error, 1)
	go func() {
		defer closeStdin()
		if req.Stdin == nil {
			copyErrCh <- nil
			return
		}
		buf := make([]byte, sqlImportBufferSize)
		_, err := io.CopyBuffer(stdinPipe, req.Stdin, buf)
		copyErrCh <- err
	}()

	waitErr := cmd.Wait()
	close(done)
	<-watchDone
	closeStdin()
	copyErr := <-copyErrCh

	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if waitErr != nil {
		return fmt.Errorf("proses %s berhenti dengan error: %w", filepath.Base(req.Binary), waitErr)
	}
	if copyErr != nil {
		return fmt.Errorf("gagal mengalirkan data SQL ke %s: %w", filepath.Base(req.Binary), copyErr)
	}
	return nil
}
