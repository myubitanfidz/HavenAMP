package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"havenamp/internal/core"
	"havenamp/internal/sys"
)

var (
	// RecommendedPHPExtensions marks core extensions highlighted in the UI.
	RecommendedPHPExtensions = []string{"curl", "fileinfo", "mbstring", "openssl", "pdo_mysql", "zip"}

	// DefaultPHPExtensionsPreset defines HavenAMP's standard extension set for Reset to Default.
	DefaultPHPExtensionsPreset = []string{"curl", "fileinfo", "gd", "intl", "mbstring", "mysqli", "openssl", "pdo_mysql", "zip"}

	recommendedExtSet = sliceToSet(RecommendedPHPExtensions)
	defaultPresetSet  = sliceToSet(DefaultPHPExtensionsPreset)
)

// PHPExtensionManager discovers ext/*.dll, edits php.ini atomically with backup/rollback, and verifies via `php -m`.
type PHPExtensionManager struct {
	PHPExePath     string
	PHPIniPath     string
	ExtDir         string
	IsPHPRunning   func() bool
	Runner         CommandRunner
	CommandTimeout time.Duration
}

type dllEntry struct {
	name    string
	dllName string
}

// List scans ExtDir for *.dll files, parses php.ini active directives, and queries `php -m` for loaded modules.
func (m *PHPExtensionManager) List(ctx context.Context) ([]PHPExtensionInfo, error) {
	if strings.TrimSpace(m.ExtDir) == "" {
		return nil, errors.New("runtimecontrol: direktori ext PHP kosong")
	}
	if strings.TrimSpace(m.PHPIniPath) == "" {
		return nil, errors.New("runtimecontrol: path php.ini kosong")
	}

	dlls, err := scanExtDLLs(m.ExtDir)
	if err != nil {
		return nil, err
	}

	enabledSet := make(map[string]bool)
	if rawIni, readErr := os.ReadFile(m.PHPIniPath); readErr == nil {
		lines, _ := sys.SplitLinesPreserveEnding(string(rawIni))
		enabledSet = sys.ParseActivePHPExtensions(lines)
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("gagal membaca php.ini %s: %w", m.PHPIniPath, readErr)
	}

	loadedSet := make(map[string]bool)
	if out, modErr := m.runPHPModules(ctx); modErr == nil {
		loadedSet = parseLoadedModules(out)
	}

	out := make([]PHPExtensionInfo, 0, len(dlls))
	for _, entry := range dlls {
		_, recommended := recommendedExtSet[entry.name]
		out = append(out, PHPExtensionInfo{
			Name:        entry.name,
			DLLName:     entry.dllName,
			Enabled:     enabledSet[entry.name],
			Loaded:      loadedSet[entry.name],
			Recommended: recommended,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// SetEnabled enables or disables one verified extension in php.ini, with backup, `php -m` verification, and auto-rollback.
func (m *PHPExtensionManager) SetEnabled(ctx context.Context, name string, enabled bool) (PHPExtensionToggleResult, error) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if !IsSafeExtensionName(normalized) {
		return PHPExtensionToggleResult{}, fmt.Errorf("nama ekstensi PHP %q tidak valid", name)
	}

	dlls, err := scanExtDLLs(m.ExtDir)
	if err != nil {
		return PHPExtensionToggleResult{}, err
	}
	if _, exists := dlls[normalized]; !exists {
		return PHPExtensionToggleResult{}, fmt.Errorf("ekstensi %q tidak ditemukan di folder ext/", normalized)
	}

	if err := validateSafePHPIniPath(m.PHPIniPath, true); err != nil {
		return PHPExtensionToggleResult{}, err
	}
	origBytes, err := os.ReadFile(m.PHPIniPath)
	if err != nil {
		return PHPExtensionToggleResult{}, fmt.Errorf("gagal membaca php.ini %s: %w", m.PHPIniPath, err)
	}

	lines, sep := sys.SplitLinesPreserveEnding(string(origBytes))
	activeBefore := sys.ParseActivePHPExtensions(lines)
	prevEnabled := activeBefore[normalized]

	updatedLines, changed := sys.MutatePHPExtensionLine(lines, normalized, enabled)
	if changed {
		nextContent := strings.Join(updatedLines, sep)
		verifyReason, err := m.applyWithBackupAndVerify(ctx, origBytes, []byte(nextContent), func(loaded map[string]bool) error {
			isLoaded := loaded[normalized]
			if enabled && !isLoaded {
				return fmt.Errorf("modul %s tidak termuat pada keluaran php -m", normalized)
			}
			if !enabled && isLoaded {
				return fmt.Errorf("modul %s masih termuat pada keluaran php -m", normalized)
			}
			return nil
		})
		if err != nil {
			return PHPExtensionToggleResult{}, err
		}
		if verifyReason != "" {
			return PHPExtensionToggleResult{
				Name:            normalized,
				Enabled:         prevEnabled,
				Verified:        false,
				RestartRequired: false,
				Message:         fmt.Sprintf("Verifikasi php -m gagal; php.ini dipulihkan otomatis: %s", verifyReason),
			}, nil
		}
	} else {
		// Even if php.ini already matched, verify current php -m health.
		if reason := m.verifyCurrentModules(ctx, func(loaded map[string]bool) error {
			if enabled && !loaded[normalized] {
				return fmt.Errorf("modul %s tidak termuat pada keluaran php -m", normalized)
			}
			if !enabled && loaded[normalized] {
				return fmt.Errorf("modul %s masih termuat pada keluaran php -m", normalized)
			}
			return nil
		}); reason != "" {
			return PHPExtensionToggleResult{
				Name:            normalized,
				Enabled:         prevEnabled,
				Verified:        false,
				RestartRequired: false,
				Message:         fmt.Sprintf("Verifikasi php -m gagal: %s", reason),
			}, nil
		}
	}

	restartRequired := m.isPHPRunning()
	stateWord := "dinonaktifkan"
	if enabled {
		stateWord = "diaktifkan"
	}
	return PHPExtensionToggleResult{
		Name:            normalized,
		Enabled:         enabled,
		Verified:        true,
		RestartRequired: restartRequired,
		Message:         fmt.Sprintf("Ekstensi %s berhasil %s dan terverifikasi.", normalized, stateWord),
	}, nil
}

// ResetToDefault resets only extension=/zend_extension= lines in php.ini to HavenAMP's available preset with auto-rollback.
func (m *PHPExtensionManager) ResetToDefault(ctx context.Context) (PHPExtensionsResetResult, error) {
	dlls, err := scanExtDLLs(m.ExtDir)
	if err != nil {
		return PHPExtensionsResetResult{}, err
	}

	if err := validateSafePHPIniPath(m.PHPIniPath, true); err != nil {
		return PHPExtensionsResetResult{}, err
	}
	origBytes, err := os.ReadFile(m.PHPIniPath)
	if err != nil {
		return PHPExtensionsResetResult{}, fmt.Errorf("gagal membaca php.ini %s: %w", m.PHPIniPath, err)
	}

	targetEnabled := make([]string, 0, len(DefaultPHPExtensionsPreset))
	for _, preset := range DefaultPHPExtensionsPreset {
		if _, ok := dlls[preset]; ok {
			targetEnabled = append(targetEnabled, preset)
		}
	}
	sort.Strings(targetEnabled)

	lines, sep := sys.SplitLinesPreserveEnding(string(origBytes))
	activeBefore := sys.ParseActivePHPExtensions(lines)

	disabledSet := make(map[string]struct{})
	for extName := range activeBefore {
		if _, inPreset := defaultPresetSet[extName]; !inPreset {
			disabledSet[extName] = struct{}{}
		}
	}
	disabledList := make([]string, 0, len(disabledSet))
	for extName := range disabledSet {
		disabledList = append(disabledList, extName)
	}
	sort.Strings(disabledList)

	changed := false
	for _, extName := range disabledList {
		var c bool
		lines, c = sys.MutatePHPExtensionLine(lines, extName, false)
		if c {
			changed = true
		}
	}
	for _, extName := range targetEnabled {
		var c bool
		lines, c = sys.MutatePHPExtensionLine(lines, extName, true)
		if c {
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

	if changed {
		nextContent := strings.Join(updatedOrSame(lines), sep)
		verifyReason, err := m.applyWithBackupAndVerify(ctx, origBytes, []byte(nextContent), verifyTarget)
		if err != nil {
			return PHPExtensionsResetResult{}, err
		}
		if verifyReason != "" {
			return PHPExtensionsResetResult{
				EnabledExtensions:  []string{},
				DisabledExtensions: []string{},
				Verified:           false,
				RestartRequired:    false,
				Message:            fmt.Sprintf("Verifikasi php -m gagal saat reset; php.ini dipulihkan otomatis: %s", verifyReason),
			}, nil
		}
	} else {
		if reason := m.verifyCurrentModules(ctx, verifyTarget); reason != "" {
			return PHPExtensionsResetResult{
				EnabledExtensions:  []string{},
				DisabledExtensions: []string{},
				Verified:           false,
				RestartRequired:    false,
				Message:            fmt.Sprintf("Verifikasi php -m gagal saat reset: %s", reason),
			}, nil
		}
	}

	return PHPExtensionsResetResult{
		EnabledExtensions:  targetEnabled,
		DisabledExtensions: disabledList,
		Verified:           true,
		RestartRequired:    m.isPHPRunning(),
		Message:            fmt.Sprintf("Ekstensi php.ini dikembalikan ke default (%d aktif, %d dinonaktifkan).", len(targetEnabled), len(disabledList)),
	}, nil
}

// CopyExtensionsFrom additively enables active extensions from sourceIniPath available in ExtDir,
// with atomic backup/rollback and a single `php -m` verification pass.
func (m *PHPExtensionManager) CopyExtensionsFrom(ctx context.Context, sourceIniPath string) (PHPExtensionsCopyResult, error) {
	srcIni := strings.TrimSpace(sourceIniPath)
	if srcIni == "" {
		return PHPExtensionsCopyResult{}, errors.New("runtimecontrol: path php.ini sumber kosong")
	}
	if strings.TrimSpace(m.ExtDir) == "" {
		return PHPExtensionsCopyResult{}, errors.New("runtimecontrol: direktori ext PHP target kosong")
	}
	if strings.TrimSpace(m.PHPIniPath) == "" {
		return PHPExtensionsCopyResult{}, errors.New("runtimecontrol: path php.ini target kosong")
	}
	if strings.EqualFold(filepath.Clean(srcIni), filepath.Clean(m.PHPIniPath)) {
		return PHPExtensionsCopyResult{}, errors.New("runtimecontrol: php.ini sumber dan target tidak boleh sama")
	}

	if err := validateSafePHPIniPath(srcIni, true); err != nil {
		return PHPExtensionsCopyResult{}, err
	}
	srcBytes, err := os.ReadFile(srcIni)
	if err != nil {
		return PHPExtensionsCopyResult{}, fmt.Errorf("gagal membaca php.ini sumber %s: %w", srcIni, err)
	}
	srcLines, _ := sys.SplitLinesPreserveEnding(string(srcBytes))
	srcActive := sys.ParseActivePHPExtensions(srcLines)

	sourceNames := make([]string, 0, len(srcActive))
	for extName := range srcActive {
		sourceNames = append(sourceNames, extName)
	}
	sort.Strings(sourceNames)

	targetDLLs, err := scanExtDLLs(m.ExtDir)
	if err != nil {
		return PHPExtensionsCopyResult{}, err
	}

	if err := validateSafePHPIniPath(m.PHPIniPath, true); err != nil {
		return PHPExtensionsCopyResult{}, err
	}
	origBytes, err := os.ReadFile(m.PHPIniPath)
	if err != nil {
		return PHPExtensionsCopyResult{}, fmt.Errorf("gagal membaca php.ini target %s: %w", m.PHPIniPath, err)
	}
	lines, sep := sys.SplitLinesPreserveEnding(string(origBytes))
	targetActive := sys.ParseActivePHPExtensions(lines)

	copied := make([]string, 0, len(sourceNames))
	skipped := make([]string, 0)
	alreadyEnabled := make([]string, 0, len(sourceNames))
	for _, extName := range sourceNames {
		if _, ok := targetDLLs[extName]; !ok {
			skipped = append(skipped, extName)
			continue
		}
		if targetActive[extName] {
			alreadyEnabled = append(alreadyEnabled, extName)
			continue
		}
		copied = append(copied, extName)
	}

	if len(copied) == 0 {
		return PHPExtensionsCopyResult{
			CopiedExtensions:  copied,
			SkippedExtensions: skipped,
			AlreadyEnabled:    alreadyEnabled,
			Verified:          true,
			RestartRequired:   false,
			Message:           fmt.Sprintf("Tidak ada ekstensi baru untuk disalin (%d sudah aktif, %d tidak tersedia di target).", len(alreadyEnabled), len(skipped)),
		}, nil
	}

	lines, _ = sys.EnsurePHPExtensionDirLines(lines)
	for _, extName := range copied {
		lines, _ = sys.MutatePHPExtensionLine(lines, extName, true)
	}

	verifyCopied := func(loaded map[string]bool) error {
		for _, extName := range copied {
			if !loaded[extName] {
				return fmt.Errorf("modul salinan %s tidak termuat pada keluaran php -m", extName)
			}
		}
		return nil
	}

	nextContent := strings.Join(updatedOrSame(lines), sep)
	verifyReason, err := m.applyWithBackupAndVerify(ctx, origBytes, []byte(nextContent), verifyCopied)
	if err != nil {
		return PHPExtensionsCopyResult{}, err
	}
	if verifyReason != "" {
		return PHPExtensionsCopyResult{
			CopiedExtensions:  []string{},
			SkippedExtensions: skipped,
			AlreadyEnabled:    alreadyEnabled,
			Verified:          false,
			RestartRequired:   false,
			Message:           fmt.Sprintf("Verifikasi php -m gagal saat menyalin ekstensi; php.ini target dipulihkan otomatis: %s", verifyReason),
		}, nil
	}

	return PHPExtensionsCopyResult{
		CopiedExtensions:  copied,
		SkippedExtensions: skipped,
		AlreadyEnabled:    alreadyEnabled,
		Verified:          true,
		RestartRequired:   m.isPHPRunning(),
		Message:           fmt.Sprintf("Berhasil menyalin %d ekstensi terverifikasi (%d dilewati, %d sudah aktif).", len(copied), len(skipped), len(alreadyEnabled)),
	}, nil
}

func updatedOrSame(lines []string) []string {
	if lines == nil {
		return []string{}
	}
	return lines
}

func (m *PHPExtensionManager) applyWithBackupAndVerify(
	ctx context.Context,
	origBytes []byte,
	nextBytes []byte,
	checkLoaded func(map[string]bool) error,
) (string, error) {
	bakPath := m.PHPIniPath + ".bak"
	if err := writeFileAtomic(bakPath, origBytes); err != nil {
		return "", fmt.Errorf("gagal membuat cadangan php.ini.bak: %w", err)
	}

	if err := writeFileAtomic(m.PHPIniPath, nextBytes); err != nil {
		_ = os.Remove(bakPath)
		return "", fmt.Errorf("gagal menulis pembaruan atomik php.ini: %w", err)
	}

	if reason := m.verifyCurrentModules(ctx, checkLoaded); reason != "" {
		if restoreErr := restoreFromBackup(bakPath, m.PHPIniPath, origBytes); restoreErr != nil {
			return "", fmt.Errorf("verifikasi php -m gagal (%s) dan rollback gagal: %w", reason, restoreErr)
		}
		return reason, nil
	}

	_ = os.Remove(bakPath)
	return "", nil
}

func (m *PHPExtensionManager) verifyCurrentModules(ctx context.Context, checkLoaded func(map[string]bool) error) string {
	out, err := m.runPHPModules(ctx)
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
	loaded := parseLoadedModules(out)
	if checkLoaded != nil {
		if checkErr := checkLoaded(loaded); checkErr != nil {
			return checkErr.Error()
		}
	}
	return ""
}

func (m *PHPExtensionManager) runPHPModules(ctx context.Context) (string, error) {
	if strings.TrimSpace(m.PHPExePath) == "" {
		return "", errors.New("runtimecontrol: path php.exe kosong")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := m.CommandTimeout
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	runner := m.Runner
	if runner == nil {
		runner = runCommandHidden
	}
	return runner(runCtx, filepath.Dir(m.PHPExePath), m.PHPExePath, "-c", m.PHPIniPath, "-m")
}

func (m *PHPExtensionManager) isPHPRunning() bool {
	return m.IsPHPRunning != nil && m.IsPHPRunning()
}

func scanExtDLLs(extDir string) (map[string]dllEntry, error) {
	entries, err := os.ReadDir(extDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]dllEntry{}, nil
		}
		return nil, fmt.Errorf("gagal memindai direktori ext %s: %w", extDir, err)
	}

	result := make(map[string]dllEntry, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fileName := entry.Name()
		lower := strings.ToLower(fileName)
		if !strings.HasSuffix(lower, ".dll") {
			continue
		}
		norm, ok := sys.NormalizePHPExtensionToken(fileName)
		if !ok {
			continue
		}
		result[norm] = dllEntry{
			name:    norm,
			dllName: fileName,
		}
	}
	return result, nil
}

func parseLoadedModules(output string) map[string]bool {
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
		if IsSafeExtensionName(lower) {
			loaded[lower] = true
		}
	}
	return loaded
}

func validateSafePHPIniPath(targetPath string, mustExist bool) error {
	cleaned := filepath.Clean(strings.TrimSpace(targetPath))
	if cleaned == "" || cleaned == "." {
		return errors.New("runtimecontrol: path php.ini tidak boleh kosong")
	}
	info, err := os.Lstat(cleaned)
	if err != nil {
		if !mustExist && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("gagal memeriksa php.ini %s: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleaned, info) || !info.Mode().IsRegular() {
		return fmt.Errorf("php.ini %s tidak valid (symlink, reparse point, atau bukan file reguler)", cleaned)
	}
	return nil
}

func writeFileAtomic(targetPath string, data []byte) error {
	cleaned := filepath.Clean(strings.TrimSpace(targetPath))
	if err := validateSafePHPIniPath(cleaned, false); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(cleaned), ".php.ini.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, cleaned); err != nil {
		cleanup()
		return err
	}
	return nil
}

func restoreFromBackup(bakPath, targetPath string, fallbackOrig []byte) error {
	if rawBak, err := os.ReadFile(bakPath); err == nil {
		if err := writeFileAtomic(targetPath, rawBak); err != nil {
			return err
		}
		_ = os.Remove(bakPath)
		return nil
	}
	if err := writeFileAtomic(targetPath, fallbackOrig); err != nil {
		return err
	}
	_ = os.Remove(bakPath)
	return nil
}

func sliceToSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item] = struct{}{}
	}
	return set
}
