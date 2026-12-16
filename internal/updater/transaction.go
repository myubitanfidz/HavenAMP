package updater

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// StagingDirPrefix is the isolated directory prefix created under %TEMP% for update staging.
	StagingDirPrefix = "havenamp-update-"
	// BackupDirPrefix is the isolated directory prefix created under %TEMP% for core binary backups.
	BackupDirPrefix = "havenamp-backup-"
	// UpdaterLogFileName stores concise structured JSON lines for update/rollback transactions.
	UpdaterLogFileName = "updater.log"
	// BackupManifestFileName stores pre-swap binary hashes inside the isolated backup directory.
	BackupManifestFileName = "backup-manifest.json"
	// MaxUpdaterLogBytes caps updater.log at 512 KB before atomic tail-trimming triggers.
	MaxUpdaterLogBytes int64 = 512 * 1024
	updaterLogRetainBytes int64 = MaxUpdaterLogBytes / 2
)

var updaterLogMu sync.Mutex

// DefaultCoreBinaries returns the allowlisted core binaries replaced via the external helper.
func DefaultCoreBinaries() []string {
	return []string{"HavenAMP.exe", "havenamp-hosts.exe"}
}

// SwapFilePlan describes one allowlisted core binary in a backup/swap/rollback transaction.
type SwapFilePlan struct {
	Name           string `json:"name"`
	StagedPath     string `json:"stagedPath"`
	TargetPath     string `json:"targetPath"`
	BackupPath     string `json:"backupPath"`
	ExpectedSHA256 string `json:"expectedSha256"`
	OriginalSHA256 string `json:"originalSha256,omitempty"`
	ExistedBefore  bool   `json:"existedBefore"`
}

// SwapPlan captures the immutable plan required for swap-time and startup-time rollback.
type SwapPlan struct {
	AppDir    string         `json:"appDir"`
	ExePath   string         `json:"exePath"`
	StageDir  string         `json:"stageDir"`
	BackupDir string         `json:"backupDir"`
	LogPath   string         `json:"logPath"`
	Files     []SwapFilePlan `json:"files"`
}

// SwapHooks decouples file copy, process launch, and startup probing for deterministic testing.
type SwapHooks struct {
	CopyFile   func(src, dst string) error
	LaunchExe  func(exePath, appDir string) error
	ProbeStart func() error
}

type backupManifest struct {
	CreatedAt string         `json:"createdAt"`
	AppDir    string         `json:"appDir"`
	Files     []SwapFilePlan `json:"files"`
}

type transactionLogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

// GenerateNonce returns a 16-character lowercase hex nonce backed by crypto/rand.
func GenerateNonce() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("updater: generate nonce: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// BuildStagingDirName builds a sanitized isolated staging folder name under base temp dir.
func BuildStagingDirName(version, nonce string) (string, error) {
	return buildPrefixedDirName(StagingDirPrefix, version, nonce)
}

// BuildBackupDirName builds a sanitized isolated backup folder name under base temp dir.
func BuildBackupDirName(version, nonce string) (string, error) {
	return buildPrefixedDirName(BackupDirPrefix, version, nonce)
}

func buildPrefixedDirName(prefix, version, nonce string) (string, error) {
	cleanNonce := strings.ToLower(strings.TrimSpace(nonce))
	if cleanNonce == "" || !isHexString(cleanNonce) {
		return "", fmt.Errorf("updater: invalid nonce %q", nonce)
	}
	cleanVer := sanitizeVersionToken(version)
	return prefix + cleanVer + "-" + cleanNonce, nil
}

func sanitizeVersionToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimLeft(trimmed, "vV")
	var b strings.Builder
	for i := 0; i < len(trimmed) && b.Len() < 32; i++ {
		ch := trimmed[i]
		if (ch >= '0' && ch <= '9') ||
			(ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			ch == '.' || ch == '_' || ch == '-' {
			b.WriteByte(ch)
		}
	}
	out := strings.Trim(b.String(), ".-_")
	if out == "" {
		return "unknown"
	}
	return out
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		isHex := (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')
		if !isHex {
			return false
		}
	}
	return true
}

// CreateIsolatedWorkDirs allocates and creates an isolated staging directory (and returns its
// paired backup directory path) inside baseTempDir.
func CreateIsolatedWorkDirs(baseTempDir, version string) (stagingDir, backupDir string, err error) {
	cleanBase := filepath.Clean(strings.TrimSpace(baseTempDir))
	if cleanBase == "." || cleanBase == "" || !filepath.IsAbs(cleanBase) {
		return "", "", fmt.Errorf("updater: base temp directory must be an absolute path: %q", baseTempDir)
	}
	nonce, err := GenerateNonce()
	if err != nil {
		return "", "", err
	}
	stageName, err := BuildStagingDirName(version, nonce)
	if err != nil {
		return "", "", err
	}
	backupName, err := BuildBackupDirName(version, nonce)
	if err != nil {
		return "", "", err
	}
	stagingDir, err = joinContainedPath(cleanBase, stageName)
	if err != nil {
		return "", "", fmt.Errorf("updater: resolve staging dir: %w", err)
	}
	backupDir, err = joinContainedPath(cleanBase, backupName)
	if err != nil {
		return "", "", fmt.Errorf("updater: resolve backup dir: %w", err)
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", "", fmt.Errorf("updater: create staging dir: %w", err)
	}
	return stagingDir, backupDir, nil
}

// FileSHA256 computes the lowercase hex SHA-256 digest of the file at path.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("updater: open file for sha256: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("updater: hash file %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha256HexEqual(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if len(na) != sha256.Size*2 || len(nb) != sha256.Size*2 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(na), []byte(nb)) == 1
}

