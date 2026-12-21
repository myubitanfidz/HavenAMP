//go:build windows

package drivers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"havenamp/internal/core"
)

const (
	maxApplicationIDLen        = 150
	maxBridgePorts             = 8
	minBridgePort              = 1024
	maxBridgePort              = 65535
	maxMobileMetaFileBytes     = 1 << 20
	androidInstallTimeout      = 120 * time.Second
	mobileBuildTailBufferBytes = 4096
)

var (
	reApplicationID            = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
	reGradleDefaultConfigBlock = regexp.MustCompile(`\bdefaultConfig\s*\{`)
	reGradleAppID              = regexp.MustCompile(`\bapplicationId\s*(?:=\s*)?["']([^"']+)["']`)
	reGradleAppIDSuffix        = regexp.MustCompile(`\bapplicationIdSuffix\s*(?:=\s*)?["']([^"']+)["']`)
	reGradleDebugBlock         = regexp.MustCompile(`\b(?:debug|(?:getByName|named|maybeCreate|create)\s*\(\s*["']debug["']\s*\))\s*\{`)
	reGradleDebugPropSuffix    = regexp.MustCompile(`\bbuildTypes\s*\.\s*(?:debug|(?:getByName|named|maybeCreate|create)\s*\(\s*["']debug["']\s*\))\s*\.\s*applicationIdSuffix\s*(?:=\s*)?["']([^"']+)["']`)
	reGradleNS                 = regexp.MustCompile(`\bnamespace\s*(?:=\s*)?["']([^"']+)["']`)
	reManifestTag    = regexp.MustCompile(`(?s)<manifest\b(?:[^>"']|"[^"]*"|'[^']*')*>`)
	reManifestPkg    = regexp.MustCompile(`(?:^|\s)package\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	reXMLCommentSpan = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// MobileBuildStatus reports live or final build/install/launch state for a mobile project.
type MobileBuildStatus struct {
	Running   bool   `json:"running"`
	Stage     string `json:"stage,omitempty"` // "idle" | "building" | "installing" | "launching" | "failed" | "canceled"
	LastError string `json:"lastError,omitempty"`
	APKPath   string `json:"apkPath,omitempty"`
}

// ProjectMobileInfo summarizes mobile project detection metadata and build state.
type ProjectMobileInfo struct {
	IsMobile        bool              `json:"isMobile"`
	ProjectType     string            `json:"projectType,omitempty"` // "android-gradle" | "flutter"
	ApplicationID   string            `json:"applicationId,omitempty"`
	DetectedAPKPath string            `json:"detectedApkPath,omitempty"`
	CanBuild        bool              `json:"canBuild"`
	BuildStatus     MobileBuildStatus `json:"buildStatus"`
}

// MobileRunResult summarizes the outcome of launching a mobile project on a target device.
type MobileRunResult struct {
	Status          string `json:"status"` // "launched" | "apk_missing" | "device_offline" | "error"
	Message         string `json:"message"`
	ProjectID       string `json:"projectId,omitempty"`
	Serial          string `json:"serial,omitempty"`
	DeviceName      string `json:"deviceName,omitempty"`
	ApplicationID   string `json:"applicationId,omitempty"`
	ProjectType     string `json:"projectType,omitempty"`
	DetectedAPKPath string `json:"detectedApkPath,omitempty"`
}

// ValidateApplicationID validates an Android applicationId / package name.
func ValidateApplicationID(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("applicationId contains invalid control characters")
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("applicationId cannot be empty")
	}
	if len(s) > maxApplicationIDLen {
		return "", fmt.Errorf("applicationId exceeds %d characters", maxApplicationIDLen)
	}
	if !reApplicationID.MatchString(s) {
		return "", fmt.Errorf("invalid applicationId %q", s)
	}
	return s, nil
}

// ValidateAPKPath validates a path to an existing regular .apk file and rejects flag injection.
func ValidateAPKPath(raw string) (string, error) {
	return validateRegularFilePath(raw, "APK path", ".apk", os.Stat)
}

// ValidateBridgePorts validates 1..8 unique non-privileged TCP ports in range 1024..65535 for adb reverse.
func ValidateBridgePorts(ports []int) ([]int, error) {
	if len(ports) == 0 || len(ports) > maxBridgePorts {
		return nil, fmt.Errorf("bridge ports must contain between 1 and %d ports", maxBridgePorts)
	}
	seen := make(map[int]struct{}, len(ports))
	out := make([]int, 0, len(ports))
	for _, port := range ports {
		if port < 1 || port > maxBridgePort {
			return nil, fmt.Errorf("bridge port %d must be between %d and %d", port, minBridgePort, maxBridgePort)
		}
		if port < minBridgePort {
			return nil, fmt.Errorf("bridge port %d (< %d) requires root on Android; use non-privileged ports %d-%d (e.g. 8000, 5173) or LAN sslip.io for port 80/443", port, minBridgePort, minBridgePort, maxBridgePort)
		}
		if _, dup := seen[port]; dup {
			return nil, fmt.Errorf("duplicate bridge port %d", port)
		}
		seen[port] = struct{}{}
		out = append(out, port)
	}
	return out, nil
}

func stripGradleComments(content string) string {
	var b strings.Builder
	b.Grow(len(content))
	n := len(content)
	for i := 0; i < n; {
		c := content[i]
		// Handle Kotlin triple-quoted raw strings """...""" (no backslash escaping).
		if c == '"' && i+2 < n && content[i+1] == '"' && content[i+2] == '"' {
			b.WriteString(`"""`)
			i += 3
			for i < n {
				if content[i] == '"' && i+2 < n && content[i+1] == '"' && content[i+2] == '"' {
					// Consume extra leading quotes before the closing """ (e.g. """" -> " + """).
					for i+3 < n && content[i+3] == '"' {
						b.WriteByte('"')
						i++
					}
					b.WriteString(`"""`)
					i += 3
					break
				}
				b.WriteByte(content[i])
				i++
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote := c
			b.WriteByte(c)
			i++
			for i < n {
				ch := content[i]
				b.WriteByte(ch)
				i++
				if ch == '\\' && i < n {
					b.WriteByte(content[i])
					i++
					continue
				}
				if ch == quote {
					break
				}
			}
			continue
		}
		if c == '/' && i+1 < n && content[i+1] == '/' {
			i += 2
			for i < n && content[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && content[i+1] == '*' {
			i += 2
			for i+1 < n && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func firstValidSubmatch(re *regexp.Regexp, content string) string {
	for _, m := range re.FindAllStringSubmatch(content, -1) {
		for _, g := range m[1:] {
			if g == "" {
				continue
			}
			if valid, err := ValidateApplicationID(g); err == nil {
				return valid
			}
		}
	}
	return ""
}

func gradleBlockBody(content string, openBrace int) string {
	depth := 0
	n := len(content)
	for i := openBrace; i < n; i++ {
		c := content[i]
		if c == '"' && i+2 < n && content[i+1] == '"' && content[i+2] == '"' {
			i += 3
			for i < n {
				if content[i] == '"' && i+2 < n && content[i+1] == '"' && content[i+2] == '"' {
					for i+3 < n && content[i+3] == '"' {
						i++
					}
					i += 2 // loop increment advances past third quote
					break
				}
				i++
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < n {
				ch := content[i]
				if ch == '\\' && i+1 < n {
					i += 2
					continue
				}
				if ch == quote {
					break
				}
				i++
			}
			continue
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return content[openBrace+1 : i]
			}
		}
	}
	return ""
}

func extractDebugApplicationIDSuffix(cleaned string) string {
	for _, idx := range reGradleDebugBlock.FindAllStringIndex(cleaned, -1) {
		body := gradleBlockBody(cleaned, idx[1]-1)
		if body == "" {
			continue
		}
		if m := reGradleAppIDSuffix.FindStringSubmatch(body); len(m) > 1 {
			return m[1]
		}
	}
	if m := reGradleDebugPropSuffix.FindStringSubmatch(cleaned); len(m) > 1 {
		return m[1]
	}
	return ""
}

// ParseGradleApplicationID extracts applicationId (prioritizing defaultConfig before global matches
// and falling back to namespace) plus any valid debug applicationIdSuffix from Groovy or Kotlin DSL build.gradle(.kts).
func ParseGradleApplicationID(content string) string {
	cleaned := stripGradleComments(content)
	baseID := ""
	for _, idx := range reGradleDefaultConfigBlock.FindAllStringIndex(cleaned, -1) {
		body := gradleBlockBody(cleaned, idx[1]-1)
		if body == "" {
			continue
		}
		if id := firstValidSubmatch(reGradleAppID, body); id != "" {
			baseID = id
			break
		}
	}
	if baseID == "" {
		baseID = firstValidSubmatch(reGradleAppID, cleaned)
	}
	if baseID == "" {
		baseID = firstValidSubmatch(reGradleNS, cleaned)
	}
	if baseID == "" {
		return ""
	}
	if suffix := extractDebugApplicationIDSuffix(cleaned); suffix != "" {
		if combined, err := ValidateApplicationID(baseID + suffix); err == nil {
			return combined
		}
	}
	return baseID
}

// ParseManifestPackage extracts the package attribute from an AndroidManifest.xml <manifest> tag.
func ParseManifestPackage(content string) string {
	cleaned := reXMLCommentSpan.ReplaceAllString(content, " ")
	tag := reManifestTag.FindString(cleaned)
	if tag == "" {
		return ""
	}
	return firstValidSubmatch(reManifestPkg, tag)
}

// IsPackageInPMList checks for an exact package:<appID> line in `pm list packages` output.
func IsPackageInPMList(output string, appID string) bool {
	validID, err := ValidateApplicationID(appID)
	if err != nil {
		return false
	}
	want := "package:" + validID
	for _, rawLine := range strings.Split(output, "\n") {
		if strings.TrimSpace(rawLine) == want {
			return true
		}
	}
	return false
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode().IsRegular()
}

func isExistingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func readSmallTextFile(path string) (string, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return "", false
	}
	lstatInfo, err := os.Lstat(cleaned)
	if err != nil || lstatInfo.Mode()&os.ModeSymlink != 0 || core.IsReparsePoint(cleaned, lstatInfo) || !lstatInfo.Mode().IsRegular() || lstatInfo.Size() > maxMobileMetaFileBytes {
		return "", false
	}
	f, err := os.Open(cleaned)
	if err != nil {
		return "", false
	}
	defer func() {
		_ = f.Close()
	}()
	fdInfo, err := f.Stat()
	if err != nil || !fdInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fdInfo) {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMobileMetaFileBytes+1))
	if err != nil || len(data) > maxMobileMetaFileBytes {
		return "", false
	}
	return string(data), true
}

