//go:build windows

package drivers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"havenamp/internal/core"
)

const (
	maxPHPIniBytes          = 4 * 1024 * 1024
	extraExtDescription     = "Ekstensi tambahan terdeteksi di ext/"
	phpIniDirectiveExt      = "extension"
	phpIniDirectiveZend     = "zend_extension"
	defaultPHPVerifyTimeout = 5 * time.Second
)

var (
	phpExtNamePattern         = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	activeExtDirPattern       = regexp.MustCompile(`(?i)^\s*extension_dir\s*=\s*\S+`)
	commentedWinExtDirPattern = regexp.MustCompile(`(?i)^(\s*);(\s*extension_dir\s*=\s*"?ext"?\s*)$`)

	// DefaultPHPExtensionsPreset defines HavenAMP's standard extension set for Reset to Default.
	DefaultPHPExtensionsPreset = []string{"curl", "fileinfo", "gd", "intl", "mbstring", "mysqli", "openssl", "pdo_mysql", "zip"}
)

// PHPCommandRunner runs a php.exe command inside workDir and returns trimmed combined output.
type PHPCommandRunner func(ctx context.Context, workDir, binary string, args ...string) (string, error)

// PHPExtensionsResetResult reports the outcome of resetting php.ini extensions to HavenAMP defaults.
type PHPExtensionsResetResult struct {
	EnabledExtensions  []string `json:"enabledExtensions"`
	DisabledExtensions []string `json:"disabledExtensions"`
	Verified           bool     `json:"verified"`
	RestartRequired    bool     `json:"restartRequired"`
	Message            string   `json:"message"`
}

// PHPExtensionItem describes one curated or ext/-detected PHP extension and its php.ini state.
type PHPExtensionItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	DLLName     string `json:"dllName"`
	DLLFound    bool   `json:"dllFound"`
	Enabled     bool   `json:"enabled"`
	Zend        bool   `json:"zend"`
	Curated     bool   `json:"curated"`
}

// PHPExtensionsReport summarizes extensions available and enabled for a single PHP installation.
type PHPExtensionsReport struct {
	PHPVersion        string             `json:"phpVersion"`
	PHPDir            string             `json:"phpDir"`
	IniPath           string             `json:"iniPath"`
	AvailableVersions []string           `json:"availableVersions"`
	Extensions        []PHPExtensionItem `json:"extensions"`
	Error             string             `json:"error,omitempty"`
}

type curatedPHPExt struct {
	name        string
	description string
	zend        bool
}

var curatedPHPExtensions = []curatedPHPExt{
	{name: "curl", description: "Klien HTTP/HTTPS untuk cURL dan permintaan API"},
	{name: "exif", description: "Membaca metadata gambar EXIF (JPEG/TIFF)"},
	{name: "fileinfo", description: "Deteksi tipe MIME berkas secara akurat"},
	{name: "gd", description: "Manipulasi gambar (JPEG, PNG, WebP, GIF)"},
	{name: "intl", description: "Dukungan internasionalisasi, lokal, dan format Unicode (ICU)"},
	{name: "mbstring", description: "Pemrosesan string multibyte (UTF-8)"},
	{name: "mysqli", description: "Driver MySQL Improved untuk koneksi basis data"},
	{name: "opcache", description: "Cache bytecode Zend untuk akselerasi eksekusi PHP", zend: true},
	{name: "openssl", description: "Enkripsi TLS/SSL, sertifikat, dan kriptografi"},
	{name: "pdo_mysql", description: "Driver PDO untuk MySQL dan MariaDB"},
	{name: "pdo_sqlite", description: "Driver PDO untuk basis data SQLite"},
	{name: "redis", description: "Klien PHP untuk cache dan antrean Redis"},
	{name: "soap", description: "Klien dan server protokol web service SOAP"},
	{name: "sockets", description: "Akses komunikasi jaringan socket tingkat rendah"},
	{name: "xsl", description: "Transformasi dokumen XML dengan stylesheet XSLT"},
	{name: "zip", description: "Membaca dan membuat arsip terkompresi ZIP"},
}

var curatedPHPExtensionMap = buildCuratedPHPExtMap()

func buildCuratedPHPExtMap() map[string]curatedPHPExt {
	m := make(map[string]curatedPHPExt, len(curatedPHPExtensions))
	for _, item := range curatedPHPExtensions {
		m[item.name] = item
	}
	return m
}

