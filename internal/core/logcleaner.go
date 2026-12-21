//go:build windows

package core

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	LogCategoryNginx = "nginx"
	LogCategoryPHP   = "php"
	LogCategoryMySQL = "mysql"
	LogCategoryApp   = "app"
)

// LogCategoryRoot maps a directory (optionally non-recursive with filename prefix filters) to a log category.
type LogCategoryRoot struct {
	Category      string
	Label         string
	Dir           string
	RuntimeRoot   string
	NonRecursive  bool
	IncludePrefix []string
	ExcludePrefix []string
}

// LogCategoryUsage summarizes disk usage for one log category.
type LogCategoryUsage struct {
	Category  string `json:"category"`
	Label     string `json:"label"`
	FileCount int    `json:"fileCount"`
	SizeBytes int64  `json:"sizeBytes"`
}

// LogDiskUsageReport summarizes total and per-category log disk usage.
type LogDiskUsageReport struct {
	TotalBytes int64              `json:"totalBytes"`
	TotalFiles int                `json:"totalFiles"`
	Categories []LogCategoryUsage `json:"categories"`
	ScannedAt  string             `json:"scannedAt"`
}

// LogCleanResult summarizes the outcome of a safe log cleaning pass.
type LogCleanResult struct {
	Success      bool     `json:"success"`
	Message      string   `json:"message"`
	FreedBytes   int64    `json:"freedBytes"`
	CleanedFiles int      `json:"cleanedFiles"`
	SkippedFiles int      `json:"skippedFiles"`
	Categories   []string `json:"categories"`
	Warnings     []string `json:"warnings,omitempty"`
}

var (
	orderedLogCategories = []string{
		LogCategoryNginx,
		LogCategoryPHP,
		LogCategoryMySQL,
		LogCategoryApp,
	}
	defaultLogCategoryLabels = map[string]string{
		LogCategoryNginx: "Nginx",
		LogCategoryPHP:   "PHP",
		LogCategoryMySQL: "MySQL / MariaDB",
		LogCategoryApp:   "HavenAMP & Tunnel",
	}
	deniedLogPrefixes = []string{
		"ibdata",
		"ib_logfile",
		"ib_buffer_pool",
		"ibtmp",
		"#innodb_",
		"undo_",
		"binlog.",
		"mysql-bin.",
		"mariadb-bin.",
		"aria_log",
	}
	deniedLogExtensions = []string{
		".ibd",
		".frm",
		".myd",
		".myi",
		".mad",
		".mai",
		".trg",
		".trn",
		".opt",
		".sdi",
		".pid",
		".ini",
		".conf",
		".cnf",
		".sql",
		".gz",
		".zip",
		".bak",
		".exe",
		".dll",
		".db",
		".sqlite",
		".sqlite3",
		".wal",
		".shm",
		".json",
		".pem",
		".key",
		".crt",
		".pfx",
		".env",
		".yml",
		".yaml",
	}
)

// ValidLogCategories returns the supported log category identifiers in canonical order.
func ValidLogCategories() []string {
	out := make([]string, len(orderedLogCategories))
	copy(out, orderedLogCategories)
	return out
}

// ValidateLogCategories validates, normalizes, and deduplicates selected log categories.
// An empty or nil slice selects all canonical log categories.
func ValidateLogCategories(categories []string) ([]string, error) {
	if len(categories) == 0 {
		return ValidLogCategories(), nil
	}

	selected := make(map[string]struct{}, len(categories))
	for _, raw := range categories {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if _, ok := defaultLogCategoryLabels[norm]; !ok {
			return nil, fmt.Errorf("kategori log tidak valid: %q", raw)
		}
		selected[norm] = struct{}{}
	}

	out := make([]string, 0, len(selected))
	for _, cat := range orderedLogCategories {
		if _, ok := selected[cat]; ok {
			out = append(out, cat)
		}
	}
	return out, nil
}