func resolveAppIDFromFiles(gradleFiles []string, manifestPath string) string {
	for _, gradlePath := range gradleFiles {
		if text, ok := readSmallTextFile(gradlePath); ok {
			if id := ParseGradleApplicationID(text); id != "" {
				return id
			}
		}
	}
	if text, ok := readSmallTextFile(manifestPath); ok {
		return ParseManifestPackage(text)
	}
	return ""
}

// DetectMobileProject detects Flutter and Android Gradle projects using pure filesystem checks.
func DetectMobileProject(projectDir string) ProjectMobileInfo {
	base := ProjectMobileInfo{
		BuildStatus: MobileBuildStatus{Stage: "idle"},
	}
	dir := strings.TrimSpace(projectDir)
	if dir == "" || hasControlChar(dir) || !isExistingDir(dir) {
		return base
	}
	cleaned := filepath.Clean(dir)

	if isRegularFile(filepath.Join(cleaned, "pubspec.yaml")) && isExistingDir(filepath.Join(cleaned, "android")) {
		base.IsMobile = true
		base.ProjectType = "flutter"
		base.CanBuild = true
		base.ApplicationID = resolveAppIDFromFiles(
			[]string{
				filepath.Join(cleaned, "android", "app", "build.gradle.kts"),
				filepath.Join(cleaned, "android", "app", "build.gradle"),
			},
			filepath.Join(cleaned, "android", "app", "src", "main", "AndroidManifest.xml"),
		)
		base.DetectedAPKPath = FindLatestDebugAPK(cleaned, "flutter")
		return base
	}

	hasGradlew := isRegularFile(filepath.Join(cleaned, "gradlew.bat"))
	hasAppGradle := isRegularFile(filepath.Join(cleaned, "app", "build.gradle.kts")) ||
		isRegularFile(filepath.Join(cleaned, "app", "build.gradle"))
	if hasGradlew && hasAppGradle {
		base.IsMobile = true
		base.ProjectType = "android-gradle"
		base.CanBuild = true
		base.ApplicationID = resolveAppIDFromFiles(
			[]string{
				filepath.Join(cleaned, "app", "build.gradle.kts"),
				filepath.Join(cleaned, "app", "build.gradle"),
			},
			filepath.Join(cleaned, "app", "src", "main", "AndroidManifest.xml"),
		)
		base.DetectedAPKPath = FindLatestDebugAPK(cleaned, "android-gradle")
		return base
	}

	return base
}