// IsValidPHPExtensionName reports whether lowercased name matches ^[a-z0-9_]{1,32}$.
func IsValidPHPExtensionName(name string) bool {
	return phpExtNamePattern.MatchString(strings.ToLower(name))
}

// ValidatePHPDir rejects empty, NUL-bearing, UNC, raw traversal, symlink/reparse, or non-directory paths.
func ValidatePHPDir(phpDir string) (string, error) {
	if strings.ContainsRune(phpDir, 0) {
		return "", fmt.Errorf("direktori PHP tidak valid: mengandung byte NUL")
	}
	trimmed := strings.TrimSpace(phpDir)
	if trimmed == "" {
		return "", fmt.Errorf("direktori PHP tidak boleh kosong")
	}
	if strings.HasPrefix(phpDir, `\\`) || strings.HasPrefix(phpDir, `//`) ||
		strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return "", fmt.Errorf("direktori PHP tidak boleh menggunakan path UNC: %q", phpDir)
	}
	if hasRawDotDot(phpDir) || hasRawDotDot(trimmed) {
		return "", fmt.Errorf("direktori PHP tidak boleh mengandung segmen traversal '..': %q", phpDir)
	}

	absDir, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("gagal menormalisasi direktori PHP %q: %w", phpDir, err)
	}
	if strings.HasPrefix(absDir, `\\`) || strings.HasPrefix(absDir, `//`) {
		return "", fmt.Errorf("direktori PHP tidak boleh mengarah ke path UNC: %q", absDir)
	}
	cleanDir := filepath.Clean(absDir)

	info, err := os.Lstat(cleanDir)
	if err != nil {
		return "", fmt.Errorf("gagal memeriksa direktori PHP %q: %w", cleanDir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleanDir, info) {
		return "", fmt.Errorf("direktori PHP %q tidak boleh berupa symlink atau reparse point", cleanDir)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("direktori PHP %q bukan folder", cleanDir)
	}
	return cleanDir, nil
}

