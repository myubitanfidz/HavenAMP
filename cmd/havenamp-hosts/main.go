//go:build windows

package main

import (
    "bufio"
    "context"
    "errors"
    "flag"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "syscall"
    "time"

    "golang.org/x/sys/windows"

	"havenamp/internal/ssl"
	"havenamp/internal/sys"
	"havenamp/internal/vhost"
)

const (
    createNoWindowFlag uint32 = 0x08000000
    dnsFlushTimeout           = 5 * time.Second
)

var isProcessElevated = func() bool {
    return windows.GetCurrentProcessToken().IsElevated()
}

func main() {
    action := flag.String("action", "sync", "aksi yang dijalankan (sync | trust-ca | untrust-ca | harden-acl)")
    domainsFile := flag.String("domains-file", "", "path file teks berisi daftar domain (satu per baris)")
    hostsFile := flag.String("hosts-file", vhost.DefaultWindowsHostsPath, "path target file hosts Windows")
    certFile := flag.String("cert-file", "", "path file sertifikat Root CA (.crt) untuk dipasang ke Windows Root Store")
    caName := flag.String("ca-name", ssl.RootCACommonName, "CommonName Root CA untuk penghapusan dari Windows Root Store")
    runtimeRoot := flag.String("runtime-root", "", "path direktori runtime HavenAMP untuk hardening ACL")
    skipFlush := flag.Bool("skip-flush", false, "lewati pembersihan cache DNS (untuk pengujian)")
    flag.Parse()

    if err := run(*action, *domainsFile, *hostsFile, *certFile, *caName, *runtimeRoot, *skipFlush); err != nil {
        fmt.Fprintf(os.Stderr, "havenamp-hosts error: %v\n", err)
        os.Exit(1)
    }
}

func run(action, domainsFile, hostsFile, certFile, caName, runtimeRoot string, skipFlush bool) error {
    switch action {
    case "sync":
        if strings.TrimSpace(domainsFile) == "" {
            return errors.New("flag -domains-file wajib diisi")
        }
        if isProcessElevated() && !isDefaultWindowsHostsPath(hostsFile) {
            return fmt.Errorf("flag -hosts-file tidak boleh diubah saat berelevasi; hanya %s yang diizinkan", vhost.DefaultWindowsHostsPath)
        }
        domains, err := readDomainsFile(domainsFile)
        if err != nil {
            return err
        }
        if err := vhost.SyncHostsFile(hostsFile, domains); err != nil {
            return err
        }
        if !skipFlush {
            if err := flushWindowsDNS(); err != nil {
                return fmt.Errorf("file hosts diperbarui tetapi flush DNS gagal: %w", err)
            }
        }
        return nil

    case "trust-ca":
        if strings.TrimSpace(certFile) == "" {
            return errors.New("flag -cert-file wajib diisi untuk aksi trust-ca")
        }
        return ssl.TrustCertInWindowsStore(certFile)

    case "untrust-ca":
        return ssl.UntrustCertInWindowsStore(caName)

    case "harden-acl":
        validatedRoot, err := validateHardenACLRuntimeRoot(runtimeRoot)
        if err != nil {
            return err
        }
        return sys.HardenSensitiveRuntimePaths(validatedRoot)

    default:
        return fmt.Errorf("aksi %q tidak dikenali", action)
    }
}

func validateHardenACLRuntimeRoot(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("flag -runtime-root wajib diisi untuk aksi harden-acl")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return "", fmt.Errorf("path jaringan UNC tidak diizinkan untuk harden-acl: %s", trimmed)
	}
	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("flag -runtime-root harus berupa path absolut: %s", cleaned)
	}
	if filepath.Dir(cleaned) == cleaned {
		return "", fmt.Errorf("flag -runtime-root tidak boleh berupa root drive: %s", cleaned)
	}
	if !strings.EqualFold(filepath.Base(cleaned), "runtime") {
		return "", fmt.Errorf("flag -runtime-root harus menunjuk ke direktori bernama runtime: %s", cleaned)
	}

	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	cleanSysRoot := strings.ToLower(strings.TrimRight(filepath.Clean(sysRoot), `\/`))
	lowerCleaned := strings.ToLower(cleaned)
	if lowerCleaned == cleanSysRoot || strings.HasPrefix(lowerCleaned, cleanSysRoot+`\`) {
		return "", fmt.Errorf("flag -runtime-root tidak boleh berada di dalam direktori sistem %s", sysRoot)
	}

	info, err := os.Lstat(cleaned)
	if err != nil {
		return "", fmt.Errorf("direktori runtime %s tidak dapat diakses: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("menolak harden-acl pada symlink %s", cleaned)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("target -runtime-root %s bukan direktori", cleaned)
	}
	return cleaned, nil
}

func readDomainsFile(path string) ([]string, error) {
    file, err := os.Open(path)
    if err != nil {
        return nil, fmt.Errorf("gagal membuka file daftar domain %s: %w", path, err)
    }
    defer func() {
        _ = file.Close()
    }()

    domains := make([]string, 0)
    scanner := bufio.NewScanner(file)
    for scanner.Scan() {
        line := strings.TrimSpace(scanner.Text())
        if line == "" || strings.HasPrefix(line, "#") {
            continue
        }
        domains = append(domains, line)
    }
    if err := scanner.Err(); err != nil {
        return nil, fmt.Errorf("gagal membaca file daftar domain %s: %w", path, err)
    }
    return domains, nil
}

func flushWindowsDNS() error {
    dnsapi := windows.NewLazySystemDLL("dnsapi.dll")
    proc := dnsapi.NewProc("DnsFlushResolverCache")
    if err := proc.Find(); err == nil {
        ret, _, _ := proc.Call()
        if ret != 0 {
            return nil
        }
    }

    ctx, cancel := context.WithTimeout(context.Background(), dnsFlushTimeout)
    defer cancel()

    cmd := exec.CommandContext(ctx, system32ExePath("ipconfig.exe"), "/flushdns")
    cmd.SysProcAttr = &syscall.SysProcAttr{
        HideWindow:    true,
        CreationFlags: createNoWindowFlag,
    }
    output, err := cmd.CombinedOutput()
    if err != nil {
        return fmt.Errorf("ipconfig /flushdns gagal (%s): %w", strings.TrimSpace(string(output)), err)
    }
    return nil
}

func isDefaultWindowsHostsPath(path string) bool {
    cleaned := filepath.Clean(strings.TrimSpace(path))
    expected := filepath.Clean(vhost.DefaultWindowsHostsPath)
    return strings.EqualFold(cleaned, expected)
}

func system32ExePath(name string) string {
    root := strings.TrimSpace(os.Getenv("SystemRoot"))
    if root == "" {
        root = `C:\Windows`
    }
    return filepath.Join(root, "System32", name)
}