func isExcludedAPKName(lowerName string) bool {
	return strings.Contains(lowerName, "release") ||
		strings.Contains(lowerName, "profile") ||
		strings.Contains(lowerName, "androidtest")
}

func latestAPKInDirs(dirs []string) string {
	var bestPath string
	var bestName string
	var bestMod time.Time
	var bestIsDebug bool
	for _, scanDir := range dirs {
		entries, err := os.ReadDir(scanDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".apk") {
				continue
			}
			name := entry.Name()
			lower := strings.ToLower(name)
			if isExcludedAPKName(lower) {
				continue
			}
			info, err := entry.Info()
			if err != nil || info.IsDir() || !info.Mode().IsRegular() {
				continue
			}
			mod := info.ModTime()
			isDebug := strings.Contains(lower, "debug")
			candidatePath := filepath.Join(scanDir, name)
			better := false
			switch {
			case bestPath == "":
				better = true
			case mod.After(bestMod):
				better = true
			case mod.Equal(bestMod) && isDebug != bestIsDebug:
				better = isDebug
			case mod.Equal(bestMod) && isDebug == bestIsDebug && name < bestName:
				better = true
			case mod.Equal(bestMod) && isDebug == bestIsDebug && name == bestName && candidatePath < bestPath:
				better = true
			}
			if better {
				bestPath = candidatePath
				bestName = name
				bestMod = mod
				bestIsDebug = isDebug
			}
		}
	}
	return bestPath
}

