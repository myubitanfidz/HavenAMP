package updater

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	maxExtractFileBytes  int64 = 256 * 1024 * 1024
	maxExtractTotalBytes int64 = 1024 * 1024 * 1024
	peMinHeaderBytes           = 64
)

var (
	phpVersionRegex = regexp.MustCompile(`(?i)php[-_]?(\d+\.\d+(?:\.\d+)?)`)

	// applyBeforeWriteHook is a package-level test hook invoked before writing each target file.
	applyBeforeWriteHook func(relTarget string) error

	windowsReservedNames = map[string]struct{}{
		"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
		"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
		"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
	}
)

// StagedFile describes a single allowlisted file extracted into the staging directory.
type StagedFile struct {
	StagedPath   string
	RelTarget    string
	Component    ComponentKind
	IsCoreBinary bool
}

// StagedPackage holds validated and staged artifacts ready for application.
type StagedPackage struct {
	WorkDir      string
	ZipPath      string
	StageDir     string
	CoreStageDir string
	CoreHashes   map[string]string
	Kind         PackageKind
	Component    ComponentKind
	Components   []ComponentKind
	HasCoreExe   bool
	PHPVersion   string
	Files        []StagedFile
}

type stagedCandidate struct {
	entry        *zip.File
	relTarget    string
	component    ComponentKind
	isCoreBinary bool
}

type standaloneKind int

const (
	standaloneNone standaloneKind = iota
	standaloneNginx
	standalonePHP
	standaloneMySQL
	standaloneAdminer
)

