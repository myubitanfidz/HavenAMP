//go:build windows

package dbbackup

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/sys"
)

const (
	KindManual     = "manual"
	KindPreRestore = "pre-restore"

	defaultMySQLHost             = "127.0.0.1"
	defaultMySQLPort             = 3306
	defaultMySQLUser             = "root"
	defaultQueryTimeout          = 15 * time.Second
	defaultDumpTimeout           = 10 * time.Minute
	defaultRestoreTimeout        = 10 * time.Minute
	maxDBNameLength              = 64
	ioBufferSize                 = 64 * 1024
	maxCapturedStderrBytes       = 64 * 1024
	maxPreRestoreSnapshotsPerDB  = 5
)

var (
	validDBNamePattern    = regexp.MustCompile(`^[a-zA-Z0-9_$-]{1,64}$`)
	preRestoreFilePattern = regexp.MustCompile(`^([a-zA-Z0-9_$-]+)-pre-restore-(\d{8}-\d{6})\.sql\.gz$`)
	manualSnapshotPattern = regexp.MustCompile(`^([a-zA-Z0-9_$-]+)-(\d{8}-\d{6})\.sql\.gz$`)
	systemDatabases       = map[string]struct{}{
		"information_schema": {},
		"performance_schema": {},
		"mysql":              {},
		"sys":                {},
	}
	emptyReader     = bytes.NewReader(nil)
	bufioWriterPool = sync.Pool{
		New: func() any { return bufio.NewWriterSize(io.Discard, ioBufferSize) },
	}
	bufioReaderPool = sync.Pool{
		New: func() any { return bufio.NewReaderSize(emptyReader, ioBufferSize) },
	}
	gzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return w
		},
	}
	gzipReaderPool sync.Pool
)

// SnapshotInfo summarizes one stored .sql.gz database snapshot.
type SnapshotInfo struct {
	FileName  string `json:"fileName"`
	DBName    string `json:"dbName"`
	Kind      string `json:"kind"`
	CreatedAt string `json:"createdAt"`
	SizeBytes int64  `json:"sizeBytes"`
}

// RestoreResult summarizes the outcome of a database restore operation.
type RestoreResult struct {
	Restored         bool          `json:"restored"`
	Cancelled        bool          `json:"cancelled"`
	TargetDB         string        `json:"targetDb"`
	SourceFile       string        `json:"sourceFile"`
	PreRestoreBackup *SnapshotInfo `json:"preRestoreBackup,omitempty"`
	CreatedTargetDB  bool          `json:"createdTargetDb"`
	Message          string        `json:"message"`
}

