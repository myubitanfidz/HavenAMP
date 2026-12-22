//go:build windows

package sys

import (
    "errors"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "syscall"

    "havenamp/internal/core"
)

const (
    createNewConsoleFlag uint32 = 0x00000010
    terminalBannerCmd           = "Write-Host '[HavenAMP] Lingkungan aktif: PHP, MySQL & Composer siap dipakai.' -ForegroundColor Cyan"
)

// BuildToolEnv menyusun salinan environment proses dengan direktori tool HavenAMP
// (PHP, MySQL, Composer) didahulukan di PATH tanpa mengubah Registry Windows.
func BuildToolEnv(baseEnv []string, phpDir, mysqlBinDir, composerDir string) []string {
    seen := make(map[string]struct{})
    entries := make([]string, 0, 16)

    for _, raw := range []string{phpDir, mysqlBinDir, composerDir} {
        trimmed := strings.TrimSpace(raw)
        if trimmed == "" {
            continue
        }
        cleaned := filepath.Clean(trimmed)
        key := strings.ToLower(cleaned)
        if _, exists := seen[key]; exists {
            continue
        }
        seen[key] = struct{}{}
        entries = append(entries, cleaned)
    }

    var existingPath string
    hasExistingPath := false
    for _, kv := range baseEnv {
        if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
            if !hasExistingPath {
                existingPath = kv[5:]
                hasExistingPath = true
            }
        }
    }

    if existingPath != "" {
        for _, part := range strings.Split(existingPath, ";") {
            trimmed := strings.TrimSpace(part)
            if trimmed == "" {
                continue
            }
            key := strings.ToLower(filepath.Clean(trimmed))
            if _, exists := seen[key]; exists {
                continue
            }
            seen[key] = struct{}{}
            entries = append(entries, trimmed)
        }
    }

    newPathEntry := "PATH=" + strings.Join(entries, ";")
    out := make([]string, 0, len(baseEnv)+1)
    replaced := false
    for _, kv := range baseEnv {
        if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
            if !replaced {
                out = append(out, newPathEntry)
                replaced = true
            }
            continue
        }
        out = append(out, kv)
    }
    if !replaced {
        out = append(out, newPathEntry)
    }
    return out
}

// ValidateRegisteredProjectPath memvalidasi bahwa projectPath adalah direktori valid
// dan terdaftar secara eksplisit dalam daftar root proyek HavenAMP.
func ValidateRegisteredProjectPath(projectPath string, registeredRoots []string) (string, error) {
    absPath, err := validateExistingDir(projectPath)
    if err != nil {
        return "", err
    }

    for _, root := range registeredRoots {
        trimmedRoot := strings.TrimSpace(root)
        if trimmedRoot == "" {
            continue
        }
        rootAbs, err := filepath.Abs(trimmedRoot)
        if err != nil {
            rootAbs = filepath.Clean(trimmedRoot)
        } else {
            rootAbs = filepath.Clean(rootAbs)
        }
        if strings.EqualFold(absPath, rootAbs) {
            return absPath, nil
        }
    }

    return "", fmt.Errorf("path proyek %q tidak terdaftar di registry HavenAMP", absPath)
}

// OpenProjectTerminal membuka Windows Terminal atau PowerShell di direktori proyek
// dengan environment PHP, MySQL, dan Composer sudah aktif di sesi tersebut.
func OpenProjectTerminal(projectPath, phpDir, mysqlBinDir, composerDir string) error {
    absPath, err := validateExistingDir(projectPath)
    if err != nil {
        return err
    }
    if strings.HasPrefix(absPath, "-") {
        return fmt.Errorf("path proyek tidak valid: %q", absPath)
    }

    psExe := core.WindowsPowerShellExe()
    var cmd *exec.Cmd
    if wtPath, err := exec.LookPath("wt.exe"); err == nil && strings.TrimSpace(wtPath) != "" {
        cmd = exec.Command(wtPath, "-d", absPath, psExe, "-NoExit", "-Command", terminalBannerCmd)
    } else {
        cmd = exec.Command(psExe, "-NoExit", "-Command", terminalBannerCmd)
        cmd.Dir = absPath
        cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsoleFlag}
    }

    cmd.Env = BuildToolEnv(os.Environ(), phpDir, mysqlBinDir, composerDir)
    if err := cmd.Start(); err != nil {
        return fmt.Errorf("gagal membuka terminal proyek: %w", err)
    }
    go func() { _ = cmd.Wait() }()
    return nil
}