func writeFileAtomic(destPath string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	tmpPath := destPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, perm); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp file: %w", err)
	}
	return nil
}

// BuildSwapPlan inspects staged core binaries and existing targets to produce a verified swap plan.
func BuildSwapPlan(appDir, exePath, coreStageDir, backupDir, logPath string, allowedFiles []string) (*SwapPlan, error) {
	if strings.TrimSpace(appDir) == "" ||
		strings.TrimSpace(exePath) == "" ||
		strings.TrimSpace(coreStageDir) == "" ||
		strings.TrimSpace(backupDir) == "" {
		return nil, errors.New("updater: appDir, exePath, coreStageDir, and backupDir must not be empty")
	}

	allowlist := make(map[string]struct{}, len(DefaultCoreBinaries()))
	for _, allowed := range DefaultCoreBinaries() {
		allowlist[allowed] = struct{}{}
	}
	if len(allowedFiles) == 0 {
		allowedFiles = DefaultCoreBinaries()
	}

	plan := &SwapPlan{
		AppDir:    filepath.Clean(appDir),
		ExePath:   filepath.Clean(exePath),
		StageDir:  filepath.Clean(coreStageDir),
		BackupDir: filepath.Clean(backupDir),
		LogPath:   strings.TrimSpace(logPath),
		Files:     make([]SwapFilePlan, 0, len(allowedFiles)),
	}

	for _, name := range allowedFiles {
		if _, ok := allowlist[name]; !ok {
			return nil, fmt.Errorf("updater: disallowed core binary %q", name)
		}

		stagedPath, err := joinContainedPath(plan.StageDir, name)
		if err != nil {
			return nil, fmt.Errorf("updater: staged path for %s: %w", name, err)
		}
		info, statErr := os.Stat(stagedPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return nil, fmt.Errorf("updater: inspect staged binary %s: %w", name, statErr)
		}
		if info.IsDir() || info.Size() == 0 {
			return nil, fmt.Errorf("updater: staged binary %s is invalid or empty", name)
		}
		if err := verifyPEHeader(stagedPath); err != nil {
			return nil, fmt.Errorf("updater: verify staged PE %s: %w", name, err)
		}

		expectedHash, err := FileSHA256(stagedPath)
		if err != nil {
			return nil, fmt.Errorf("updater: hash staged binary %s: %w", name, err)
		}

		targetPath, err := joinContainedPath(plan.AppDir, name)
		if err != nil {
			return nil, fmt.Errorf("updater: target path for %s: %w", name, err)
		}
		backupPath, err := joinContainedPath(plan.BackupDir, name)
		if err != nil {
			return nil, fmt.Errorf("updater: backup path for %s: %w", name, err)
		}

		entry := SwapFilePlan{
			Name:           name,
			StagedPath:     stagedPath,
			TargetPath:     targetPath,
			BackupPath:     backupPath,
			ExpectedSHA256: expectedHash,
		}

		if tInfo, tErr := os.Stat(targetPath); tErr == nil {
			if tInfo.IsDir() {
				return nil, fmt.Errorf("updater: target path %s is a directory", targetPath)
			}
			origHash, hashErr := FileSHA256(targetPath)
			if hashErr != nil {
				return nil, fmt.Errorf("updater: hash existing binary %s: %w", name, hashErr)
			}
			entry.ExistedBefore = true
			entry.OriginalSHA256 = origHash
		} else if !os.IsNotExist(tErr) {
			return nil, fmt.Errorf("updater: stat target binary %s: %w", name, tErr)
		}

		plan.Files = append(plan.Files, entry)
	}

	if len(plan.Files) == 0 {
		return nil, errors.New("updater: no staged core binaries found for swap plan")
	}
	return plan, nil
}