// StageAndValidateZip inspects, validates, and extracts allowlisted files from a release ZIP.
func StageAndValidateZip(zipPath, workDir string, onProgress func(ProgressEvent)) (*StagedPackage, error) {
	if strings.TrimSpace(zipPath) == "" {
		return nil, errors.New("zip path is empty")
	}
	if strings.TrimSpace(workDir) == "" {
		return nil, errors.New("work dir is empty")
	}

	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	defer func() {
		_ = reader.Close()
	}()

	type normalizedEntry struct {
		file *zip.File
		norm string
	}

	nonDirEntries := make([]normalizedEntry, 0, len(reader.File))
	for _, entry := range reader.File {
		if entry.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("symlink entry not allowed in archive: %s", entry.Name)
		}
		endsWithSlash := strings.HasSuffix(entry.Name, "/") || strings.HasSuffix(entry.Name, "\\")
		if endsWithSlash && entry.UncompressedSize64 > 0 {
			return nil, fmt.Errorf("non-directory zip entry ends with slash: %q", entry.Name)
		}
		isDir := entry.FileInfo().IsDir() || endsWithSlash
		norm, err := ValidateZipEntryPath(entry.Name, isDir)
		if err != nil {
			return nil, err
		}
		if isDir {
			continue
		}
		nonDirEntries = append(nonDirEntries, normalizedEntry{file: entry, norm: norm})
	}

	if len(nonDirEntries) == 0 {
		return nil, errors.New("zip archive contains no files")
	}

	strippedPaths := make([]string, len(nonDirEntries))
	for i, e := range nonDirEntries {
		strippedPaths[i] = e.norm
	}
	wrapperFolder := detectWrapperFolder(strippedPaths)
	if wrapperFolder != "" {
		prefix := wrapperFolder + "/"
		for i := range strippedPaths {
			strippedPaths[i] = strings.TrimPrefix(strippedPaths[i], prefix)
		}
	}

	isPortable := hasPortableLayout(strippedPaths)
	saKind := standaloneNone
	phpVer := ""
	if !isPortable {
		saKind = detectStandaloneKind(strippedPaths)
		if saKind == standalonePHP {
			phpVer = resolvePHPVersion(wrapperFolder, filepath.Base(zipPath), strippedPaths)
		}
	}

	candidates := make([]stagedCandidate, 0, len(nonDirEntries))
	for i, e := range nonDirEntries {
		rel := strippedPaths[i]
		var cand stagedCandidate
		var ok bool
		if isPortable {
			cand, ok = mapPortableEntry(e.file, rel, &phpVer)
		} else {
			cand, ok = mapStandaloneEntry(e.file, rel, saKind, phpVer)
		}
		if ok {
			candidates = append(candidates, cand)
		}
	}

	if len(candidates) == 0 {
		return nil, errors.New("no allowlisted update files found in archive")
	}

	stageDir := filepath.Join(workDir, "stage")
	coreStageDir := filepath.Join(workDir, "core")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, fmt.Errorf("create stage directory: %w", err)
	}

	pkg := &StagedPackage{
		WorkDir:    workDir,
		ZipPath:    zipPath,
		StageDir:   stageDir,
		CoreHashes: make(map[string]string),
		PHPVersion: phpVer,
		Files:      make([]StagedFile, 0, len(candidates)),
	}

	var totalExtracted int64
	seenComp := make(map[ComponentKind]struct{})

	for idx, cand := range candidates {
		if onProgress != nil {
			onProgress(ProgressEvent{
				Stage:      "extracting",
				Message:    fmt.Sprintf("Memvalidasi dan mengekstrak %s", cand.relTarget),
				Downloaded: int64(idx),
				Total:      int64(len(candidates)),
				Percent:    calcPercent(int64(idx), int64(len(candidates))),
			})
		}

		stagedPath, err := joinContainedPath(stageDir, cand.relTarget)
		if err != nil {
			return nil, err
		}

		n, err := extractAndVerifyEntry(cand.entry, stagedPath, &totalExtracted)
		if err != nil {
			return nil, err
		}
		_ = n

		if cand.isCoreBinary {
			if !pkg.HasCoreExe {
				if err := os.MkdirAll(coreStageDir, 0o755); err != nil {
					return nil, fmt.Errorf("create core stage directory: %w", err)
				}
				pkg.CoreStageDir = coreStageDir
				pkg.HasCoreExe = true
			}
			coreCopyPath, err := joinContainedPath(coreStageDir, filepath.Base(cand.relTarget))
			if err != nil {
				return nil, err
			}
			if err := copyFileAtomic(stagedPath, coreCopyPath); err != nil {
				return nil, fmt.Errorf("stage core binary %s: %w", cand.relTarget, err)
			}
			coreHash, err := FileSHA256(coreCopyPath)
			if err != nil {
				return nil, fmt.Errorf("hash staged core binary %s: %w", cand.relTarget, err)
			}
			pkg.CoreHashes[filepath.Base(cand.relTarget)] = coreHash
		}

		if cand.component != ComponentNone {
			if _, exists := seenComp[cand.component]; !exists {
				seenComp[cand.component] = struct{}{}
				pkg.Components = append(pkg.Components, cand.component)
			}
		}

		pkg.Files = append(pkg.Files, StagedFile{
			StagedPath:   stagedPath,
			RelTarget:    cand.relTarget,
			Component:    cand.component,
			IsCoreBinary: cand.isCoreBinary,
		})
	}

	switch {
	case pkg.HasCoreExe && len(pkg.Components) > 0:
		pkg.Kind = PackageKindFull
	case pkg.HasCoreExe:
		pkg.Kind = PackageKindCore
	default:
		pkg.Kind = PackageKindComponent
	}
	if len(pkg.Components) == 1 {
		pkg.Component = pkg.Components[0]
	}

	if onProgress != nil {
		onProgress(ProgressEvent{
			Stage:      "validating",
			Message:    "Validasi paket selesai",
			Downloaded: int64(len(candidates)),
			Total:      int64(len(candidates)),
			Percent:    100,
		})
	}

	return pkg, nil
}

