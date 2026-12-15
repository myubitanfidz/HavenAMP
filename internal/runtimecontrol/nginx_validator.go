package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	nginxDiagLinePattern  = regexp.MustCompile(`(?i)\[(emerg|error)\]\s*(?:\d+#\d+:\s*)?(.*)$`)
	nginxFileLinePattern  = regexp.MustCompile(`^(.*?)\s+in\s+"?(.+?)"?:(\d+)\s*$`)
	nginxFileOnlyPattern  = regexp.MustCompile(`^(.*?)\s+in\s+"?([^"]+?)"?\s*$`)
)

// NginxConfigError carries structured `nginx -t` failure details when blocking reload or restart.
type NginxConfigError struct {
	Result NginxValidationResult
}

func (e *NginxConfigError) Error() string {
	if e == nil {
		return "konfigurasi Nginx tidak valid"
	}
	msg := strings.TrimSpace(e.Result.ErrorMessage)
	if msg == "" {
		msg = strings.TrimSpace(e.Result.Output)
	}
	if msg == "" {
		msg = "pemeriksaan sintaks nginx -t gagal"
	}
	if e.Result.ErrorFile != "" && e.Result.ErrorLine > 0 {
		return fmt.Sprintf("konfigurasi Nginx tidak valid (%s:%d): %s", filepath.Base(e.Result.ErrorFile), e.Result.ErrorLine, msg)
	}
	if e.Result.ErrorFile != "" {
		return fmt.Sprintf("konfigurasi Nginx tidak valid (%s): %s", filepath.Base(e.Result.ErrorFile), msg)
	}
	return fmt.Sprintf("konfigurasi Nginx tidak valid: %s", msg)
}

// ValidateNginxConfig runs `nginx -t -p <prefixDir> -c <confPath>` with a 5-second timeout and hidden window.
func ValidateNginxConfig(ctx context.Context, nginxBin, prefixDir, confPath string) (NginxValidationResult, error) {
	return ValidateNginxConfigWithRunner(ctx, runCommandHidden, nginxBin, prefixDir, confPath)
}

// ValidateNginxConfigWithRunner runs `nginx -t` using runner for deterministic testing.
func ValidateNginxConfigWithRunner(
	ctx context.Context,
	runner CommandRunner,
	nginxBin string,
	prefixDir string,
	confPath string,
) (NginxValidationResult, error) {
	if strings.TrimSpace(nginxBin) == "" {
		return NginxValidationResult{}, errors.New("runtimecontrol: path binary Nginx kosong")
	}
	if strings.TrimSpace(confPath) == "" {
		return NginxValidationResult{}, errors.New("runtimecontrol: path konfigurasi Nginx kosong")
	}
	if runner == nil {
		runner = runCommandHidden
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		ctx, cancel = context.WithTimeout(ctx, DefaultCommandTimeout)
	} else {
		var innerCancel context.CancelFunc
		ctx, innerCancel = context.WithTimeout(ctx, DefaultCommandTimeout)
		cancel = innerCancel
	}
	defer cancel()

	workDir := filepath.Dir(nginxBin)
	resolvedPrefix := strings.TrimSpace(prefixDir)
	if resolvedPrefix == "" {
		resolvedPrefix = workDir
	}

	args := []string{
		"-t",
		"-p", filepath.ToSlash(filepath.Clean(resolvedPrefix)),
		"-c", filepath.ToSlash(filepath.Clean(confPath)),
	}

	out, err := runner(ctx, workDir, nginxBin, args...)
	if err == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = ctx.Err()
	}
	return ParseNginxTestOutput(out, err), nil
}

// ParseNginxTestOutput parses `nginx -t` stderr/stdout and exit error into a structured NginxValidationResult.
func ParseNginxTestOutput(output string, exitErr error) NginxValidationResult {
	trimmed := strings.TrimSpace(output)
	if errors.Is(exitErr, context.DeadlineExceeded) {
		return NginxValidationResult{
			Valid:        false,
			Output:       trimmed,
			ErrorMessage: "Validasi konfigurasi Nginx melebihi batas waktu (5 detik)",
		}
	}

	lower := strings.ToLower(trimmed)
	if exitErr == nil && strings.Contains(lower, "syntax is ok") && strings.Contains(lower, "test is successful") {
		return NginxValidationResult{
			Valid:  true,
			Output: trimmed,
		}
	}

	res := NginxValidationResult{
		Valid:  false,
		Output: trimmed,
	}

	diagLine := findNginxErrorLine(trimmed)
	if diagLine == "" {
		if trimmed != "" {
			res.ErrorMessage = firstNonEmptyLine(trimmed)
		} else if exitErr != nil {
			res.ErrorMessage = exitErr.Error()
		} else {
			res.ErrorMessage = "Validasi konfigurasi Nginx gagal tanpa pesan detail"
		}
		return res
	}

	if m := nginxFileLinePattern.FindStringSubmatch(diagLine); m != nil {
		res.ErrorMessage = strings.TrimSpace(m[1])
		res.ErrorFile = cleanNginxErrorPath(m[2])
		if lineNum, convErr := strconv.Atoi(m[3]); convErr == nil && lineNum > 0 {
			res.ErrorLine = lineNum
		}
		return res
	}

	if m := nginxFileOnlyPattern.FindStringSubmatch(diagLine); m != nil {
		res.ErrorMessage = strings.TrimSpace(m[1])
		res.ErrorFile = cleanNginxErrorPath(m[2])
		return res
	}

	res.ErrorMessage = strings.TrimSpace(diagLine)
	return res
}

func findNginxErrorLine(output string) string {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for _, line := range lines {
		match := nginxDiagLinePattern.FindStringSubmatch(line)
		if match != nil {
			return strings.TrimSpace(match[2])
		}
	}
	return ""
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

func cleanNginxErrorPath(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.Trim(cleaned, `"`)
	return cleaned
}