// BackupCoreBinaries copies all pre-existing target binaries into plan.BackupDir, verifies their
// SHA-256 digests match OriginalSHA256, and records backup-manifest.json.
func BackupCoreBinaries(plan *SwapPlan) ([]string, error) {
	if plan == nil || len(plan.Files) == 0 {
		return nil, errors.New("updater: swap plan is empty")
	}
	if err := os.MkdirAll(plan.BackupDir, 0o755); err != nil {
		return nil, fmt.Errorf("updater: create backup dir: %w", err)
	}

	var backupPaths []string
	for _, f := range plan.Files {
		if !f.ExistedBefore {
			continue
		}
		if err := copyFileAtomic(f.TargetPath, f.BackupPath); err != nil {
			return nil, fmt.Errorf("updater: backup %s: %w", f.Name, err)
		}
		copiedHash, err := FileSHA256(f.BackupPath)
		if err != nil {
			return nil, fmt.Errorf("updater: verify backup hash %s: %w", f.Name, err)
		}
		if !sha256HexEqual(copiedHash, f.OriginalSHA256) {
			return nil, fmt.Errorf("updater: backup hash mismatch for %s", f.Name)
		}
		backupPaths = append(backupPaths, f.BackupPath)
	}

	manifest := backupManifest{
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		AppDir:    plan.AppDir,
		Files:     plan.Files,
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("updater: marshal backup manifest: %w", err)
	}
	manifestPath := filepath.Join(plan.BackupDir, BackupManifestFileName)
	if err := writeFileAtomic(manifestPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("updater: write backup manifest: %w", err)
	}
	return backupPaths, nil
}

// RestoreCoreBinaries restores pre-existing binaries from plan.BackupDir and verifies hashes,
// removing any newly created files that did not exist before the swap.
func RestoreCoreBinaries(plan *SwapPlan) error {
	if plan == nil {
		return errors.New("updater: swap plan is nil")
	}

	var restoreErrs []error
	for i := len(plan.Files) - 1; i >= 0; i-- {
		f := plan.Files[i]
		if !f.ExistedBefore {
			if rmErr := os.Remove(f.TargetPath); rmErr != nil && !os.IsNotExist(rmErr) {
				restoreErrs = append(restoreErrs, fmt.Errorf("remove %s: %w", f.Name, rmErr))
			}
			continue
		}
		if err := copyFileAtomic(f.BackupPath, f.TargetPath); err != nil {
			restoreErrs = append(restoreErrs, fmt.Errorf("restore %s: %w", f.Name, err))
			continue
		}
		restoredHash, err := FileSHA256(f.TargetPath)
		if err != nil {
			restoreErrs = append(restoreErrs, fmt.Errorf("verify restored %s: %w", f.Name, err))
			continue
		}
		if !sha256HexEqual(restoredHash, f.OriginalSHA256) {
			restoreErrs = append(restoreErrs, fmt.Errorf("restored hash mismatch for %s", f.Name))
		}
	}

	if len(restoreErrs) > 0 {
		return fmt.Errorf("updater: rollback failed: %w", errors.Join(restoreErrs...))
	}
	return nil
}