// FindLatestDebugAPK non-recursively finds the newest debug-eligible .apk regular file across standard output directories.
func FindLatestDebugAPK(projectDir, projectType string) string {
	dir := strings.TrimSpace(projectDir)
	if dir == "" || hasControlChar(dir) {
		return ""
	}
	cleaned := filepath.Clean(dir)
	var dirs []string
	switch projectType {
	case "flutter":
		dirs = []string{
			filepath.Join(cleaned, "build", "app", "outputs", "flutter-apk"),
			filepath.Join(cleaned, "android", "app", "build", "outputs", "apk", "debug"),
		}
	case "android-gradle":
		dirs = []string{
			filepath.Join(cleaned, "app", "build", "outputs", "apk", "debug"),
		}
	default:
		return ""
	}
	return latestAPKInDirs(dirs)
}

// IsPackageInstalled checks whether appID is installed on the target device via `adb shell pm list packages`.
func (m *AndroidManager) IsPackageInstalled(ctx context.Context, tools MobileToolStatus, serial, appID string) (bool, error) {
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return false, err
	}
	validAppID, err := ValidateApplicationID(appID)
	if err != nil {
		return false, err
	}
	if err := requireADB(tools); err != nil {
		return false, err
	}
	out, err := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "shell", "pm", "list", "packages", validAppID)
	if err != nil {
		return false, wrapADBErr("adb pm list packages", out, err)
	}
	return IsPackageInPMList(out, validAppID), nil
}

// LaunchApp launches an installed Android application via its launcher activity using monkey.
func (m *AndroidManager) LaunchApp(ctx context.Context, tools MobileToolStatus, serial, appID string) error {
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return err
	}
	validAppID, err := ValidateApplicationID(appID)
	if err != nil {
		return err
	}
	if err := requireADB(tools); err != nil {
		return err
	}
	out, err := m.runner().Run(ctx, tools.ADBPath, "-s", validSerial, "shell", "monkey", "-p", validAppID, "-c", "android.intent.category.LAUNCHER", "1")
	if err != nil {
		return wrapADBErr("adb launch "+validAppID, out, err)
	}
	lowerOut := strings.ToLower(out)
	if strings.Contains(lowerOut, "no activities found") || strings.Contains(lowerOut, "monkey aborted") {
		return fmt.Errorf("adb launch %s failed: %s", validAppID, out)
	}
	return nil
}

