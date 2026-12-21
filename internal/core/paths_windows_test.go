//go:build windows

package core

import (
	"path/filepath"
	"testing"
)

func TestWindowsOSBinaryHelpers(t *testing.T) {
	t.Setenv("SystemRoot", `D:\WinOS\`)
	if got, want := WindowsExe("explorer.exe"), filepath.Join(`D:\WinOS`, "explorer.exe"); got != want {
		t.Fatalf("WindowsExe = %q, want %q", got, want)
	}
	if got, want := System32Exe("taskkill.exe"), filepath.Join(`D:\WinOS`, "System32", "taskkill.exe"); got != want {
		t.Fatalf("System32Exe = %q, want %q", got, want)
	}
	if got, want := WindowsPowerShellExe(), filepath.Join(`D:\WinOS`, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"); got != want {
		t.Fatalf("WindowsPowerShellExe = %q, want %q", got, want)
	}

	t.Setenv("SystemRoot", "")
	if got, want := WindowsExe("explorer.exe"), `C:\Windows\explorer.exe`; got != want {
		t.Fatalf("WindowsExe fallback = %q, want %q", got, want)
	}
	if got, want := System32Exe("rundll32.exe"), `C:\Windows\System32\rundll32.exe`; got != want {
		t.Fatalf("System32Exe fallback = %q, want %q", got, want)
	}
	if got, want := WindowsPowerShellExe(), `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`; got != want {
		t.Fatalf("WindowsPowerShellExe fallback = %q, want %q", got, want)
	}
}