// ResolveVSCodeExecutable mencari executable VS Code dari PATH maupun lokasi instalasi standar Windows.
func ResolveVSCodeExecutable(
    lookPath func(string) (string, error),
    getenv func(string) string,
    fileExists func(string) bool,
) (string, error) {
    if lookPath == nil {
        lookPath = exec.LookPath
    }
    if getenv == nil {
        getenv = os.Getenv
    }
    if fileExists == nil {
        fileExists = isRegularFile
    }

    if p, err := lookPath("code"); err == nil && strings.TrimSpace(p) != "" {
        cleaned := filepath.Clean(strings.TrimSpace(p))
        ext := strings.ToLower(filepath.Ext(cleaned))
        if (ext == ".cmd" || ext == ".bat") && strings.EqualFold(filepath.Base(filepath.Dir(cleaned)), "bin") {
            sibling := filepath.Join(filepath.Dir(filepath.Dir(cleaned)), "Code.exe")
            if fileExists(sibling) {
                return sibling, nil
            }
        }
        return cleaned, nil
    }

    if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
        candidate := filepath.Join(localAppData, "Programs", "Microsoft VS Code", "Code.exe")
        if fileExists(candidate) {
            return candidate, nil
        }
    }

    if programFiles := strings.TrimSpace(getenv("ProgramFiles")); programFiles != "" {
        candidate := filepath.Join(programFiles, "Microsoft VS Code", "Code.exe")
        if fileExists(candidate) {
            return candidate, nil
        }
    }

    return "", errors.New("VS Code tidak ditemukan di PATH maupun folder instalasi standar Windows; pastikan VS Code sudah terpasang.")
}

// OpenProjectInVSCode membuka folder proyek di VS Code dengan environment tool HavenAMP aktif.
func OpenProjectInVSCode(projectPath, phpDir, mysqlBinDir, composerDir string) error {
    absPath, err := validateExistingDir(projectPath)
    if err != nil {
        return err
    }

    exePath, err := ResolveVSCodeExecutable(exec.LookPath, os.Getenv, isRegularFile)
    if err != nil {
        return err
    }

    cmd := exec.Command(exePath, absPath)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: core.CreateNoWindowFlag,
    }
    cmd.Env = BuildToolEnv(os.Environ(), phpDir, mysqlBinDir, composerDir)
    if err := cmd.Start(); err != nil {
        return fmt.Errorf("gagal membuka VS Code: %w", err)
    }
    go func() { _ = cmd.Wait() }()
    return nil
}

func validateExistingDir(projectPath string) (string, error) {
    trimmed := strings.TrimSpace(projectPath)
    if trimmed == "" {
        return "", errors.New("path proyek tidak boleh kosong")
    }
    absPath, err := filepath.Abs(trimmed)
    if err != nil {
        return "", fmt.Errorf("gagal menyelesaikan path proyek %q: %w", projectPath, err)
    }
    cleaned := filepath.Clean(absPath)
    info, err := os.Stat(cleaned)
    if err != nil {
        return "", fmt.Errorf("direktori proyek tidak ditemukan (%s): %w", cleaned, err)
    }
    if !info.IsDir() {
        return "", fmt.Errorf("path proyek bukan direktori: %s", cleaned)
    }
    return cleaned, nil
}

func isRegularFile(path string) bool {
    info, err := os.Stat(path)
    return err == nil && !info.IsDir()
}