// InspectPHPExtensions scans ext/ and parses php.ini (preserving comments) for one PHP installation.
func InspectPHPExtensions(phpDir string) (PHPExtensionsReport, error) {
	report := PHPExtensionsReport{
		AvailableVersions: []string{},
		Extensions:        []PHPExtensionItem{},
	}

	cleanDir, err := ValidatePHPDir(phpDir)
	if err != nil {
		return report, err
	}
	report.PHPDir = cleanDir

	extDir, err := validatePHPChild(cleanDir, "ext", true)
	if err != nil {
		return report, err
	}
	iniPath, err := validatePHPChild(cleanDir, "php.ini", false)
	if err != nil {
		return report, err
	}
	report.IniPath = iniPath

	dllFiles, err := scanPHPExtDLLs(extDir)
	if err != nil {
		return report, err
	}

	rawIni, err := readVerifiedRegularFile(iniPath)
	if err != nil {
		return report, err
	}

	enabled := make(map[string]bool)
	iniZend := make(map[string]bool)
	for _, line := range splitIniLines(string(rawIni)) {
		dir, ok := parsePHPExtDirectiveLine(line)
		if !ok {
			continue
		}
		if dir.zend {
			iniZend[dir.extName] = true
		}
		if !dir.commented {
			enabled[dir.extName] = true
		}
	}

	seen := make(map[string]bool, len(curatedPHPExtensions)+len(dllFiles))
	items := make([]PHPExtensionItem, 0, len(curatedPHPExtensions)+len(dllFiles))

	for _, spec := range curatedPHPExtensions {
		seen[spec.name] = true
		dllName, found := dllFiles[spec.name]
		if !found {
			dllName = "php_" + spec.name + ".dll"
		}
		items = append(items, PHPExtensionItem{
			Name:        spec.name,
			Description: spec.description,
			DLLName:     dllName,
			DLLFound:    found,
			Enabled:     enabled[spec.name],
			Zend:        spec.zend || iniZend[spec.name],
			Curated:     true,
		})
	}

	for name, dllName := range dllFiles {
		if seen[name] {
			continue
		}
		items = append(items, PHPExtensionItem{
			Name:        name,
			Description: extraExtDescription,
			DLLName:     dllName,
			DLLFound:    true,
			Enabled:     enabled[name],
			Zend:        isImplicitZendExt(name) || iniZend[name],
			Curated:     false,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})
	report.Extensions = items
	return report, nil
}

// SetPHPExtensionEnabled atomically enables or disables one PHP extension inside php.ini while preserving comments and EOL.
func SetPHPExtensionEnabled(phpDir string, name string, enabled bool) error {
	cleanDir, err := ValidatePHPDir(phpDir)
	if err != nil {
		return err
	}

	if !IsValidPHPExtensionName(name) {
		return fmt.Errorf("nama ekstensi PHP %q tidak valid", name)
	}
	extName := strings.ToLower(name)

	extDir, err := validatePHPChild(cleanDir, "ext", true)
	if err != nil {
		return err
	}
	iniPath, err := validatePHPChild(cleanDir, "php.ini", false)
	if err != nil {
		return err
	}

	dllFiles, err := scanPHPExtDLLs(extDir)
	if err != nil {
		return err
	}

	spec, isCurated := curatedPHPExtensionMap[extName]
	_, hasDLL := dllFiles[extName]
	if !isCurated && !hasDLL {
		return fmt.Errorf("ekstensi PHP %q tidak ditemukan di katalog maupun folder ext/", extName)
	}
	if enabled && !hasDLL {
		return fmt.Errorf("berkas DLL untuk ekstensi PHP %q (php_%s.dll) tidak ditemukan di folder ext/", extName, extName)
	}

	rawIni, err := readVerifiedRegularFile(iniPath)
	if err != nil {
		return err
	}

	entries, dominantEOL := splitIniEntriesPreserveEOL(string(rawIni))
	wantZend := (isCurated && spec.zend) || isImplicitZendExt(extName)
	directive := phpIniDirectiveExt
	if wantZend {
		directive = phpIniDirectiveZend
	}
	insertToken := extName
	if actualDLL, ok := dllFiles[extName]; ok && !strings.HasPrefix(strings.ToLower(actualDLL), "php_") {
		insertToken = actualDLL
	}

	changed := false
	if enabled {
		changed = uncommentWinExtDirEntries(&entries)
	}
	if mutatePHPExtEntries(&entries, extName, insertToken, enabled, wantZend, directive, dominantEOL) {
		changed = true
	}
	if !changed {
		return nil
	}

	return writeFileAtomic(iniPath, joinIniEntries(entries, len(rawIni)+len(directive)+len(insertToken)+8))
}

// EnableAvailablePHPExtensions enables each requested extension whose DLL exists in ext/
// in a single atomic php.ini write while preserving comments and EOL.
func EnableAvailablePHPExtensions(phpDir string, names []string) ([]string, error) {
	cleanDir, err := ValidatePHPDir(phpDir)
	if err != nil {
		return nil, err
	}
	iniPath, err := validatePHPChild(cleanDir, "php.ini", false)
	if err != nil {
		return nil, err
	}
	var dllFiles map[string]string
	extDir, extErr := validatePHPChild(cleanDir, "ext", true)
	if extErr != nil {
		if !errors.Is(extErr, os.ErrNotExist) {
			return nil, extErr
		}
		dllFiles = map[string]string{}
	} else {
		dllFiles, err = scanPHPExtDLLs(extDir)
		if err != nil {
			return nil, err
		}
	}
	rawIni, err := readVerifiedRegularFile(iniPath)
	if err != nil {
		return nil, err
	}

	entries, dominantEOL := splitIniEntriesPreserveEOL(string(rawIni))
	changed := ensurePHPExtDirEntries(&entries, dominantEOL)
	enabledList := make([]string, 0, len(names))

	for _, name := range names {
		extName := strings.ToLower(strings.TrimSpace(name))
		if _, ok := dllFiles[extName]; !ok {
			continue
		}
		if !IsValidPHPExtensionName(extName) {
			return enabledList, fmt.Errorf("nama ekstensi PHP %q tidak valid", name)
		}
		spec, isCurated := curatedPHPExtensionMap[extName]
		wantZend := (isCurated && spec.zend) || isImplicitZendExt(extName)
		directive := phpIniDirectiveExt
		if wantZend {
			directive = phpIniDirectiveZend
		}
		insertToken := extName
		if actualDLL := dllFiles[extName]; !strings.HasPrefix(strings.ToLower(actualDLL), "php_") {
			insertToken = actualDLL
		}
		if mutatePHPExtEntries(&entries, extName, insertToken, true, wantZend, directive, dominantEOL) {
			changed = true
		}
		enabledList = append(enabledList, extName)
	}

	if !changed {
		return enabledList, nil
	}
	if err := writeFileAtomic(iniPath, joinIniEntries(entries, len(rawIni)+len(names)*24)); err != nil {
		return enabledList, fmt.Errorf("gagal menyimpan ekstensi php.ini: %w", err)
	}
	return enabledList, nil
}

// ResetPHPExtensionsToDefault resets extension=/zend_extension= lines in php.ini to HavenAMP's
// available DefaultPHPExtensionsPreset with atomic backup and `php -m` verification rollback.
func ResetPHPExtensionsToDefault(ctx context.Context, phpDir string, runner PHPCommandRunner) (PHPExtensionsResetResult, error) {
	cleanDir, err := ValidatePHPDir(phpDir)
	if err != nil {
		return PHPExtensionsResetResult{}, err
	}
	extDir, err := validatePHPChild(cleanDir, "ext", true)
	if err != nil {
		return PHPExtensionsResetResult{}, err
	}
	iniPath, err := validatePHPChild(cleanDir, "php.ini", false)
	if err != nil {
		return PHPExtensionsResetResult{}, err
	}
	dllFiles, err := scanPHPExtDLLs(extDir)
	if err != nil {
		return PHPExtensionsResetResult{}, err
	}
	rawIni, err := readVerifiedRegularFile(iniPath)
	if err != nil {
		return PHPExtensionsResetResult{}, err
	}

	presetSet := make(map[string]struct{}, len(DefaultPHPExtensionsPreset))
	targetEnabled := make([]string, 0, len(DefaultPHPExtensionsPreset))
	for _, preset := range DefaultPHPExtensionsPreset {
		presetSet[preset] = struct{}{}
		if _, ok := dllFiles[preset]; ok {
			targetEnabled = append(targetEnabled, preset)
		}
	}
	sort.Strings(targetEnabled)

	entries, dominantEOL := splitIniEntriesPreserveEOL(string(rawIni))
	activeBefore := collectActiveExtNames(entries)

	disabledList := make([]string, 0)
	for extName := range activeBefore {
		if _, inPreset := presetSet[extName]; !inPreset {
			disabledList = append(disabledList, extName)
		}
	}
	sort.Strings(disabledList)

	changed := ensurePHPExtDirEntries(&entries, dominantEOL)
	for _, extName := range disabledList {
		spec, isCurated := curatedPHPExtensionMap[extName]
		wantZend := (isCurated && spec.zend) || isImplicitZendExt(extName)
		directive := phpIniDirectiveExt
		if wantZend {
			directive = phpIniDirectiveZend
		}
		if mutatePHPExtEntries(&entries, extName, extName, false, wantZend, directive, dominantEOL) {
			changed = true
		}
	}
	for _, extName := range targetEnabled {
		spec, isCurated := curatedPHPExtensionMap[extName]
		wantZend := (isCurated && spec.zend) || isImplicitZendExt(extName)
		directive := phpIniDirectiveExt
		if wantZend {
			directive = phpIniDirectiveZend
		}
		insertToken := extName
		if actualDLL, ok := dllFiles[extName]; ok && !strings.HasPrefix(strings.ToLower(actualDLL), "php_") {
			insertToken = actualDLL
		}
		if mutatePHPExtEntries(&entries, extName, insertToken, true, wantZend, directive, dominantEOL) {
			changed = true
		}
	}

	verifyTarget := func(loaded map[string]bool) error {
		for _, extName := range targetEnabled {
			if !loaded[extName] {
				return fmt.Errorf("modul default %s tidak termuat pada keluaran php -m", extName)
			}
		}
		for _, extName := range disabledList {
			if loaded[extName] {
				return fmt.Errorf("modul non-default %s masih termuat pada keluaran php -m", extName)
			}
		}
		return nil
	}

	phpExe := filepath.Join(cleanDir, "php.exe")
	canVerify := runner != nil || isRunnableWindowsBinary(phpExe)

	if changed {
		nextBytes := joinIniEntries(entries, len(rawIni)+len(targetEnabled)*24)
		if canVerify {
			bakPath := iniPath + ".bak"
			if err := writeFileAtomic(bakPath, rawIni); err != nil {
				return PHPExtensionsResetResult{}, fmt.Errorf("gagal membuat cadangan php.ini.bak: %w", err)
			}
			if err := writeFileAtomic(iniPath, nextBytes); err != nil {
				_ = os.Remove(bakPath)
				return PHPExtensionsResetResult{}, fmt.Errorf("gagal menulis pembaruan atomik php.ini: %w", err)
			}
			if reason := verifyPHPModules(ctx, phpExe, iniPath, runner, verifyTarget); reason != "" {
				if rbErr := restorePHPIniFromBackup(bakPath, iniPath, rawIni); rbErr != nil {
					return PHPExtensionsResetResult{}, fmt.Errorf("verifikasi php -m gagal (%s) dan rollback gagal: %w", reason, rbErr)
				}
				return PHPExtensionsResetResult{
					EnabledExtensions:  []string{},
					DisabledExtensions: []string{},
					Verified:           false,
					Message:            fmt.Sprintf("Verifikasi php -m gagal saat reset; php.ini dipulihkan otomatis: %s", reason),
				}, nil
			}
			_ = os.Remove(bakPath)
		} else {
			if err := writeFileAtomic(iniPath, nextBytes); err != nil {
				return PHPExtensionsResetResult{}, fmt.Errorf("gagal menulis pembaruan atomik php.ini: %w", err)
			}
		}
	} else if canVerify {
		if reason := verifyPHPModules(ctx, phpExe, iniPath, runner, verifyTarget); reason != "" {
			return PHPExtensionsResetResult{
				EnabledExtensions:  []string{},
				DisabledExtensions: []string{},
				Verified:           false,
				Message:            fmt.Sprintf("Verifikasi php -m gagal saat reset: %s", reason),
			}, nil
		}
	}

	return PHPExtensionsResetResult{
		EnabledExtensions:  targetEnabled,
		DisabledExtensions: disabledList,
		Verified:           true,
		Message:            fmt.Sprintf("Ekstensi php.ini dikembalikan ke default (%d aktif, %d dinonaktifkan).", len(targetEnabled), len(disabledList)),
	}, nil
}

func joinIniEntries(entries []iniEntry, capacity int) []byte {
	var b strings.Builder
	b.Grow(capacity)
	for _, e := range entries {
		b.WriteString(e.text)
		b.WriteString(e.eol)
	}
	return []byte(b.String())
}

func uncommentWinExtDirEntries(entries *[]iniEntry) bool {
	s := *entries
	inScoped := false
	for _, e := range s {
		trimmed := strings.TrimSpace(e.text)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inner := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			inScoped = strings.HasPrefix(inner, "path=") || strings.HasPrefix(inner, "host=")
			continue
		}
		if !inScoped && activeExtDirPattern.MatchString(e.text) {
			return false
		}
	}
	inScoped = false
	for i := range s {
		trimmed := strings.TrimSpace(s[i].text)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inner := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			inScoped = strings.HasPrefix(inner, "path=") || strings.HasPrefix(inner, "host=")
			continue
		}
		if !inScoped {
			if match := commentedWinExtDirPattern.FindStringSubmatch(s[i].text); match != nil {
				s[i].text = match[1] + strings.TrimLeft(match[2], " \t")
				return true
			}
		}
	}
	return false
}