// ApplyRuntimeComponents writes staged non-core component files into runtimeRoot/appRoot
// with per-file .bak backups and full transactional rollback on any error.
func ApplyRuntimeComponents(
	pkg *StagedPackage,
	appRoot string,
	runtimeRoot string,
	ensureAdminer func(adminerDir string) (bool, error),
) ([]string, error) {
	if pkg == nil {
		return nil, errors.New("staged package is nil")
	}
	if strings.TrimSpace(appRoot) == "" || strings.TrimSpace(runtimeRoot) == "" {
		return nil, errors.New("appRoot and runtimeRoot must not be empty")
	}

	type backupRecord struct {
		target string
		bak    string
	}

	var (
		backups      []backupRecord
		createdFiles []string
		appliedFiles []string
		adminerHit   bool
	)

	rollback := func() {
		for i := len(createdFiles) - 1; i >= 0; i-- {
			_ = os.Remove(createdFiles[i])
		}
		for i := len(backups) - 1; i >= 0; i-- {
			b := backups[i]
			_ = os.Remove(b.target)
			_ = os.Rename(b.bak, b.target)
		}
	}

	for _, f := range pkg.Files {
		if f.IsCoreBinary {
			continue
		}

		targetPath, err := resolveApplyTargetPath(f.RelTarget, appRoot, runtimeRoot)
		if err != nil {
			rollback()
			return nil, err
		}

		// Preserve an existing php.ini inside the target PHP directory.
		if f.Component == ComponentPHP && strings.EqualFold(filepath.Base(targetPath), "php.ini") {
			if _, statErr := os.Stat(targetPath); statErr == nil {
				continue
			}
		}

		if f.Component == ComponentAdminer && strings.EqualFold(filepath.Base(targetPath), "adminer.php") {
			if err := verifyAdminerPHP(f.StagedPath); err != nil {
				rollback()
				return nil, err
			}
			adminerHit = true
		}

		if applyBeforeWriteHook != nil {
			if err := applyBeforeWriteHook(f.RelTarget); err != nil {
				rollback()
				return nil, err
			}
		}

		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			rollback()
			return nil, fmt.Errorf("create target directory for %s: %w", f.RelTarget, err)
		}

		if _, statErr := os.Stat(targetPath); statErr == nil {
			bakPath := targetPath + ".bak"
			_ = os.Remove(bakPath)
			if err := os.Rename(targetPath, bakPath); err != nil {
				rollback()
				return nil, fmt.Errorf("backup %s: %w", f.RelTarget, err)
			}
			backups = append(backups, backupRecord{target: targetPath, bak: bakPath})
		} else if os.IsNotExist(statErr) {
			createdFiles = append(createdFiles, targetPath)
		} else {
			rollback()
			return nil, fmt.Errorf("inspect target %s: %w", f.RelTarget, statErr)
		}

		if err := copyFileAtomic(f.StagedPath, targetPath); err != nil {
			rollback()
			return nil, fmt.Errorf("write target %s: %w", f.RelTarget, err)
		}

		appliedFiles = append(appliedFiles, f.RelTarget)
	}

	if adminerHit && ensureAdminer != nil {
		adminerDir := filepath.Join(runtimeRoot, "bin", "adminer")
		if _, err := ensureAdminer(adminerDir); err != nil {
			rollback()
			return nil, fmt.Errorf("ensure adminer wrapper: %w", err)
		}
	}

	for _, b := range backups {
		_ = os.Remove(b.bak)
	}

	return appliedFiles, nil
}

func resolveApplyTargetPath(relTarget, appRoot, runtimeRoot string) (string, error) {
	norm := strings.ReplaceAll(strings.TrimSpace(relTarget), "\\", "/")
	lower := strings.ToLower(norm)
	if strings.HasPrefix(lower, "runtime/") {
		sub := norm[len("runtime/"):]
		return joinContainedPath(runtimeRoot, sub)
	}
	return joinContainedPath(appRoot, norm)
}

func verifyAdminerPHP(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open staged adminer.php: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	buf := make([]byte, 512)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return fmt.Errorf("read staged adminer.php: %w", err)
	}

	trimmed := bytes.TrimPrefix(buf[:n], []byte{0xEF, 0xBB, 0xBF})
	trimmed = bytes.TrimLeft(trimmed, " \t\r\n")
	if !bytes.HasPrefix(trimmed, []byte("<?php")) {
		return errors.New("invalid adminer.php: missing <?php header")
	}
	return nil
}

// ValidateZipEntryPath normalizes a ZIP entry name and rejects traversal, absolute/UNC,
// drive-prefixed, NUL-containing, or Windows-reserved path segments.
func ValidateZipEntryPath(raw string, isDir bool) (string, error) {
	if raw == "" {
		return "", errors.New("empty zip entry name")
	}
	if strings.IndexByte(raw, 0) >= 0 {
		return "", fmt.Errorf("zip entry contains NUL byte: %q", raw)
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") {
		return "", fmt.Errorf("zip entry has absolute path: %q", raw)
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "\\\\") {
		return "", fmt.Errorf("zip entry has UNC path: %q", raw)
	}
	if len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':' {
		return "", fmt.Errorf("zip entry has drive prefix: %q", raw)
	}

	norm := strings.ReplaceAll(raw, "\\", "/")
	if isDir {
		norm = strings.TrimSuffix(norm, "/")
		if norm == "" {
			return "", nil
		}
	} else if strings.HasSuffix(norm, "/") {
		return "", fmt.Errorf("non-directory zip entry ends with slash: %q", raw)
	}

	segments := strings.Split(norm, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("unsafe zip entry path segment in %q", raw)
		}
		if isWindowsReservedName(seg) {
			return "", fmt.Errorf("windows reserved filename in zip entry %q", raw)
		}
	}
	return norm, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsReservedName(seg string) bool {
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	_, reserved := windowsReservedNames[strings.ToUpper(strings.TrimRight(base, " "))]
	return reserved
}