// IsAllowedLogFile reports whether fileName matches the strict safe log allowlist and passes the denylist.
func IsAllowedLogFile(fileName string) bool {
	allowed, _ := classifyLogFile(fileName)
	return allowed
}

func classifyLogFile(fileName string) (allowed bool, rotated bool) {
	if fileName == "" || fileName == "." || fileName == ".." {
		return false, false
	}
	if strings.ContainsRune(fileName, 0) ||
		strings.ContainsAny(fileName, `\/`) ||
		strings.Contains(fileName, "..") {
		return false, false
	}

	lower := strings.ToLower(fileName)
	if isDeniedLogFileName(lower) {
		return false, false
	}

	// Check rotated patterns before active extensions. Bare *.old is rejected so non-log backups are never removed.
	for _, suffix := range []string{".log.old", ".err.old"} {
		if strings.HasSuffix(lower, suffix) {
			return len(strings.TrimSuffix(lower, suffix)) > 0, true
		}
	}
	if idx := strings.LastIndexByte(lower, '.'); idx > 0 && idx < len(lower)-1 {
		ext := lower[idx+1:]
		if isAllASCIIDigits(ext) {
			base := lower[:idx]
			for _, activeExt := range []string{".log", ".err"} {
				if strings.HasSuffix(base, activeExt) {
					return len(strings.TrimSuffix(base, activeExt)) > 0, true
				}
			}
		}
	}

	for _, activeExt := range []string{".log", ".err"} {
		if strings.HasSuffix(lower, activeExt) {
			return len(strings.TrimSuffix(lower, activeExt)) > 0, false
		}
	}
	return false, false
}

func isDeniedLogFileName(lower string) bool {
	candidate := lower
	for {
		if matchesLogDenylist(candidate) {
			return true
		}
		if strings.HasSuffix(candidate, ".old") {
			next := strings.TrimSuffix(candidate, ".old")
			if next != "" {
				candidate = next
				continue
			}
		}
		if idx := strings.LastIndexByte(candidate, '.'); idx > 0 && idx < len(candidate)-1 {
			if isAllASCIIDigits(candidate[idx+1:]) {
				candidate = candidate[:idx]
				continue
			}
		}
		break
	}
	return false
}