// CommandRequest describes a CLI process invocation for dump or client binaries.
type CommandRequest struct {
	Binary string
	Args   []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// CommandRunner abstracts CLI execution so tests can run deterministically without real DB servers.
type CommandRunner interface {
	Run(ctx context.Context, req CommandRequest) error
}

// Config configures binary resolution, snapshot storage, credentials, and execution behavior.
type Config struct {
	BinDirs        []string
	SnapshotsDir   string
	TempDir        string
	Host           string
	Port           int
	User           string
	Password       string
	QueryTimeout   time.Duration
	DumpTimeout    time.Duration
	RestoreTimeout time.Duration
	Now            func() time.Time
	Runner         CommandRunner
}

// Manager manages atomic .sql.gz snapshots and pre-restore guarded database restores.
type Manager struct {
	opMu sync.Mutex
	cfg  Config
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

type windowsCommandRunner struct{}

func (windowsCommandRunner) Run(ctx context.Context, req CommandRequest) error {
	proc, err := core.StartCommandInJob(ctx, core.JobProcessSpec{
		Binary:    req.Binary,
		Args:      req.Args,
		WorkDir:   filepath.Dir(req.Binary),
		StdinPipe: req.Stdin != nil,
		Stdout:    req.Stdout,
		Stderr:    req.Stderr,
	})
	if err != nil {
		return err
	}
	defer func() {
		_ = proc.Close()
	}()

	var copyErrCh chan error
	var closeStdinOnce sync.Once
	closeStdin := func() {
		closeStdinOnce.Do(func() {
			if p := proc.StdinPipe(); p != nil {
				_ = p.Close()
			}
		})
	}
	if req.Stdin != nil {
		copyErrCh = make(chan error, 1)
		go func() {
			defer closeStdin()
			stdinPipe := proc.StdinPipe()
			if stdinPipe == nil {
				copyErrCh <- nil
				return
			}
			buf := make([]byte, ioBufferSize)
			_, copyErr := io.CopyBuffer(stdinPipe, req.Stdin, buf)
			copyErrCh <- copyErr
		}()
	}

	waitErr := proc.Wait()
	closeStdin()
	var copyErr error
	if copyErrCh != nil {
		copyErr = <-copyErrCh
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if waitErr != nil {
		return waitErr
	}
	return copyErr
}

// NewManager creates a database backup/restore manager with safe defaults.
func NewManager(cfg Config) *Manager {
	if strings.TrimSpace(cfg.Host) == "" {
		cfg.Host = defaultMySQLHost
	}
	if cfg.Port <= 0 {
		cfg.Port = defaultMySQLPort
	}
	if strings.TrimSpace(cfg.User) == "" {
		cfg.User = defaultMySQLUser
	}
	if cfg.QueryTimeout <= 0 {
		cfg.QueryTimeout = defaultQueryTimeout
	}
	if cfg.DumpTimeout <= 0 {
		cfg.DumpTimeout = defaultDumpTimeout
	}
	if cfg.RestoreTimeout <= 0 {
		cfg.RestoreTimeout = defaultRestoreTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Runner == nil {
		cfg.Runner = windowsCommandRunner{}
	}
	return &Manager{cfg: cfg}
}

// ValidateDatabaseName rejects empty names, invalid characters, overlong names, and system databases.
func ValidateDatabaseName(name string) error {
	if name == "" {
		return errors.New("nama database tidak boleh kosong")
	}
	if len(name) > maxDBNameLength {
		return fmt.Errorf("nama database melebihi batas %d karakter", maxDBNameLength)
	}
	if !validDBNamePattern.MatchString(name) {
		return fmt.Errorf("nama database %q hanya boleh berisi huruf, angka, '_', '$', atau '-'", name)
	}
	if _, isSystem := systemDatabases[strings.ToLower(name)]; isSystem {
		return fmt.Errorf("database sistem %q dilindungi dan tidak diizinkan", name)
	}
	return nil
}

// ValidateSnapshotFileName rejects path traversal, directory separators, and non-.sql.gz filenames.
func ValidateSnapshotFileName(fileName string) error {
	if fileName == "" {
		return errors.New("nama file snapshot tidak boleh kosong")
	}
	if strings.ContainsRune(fileName, '\x00') {
		return errors.New("nama file snapshot tidak valid")
	}
	if strings.Contains(fileName, "..") || strings.ContainsAny(fileName, `/\:`) {
		return fmt.Errorf("nama file snapshot %q mengandung karakter jalur terlarang", fileName)
	}
	if filepath.Base(fileName) != fileName || filepath.Clean(fileName) != fileName {
		return fmt.Errorf("nama file snapshot %q tidak valid", fileName)
	}
	lower := strings.ToLower(fileName)
	if !strings.HasSuffix(lower, ".sql.gz") || len(fileName) <= len(".sql.gz") {
		return fmt.Errorf("nama file snapshot %q harus berakhiran .sql.gz", fileName)
	}
	return nil
}

// ParseSnapshotFileName extracts database name, snapshot kind, and timestamp from a deterministic archive name.
func ParseSnapshotFileName(fileName string) (dbName string, kind string, ts time.Time, ok bool) {
	if matches := preRestoreFilePattern.FindStringSubmatch(fileName); len(matches) == 3 {
		parsed, err := time.ParseInLocation("20060102-150405", matches[2], time.Local)
		if err != nil {
			return "", "", time.Time{}, false
		}
		return matches[1], KindPreRestore, parsed, true
	}
	if matches := manualSnapshotPattern.FindStringSubmatch(fileName); len(matches) == 3 {
		parsed, err := time.ParseInLocation("20060102-150405", matches[2], time.Local)
		if err != nil {
			return "", "", time.Time{}, false
		}
		return matches[1], KindManual, parsed, true
	}
	return "", "", time.Time{}, false
}

// ResolveDumpBinary finds mariadb-dump.exe or mysqldump.exe from configured runtime directories.
func (m *Manager) ResolveDumpBinary() (string, error) {
	return m.resolveBinary([]string{"mariadb-dump.exe", "mysqldump.exe"}, "mariadb-dump.exe / mysqldump.exe")
}

// ResolveClientBinary finds mariadb.exe or mysql.exe from configured runtime directories.
func (m *Manager) ResolveClientBinary() (string, error) {
	return m.resolveBinary([]string{"mariadb.exe", "mysql.exe"}, "mariadb.exe / mysql.exe")
}

func (m *Manager) resolveBinary(names []string, label string) (string, error) {
	dirs := m.candidateBinDirs()
	for _, name := range names {
		for _, dir := range dirs {
			candidate := filepath.Join(dir, name)
			if fileExists(candidate) {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("binary %s tidak ditemukan di direktori runtime database", label)
}

func (m *Manager) candidateBinDirs() []string {
	seen := make(map[string]struct{}, len(m.cfg.BinDirs)*2)
	dirs := make([]string, 0, len(m.cfg.BinDirs)*2)
	for _, raw := range m.cfg.BinDirs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		for _, candidate := range []string{filepath.Clean(trimmed), filepath.Join(filepath.Clean(trimmed), "bin")} {
			key := strings.ToLower(candidate)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			dirs = append(dirs, candidate)
		}
	}
	return dirs
}

// ListUserDatabases queries SHOW DATABASES and returns sorted non-system databases matching allowed names.
func (m *Manager) ListUserDatabases(ctx context.Context) ([]string, error) {
	clientBin, err := m.ResolveClientBinary()
	if err != nil {
		return nil, err
	}

	cnfPath, cleanup, err := m.writeTempDefaultsFile()
	if err != nil {
		return nil, err
	}
	defer cleanup()

	runCtx, cancel := ensureTimeout(ctx, m.cfg.QueryTimeout)
	defer cancel()

	args := m.clientArgs(clientBin, cnfPath, "--batch", "--skip-column-names", "-e", "SHOW DATABASES;")
	var stdoutBuf bytes.Buffer
	stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
	if err := m.cfg.Runner.Run(runCtx, CommandRequest{
		Binary: clientBin,
		Args:   args,
		Stdout: &stdoutBuf,
		Stderr: stderrBuf,
	}); err != nil {
		return nil, fmt.Errorf("gagal membaca daftar database (%s): %w", friendlyCLIError(stderrBuf.String()), err)
	}

	lines := strings.Split(strings.ReplaceAll(stdoutBuf.String(), "\r\n", "\n"), "\n")
	seen := make(map[string]struct{}, len(lines))
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		dbName := strings.TrimSpace(line)
		if ValidateDatabaseName(dbName) != nil {
			continue
		}
		if _, ok := seen[dbName]; ok {
			continue
		}
		seen[dbName] = struct{}{}
		result = append(result, dbName)
	}
	sort.Strings(result)
	return result, nil
}

// ListSnapshots lists stored .sql.gz snapshots under SnapshotsDir ordered newest first.
func (m *Manager) ListSnapshots() ([]SnapshotInfo, error) {
	dir := strings.TrimSpace(m.cfg.SnapshotsDir)
	if dir == "" {
		return nil, errors.New("direktori snapshot belum dikonfigurasi")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SnapshotInfo{}, nil
		}
		return nil, fmt.Errorf("gagal membaca direktori snapshot %s: %w", dir, err)
	}

	type snapshotEntry struct {
		info SnapshotInfo
		ts   time.Time
	}
	collected := make([]snapshotEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".tmp") || !strings.HasSuffix(lower, ".sql.gz") {
			continue
		}
		if ValidateSnapshotFileName(name) != nil {
			continue
		}

		info, statErr := entry.Info()
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}

		dbName, kind, ts, parsed := ParseSnapshotFileName(name)
		if !parsed {
			kind = KindManual
			ts = info.ModTime()
		}
		collected = append(collected, snapshotEntry{
			info: SnapshotInfo{
				FileName:  name,
				DBName:    dbName,
				Kind:      kind,
				CreatedAt: ts.Format(time.RFC3339),
				SizeBytes: info.Size(),
			},
			ts: ts,
		})
	}

	sort.Slice(collected, func(i, j int) bool {
		if !collected[i].ts.Equal(collected[j].ts) {
			return collected[i].ts.After(collected[j].ts)
		}
		return collected[i].info.FileName > collected[j].info.FileName
	})

	items := make([]SnapshotInfo, len(collected))
	for i := range collected {
		items[i] = collected[i].info
	}
	return items, nil
}

// CreateSnapshot streams a database dump through gzip into an atomic .sql.gz archive.
func (m *Manager) CreateSnapshot(ctx context.Context, dbName string) (SnapshotInfo, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.createSnapshotWithDefaultsLocked(ctx, dbName, KindManual, "")
}

func (m *Manager) createSnapshotWithDefaultsLocked(ctx context.Context, dbName string, kind string, existingCnfPath string) (SnapshotInfo, error) {
	if err := ValidateDatabaseName(dbName); err != nil {
		return SnapshotInfo{}, err
	}
	snapshotsDir := strings.TrimSpace(m.cfg.SnapshotsDir)
	if snapshotsDir == "" {
		return SnapshotInfo{}, errors.New("direktori snapshot belum dikonfigurasi")
	}

	dumpBin, err := m.ResolveDumpBinary()
	if err != nil {
		return SnapshotInfo{}, err
	}

	if err := os.MkdirAll(snapshotsDir, 0o755); err != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal membuat direktori snapshot: %w", err)
	}

	ts := m.cfg.Now()
	finalPath, fileName := m.allocateSnapshotTarget(snapshotsDir, dbName, kind, ts)
	tmpPath := finalPath + ".tmp"

	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal membuat file sementara snapshot %s: %w", tmpPath, err)
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	cnfPath := existingCnfPath
	if cnfPath == "" {
		var cleanup func()
		cnfPath, cleanup, err = m.writeTempDefaultsFile()
		if err != nil {
			_ = tmpFile.Close()
			return SnapshotInfo{}, err
		}
		defer cleanup()
	}

	bufW := bufioWriterPool.Get().(*bufio.Writer)
	bufW.Reset(tmpFile)
	gzW := gzipWriterPool.Get().(*gzip.Writer)
	gzW.Reset(bufW)

	runCtx, cancel := ensureTimeout(ctx, m.cfg.DumpTimeout)
	defer cancel()

	args := m.clientArgs(
		dumpBin,
		cnfPath,
		"--single-transaction",
		"--routines",
		"--triggers",
		"--events",
		"--hex-blob",
		"--default-character-set=utf8mb4",
		"--",
		dbName,
	)

	stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
	runErr := m.cfg.Runner.Run(runCtx, CommandRequest{
		Binary: dumpBin,
		Args:   args,
		Stdout: gzW,
		Stderr: stderrBuf,
	})
	gzErr := gzW.Close()
	gzW.Reset(io.Discard)
	gzipWriterPool.Put(gzW)
	flushErr := bufW.Flush()
	bufW.Reset(io.Discard)
	bufioWriterPool.Put(bufW)
	closeErr := tmpFile.Close()

	if runErr != nil {
		return SnapshotInfo{}, fmt.Errorf("pembuatan snapshot database %q gagal (%s): %w", dbName, friendlyCLIError(stderrBuf.String()), runErr)
	}
	if gzErr != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal menyelesaikan kompresi gzip snapshot %q: %w", dbName, gzErr)
	}
	if flushErr != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal menulis buffer snapshot %q: %w", dbName, flushErr)
	}
	if closeErr != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal menutup file sementara snapshot %q: %w", dbName, closeErr)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal menyimpan arsip snapshot %s secara atomik: %w", fileName, err)
	}
	removeTmp = false

	stat, err := os.Stat(finalPath)
	if err != nil {
		return SnapshotInfo{}, fmt.Errorf("gagal membaca metadata snapshot %s: %w", fileName, err)
	}

	return SnapshotInfo{
		FileName:  fileName,
		DBName:    dbName,
		Kind:      kind,
		CreatedAt: ts.Format(time.RFC3339),
		SizeBytes: stat.Size(),
	}, nil
}

