//go:build windows

package core

import (
	"os"
	"path/filepath"
	"strings"
)

func windowsSystemRoot() string {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Clean(root)
}

// WindowsExe mengembalikan path absolut ke executable di bawah %SystemRoot%.
func WindowsExe(name string) string {
	return filepath.Join(windowsSystemRoot(), name)
}

// System32Exe mengembalikan path absolut ke executable di bawah %SystemRoot%\System32.
func System32Exe(name string) string {
	return filepath.Join(windowsSystemRoot(), "System32", name)
}

// WindowsPowerShellExe mengembalikan path absolut ke powershell.exe bawaan Windows.
func WindowsPowerShellExe() string {
	return filepath.Join(windowsSystemRoot(), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}