func ensurePHPExtDirEntries(entries *[]iniEntry, dominantEOL string) bool {
	s := *entries
	phpSectionIdx := -1
	inScoped := false
	for i, e := range s {
		trimmed := strings.TrimSpace(e.text)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inner := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			if inner == "php" && phpSectionIdx == -1 {
				phpSectionIdx = i
			}
			inScoped = strings.HasPrefix(inner, "path=") || strings.HasPrefix(inner, "host=")
			continue
		}
		if !inScoped && activeExtDirPattern.MatchString(e.text) {
			return false
		}
	}
	if uncommentWinExtDirEntries(entries) {
		return true
	}
	s = *entries
	newEntry := iniEntry{text: `extension_dir = "ext"`, eol: dominantEOL}
	insertAt := len(s)
	if phpSectionIdx >= 0 {
		insertAt = phpSectionIdx + 1
	} else if insertAt > 0 && s[insertAt-1].eol == "" {
		s[insertAt-1].eol = dominantEOL
	}
	updated := make([]iniEntry, 0, len(s)+1)
	updated = append(updated, s[:insertAt]...)
	updated = append(updated, newEntry)
	updated = append(updated, s[insertAt:]...)
	*entries = updated
	return true
}

func collectActiveExtNames(entries []iniEntry) map[string]bool {
	active := make(map[string]bool)
	inScoped := false
	for _, e := range entries {
		trimmed := strings.TrimSpace(e.text)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inner := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			inScoped = strings.HasPrefix(inner, "path=") || strings.HasPrefix(inner, "host=")
			continue
		}
		if inScoped {
			continue
		}
		dir, ok := parsePHPExtDirectiveLine(e.text)
		if ok && !dir.commented {
			active[dir.extName] = true
		}
	}
	return active
}

func isRunnableWindowsBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() < 64 {
		return false
	}
	var magic [2]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic[0] == 'M' && magic[1] == 'Z'
}

func verifyPHPModules(ctx context.Context, phpExe, iniPath string, runner PHPCommandRunner, checkLoaded func(map[string]bool) error) string {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultPHPVerifyTimeout)
	defer cancel()

	if runner == nil {
		runner = func(c context.Context, workDir, binary string, args ...string) (string, error) {
			cmd := exec.CommandContext(c, binary, args...)
			cmd.SysProcAttr = &syscall.SysProcAttr{
				HideWindow:    true,
				CreationFlags: core.CreateNoWindowFlag,
			}
			if workDir != "" {
				cmd.Dir = workDir
			}
			out, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(out)), err
		}
	}

	out, err := runner(runCtx, filepath.Dir(phpExe), phpExe, "-c", iniPath, "-m")
	lowerOut := strings.ToLower(out)
	if strings.Contains(lowerOut, "php startup: unable to load dynamic library") {
		return firstNonEmptyLine(out)
	}
	if err != nil {
		if out != "" {
			return firstNonEmptyLine(out)
		}
		return err.Error()
	}
	if checkLoaded != nil {
		if checkErr := checkLoaded(parseLoadedPHPModules(out)); checkErr != nil {
			return checkErr.Error()
		}
	}
	return ""
}