func (m *Manager) allocateSnapshotTarget(snapshotsDir, dbName, kind string, baseTime time.Time) (string, string) {
	candidateTime := baseTime
	for i := 0; i < 60; i++ {
		stamp := candidateTime.Format("20060102-150405")
		var name string
		if kind == KindPreRestore {
			name = fmt.Sprintf("%s-pre-restore-%s.sql.gz", dbName, stamp)
		} else {
			name = fmt.Sprintf("%s-%s.sql.gz", dbName, stamp)
		}
		target := filepath.Join(snapshotsDir, name)
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			if _, tmpErr := os.Stat(target + ".tmp"); errors.Is(tmpErr, os.ErrNotExist) {
				return target, name
			}
		}
		candidateTime = candidateTime.Add(time.Second)
	}
	stamp := baseTime.Format("20060102-150405")
	if kind == KindPreRestore {
		name := fmt.Sprintf("%s-pre-restore-%s.sql.gz", dbName, stamp)
		return filepath.Join(snapshotsDir, name), name
	}
	name := fmt.Sprintf("%s-%s.sql.gz", dbName, stamp)
	return filepath.Join(snapshotsDir, name), name
}

// RestoreFromSnapshot restores a stored .sql.gz snapshot into targetDB after a mandatory pre-restore backup.
func (m *Manager) RestoreFromSnapshot(ctx context.Context, snapshotFileName string, targetDB string) (RestoreResult, error) {
	if err := ValidateDatabaseName(targetDB); err != nil {
		return RestoreResult{}, err
	}
	snapshotPath, err := resolveSnapshotPath(m.cfg.SnapshotsDir, snapshotFileName)
	if err != nil {
		return RestoreResult{}, err
	}
	info, err := os.Lstat(snapshotPath)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("file snapshot %q tidak ditemukan: %w", snapshotFileName, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return RestoreResult{}, fmt.Errorf("file snapshot %q bukan berkas reguler yang valid", snapshotFileName)
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.restoreFromPathLocked(ctx, snapshotPath, snapshotFileName, targetDB)
}

// RestoreFromExternalFile restores a user-selected .sql or .sql.gz file into targetDB with pre-restore protection.
func (m *Manager) RestoreFromExternalFile(ctx context.Context, externalFilePath string, targetDB string) (RestoreResult, error) {
	if err := ValidateDatabaseName(targetDB); err != nil {
		return RestoreResult{}, err
	}
	trimmed := strings.TrimSpace(externalFilePath)
	if trimmed == "" {
		return RestoreResult{}, errors.New("path file SQL sumber tidak boleh kosong")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return RestoreResult{}, errors.New("path jaringan UNC tidak diizinkan untuk restore")
	}

	cleaned := filepath.Clean(trimmed)
	lower := strings.ToLower(cleaned)
	if !strings.HasSuffix(lower, ".sql") && !strings.HasSuffix(lower, ".sql.gz") {
		return RestoreResult{}, fmt.Errorf("format file %q tidak didukung; pilih file .sql atau .sql.gz", filepath.Base(cleaned))
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.restoreFromPathLocked(ctx, cleaned, filepath.Base(cleaned), targetDB)
}

func (m *Manager) restoreFromPathLocked(ctx context.Context, sourcePath string, displaySource string, targetDB string) (RestoreResult, error) {
	isGzip, err := validateRestoreSourceFile(sourcePath)
	if err != nil {
		return RestoreResult{}, err
	}

	clientBin, err := m.ResolveClientBinary()
	if err != nil {
		return RestoreResult{}, err
	}

	cnfPath, cleanup, err := m.writeTempDefaultsFile()
	if err != nil {
		return RestoreResult{}, err
	}
	defer cleanup()

	exists, err := m.databaseExistsWithDefaultsLocked(ctx, clientBin, cnfPath, targetDB)
	if err != nil {
		return RestoreResult{}, err
	}

	var preRestoreBackup *SnapshotInfo
	if exists {
		backupInfo, backupErr := m.createSnapshotWithDefaultsLocked(ctx, targetDB, KindPreRestore, cnfPath)
		if backupErr != nil {
			return RestoreResult{}, fmt.Errorf("restore dibatalkan karena backup otomatis pre-restore untuk %q gagal: %w", targetDB, backupErr)
		}
		preRestoreBackup = &backupInfo
	}

	if err := m.ensureDatabaseExistsWithDefaultsLocked(ctx, clientBin, cnfPath, targetDB); err != nil {
		return RestoreResult{}, err
	}

	srcFile, err := os.Open(sourcePath)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("gagal membuka file restore %s: %w", displaySource, err)
	}
	defer func() {
		_ = srcFile.Close()
	}()

	bufR := bufioReaderPool.Get().(*bufio.Reader)
	bufR.Reset(srcFile)
	defer func() {
		bufR.Reset(emptyReader)
		bufioReaderPool.Put(bufR)
	}()

	var sqlReader io.Reader = bufR
	if isGzip {
		var gzReader *gzip.Reader
		if pooled := gzipReaderPool.Get(); pooled != nil {
			gzReader = pooled.(*gzip.Reader)
			if gzErr := gzReader.Reset(bufR); gzErr != nil {
				return RestoreResult{}, fmt.Errorf("header gzip pada %s tidak valid: %w", displaySource, gzErr)
			}
		} else {
			var gzErr error
			gzReader, gzErr = gzip.NewReader(bufR)
			if gzErr != nil {
				return RestoreResult{}, fmt.Errorf("header gzip pada %s tidak valid: %w", displaySource, gzErr)
			}
		}
		defer func() {
			_ = gzReader.Close()
			gzipReaderPool.Put(gzReader)
		}()
		sqlReader = gzReader
	}

	runCtx, cancel := ensureTimeout(ctx, m.cfg.RestoreTimeout)
	defer cancel()

	args := m.clientArgs(clientBin, cnfPath, "--default-character-set=utf8mb4", "--", targetDB)
	stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
	if err := m.cfg.Runner.Run(runCtx, CommandRequest{
		Binary: clientBin,
		Args:   args,
		Stdin:  sqlReader,
		Stderr: stderrBuf,
	}); err != nil {
		if preRestoreBackup != nil {
			return RestoreResult{}, fmt.Errorf(
				"restore database %q gagal (%s); cadangan aman tersimpan di %s: %w",
				targetDB,
				friendlyCLIError(stderrBuf.String()),
				preRestoreBackup.FileName,
				err,
			)
		}
		return RestoreResult{}, fmt.Errorf("restore database %q gagal (%s): %w", targetDB, friendlyCLIError(stderrBuf.String()), err)
	}

	_ = m.prunePreRestoreSnapshotsLocked(targetDB, maxPreRestoreSnapshotsPerDB, displaySource)

	msg := fmt.Sprintf("Database %s berhasil direstore dari %s.", targetDB, displaySource)
	if preRestoreBackup != nil {
		msg = fmt.Sprintf("Database %s direstore dari %s (cadangan otomatis: %s).", targetDB, displaySource, preRestoreBackup.FileName)
	}

	return RestoreResult{
		Restored:         true,
		Cancelled:        false,
		TargetDB:         targetDB,
		SourceFile:       displaySource,
		PreRestoreBackup: preRestoreBackup,
		CreatedTargetDB:  !exists,
		Message:          msg,
	}, nil
}

// DeleteSnapshot deletes a stored .sql.gz file inside SnapshotsDir after path-traversal validation.
func (m *Manager) DeleteSnapshot(snapshotFileName string) error {
	targetPath, err := resolveSnapshotPath(m.cfg.SnapshotsDir, snapshotFileName)
	if err != nil {
		return err
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	info, err := os.Lstat(targetPath)
	if err != nil {
		return fmt.Errorf("snapshot %q tidak ditemukan: %w", snapshotFileName, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		return fmt.Errorf("snapshot %q bukan file snapshot yang valid", snapshotFileName)
	}
	if err := os.Remove(targetPath); err != nil {
		return fmt.Errorf("gagal menghapus snapshot %q: %w", snapshotFileName, err)
	}
	return nil
}

// prunePreRestoreSnapshotsLocked retains at most maxKeep newest pre-restore snapshots for dbName.
// Caller must hold m.opMu.
func (m *Manager) prunePreRestoreSnapshotsLocked(dbName string, maxKeep int, excludeFile string) error {
	if maxKeep <= 0 {
		return nil
	}
	dir := strings.TrimSpace(m.cfg.SnapshotsDir)
	if dir == "" {
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("gagal membaca direktori snapshot %s: %w", dir, err)
	}

	type preRestoreCandidate struct {
		name string
		ts   time.Time
	}
	exclude := strings.TrimSpace(excludeFile)
	candidates := make([]preRestoreCandidate, 0, maxKeep+2)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(strings.ToLower(name), ".tmp") {
			continue
		}
		if exclude != "" && strings.EqualFold(name, exclude) {
			continue
		}
		parsedDB, kind, ts, ok := ParseSnapshotFileName(name)
		if !ok || kind != KindPreRestore || !strings.EqualFold(parsedDB, dbName) {
			continue
		}
		candidates = append(candidates, preRestoreCandidate{name: name, ts: ts})
	}
	if len(candidates) <= maxKeep {
		return nil
	}

	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].ts.Equal(candidates[j].ts) {
			return candidates[i].ts.After(candidates[j].ts)
		}
		return candidates[i].name > candidates[j].name
	})

	var errs []error
	for _, cand := range candidates[maxKeep:] {
		targetPath, err := resolveSnapshotPath(dir, cand.name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		info, err := os.Lstat(targetPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			errs = append(errs, err)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) databaseExistsWithDefaultsLocked(ctx context.Context, clientBin string, cnfPath string, dbName string) (bool, error) {
	runCtx, cancel := ensureTimeout(ctx, m.cfg.QueryTimeout)
	defer cancel()

	query := fmt.Sprintf(
		"SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = '%s';",
		escapeSQLStringLiteral(dbName),
	)
	args := m.clientArgs(clientBin, cnfPath, "--batch", "--skip-column-names", "-e", query)
	var stdoutBuf bytes.Buffer
	stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
	if err := m.cfg.Runner.Run(runCtx, CommandRequest{
		Binary: clientBin,
		Args:   args,
		Stdout: &stdoutBuf,
		Stderr: stderrBuf,
	}); err != nil {
		return false, fmt.Errorf("gagal memeriksa keberadaan database %q (%s): %w", dbName, friendlyCLIError(stderrBuf.String()), err)
	}

	for _, line := range strings.Split(strings.ReplaceAll(stdoutBuf.String(), "\r\n", "\n"), "\n") {
		if strings.EqualFold(strings.TrimSpace(line), dbName) {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) ensureDatabaseExistsWithDefaultsLocked(ctx context.Context, clientBin string, cnfPath string, dbName string) error {
	runCtx, cancel := ensureTimeout(ctx, m.cfg.QueryTimeout)
	defer cancel()

	sqlStmt := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", dbName)
	args := m.clientArgs(clientBin, cnfPath, "-e", sqlStmt)
	stderrBuf := &limitedBuffer{max: maxCapturedStderrBytes}
	if err := m.cfg.Runner.Run(runCtx, CommandRequest{
		Binary: clientBin,
		Args:   args,
		Stderr: stderrBuf,
	}); err != nil {
		return fmt.Errorf("gagal menyiapkan database tujuan %q (%s): %w", dbName, friendlyCLIError(stderrBuf.String()), err)
	}
	return nil
}

func (m *Manager) clientArgs(binaryPath string, defaultsExtraFile string, extra ...string) []string {
	args := make([]string, 0, 2+len(extra))
	args = append(args, "--defaults-extra-file="+defaultsExtraFile)
	if !isMariaDBBinary(binaryPath) {
		args = append(args, "--ssl-mode=DISABLED")
	}
	args = append(args, extra...)
	return args
}

func (m *Manager) writeTempDefaultsFile() (string, func(), error) {
	if containsControlChars(m.cfg.Host) || containsControlChars(m.cfg.User) || containsControlChars(m.cfg.Password) {
		return "", nil, errors.New("kredensial koneksi mengandung karakter kontrol terlarang")
	}

	tempDir := strings.TrimSpace(m.cfg.TempDir)
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return "", nil, fmt.Errorf("gagal membuat direktori sementara kredensial: %w", err)
	}

	f, err := os.CreateTemp(tempDir, "havenamp-db-*.cnf")
	if err != nil {
		return "", nil, fmt.Errorf("gagal membuat file sementara kredensial: %w", err)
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
		return "", nil, fmt.Errorf("gagal menulis kredensial sementara: %w", writeErr)
	}
	if closeErr != nil {
		cleanup()
		return "", nil, fmt.Errorf("gagal menutup file kredensial sementara: %w", closeErr)
	}
	if err := os.Chmod(cnfPath, 0o600); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("gagal mengatur izin file kredensial sementara: %w", err)
	}
	if err := sys.RestrictPathACL(cnfPath); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("gagal mengunci ACL file kredensial sementara: %w", err)
	}

	return cnfPath, cleanup, nil
}

func resolveSnapshotPath(snapshotsDir, fileName string) (string, error) {
	if err := ValidateSnapshotFileName(fileName); err != nil {
		return "", err
	}
	trimmedDir := strings.TrimSpace(snapshotsDir)
	if trimmedDir == "" {
		return "", errors.New("direktori snapshot belum dikonfigurasi")
	}
	base := filepath.Clean(trimmedDir)
	target := filepath.Clean(filepath.Join(base, fileName))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel != fileName || filepath.Dir(target) != base || strings.Contains(rel, "..") {
		return "", fmt.Errorf("jalur snapshot %q tidak berada di dalam direktori snapshot", fileName)
	}
	return target, nil
}

func validateRestoreSourceFile(sourcePath string) (isGzip bool, err error) {
	info, err := os.Lstat(sourcePath)
	if err != nil {
		return false, fmt.Errorf("file restore %q tidak ditemukan: %w", filepath.Base(sourcePath), err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("file restore %q tidak boleh berupa symlink", filepath.Base(sourcePath))
	}
	if info.IsDir() {
		return false, fmt.Errorf("path %q adalah direktori, bukan file SQL", filepath.Base(sourcePath))
	}
	if info.Size() <= 0 {
		return false, fmt.Errorf("file restore %q kosong", filepath.Base(sourcePath))
	}

	lower := strings.ToLower(sourcePath)
	isGzip = strings.HasSuffix(lower, ".gz")
	if !isGzip {
		if !strings.HasSuffix(lower, ".sql") {
			return false, fmt.Errorf("format file %q tidak didukung", filepath.Base(sourcePath))
		}
		return false, nil
	}

	f, err := os.Open(sourcePath)
	if err != nil {
		return false, fmt.Errorf("gagal membuka arsip gzip %q: %w", filepath.Base(sourcePath), err)
	}
	defer func() {
		_ = f.Close()
	}()

	var magic [2]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false, fmt.Errorf("arsip gzip %q tidak valid atau terpotong: %w", filepath.Base(sourcePath), err)
	}
	if magic[0] != 0x1f || magic[1] != 0x8b {
		return false, fmt.Errorf("file %q bukan arsip gzip valid (magic header tidak cocok)", filepath.Base(sourcePath))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, fmt.Errorf("gagal membaca ulang arsip gzip %q: %w", filepath.Base(sourcePath), err)
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, fmt.Errorf("arsip gzip %q korup: %w", filepath.Base(sourcePath), err)
	}
	_ = gz.Close()

	return true, nil
}

func isMariaDBBinary(binaryPath string) bool {
	return strings.HasPrefix(strings.ToLower(filepath.Base(binaryPath)), "mariadb")
}

func containsControlChars(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func escapeINIValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func escapeSQLStringLiteral(s string) string {
	return strings.ReplaceAll(s, `'`, `''`)
}

func friendlyCLIError(stderr string) string {
	cleaned := strings.TrimSpace(stderr)
	if cleaned == "" {
		return "pastikan layanan database sedang berjalan"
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
