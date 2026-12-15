//go:build windows

package main

import (
    "os"
    "path/filepath"
    "testing"

    "havenamp/internal/vhost"
)

func TestRunRejectsCustomHostsFileWhenElevated(t *testing.T) {
    orig := isProcessElevated
    t.Cleanup(func() { isProcessElevated = orig })
    isProcessElevated = func() bool { return true }

    tmp := t.TempDir()
    domainsFile := filepath.Join(tmp, "domains.txt")
    if err := os.WriteFile(domainsFile, []byte("app.test\n"), 0o644); err != nil {
        t.Fatalf("gagal menulis domains.txt: %v", err)
    }

    customHosts := filepath.Join(tmp, "hosts")
    if err := run("sync", domainsFile, customHosts, "", "", "", true); err == nil {
        t.Fatalf("run seharusnya menolak -hosts-file kustom saat proses berelevasi")
    }

    if !isDefaultWindowsHostsPath(vhost.DefaultWindowsHostsPath) {
        t.Fatalf("isDefaultWindowsHostsPath seharusnya menerima DefaultWindowsHostsPath")
    }
    if isDefaultWindowsHostsPath(customHosts) {
        t.Fatalf("isDefaultWindowsHostsPath seharusnya menolak path kustom")
    }
}

func TestRunHardenACLAllowlistValidation(t *testing.T) {
    tmp := t.TempDir()
    badNamedDir := filepath.Join(tmp, "not-runtime")
    if err := os.MkdirAll(badNamedDir, 0o755); err != nil {
        t.Fatalf("MkdirAll badNamedDir: %v", err)
    }

    for _, badRoot := range []string{
        "",
        "   ",
        "runtime",
        `\\127.0.0.1\c$\runtime`,
        `//127.0.0.1/c$/runtime`,
        `C:\`,
        `C:\Windows\runtime`,
        badNamedDir,
        filepath.Join(tmp, "missing", "runtime"),
    } {
        if err := run("harden-acl", "", "", "", "", badRoot, true); err == nil {
            t.Fatalf("run(harden-acl, %q) seharusnya ditolak", badRoot)
        }
    }

    validRuntime := filepath.Join(tmp, "runtime")
    configDir := filepath.Join(validRuntime, "config")
    if err := os.MkdirAll(configDir, 0o755); err != nil {
        t.Fatalf("MkdirAll configDir: %v", err)
    }
    if err := run("harden-acl", "", "", "", "", validRuntime, true); err != nil {
        t.Fatalf("run(harden-acl) pada direktori runtime valid gagal: %v", err)
    }
}