func parseLoadedPHPModules(output string) map[string]bool {
	loaded := make(map[string]bool)
	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "warning:") || strings.HasPrefix(lower, "php warning:") || strings.HasPrefix(lower, "php startup:") {
			continue
		}
		if lower == "zend opcache" {
			loaded["opcache"] = true
			continue
		}
		if IsValidPHPExtensionName(lower) {
			loaded[lower] = true
		}
	}
	return loaded
}

func firstNonEmptyLine(output string) string {
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func restorePHPIniFromBackup(bakPath, iniPath string, fallbackOrig []byte) error {
	if rawBak, err := os.ReadFile(bakPath); err == nil {
		if err := writeFileAtomic(iniPath, rawBak); err != nil {
			return err
		}
		_ = os.Remove(bakPath)
		return nil
	}
	if err := writeFileAtomic(iniPath, fallbackOrig); err != nil {
		return err
	}
	_ = os.Remove(bakPath)
	return nil
}

type iniEntry struct {
	text string
	eol  string
}

func splitIniEntriesPreserveEOL(content string) ([]iniEntry, string) {
	if content == "" {
		return nil, "\n"
	}
	var entries []iniEntry
	var crlfCount, lfCount int
	start := 0
	for i := 0; i < len(content); i++ {
		switch content[i] {
		case '\r':
			if i+1 < len(content) && content[i+1] == '\n' {
				entries = append(entries, iniEntry{text: content[start:i], eol: "\r\n"})
				crlfCount++
				i++
				start = i + 1
			} else {
				entries = append(entries, iniEntry{text: content[start:i], eol: "\r"})
				start = i + 1
			}
		case '\n':
			entries = append(entries, iniEntry{text: content[start:i], eol: "\n"})
			lfCount++
			start = i + 1
		}
	}
	if start < len(content) {
		entries = append(entries, iniEntry{text: content[start:], eol: ""})
	}
	dominant := "\n"
	if crlfCount > 0 && crlfCount >= lfCount {
		dominant = "\r\n"
	}
	return entries, dominant
}

type parsedExtDirective struct {
	indent    string
	commented bool
	keyword   string
	zend      bool
	rhs       string
	extName   string
}

func mutatePHPExtEntries(entries *[]iniEntry, extName string, insertToken string, enabled bool, wantZend bool, defaultDirective string, dominantEOL string) bool {
	s := *entries
	activeValidFound := false
	firstWrongActiveIdx := -1
	firstCommentedIdx := -1
	lastExtLineIdx := -1
	phpSectionIdx := -1
	inScopedSection := false

	for i, entry := range s {
		line := entry.text
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inner := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			if inner == "php" && phpSectionIdx == -1 {
				phpSectionIdx = i
			}
			inScopedSection = strings.HasPrefix(inner, "path=") || strings.HasPrefix(inner, "host=")
		}
		dir, ok := parsePHPExtDirectiveLine(line)
		if !ok {
			continue
		}
		if !inScopedSection {
			lastExtLineIdx = i
		}
		if dir.extName != extName {
			continue
		}
		if !dir.commented {
			if !enabled {
				s[i].text = ";" + line
				activeValidFound = true
			} else if wantZend && !dir.zend {
				if firstWrongActiveIdx == -1 {
					firstWrongActiveIdx = i
				}
			} else {
				activeValidFound = true
			}
		} else if firstCommentedIdx == -1 {
			firstCommentedIdx = i
		}
	}

	if !enabled {
		return activeValidFound || firstWrongActiveIdx >= 0
	}
	if activeValidFound {
		return false
	}
	if firstWrongActiveIdx >= 0 {
		dir, _ := parsePHPExtDirectiveLine(s[firstWrongActiveIdx].text)
		s[firstWrongActiveIdx].text = dir.indent + phpIniDirectiveZend + dir.rhs
		return true
	}

	if firstCommentedIdx >= 0 {
		dir, _ := parsePHPExtDirectiveLine(s[firstCommentedIdx].text)
		keyword := dir.keyword
		if wantZend && !dir.zend {
			keyword = phpIniDirectiveZend
		}
		s[firstCommentedIdx].text = dir.indent + keyword + dir.rhs
		return true
	}

	newLine := defaultDirective + "=" + insertToken
	insertAt := len(s)
	if lastExtLineIdx >= 0 {
		insertAt = lastExtLineIdx + 1
	} else if phpSectionIdx >= 0 {
		insertAt = phpSectionIdx + 1
	}
	if insertAt == len(s) && len(s) > 0 && s[len(s)-1].eol == "" {
		s[len(s)-1].eol = dominantEOL
	}
	newEntry := iniEntry{text: newLine, eol: dominantEOL}
	updated := make([]iniEntry, 0, len(s)+1)
	updated = append(updated, s[:insertAt]...)
	updated = append(updated, newEntry)
	updated = append(updated, s[insertAt:]...)
	*entries = updated
	return true
}