func matchesLogDenylist(lower string) bool {
	if lower == "auto.cnf" {
		return true
	}
	for _, prefix := range deniedLogPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, ext := range deniedLogExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ScanLogDiskUsage scans allowed log files under roots on demand and always returns all 4 categories in canonical order.
func ScanLogDiskUsage(roots []LogCategoryRoot) LogDiskUsageReport {
	usageByCat := make(map[string]*LogCategoryUsage, len(orderedLogCategories))
	categories := make([]LogCategoryUsage, len(orderedLogCategories))
	for i, cat := range orderedLogCategories {
		categories[i] = LogCategoryUsage{
			Category: cat,
			Label:    defaultLogCategoryLabels[cat],
		}
		usageByCat[cat] = &categories[i]
	}

	seen := make(map[string]struct{})
	var totalBytes int64
	var totalFiles int

	for _, root := range roots {
		cat := strings.ToLower(strings.TrimSpace(root.Category))
		usage, ok := usageByCat[cat]
		if !ok {
			continue
		}
		if label := strings.TrimSpace(root.Label); label != "" && usage.Label == defaultLogCategoryLabels[cat] {
			usage.Label = label
		}
		walkSafeLogRoot(root, seen, func(_ string, info os.FileInfo, _ bool) {
			usage.FileCount++
			usage.SizeBytes += info.Size()
			totalFiles++
			totalBytes += info.Size()
		})
	}

	return LogDiskUsageReport{
		TotalBytes: totalBytes,
		TotalFiles: totalFiles,
		Categories: categories,
		ScannedAt:  time.Now().UTC().Format(time.RFC3339),
	}
}

// CleanLogs safely removes rotated logs and truncates active logs for the selected categories.
func CleanLogs(roots []LogCategoryRoot, selectedCategories []string) LogCleanResult {
	validCats, err := ValidateLogCategories(selectedCategories)
	if err != nil {
		return LogCleanResult{
			Success:    false,
			Message:    err.Error(),
			Categories: []string{},
		}
	}

	selected := make(map[string]struct{}, len(validCats))
	for _, cat := range validCats {
		selected[cat] = struct{}{}
	}

	seen := make(map[string]struct{})
	var (
		freedBytes   int64
		cleanedFiles int
		skippedFiles int
		warnings     []string
	)

	for _, root := range roots {
		cat := strings.ToLower(strings.TrimSpace(root.Category))
		if _, ok := selected[cat]; !ok {
			continue
		}
		walkSafeLogRoot(root, seen, func(cleanPath string, info os.FileInfo, rotated bool) {
			size := info.Size()
			if rotated {
				if err := os.Remove(cleanPath); err == nil {
					cleanedFiles++
					freedBytes += size
					invalidateLogTailCache(cleanPath)
					return
				}
				if size > 0 {
					if err := safeTruncateVerifiedFile(cleanPath, info); err == nil {
						cleanedFiles++
						freedBytes += size
						invalidateLogTailCache(cleanPath)
						return
					}
				}
				skippedFiles++
				warnings = append(warnings, fmt.Sprintf("%s dilewati karena sedang digunakan atau akses ditolak", filepath.Base(cleanPath)))
				return
			}

			if size == 0 {
				return
			}
			if err := safeTruncateVerifiedFile(cleanPath, info); err != nil {
				skippedFiles++
				warnings = append(warnings, fmt.Sprintf("%s dilewati karena sedang digunakan atau akses ditolak", filepath.Base(cleanPath)))
				return
			}
			cleanedFiles++
			freedBytes += size
			invalidateLogTailCache(cleanPath)
		})
	}

	msg := formatLogCleanMessage(cleanedFiles, skippedFiles, freedBytes)
	return LogCleanResult{
		Success:      true,
		Message:      msg,
		FreedBytes:   freedBytes,
		CleanedFiles: cleanedFiles,
		SkippedFiles: skippedFiles,
		Categories:   validCats,
		Warnings:     warnings,
	}
}

func formatLogCleanMessage(cleanedFiles int, skippedFiles int, freedBytes int64) string {
	if cleanedFiles == 0 && skippedFiles == 0 {
		return "Tidak ada berkas log yang perlu dibersihkan."
	}
	freedText := FormatByteSize(freedBytes)
	if skippedFiles > 0 {
		return fmt.Sprintf("Berhasil membersihkan %d berkas log (%s); %d berkas dilewati karena sedang digunakan.", cleanedFiles, freedText, skippedFiles)
	}
	return fmt.Sprintf("Berhasil membersihkan %d berkas log (%s).", cleanedFiles, freedText)
}

// FormatByteSize formats a byte count into compact B, KB, MB, or GB units.
func FormatByteSize(n int64) string {
	switch {
	case n >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	case n >= 1024*1024:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func safeTruncateVerifiedFile(cleanPath string, lstatInfo os.FileInfo) error {
	f, err := os.OpenFile(cleanPath, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	fdInfo, err := f.Stat()
	if err != nil {
		return err
	}
	if !fdInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fdInfo) {
		return fmt.Errorf("berkas log %s berubah sebelum truncate", filepath.Base(cleanPath))
	}
	return f.Truncate(0)
}

func canonicalLongPath(path string) string {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return filepath.Clean(path)
	}
	buf := make([]uint16, len(path)+128)
	for {
		n, err := windows.GetLongPathName(ptr, &buf[0], uint32(len(buf)))
		if err != nil {
			return filepath.Clean(path)
		}
		if n == 0 {
			return filepath.Clean(path)
		}
		if int(n) <= len(buf) {
			return filepath.Clean(windows.UTF16ToString(buf[:n]))
		}
		buf = make([]uint16, n)
	}
}

func resolveAndVerifyNoSymlinkPath(dir string) (string, string, bool) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", "", false
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return "", "", false
	}
	if hasRawDotDotSegment(trimmed) {
		return "", "", false
	}

	absDir, err := filepath.Abs(trimmed)
	if err != nil {
		return "", "", false
	}
	if strings.HasPrefix(absDir, `\\`) || strings.HasPrefix(absDir, `//`) {
		return "", "", false
	}
	cleanDir := filepath.Clean(absDir)

	info, err := os.Lstat(cleanDir)
	if err != nil {
		return "", "", false
	}
	if info.Mode()&os.ModeSymlink != 0 || IsReparsePoint(cleanDir, info) {
		return "", "", false
	}
	if !info.IsDir() {
		return "", "", false
	}

	evalDir, err := filepath.EvalSymlinks(cleanDir)
	if err != nil {
		return "", "", false
	}
	cleanEval := filepath.Clean(evalDir)
	if !strings.EqualFold(cleanEval, canonicalLongPath(cleanDir)) {
		return "", "", false
	}
	return cleanDir, cleanEval, true
}