// ExecuteCoreSwap runs the two-layer transactional swap (swap-time + startup-time rollback).
func ExecuteCoreSwap(plan *SwapPlan, hooks SwapHooks) error {
	if plan == nil || len(plan.Files) == 0 {
		return errors.New("updater: swap plan is empty")
	}
	copyFn := hooks.CopyFile
	if copyFn == nil {
		copyFn = copyFileAtomic
	}

	logBestEffort := func(level, stage, msg string) {
		_ = AppendTransactionLog(plan.LogPath, level, stage, msg)
	}

	if _, err := BackupCoreBinaries(plan); err != nil {
		logBestEffort("error", "backup", err.Error())
		return err
	}
	logBestEffort("info", "backup", fmt.Sprintf("backed up %d core entries", len(plan.Files)))

	rollbackAndRelaunch := func(stage string, cause error) error {
		logBestEffort("error", stage, cause.Error())
		if rbErr := RestoreCoreBinaries(plan); rbErr != nil {
			logBestEffort("error", "rollback", rbErr.Error())
			return fmt.Errorf("%w (rollback error: %v)", cause, rbErr)
		}
		logBestEffort("info", "rollback", "verified restored original core binaries")
		if hooks.LaunchExe != nil {
			if launchErr := hooks.LaunchExe(plan.ExePath, plan.AppDir); launchErr != nil {
				logBestEffort("error", "relaunch_old", launchErr.Error())
				return fmt.Errorf("%w (relaunch old error: %v)", cause, launchErr)
			}
			logBestEffort("info", "relaunch_old", "relaunched previous application version")
		}
		return cause
	}

	for _, f := range plan.Files {
		if err := copyFn(f.StagedPath, f.TargetPath); err != nil {
			return rollbackAndRelaunch("swap", fmt.Errorf("updater: copy %s: %w", f.Name, err))
		}
		actualHash, err := FileSHA256(f.TargetPath)
		if err != nil {
			return rollbackAndRelaunch("swap_verify", fmt.Errorf("updater: hash %s after copy: %w", f.Name, err))
		}
		if !sha256HexEqual(actualHash, f.ExpectedSHA256) {
			return rollbackAndRelaunch("swap_verify", fmt.Errorf("updater: post-copy sha256 mismatch for %s", f.Name))
		}
	}

	if hooks.LaunchExe != nil {
		if err := hooks.LaunchExe(plan.ExePath, plan.AppDir); err != nil {
			return rollbackAndRelaunch("startup", fmt.Errorf("updater: launch updated executable: %w", err))
		}
	}
	if hooks.ProbeStart != nil {
		if err := hooks.ProbeStart(); err != nil {
			return rollbackAndRelaunch("startup_probe", fmt.Errorf("updater: startup health check failed: %w", err))
		}
	}

	logBestEffort("info", "complete", "core swap verified")
	return nil
}