func parsePHPExtDirectiveLine(line string) (parsedExtDirective, bool) {
	trimmedLeft := strings.TrimLeft(line, " \t")
	indent := line[:len(line)-len(trimmedLeft)]
	if trimmedLeft == "" || strings.HasPrefix(trimmedLeft, "#") {
		return parsedExtDirective{}, false
	}

	commented := false
	rest := trimmedLeft
	if strings.HasPrefix(rest, ";") {
		commented = true
		rest = strings.TrimLeft(rest[1:], " \t")
	}

	lower := strings.ToLower(rest)
	var keyword string
	var zend bool
	switch {
	case strings.HasPrefix(lower, phpIniDirectiveZend):
		keyword = rest[:len(phpIniDirectiveZend)]
		rest = rest[len(phpIniDirectiveZend):]
		zend = true
	case strings.HasPrefix(lower, phpIniDirectiveExt):
		keyword = rest[:len(phpIniDirectiveExt)]
		rest = rest[len(phpIniDirectiveExt):]
	default:
		return parsedExtDirective{}, false
	}

	afterKey := strings.TrimLeft(rest, " \t")
	if !strings.HasPrefix(afterKey, "=") {
		return parsedExtDirective{}, false
	}
	rhs := rest

	rawVal := strings.TrimLeft(afterKey[1:], " \t")
	val := extractIniValue(rawVal)
	extName := normalizeExtToken(val)
	if extName == "" {
		return parsedExtDirective{}, false
	}

	return parsedExtDirective{
		indent:    indent,
		commented: commented,
		keyword:   keyword,
		zend:      zend,
		rhs:       rhs,
		extName:   extName,
	}, true
}

func extractIniValue(rawVal string) string {
	if rawVal == "" {
		return ""
	}
	if rawVal[0] == '"' || rawVal[0] == '\'' {
		quote := rawVal[0]
		if end := strings.IndexByte(rawVal[1:], quote); end >= 0 {
			return strings.TrimSpace(rawVal[1 : 1+end])
		}
		return ""
	}
	if semi := strings.IndexByte(rawVal, ';'); semi >= 0 {
		rawVal = rawVal[:semi]
	}
	return strings.TrimSpace(rawVal)
}

