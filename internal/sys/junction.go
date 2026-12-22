//go:build windows

package sys

import (
    "context"
    "errors"
    "fmt"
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
    currentLinkName           = "current"
    fileAttributeReparsePoint = 0x0400
    junctionCmdTimeout        = 10 * time.Second
    cmdShellMetachars         = "&|^%()\"<>!;\r\n\x00"
)

var (
    validVersionFolderPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
    runMklinkJunction         = createJunctionCmd
)

// PHPVersion merepresentasikan satu folder versi PHP yang terdeteksi di runtime/bin/php.
type PHPVersion struct {
    Name   string `json:"name"`
    Path   string `json:"path"`
    HasCGI bool   `json:"hasCgi"`
    HasCLI bool   `json:"hasCli"`
    Active bool   `json:"active"`
}

// ListPHPVersions memindai seluruh folder versi PHP di bawah phpBaseDir (mengabaikan junction current)
// dan menandai versi yang sedang aktif ditunjuk oleh current.
func ListPHPVersions(phpBaseDir string) ([]PHPVersion, error) {
    if strings.TrimSpace(phpBaseDir) == "" {
        return nil, errors.New("path direktori PHP tidak boleh kosong")
    }

    absBase, err := filepath.Abs(phpBaseDir)
    if err != nil {
        return nil, fmt.Errorf("gagal menyelesaikan path direktori PHP: %w", err)
    }

    entries, err := os.ReadDir(absBase)
    if err != nil {
        if errors.Is(err, os.ErrNotExist) {
            return []PHPVersion{}, nil
        }
        return nil, fmt.Errorf("gagal membaca direktori PHP %s: %w", absBase, err)
    }

    activeTarget, _ := ReadJunctionTarget(filepath.Join(absBase, currentLinkName))
    activeKey := strings.ToLower(filepath.Clean(activeTarget))

    versions := make([]PHPVersion, 0, len(entries))
    for _, entry := range entries {
        if !entry.IsDir() || strings.EqualFold(entry.Name(), currentLinkName) {
            continue
        }

        versionPath := filepath.Join(absBase, entry.Name())
        hasCGI := core.FileExists(filepath.Join(versionPath, "php-cgi.exe"))
        hasCLI := core.FileExists(filepath.Join(versionPath, "php.exe"))
        if !hasCGI && !hasCLI {
            continue
        }

        isActive := activeTarget != "" && strings.ToLower(filepath.Clean(versionPath)) == activeKey
        versions = append(versions, PHPVersion{
            Name:   entry.Name(),
            Path:   versionPath,
            HasCGI: hasCGI,
            HasCLI: hasCLI,
            Active: isActive,
        })
    }

    // Urutkan menurun agar versi terbaru berada paling atas.
    sort.Slice(versions, func(i, j int) bool {
        return strings.ToLower(versions[i].Name) > strings.ToLower(versions[j].Name)
    })

    return versions, nil
}

// SwitchPHPVersion mengarahkan Directory Junction bin/php/current ke folder versionName
// tanpa memerlukan hak Administrator dan tanpa menghapus isi folder versi PHP lama.
func SwitchPHPVersion(phpBaseDir string, versionName string) (string, error) {
    if err := validateVersionFolderName(versionName); err != nil {
        return "", err
    }

    absBase, err := filepath.Abs(phpBaseDir)
    if err != nil {
        return "", fmt.Errorf("gagal menyelesaikan path absolut PHP: %w", err)
    }

    targetPath := filepath.Join(absBase, versionName)
    info, err := os.Stat(targetPath)
    if err != nil {
        return "", fmt.Errorf("folder versi PHP %q tidak ditemukan di %s: %w", versionName, targetPath, err)
    }
    if !info.IsDir() {
        return "", fmt.Errorf("path versi PHP %s bukan direktori", targetPath)
    }
    if !core.FileExists(filepath.Join(targetPath, "php-cgi.exe")) {
        return "", fmt.Errorf("php-cgi.exe tidak ditemukan di folder versi %q (pastikan paket PHP NTS)", versionName)
    }

    linkPath := filepath.Join(absBase, currentLinkName)
    if err := CreateOrReplaceJunction(linkPath, targetPath); err != nil {
        return "", err
    }

    return targetPath, nil
}