// InstallAPK installs or replaces an APK on the target device with a 120-second deadline.
func (m *AndroidManager) InstallAPK(ctx context.Context, tools MobileToolStatus, serial, apkPath string) error {
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return err
	}
	validAPK, err := ValidateAPKPath(apkPath)
	if err != nil {
		return err
	}
	if err := requireADB(tools); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	installCtx, cancel := context.WithTimeout(ctx, androidInstallTimeout)
	defer cancel()

	out, err := m.runner().Run(installCtx, tools.ADBPath, "-s", validSerial, "install", "-r", validAPK)
	if err != nil {
		return wrapADBErr("adb install", out, err)
	}
	if strings.Contains(strings.ToLower(out), "failure [") {
		return fmt.Errorf("adb install failed: %s", out)
	}
	return nil
}

type mobileBuildTailBuffer struct {
	mu   sync.Mutex
	buf  [mobileBuildTailBufferBytes]byte
	pos  int
	full bool
}

func (b *mobileBuildTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	if n >= len(b.buf) {
		copy(b.buf[:], p[n-len(b.buf):])
		b.pos = 0
		b.full = true
		return n, nil
	}
	rem := len(b.buf) - b.pos
	if n <= rem {
		copy(b.buf[b.pos:], p)
		b.pos += n
		if b.pos == len(b.buf) {
			b.pos = 0
			b.full = true
		}
		return n, nil
	}
	copy(b.buf[b.pos:], p[:rem])
	copy(b.buf[:], p[rem:])
	b.pos = n - rem
	b.full = true
	return n, nil
}

func (b *mobileBuildTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.full {
		return strings.TrimSpace(string(b.buf[:b.pos]))
	}
	out := make([]byte, len(b.buf))
	first := copy(out, b.buf[b.pos:])
	copy(out[first:], b.buf[:b.pos])
	return strings.TrimSpace(string(out))
}

func resolveCmdExe(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	systemRoot := strings.TrimSpace(getenv("SystemRoot"))
	if systemRoot == "" {
		return "cmd.exe"
	}
	return filepath.Join(filepath.Clean(systemRoot), "System32", "cmd.exe")
}

func buildCmdExeCmdLine(cmdExe, scriptPath string, scriptArgs ...string) (string, error) {
	if err := validateCmdExeToken("cmd.exe", cmdExe); err != nil {
		return "", err
	}
	if err := validateCmdExeToken("script path", scriptPath); err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(cmdExe)
	b.WriteString(`" /d /v:off /s /c ""`)
	b.WriteString(scriptPath)
	b.WriteByte('"')
	for _, arg := range scriptArgs {
		if err := validateCmdExeToken("argument", arg); err != nil {
			return "", err
		}
		b.WriteByte(' ')
		if strings.ContainsAny(arg, " \t&()<>^|;,=") {
			b.WriteByte('"')
			b.WriteString(arg)
			b.WriteByte('"')
		} else {
			b.WriteString(arg)
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}

func validateCmdExeToken(label, val string) error {
	if hasControlChar(val) {
		return fmt.Errorf("%s %q contains invalid control characters", label, val)
	}
	if strings.ContainsAny(val, "\"%!") {
		return fmt.Errorf("%s %q contains disallowed cmd.exe characters", label, val)
	}
	return nil
}

func runJobBoundedCommand(ctx context.Context, workDir, binary string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("command canceled before start: %w", err)
	}

	var tail mobileBuildTailBuffer
	isCmdExeBatch := strings.EqualFold(filepath.Base(binary), "cmd.exe") &&
		len(args) >= 5 &&
		args[0] == "/d" &&
		args[1] == "/v:off" &&
		args[2] == "/s" &&
		args[3] == "/c"

	spec := core.JobProcessSpec{
		Binary:  binary,
		WorkDir: workDir,
		Stdout:  &tail,
		Stderr:  &tail,
	}
	if isCmdExeBatch {
		cmdLine, err := buildCmdExeCmdLine(binary, args[4], args[5:]...)
		if err != nil {
			return "", fmt.Errorf("build cmd.exe command line: %w", err)
		}
		spec.RawCmdLine = cmdLine
	} else {
		spec.Args = args
	}

	proc, err := core.StartCommandInJob(ctx, spec)
	if err != nil {
		return "", fmt.Errorf("start %s: %w", filepath.Base(binary), err)
	}
	defer func() {
		_ = proc.Close()
	}()

	waitErr := proc.Wait()
	out := tail.String()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return out, fmt.Errorf("%s canceled: %w", filepath.Base(binary), ctxErr)
	}
	if waitErr != nil {
		return out, fmt.Errorf("%s failed: %w", filepath.Base(binary), waitErr)
	}
	return out, nil
}

