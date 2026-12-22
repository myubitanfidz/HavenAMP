//go:build windows

package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"havenamp/internal/core"
)

const (
	devServerMaxMetaBytes  = 1 << 20
	defaultDjangoDevPort   = 8000
	devServerMinPort       = 1
	devServerMaxPort       = 65535
)

// ProjectDevServerPreset holds the deterministic dev-server launch recipe detected for a proxy project.
type ProjectDevServerPreset struct {
	Supported    bool     `json:"supported"`
	Runtime      string   `json:"runtime,omitempty"`
	CommandLabel string   `json:"commandLabel,omitempty"`
	BinaryName   string   `json:"-"`
	BinaryPath   string   `json:"-"`
	Args         []string `json:"-"`
	Reason       string   `json:"reason,omitempty"`
}

var devServerBinaryAllowlist = map[string][]string{
	"npm":        {"npm.cmd", "npm.exe"},
	"pnpm":       {"pnpm.cmd", "pnpm.exe"},
	"yarn":       {"yarn.cmd", "yarn.exe"},
	"bun":        {"bun.exe", "bun.cmd"},
	"go":         {"go.exe"},
	"python.exe": {"python.exe"},
}

type packageJSONScripts struct {
	Scripts map[string]string `json:"scripts"`
}

func isCmdScriptPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	return ext == ".cmd" || ext == ".bat"
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", filepath.Base(path), err)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), maxBytes)
	}
	return data, nil
}

func detectNodePackageManager(projectDir string) string {
	switch {
	case isRegularFile(filepath.Join(projectDir, "pnpm-lock.yaml")):
		return "pnpm"
	case isRegularFile(filepath.Join(projectDir, "yarn.lock")):
		return "yarn"
	case isRegularFile(filepath.Join(projectDir, "bun.lock")) || isRegularFile(filepath.Join(projectDir, "bun.lockb")):
		return "bun"
	default:
		return "npm"
	}
}

// DetectDevServerPreset inspects projectDir and returns an allowlisted dev-server preset without executing code.
func DetectDevServerPreset(projectDir string, proxyPort int) ProjectDevServerPreset {
	if projectDir == "" || hasControlChar(projectDir) {
		return ProjectDevServerPreset{
			Supported: false,
			Reason:    "Direktori proyek tidak valid",
		}
	}
	trimmed := strings.TrimSpace(projectDir)
	if trimmed == "" || !isExistingDir(trimmed) {
		return ProjectDevServerPreset{
			Supported: false,
			Reason:    "Folder proyek tidak ditemukan",
		}
	}
	cleaned := filepath.Clean(trimmed)

	var fallbackReason string

	// Priority 1: Node.js (package.json with scripts.dev or scripts.start).
	pkgPath := filepath.Join(cleaned, "package.json")
	if isRegularFile(pkgPath) {
		data, err := readBoundedFile(pkgPath, devServerMaxMetaBytes)
		if err != nil {
			fallbackReason = fmt.Sprintf("package.json tidak dapat dibaca: %v", err)
		} else {
			var pkg packageJSONScripts
			trimmedData := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
			if err := json.Unmarshal(trimmedData, &pkg); err != nil {
				fallbackReason = fmt.Sprintf("Format package.json tidak valid: %v", err)
			} else {
				script := ""
				if strings.TrimSpace(pkg.Scripts["dev"]) != "" {
					script = "dev"
				} else if strings.TrimSpace(pkg.Scripts["start"]) != "" {
					script = "start"
				}
				if script != "" {
					pm := detectNodePackageManager(cleaned)
					return ProjectDevServerPreset{
						Supported:    true,
						Runtime:      "node",
						CommandLabel: pm + " run " + script,
						BinaryName:   pm,
						Args:         []string{"run", script},
					}
				}
				fallbackReason = "package.json tidak memiliki script dev atau start"
			}
		}
	}

	// Priority 2: Go (go.mod + main.go in project root).
	if isRegularFile(filepath.Join(cleaned, "go.mod")) && isRegularFile(filepath.Join(cleaned, "main.go")) {
		return ProjectDevServerPreset{
			Supported:    true,
			Runtime:      "go",
			CommandLabel: "go run .",
			BinaryName:   "go",
			Args:         []string{"run", "."},
		}
	}

	// Priority 3: Python Django (manage.py in project root).
	if isRegularFile(filepath.Join(cleaned, "manage.py")) {
		port := defaultDjangoDevPort
		if proxyPort >= devServerMinPort && proxyPort <= devServerMaxPort {
			port = proxyPort
		}
		preset := ProjectDevServerPreset{
			Supported:    true,
			Runtime:      "python",
			CommandLabel: "python manage.py runserver",
			Args:         []string{"manage.py", "runserver", fmt.Sprintf("127.0.0.1:%d", port)},
		}
		for _, venvRel := range []string{
			filepath.Join("venv", "Scripts", "python.exe"),
			filepath.Join(".venv", "Scripts", "python.exe"),
		} {
			candidate := filepath.Join(cleaned, venvRel)
			if isContainedRegularFile(cleaned, candidate) {
				preset.BinaryPath = candidate
				return preset
			}
		}
		preset.BinaryName = "python.exe"
		return preset
	}

	if fallbackReason == "" {
		fallbackReason = "Tidak ditemukan package.json (dev/start), go.mod + main.go, atau manage.py"
	}
	return ProjectDevServerPreset{
		Supported: false,
		Reason:    fallbackReason,
	}
}