// CreateOrReplaceJunction membuat atau mengganti Directory Junction NTFS di linkPath
// menuju targetPath. Jika linkPath berupa folder biasa (bukan junction), fungsi menolak
// menghapusnya demi melindungi file pengguna.
func CreateOrReplaceJunction(linkPath string, targetPath string) error {
    absLink, err := filepath.Abs(linkPath)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path junction: %w", err)
    }
    absTarget, err := filepath.Abs(targetPath)
    if err != nil {
        return fmt.Errorf("gagal menyelesaikan path target junction: %w", err)
    }

    if err := validateJunctionPath(absLink); err != nil {
        return fmt.Errorf("path junction tidak aman: %w", err)
    }
    if err := validateJunctionPath(absTarget); err != nil {
        return fmt.Errorf("path target junction tidak aman: %w", err)
    }

    var prevTarget string
    if _, statErr := os.Lstat(absLink); statErr == nil {
        reparse, attrErr := isReparsePoint(absLink)
        if attrErr != nil {
            return fmt.Errorf("gagal memeriksa atribut %s: %w", absLink, attrErr)
        }
        if !reparse {
            return fmt.Errorf("%s adalah folder biasa, bukan Directory Junction; pindahkan atau hapus manual terlebih dahulu", absLink)
        }

        prevTarget, _ = ReadJunctionTarget(absLink)

        // os.Remove memanggil RemoveDirectoryW pada junction Windows tanpa menyentuh isi folder target.
        if err := os.Remove(absLink); err != nil {
            return fmt.Errorf("gagal melepas junction lama %s: %w", absLink, err)
        }
    } else if !errors.Is(statErr, os.ErrNotExist) {
        return fmt.Errorf("gagal memeriksa path junction %s: %w", absLink, statErr)
    }

    if err := runMklinkJunction(absLink, absTarget); err != nil {
        if prevTarget != "" {
            if rbErr := runMklinkJunction(absLink, prevTarget); rbErr != nil {
                return fmt.Errorf("%w (rollback junction lama ke %s juga gagal: %v)", err, prevTarget, rbErr)
            }
        }
        return err
    }

    return nil
}

func createJunctionCmd(absLink, absTarget string) error {
    ctx, cancel := context.WithTimeout(context.Background(), junctionCmdTimeout)
    defer cancel()

    cmd := exec.CommandContext(ctx, core.System32Exe("cmd.exe"), "/C", "mklink", "/J", absLink, absTarget)
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: core.CreateNoWindowFlag,
    }

    output, err := cmd.CombinedOutput()
    if err != nil {
        return fmt.Errorf("gagal membuat Directory Junction %s -> %s (%s): %w", absLink, absTarget, strings.TrimSpace(string(output)), err)
    }
    return nil
}

func validateJunctionPath(path string) error {
    if strings.TrimSpace(path) == "" {
        return errors.New("path tidak boleh kosong")
    }
    if strings.ContainsAny(path, cmdShellMetachars) {
        return fmt.Errorf("path %q mengandung metakarakter shell tidak diizinkan", path)
    }
    return nil
}

// ReadJunctionTarget mengembalikan direktori tujuan dari sebuah Directory Junction.
func ReadJunctionTarget(linkPath string) (string, error) {
    reparse, err := isReparsePoint(linkPath)
    if err != nil {
        return "", err
    }
    if !reparse {
        return "", fmt.Errorf("%s bukan Directory Junction", linkPath)
    }

    rawTarget, err := os.Readlink(linkPath)
    if err != nil {
        return "", fmt.Errorf("gagal membaca target junction %s: %w", linkPath, err)
    }

    cleaned := strings.TrimPrefix(rawTarget, `\??\`)
    cleaned = strings.TrimPrefix(cleaned, `\\?\`)
    return filepath.Clean(cleaned), nil
}

func isReparsePoint(path string) (bool, error) {
    ptr, err := syscall.UTF16PtrFromString(path)
    if err != nil {
        return false, err
    }
    attrs, err := syscall.GetFileAttributes(ptr)
    if err != nil {
        return false, err
    }
    return attrs&fileAttributeReparsePoint != 0, nil
}

func validateVersionFolderName(name string) error {
    trimmed := strings.TrimSpace(name)
    if trimmed == "" {
        return errors.New("nama versi PHP tidak boleh kosong")
    }
    if name != trimmed || !validVersionFolderPattern.MatchString(name) {
        return fmt.Errorf("nama versi PHP %q mengandung karakter tidak diizinkan", name)
    }
    if strings.EqualFold(trimmed, currentLinkName) || trimmed == "." || trimmed == ".." {
        return fmt.Errorf("nama versi PHP %q tidak valid", name)
    }
    return nil
}