func normalizeExtToken(val string) string {
	if val == "" || strings.HasSuffix(val, `\`) || strings.HasSuffix(val, "/") {
		return ""
	}
	parts := strings.FieldsFunc(val, func(r rune) bool {
		return r == '\\' || r == '/'
	})
	if len(parts) == 0 {
		return ""
	}
	base := strings.ToLower(strings.TrimSpace(parts[len(parts)-1]))
	if base == "" {
		return ""
	}
	base = strings.TrimSuffix(base, ".dll")
	base = strings.TrimPrefix(base, "php_")
	if !IsValidPHPExtensionName(base) {
		return ""
	}
	return base
}

func scanPHPExtDLLs(extDir string) (map[string]string, error) {
	entries, err := os.ReadDir(extDir)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca folder ext PHP %q: %w", extDir, err)
	}

	dlls := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".dll") {
			continue
		}
		fullPath := filepath.Join(extDir, name)
		info, err := os.Lstat(fullPath)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(fullPath, info) || !info.Mode().IsRegular() {
			continue
		}
		stem := strings.TrimSuffix(lower, ".dll")
		cand := strings.TrimPrefix(stem, "php_")
		if !IsValidPHPExtensionName(cand) {
			continue
		}
		preferred := "php_" + cand + ".dll"
		if existing, exists := dlls[cand]; !exists || (!strings.EqualFold(existing, preferred) && strings.EqualFold(name, preferred)) {
			dlls[cand] = name
		}
	}
	return dlls, nil
}

func validatePHPChild(cleanPHPDir string, childName string, wantDir bool) (string, error) {
	childPath := filepath.Clean(filepath.Join(cleanPHPDir, childName))
	rel, err := filepath.Rel(cleanPHPDir, childPath)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q keluar dari direktori PHP %q", childPath, cleanPHPDir)
	}

	info, err := os.Lstat(childPath)
	if err != nil {
		return "", fmt.Errorf("gagal memeriksa %q: %w", childPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(childPath, info) {
		return "", fmt.Errorf("path %q tidak boleh berupa symlink atau reparse point", childPath)
	}
	if wantDir && !info.IsDir() {
		return "", fmt.Errorf("path %q bukan folder", childPath)
	}
	if !wantDir && !info.Mode().IsRegular() {
		return "", fmt.Errorf("path %q bukan berkas reguler", childPath)
	}
	return childPath, nil
}

func readVerifiedRegularFile(path string) ([]byte, error) {
	lstatInfo, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("gagal memeriksa berkas %q: %w", path, err)
	}
	if lstatInfo.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(path, lstatInfo) || !lstatInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("berkas %q tidak valid (symlink, reparse point, atau bukan berkas reguler)", path)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("gagal membuka berkas %q: %w", path, err)
	}
	defer f.Close()

	fInfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("gagal membaca metadata berkas %q: %w", path, err)
	}
	if !fInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fInfo) {
		return nil, fmt.Errorf("berkas %q berubah saat dibuka", path)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxPHPIniBytes+1))
	if err != nil {
		return nil, fmt.Errorf("gagal membaca berkas %q: %w", path, err)
	}
	if len(data) > maxPHPIniBytes {
		return nil, fmt.Errorf("berkas %q melebihi batas ukuran %d byte", path, maxPHPIniBytes)
	}
	return data, nil
}

func writeFileAtomic(targetPath string, data []byte) error {
	return core.WriteFileAtomic(targetPath, data, 0o644, core.WithRejectSymlink())
}

func splitIniLines(content string) []string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

func hasRawDotDot(raw string) bool {
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\\' || r == '/'
	}) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// ValidatePHPIniChildren rejects symlinks/reparse points for php.ini and template ini files if present.
func ValidatePHPIniChildren(phpDir string) error {
	cleanDir, err := ValidatePHPDir(phpDir)
	if err != nil {
		return err
	}
	for _, name := range []string{"php.ini", "php.ini-development", "php.ini-production"} {
		childPath := filepath.Clean(filepath.Join(cleanDir, name))
		info, statErr := os.Lstat(childPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return fmt.Errorf("gagal memeriksa %q: %w", childPath, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(childPath, info) || !info.Mode().IsRegular() {
			return fmt.Errorf("path %q tidak valid (symlink, reparse point, atau bukan berkas reguler)", childPath)
		}
	}
	return nil
}

func isImplicitZendExt(name string) bool {
	return name == "opcache" || name == "xdebug"
}