func detectWrapperFolder(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	var common string
	for _, p := range paths {
		idx := strings.IndexByte(p, '/')
		if idx <= 0 {
			return ""
		}
		first := p[:idx]
		if common == "" {
			common = first
		} else if first != common {
			return ""
		}
	}
	if strings.EqualFold(common, "runtime") || strings.EqualFold(common, "bin") || strings.EqualFold(common, "www") {
		return ""
	}
	return common
}

func hasPortableLayout(paths []string) bool {
	for _, p := range paths {
		lower := strings.ToLower(p)
		if lower == "havenamp.exe" ||
			lower == "havenamp-hosts.exe" ||
			strings.HasPrefix(lower, "runtime/bin/nginx/") ||
			strings.HasPrefix(lower, "runtime/bin/php/") ||
			strings.HasPrefix(lower, "runtime/bin/mysql/") ||
			lower == "runtime/bin/adminer/adminer.php" {
			return true
		}
	}
	return false
}

func detectStandaloneKind(paths []string) standaloneKind {
	for _, p := range paths {
		lower := strings.ToLower(p)
		switch lower {
		case "nginx.exe":
			return standaloneNginx
		case "php-cgi.exe":
			return standalonePHP
		case "bin/mysqld.exe":
			return standaloneMySQL
		case "adminer.php":
			return standaloneAdminer
		}
	}
	return standaloneNone
}

func resolvePHPVersion(wrapperFolder, zipBaseName string, paths []string) string {
	for _, candidate := range []string{wrapperFolder, zipBaseName} {
		if m := phpVersionRegex.FindStringSubmatch(candidate); len(m) >= 2 {
			return "php-" + m[1]
		}
	}
	for _, p := range paths {
		if m := phpVersionRegex.FindStringSubmatch(p); len(m) >= 2 {
			return "php-" + m[1]
		}
	}
	return "php-update"
}

func isForbiddenPath(lowerRel string) bool {
	forbiddenPrefixes := []string{
		"runtime/data/",
		"runtime/etc/",
		"runtime/config/",
		"runtime/logs/",
		"runtime/bin/php/current/",
		"www/",
	}
	for _, prefix := range forbiddenPrefixes {
		if strings.HasPrefix(lowerRel, prefix) || lowerRel == strings.TrimSuffix(prefix, "/") {
			return true
		}
	}
	return lowerRel == "runtime/bin/adminer/index.php" ||
		lowerRel == "runtime/bin/adminer/adminer.css" ||
		lowerRel == "adminer/index.php" ||
		lowerRel == "adminer/adminer.css"
}

func mapPortableEntry(entry *zip.File, rel string, phpVer *string) (stagedCandidate, bool) {
	lower := strings.ToLower(rel)
	if isForbiddenPath(lower) {
		return stagedCandidate{}, false
	}

	switch {
	case lower == "havenamp.exe":
		return stagedCandidate{entry: entry, relTarget: "HavenAMP.exe", isCoreBinary: true}, true
	case lower == "havenamp-hosts.exe":
		return stagedCandidate{entry: entry, relTarget: "havenamp-hosts.exe", isCoreBinary: true}, true
	case strings.HasPrefix(lower, "runtime/bin/nginx/"):
		if len(rel) <= len("runtime/bin/nginx/") {
			return stagedCandidate{}, false
		}
		return stagedCandidate{entry: entry, relTarget: rel, component: ComponentNginx}, true
	case strings.HasPrefix(lower, "runtime/bin/php/"):
		sub := rel[len("runtime/bin/php/"):]
		parts := strings.SplitN(sub, "/", 2)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" || strings.EqualFold(parts[0], "current") {
			return stagedCandidate{}, false
		}
		if *phpVer == "" {
			*phpVer = parts[0]
		}
		return stagedCandidate{entry: entry, relTarget: rel, component: ComponentPHP}, true
	case strings.HasPrefix(lower, "runtime/bin/mysql/"):
		if len(rel) <= len("runtime/bin/mysql/") {
			return stagedCandidate{}, false
		}
		return stagedCandidate{entry: entry, relTarget: rel, component: ComponentMySQL}, true
	case lower == "runtime/bin/adminer/adminer.php":
		return stagedCandidate{entry: entry, relTarget: "runtime/bin/adminer/adminer.php", component: ComponentAdminer}, true
	default:
		return stagedCandidate{}, false
	}
}