func validateSafeLogRoot(dir string, runtimeRoot string) (string, bool) {
	cleanRoot, evalRoot, ok := resolveAndVerifyNoSymlinkPath(dir)
	if !ok {
		return "", false
	}
	if strings.TrimSpace(runtimeRoot) != "" {
		_, evalRT, rtOK := resolveAndVerifyNoSymlinkPath(runtimeRoot)
		if !rtOK {
			return "", false
		}
		if !strings.EqualFold(evalRoot, evalRT) && !isLogPathContained(evalRT, evalRoot) {
			return "", false
		}
	}
	return cleanRoot, true
}

func hasRawDotDotSegment(raw string) bool {
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\\' || r == '/'
	}) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// IsReparsePoint reports whether path has Windows FILE_ATTRIBUTE_REPARSE_POINT set.
// It fails closed (returns true) if fallback attribute lookup errors.
func IsReparsePoint(path string, info os.FileInfo) bool {
	if win32, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return win32.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return true
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return true
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func isLogPathContained(cleanRoot string, cleanPath string) bool {
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func matchesLogPrefixFilters(name string, include []string, exclude []string) bool {
	lower := strings.ToLower(name)
	if len(include) > 0 {
		matched := false
		for _, prefix := range include {
			p := strings.ToLower(strings.TrimSpace(prefix))
			if p != "" && strings.HasPrefix(lower, p) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, prefix := range exclude {
		p := strings.ToLower(strings.TrimSpace(prefix))
		if p != "" && strings.HasPrefix(lower, p) {
			return false
		}
	}
	return true
}

func walkSafeLogRoot(
	root LogCategoryRoot,
	seen map[string]struct{},
	visit func(cleanPath string, info os.FileInfo, rotated bool),
) {
	cleanRoot, ok := validateSafeLogRoot(root.Dir, root.RuntimeRoot)
	if !ok {
		return
	}

	_ = filepath.WalkDir(cleanRoot, func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		cleanPath := filepath.Clean(entryPath)
		if cleanPath == cleanRoot {
			return nil
		}
		if !isLogPathContained(cleanRoot, cleanPath) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		info, err := os.Lstat(cleanPath)
		if err != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 || IsReparsePoint(cleanPath, info) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			if root.NonRecursive {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		name := d.Name()
		if !matchesLogPrefixFilters(name, root.IncludePrefix, root.ExcludePrefix) {
			return nil
		}
		allowed, rotated := classifyLogFile(name)
		if !allowed {
			return nil
		}

		key := strings.ToLower(cleanPath)
		if _, dup := seen[key]; dup {
			return nil
		}
		seen[key] = struct{}{}

		visit(cleanPath, info, rotated)
		return nil
	})
}