// AppendTransactionLog appends one concise JSON log line to logPath when logPath is non-empty,
// atomically trimming older entries when the file would exceed MaxUpdaterLogBytes.
func AppendTransactionLog(logPath, level, stage, message string) error {
	trimmedPath := strings.TrimSpace(logPath)
	if trimmedPath == "" {
		return nil
	}
	cleanPath := filepath.Clean(trimmedPath)
	dir := filepath.Dir(cleanPath)

	entry := transactionLogEntry{
		Time:    time.Now().UTC().Format(time.RFC3339),
		Level:   level,
		Stage:   stage,
		Message: message,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("updater: marshal log entry: %w", err)
	}
	record := append(line, '\n')

	updaterLogMu.Lock()
	defer updaterLogMu.Unlock()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("updater: create log dir: %w", err)
	}

	info, statErr := os.Lstat(cleanPath)
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("updater: log target %s must not be a symlink", cleanPath)
		}
		if info.IsDir() {
			return fmt.Errorf("updater: log target %s is a directory", cleanPath)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("updater: stat updater log: %w", statErr)
	}

	if statErr != nil || info.Size()+int64(len(record)) <= MaxUpdaterLogBytes {
		f, openErr := os.OpenFile(cleanPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if openErr != nil {
			return fmt.Errorf("updater: open updater log: %w", openErr)
		}
		_, writeErr := f.Write(record)
		closeErr := f.Close()
		if writeErr != nil {
			return fmt.Errorf("updater: write updater log: %w", writeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("updater: close updater log: %w", closeErr)
		}
		return nil
	}

	var tail []byte
	tailBudget := updaterLogRetainBytes - int64(len(record))
	if tailBudget > 0 {
		offset := info.Size() - tailBudget
		if offset < 0 {
			offset = 0
		}
		rf, openErr := os.Open(cleanPath)
		if openErr != nil {
			return fmt.Errorf("updater: open updater log for trim: %w", openErr)
		}
		if offset > 0 {
			if _, seekErr := rf.Seek(offset, io.SeekStart); seekErr != nil {
				_ = rf.Close()
				return fmt.Errorf("updater: seek updater log for trim: %w", seekErr)
			}
		}
		tail, err = io.ReadAll(io.LimitReader(rf, tailBudget))
		closeErr := rf.Close()
		if err != nil {
			return fmt.Errorf("updater: read updater log tail: %w", err)
		}
		if closeErr != nil {
			return fmt.Errorf("updater: close updater log after trim read: %w", closeErr)
		}
		if offset > 0 {
			if idx := bytes.IndexByte(tail, '\n'); idx >= 0 {
				tail = tail[idx+1:]
			} else {
				tail = nil
			}
		}
		if len(tail) > 0 && tail[len(tail)-1] != '\n' {
			tail = append(tail, '\n')
		}
	}

	tmpFile, err := os.CreateTemp(dir, "updater-log-*.tmp")
	if err != nil {
		return fmt.Errorf("updater: create temp log file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := func() {
		_ = os.Remove(tmpPath)
	}

	if len(tail) > 0 {
		if _, err := tmpFile.Write(tail); err != nil {
			_ = tmpFile.Close()
			cleanupTmp()
			return fmt.Errorf("updater: write trimmed tail: %w", err)
		}
	}
	if _, err := tmpFile.Write(record); err != nil {
		_ = tmpFile.Close()
		cleanupTmp()
		return fmt.Errorf("updater: write trimmed entry: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		cleanupTmp()
		return fmt.Errorf("updater: close temp log file: %w", err)
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		cleanupTmp()
		return fmt.Errorf("updater: rename temp log file: %w", err)
	}
	return nil
}

// ValidateCleanupTarget ensures targetPath is a direct child directory inside baseDir whose
// basename strictly starts with havenamp-update- or havenamp-backup- followed by a non-empty suffix.
func ValidateCleanupTarget(baseDir, targetPath string) error {
	if strings.IndexByte(baseDir, 0) >= 0 || strings.IndexByte(targetPath, 0) >= 0 {
		return errors.New("updater: cleanup path contains NUL byte")
	}
	rawBase := strings.TrimSpace(baseDir)
	rawTarget := strings.TrimSpace(targetPath)
	if rawBase == "" || rawTarget == "" {
		return errors.New("updater: cleanup baseDir and targetPath must not be empty")
	}
	cleanBase := filepath.Clean(rawBase)
	cleanTarget := filepath.Clean(rawTarget)
	if !filepath.IsAbs(cleanBase) {
		return fmt.Errorf("updater: cleanup baseDir must be absolute: %q", baseDir)
	}
	if filepath.Dir(cleanBase) == cleanBase {
		return fmt.Errorf("updater: cleanup baseDir must not be filesystem root: %q", cleanBase)
	}
	if cleanTarget == cleanBase {
		return errors.New("updater: cleanup target cannot equal baseDir")
	}

	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return fmt.Errorf("updater: resolve cleanup relative path: %w", err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsAny(rel, `/\`) {
		return fmt.Errorf("updater: cleanup target %q is not a direct child of %q", cleanTarget, cleanBase)
	}
	if !hasValidUpdaterCleanupPrefix(rel) {
		return fmt.Errorf("updater: cleanup target %q lacks HavenAMP updater prefix", rel)
	}
	return nil
}

func hasValidUpdaterCleanupPrefix(name string) bool {
	for _, prefix := range []string{StagingDirPrefix, BackupDirPrefix} {
		if strings.HasPrefix(name, prefix) && len(name) > len(prefix) {
			return true
		}
	}
	return false
}

// CleanupStaleStagingDirs removes leftover havenamp-update-* and havenamp-backup-* directories
// directly under baseDir, skipping non-directories, symlinks, and any unrelated entries.
func CleanupStaleStagingDirs(baseDir string) ([]string, error) {
	cleanBase := filepath.Clean(strings.TrimSpace(baseDir))
	if cleanBase == "." || cleanBase == "" || !filepath.IsAbs(cleanBase) || filepath.Dir(cleanBase) == cleanBase {
		return nil, fmt.Errorf("updater: invalid cleanup baseDir %q", baseDir)
	}

	entries, err := os.ReadDir(cleanBase)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("updater: read temp dir %s: %w", cleanBase, err)
	}

	var removed []string
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		if !hasValidUpdaterCleanupPrefix(name) {
			continue
		}
		target := filepath.Join(cleanBase, name)
		if err := ValidateCleanupTarget(cleanBase, target); err != nil {
			errs = append(errs, err)
			continue
		}
		info, lstatErr := os.Lstat(target)
		if lstatErr != nil {
			if !os.IsNotExist(lstatErr) {
				errs = append(errs, fmt.Errorf("lstat %s: %w", target, lstatErr))
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if rmErr := os.RemoveAll(target); rmErr != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", target, rmErr))
			continue
		}
		removed = append(removed, target)
	}

	if len(errs) > 0 {
		return removed, fmt.Errorf("updater: cleanup completed with errors: %w", errors.Join(errs...))
	}
	return removed, nil
}