func (m *AndroidManager) resolveFlutterBinary() (string, error) {
	for _, candidate := range []string{"flutter.bat", "flutter.exe", "flutter"} {
		p, err := m.lookPath(candidate)
		if err != nil || strings.TrimSpace(p) == "" {
			continue
		}
		if hasControlChar(p) || strings.ContainsAny(p, "\"%") {
			continue
		}
		cleaned := filepath.Clean(strings.TrimSpace(p))
		if strings.HasPrefix(cleaned, "-") || strings.ContainsAny(cleaned, "\"%") {
			continue
		}
		return cleaned, nil
	}
	return "", errors.New("flutter CLI not found in PATH")
}

// BuildProjectDebugAPK builds a debug APK inside a Windows Job Object and returns the validated APK path.
func (m *AndroidManager) BuildProjectDebugAPK(ctx context.Context, projectDir, projectType string) (string, error) {
	if hasControlChar(projectDir) {
		return "", errors.New("project directory contains invalid control characters")
	}
	trimmed := strings.TrimSpace(projectDir)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", errors.New("invalid project directory")
	}
	absDir, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("resolve project directory %q: %w", trimmed, err)
	}
	dirInfo, err := os.Stat(absDir)
	if err != nil {
		return "", fmt.Errorf("stat project directory %q: %w", absDir, err)
	}
	if !dirInfo.IsDir() {
		return "", fmt.Errorf("project path %q is not a directory", absDir)
	}

	var binary string
	var args []string
	switch projectType {
	case "android-gradle":
		gradlewPath := filepath.Join(absDir, "gradlew.bat")
		gInfo, err := os.Stat(gradlewPath)
		if err != nil {
			return "", fmt.Errorf("stat gradlew.bat: %w", err)
		}
		if gInfo.IsDir() || !gInfo.Mode().IsRegular() {
			return "", fmt.Errorf("gradlew.bat in %q is not a regular file", absDir)
		}
		binary = resolveCmdExe(m.getenv)
		args = []string{"/d", "/v:off", "/s", "/c", `.\gradlew.bat`, "assembleDebug", "--no-daemon"}
	case "flutter":
		flutterBin, err := m.resolveFlutterBinary()
		if err != nil {
			return "", err
		}
		ext := filepath.Ext(flutterBin)
		if strings.EqualFold(ext, ".bat") || strings.EqualFold(ext, ".cmd") {
			binary = resolveCmdExe(m.getenv)
			args = []string{"/d", "/v:off", "/s", "/c", flutterBin, "build", "apk", "--debug"}
		} else {
			binary = flutterBin
			args = []string{"build", "apk", "--debug"}
		}
	default:
		return "", fmt.Errorf("unsupported mobile project type %q", projectType)
	}

	runBuild := m.BuildCommandFn
	if runBuild == nil {
		runBuild = runJobBoundedCommand
	}
	out, err := runBuild(ctx, absDir, binary, args...)
	if err != nil {
		if out != "" {
			return "", fmt.Errorf("build %s debug APK: %s: %w", projectType, out, err)
		}
		return "", fmt.Errorf("build %s debug APK: %w", projectType, err)
	}

	apkPath := FindLatestDebugAPK(absDir, projectType)
	if apkPath == "" {
		return "", fmt.Errorf("build succeeded for %s but no debug APK was found", projectType)
	}
	validAPK, err := ValidateAPKPath(apkPath)
	if err != nil {
		return "", fmt.Errorf("validate built APK: %w", err)
	}
	return validAPK, nil
}