// ValidateSafeCmdScriptPath rejects characters that can alter cmd.exe command parsing.
func ValidateSafeCmdScriptPath(path string) error {
	if path == "" || strings.TrimSpace(path) == "" {
		return errors.New("script path cannot be empty")
	}
	if hasControlChar(path) {
		return errors.New("script path contains invalid control characters")
	}
	if strings.ContainsAny(path, "\"%!") {
		return fmt.Errorf("script path %q contains disallowed cmd.exe metacharacters", path)
	}
	return nil
}

func isContainedRegularFile(baseDir, candidate string) bool {
	linfo, err := os.Lstat(candidate)
	if err != nil || linfo.IsDir() || !linfo.Mode().IsRegular() || linfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	absBase, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return false
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return false
	}
	realCand, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realBase, realCand)
	if err != nil {
		return false
	}
	return !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isAllowedDevServerExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".cmd", ".bat":
		return true
	default:
		return false
	}
}

func validateDevServerBinaryPath(candidate string) (string, error) {
	if candidate == "" || hasControlChar(candidate) {
		return "", errors.New("binary path is empty or contains invalid control characters")
	}
	trimmed := strings.TrimSpace(candidate)
	if trimmed == "" {
		return "", errors.New("binary path cannot be empty")
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "." || strings.HasPrefix(cleaned, "-") || !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("invalid binary path %q", candidate)
	}
	baseName := filepath.Base(cleaned)
	if strings.HasSuffix(baseName, ".") || !isAllowedDevServerExt(cleaned) {
		return "", fmt.Errorf("binary %q must be an .exe, .cmd, or .bat file", cleaned)
	}
	if isCmdScriptPath(cleaned) {
		if err := ValidateSafeCmdScriptPath(cleaned); err != nil {
			return "", fmt.Errorf("validate script binary %q: %w", cleaned, err)
		}
	}
	info, err := os.Lstat(cleaned)
	if err != nil {
		return "", fmt.Errorf("stat binary %q: %w", cleaned, err)
	}
	if info.IsDir() || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("binary %q is not a regular file", cleaned)
	}
	return cleaned, nil
}