func mapStandaloneEntry(entry *zip.File, rel string, kind standaloneKind, phpVer string) (stagedCandidate, bool) {
	if kind == standaloneNone {
		return stagedCandidate{}, false
	}
	lower := strings.ToLower(rel)
	if isForbiddenPath(lower) {
		return stagedCandidate{}, false
	}

	// Never map top-level user/runtime folders from standalone archives.
	for _, blocked := range []string{"runtime/", "data/", "etc/", "config/", "logs/", "www/"} {
		if strings.HasPrefix(lower, blocked) {
			return stagedCandidate{}, false
		}
	}

	switch kind {
	case standaloneNginx:
		return stagedCandidate{
			entry:     entry,
			relTarget: "runtime/bin/nginx/" + rel,
			component: ComponentNginx,
		}, true
	case standalonePHP:
		return stagedCandidate{
			entry:     entry,
			relTarget: "runtime/bin/php/" + phpVer + "/" + rel,
			component: ComponentPHP,
		}, true
	case standaloneMySQL:
		return stagedCandidate{
			entry:     entry,
			relTarget: "runtime/bin/mysql/" + rel,
			component: ComponentMySQL,
		}, true
	case standaloneAdminer:
		if lower != "adminer.php" {
			return stagedCandidate{}, false
		}
		return stagedCandidate{
			entry:     entry,
			relTarget: "runtime/bin/adminer/adminer.php",
			component: ComponentAdminer,
		}, true
	default:
		return stagedCandidate{}, false
	}
}

func joinContainedPath(rootDir, relSlashPath string) (string, error) {
	cleanRoot := filepath.Clean(rootDir)
	joined := filepath.Clean(filepath.Join(cleanRoot, filepath.FromSlash(relSlashPath)))
	prefix := cleanRoot + string(os.PathSeparator)
	if joined != cleanRoot && !strings.HasPrefix(strings.ToLower(joined), strings.ToLower(prefix)) {
		return "", fmt.Errorf("resolved path %q escapes root %q", joined, cleanRoot)
	}
	return joined, nil
}

func extractAndVerifyEntry(entry *zip.File, destPath string, totalExtracted *int64) (int64, error) {
	if entry.UncompressedSize64 > uint64(maxExtractFileBytes) {
		return 0, fmt.Errorf("archive entry %s exceeds single-file limit", entry.Name)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return 0, fmt.Errorf("create staging parent directory: %w", err)
	}

	rc, err := entry.Open()
	if err != nil {
		return 0, fmt.Errorf("open zip entry %s: %w", entry.Name, err)
	}
	defer func() {
		_ = rc.Close()
	}()

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, fmt.Errorf("create staged file %s: %w", destPath, err)
	}

	written, copyErr := io.Copy(out, io.LimitReader(rc, maxExtractFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(destPath)
		return 0, fmt.Errorf("extract zip entry %s: %w", entry.Name, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return 0, fmt.Errorf("close staged file %s: %w", destPath, closeErr)
	}
	if written > maxExtractFileBytes {
		_ = os.Remove(destPath)
		return 0, fmt.Errorf("extracted entry %s exceeds %d bytes", entry.Name, maxExtractFileBytes)
	}

	*totalExtracted += written
	if *totalExtracted > maxExtractTotalBytes {
		_ = os.Remove(destPath)
		return 0, fmt.Errorf("total extracted size exceeds %d bytes", maxExtractTotalBytes)
	}

	if strings.EqualFold(filepath.Ext(destPath), ".exe") {
		if written == 0 {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("executable %s is empty", entry.Name)
		}
		if err := verifyPEHeader(destPath); err != nil {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("invalid executable %s: %w", entry.Name, err)
		}
	}

	return written, nil
}

// ValidatePEHeader verifies that header has at least 64 bytes and starts with the DOS MZ signature.
func ValidatePEHeader(header []byte) error {
	if len(header) < peMinHeaderBytes {
		return fmt.Errorf("PE header too short (%d bytes, need %d)", len(header), peMinHeaderBytes)
	}
	if header[0] != 'M' || header[1] != 'Z' {
		return errors.New("missing MZ PE signature")
	}
	return nil
}

func verifyPEHeader(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return errors.New("executable file is empty")
	}

	header := make([]byte, peMinHeaderBytes)
	n, err := io.ReadFull(f, header)
	if err != nil {
		return fmt.Errorf("read PE header (%d bytes): %w", n, err)
	}
	return ValidatePEHeader(header)
}

func copyFileAtomic(srcPath, dstPath string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = src.Close()
	}()

	tmpPath := dstPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return closeErr
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