// ResolveDevServerBinary resolves a preset binary strictly via BinaryPath or the allowlisted BinaryName map.
func ResolveDevServerBinary(preset ProjectDevServerPreset, lookPath func(string) (string, error)) (string, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	if preset.BinaryPath != "" {
		resolved, err := validateDevServerBinaryPath(preset.BinaryPath)
		if err != nil {
			return "", fmt.Errorf("resolve dev server binary path: %w", err)
		}
		return resolved, nil
	}

	key := strings.ToLower(strings.TrimSpace(preset.BinaryName))
	candidates, allowed := devServerBinaryAllowlist[key]
	if !allowed {
		return "", fmt.Errorf("dev server binary %q is not in allowlist", preset.BinaryName)
	}

	var lastErr error
	for _, candidate := range candidates {
		found, err := lookPath(candidate)
		if err != nil || strings.TrimSpace(found) == "" {
			continue
		}
		resolved, valErr := validateDevServerBinaryPath(found)
		if valErr != nil {
			lastErr = valErr
			continue
		}
		return resolved, nil
	}

	if lastErr != nil {
		return "", fmt.Errorf("resolve dev server binary %q: %w", preset.BinaryName, lastErr)
	}
	return "", fmt.Errorf("dev server binary %q not found in PATH", preset.BinaryName)
}

// BuildDevServerEnv returns a copy of baseEnv (or os.Environ() when nil) with BROWSER=none and optional valid PORT.
func BuildDevServerEnv(baseEnv []string, proxyPort int) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	hasValidPort := proxyPort >= devServerMinPort && proxyPort <= devServerMaxPort
	out := make([]string, 0, len(baseEnv)+2)
	for _, entry := range baseEnv {
		key := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			key = entry[:idx]
		}
		if strings.EqualFold(key, "BROWSER") {
			continue
		}
		if hasValidPort && strings.EqualFold(key, "PORT") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "BROWSER=none")
	if hasValidPort {
		out = append(out, fmt.Sprintf("PORT=%d", proxyPort))
	}
	return out
}

// BuildDevServerCommand constructs a hidden exec.Cmd for a native executable or safely wrapped .cmd/.bat shim.
func BuildDevServerCommand(
	ctx context.Context,
	workDir, binaryPath string,
	args, env []string,
	getenv func(string) string,
) (*exec.Cmd, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if workDir == "" || hasControlChar(workDir) || strings.TrimSpace(workDir) == "" {
		return nil, errors.New("working directory is empty or contains invalid control characters")
	}
	if binaryPath == "" || hasControlChar(binaryPath) || strings.TrimSpace(binaryPath) == "" {
		return nil, errors.New("binary path is empty or contains invalid control characters")
	}

	cleanWorkDir := filepath.Clean(strings.TrimSpace(workDir))
	cleanBinary := filepath.Clean(strings.TrimSpace(binaryPath))
	if strings.HasPrefix(cleanBinary, "-") {
		return nil, fmt.Errorf("invalid binary path %q", binaryPath)
	}

	var cmd *exec.Cmd
	if isCmdScriptPath(cleanBinary) {
		if err := ValidateSafeCmdScriptPath(cleanBinary); err != nil {
			return nil, fmt.Errorf("validate cmd script path: %w", err)
		}
		for _, arg := range args {
			if hasControlChar(arg) || strings.ContainsAny(arg, "\"%!") {
				return nil, fmt.Errorf("argument %q contains disallowed cmd.exe characters", arg)
			}
		}
		cmdExe := resolveCmdExe(getenv)
		if !filepath.IsAbs(cmdExe) {
			return nil, fmt.Errorf("resolved cmd.exe path %q must be absolute", cmdExe)
		}
		if err := ValidateSafeCmdScriptPath(cmdExe); err != nil {
			return nil, fmt.Errorf("validate cmd.exe path: %w", err)
		}
		cmdLine, err := buildCmdExeCmdLine(cmdExe, cleanBinary, args...)
		if err != nil {
			return nil, fmt.Errorf("build cmd.exe command line: %w", err)
		}
		cmd = exec.CommandContext(ctx, cmdExe)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: core.CreateNoWindowFlag,
			CmdLine:       cmdLine,
		}
	} else {
		cmd = exec.CommandContext(ctx, cleanBinary, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: core.CreateNoWindowFlag,
		}
	}

	cmd.Dir = cleanWorkDir
	cmd.Env = env
	return cmd, nil
}
