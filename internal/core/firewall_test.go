//go:build windows

package core

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

type fakeFileInfo struct {
	name string
	mode os.FileMode
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 128 }
func (f fakeFileInfo) Mode() os.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfo) Sys() any           { return nil }

func createStubNginxExe(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bin", "nginx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	exe := filepath.Join(dir, "nginx.exe")
	if err := os.WriteFile(exe, []byte("stub"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return exe
}

func TestValidateFirewallNginxPath(t *testing.T) {
	exe := createStubNginxExe(t)
	got, err := ValidateFirewallNginxPath(exe, os.Stat)
	if err != nil {
		t.Fatalf("ValidateFirewallNginxPath valid error = %v", err)
	}
	if got != filepath.Clean(exe) {
		t.Fatalf("got %q, want %q", got, filepath.Clean(exe))
	}

	dirPath := filepath.Join(t.TempDir(), "nginx.exe")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatalf("MkdirAll dirPath: %v", err)
	}
	wrongExe := filepath.Join(t.TempDir(), "cmd.exe")
	if err := os.WriteFile(wrongExe, []byte("stub"), 0o644); err != nil {
		t.Fatalf("WriteFile wrongExe: %v", err)
	}

	invalid := []string{
		"",
		`nginx.exe`,
		`relative\nginx.exe`,
		`\\server\share\nginx.exe`,
		`//server/share/nginx.exe`,
		wrongExe,
		dirPath,
		`C:\bad'path\nginx.exe`,
		`C:\bad"path\nginx.exe`,
		"C:\\bad`path\\nginx.exe",
		`C:\bad$path\nginx.exe`,
		`C:\bad;path\nginx.exe`,
		`C:\bad|path\nginx.exe`,
		`C:\bad&path\nginx.exe`,
		`C:\bad<path\nginx.exe`,
		`C:\bad>path\nginx.exe`,
		"C:\\bad\npath\\nginx.exe",
		" " + exe,
	}
	for _, tc := range invalid {
		if _, err := ValidateFirewallNginxPath(tc, os.Stat); err == nil {
			t.Fatalf("ValidateFirewallNginxPath(%q) should fail", tc)
		}
	}

	if _, err := ValidateFirewallNginxPath(exe, func(string) (os.FileInfo, error) {
		return fakeFileInfo{name: "nginx.exe", mode: os.ModeSymlink}, nil
	}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("ValidateFirewallNginxPath should reject symlink, got err=%v", err)
	}
}

func TestBuildEnableAndDisableLANFirewallScripts(t *testing.T) {
	exe := createStubNginxExe(t)

	if _, err := BuildEnableLANFirewallScript(exe, 0, 443); err == nil {
		t.Fatalf("port 0 should fail")
	}
	if _, err := BuildEnableLANFirewallScript(exe, 80, 65536); err == nil {
		t.Fatalf("port 65536 should fail")
	}
	if _, err := BuildEnableLANFirewallScript(exe, 8080, 8080); err == nil {
		t.Fatalf("equal HTTP/HTTPS ports should fail")
	}

	enableScript, err := BuildEnableLANFirewallScript(exe, 8080, 8443)
	if err != nil {
		t.Fatalf("BuildEnableLANFirewallScript error = %v", err)
	}
	for _, want := range []string{
		LANFirewallRuleHTTP,
		LANFirewallRuleHTTPS,
		"profile=private",
		"dir=in",
		"action=allow",
		"protocol=TCP",
		"localport=8080",
		"localport=8443",
		"program='" + exe + "'",
		"try {",
		"} catch {",
		"throw",
	} {
		if !strings.Contains(enableScript, want) {
			t.Fatalf("enable script missing %q:\n%s", want, enableScript)
		}
	}
	if strings.Count(enableScript, "delete rule name='"+LANFirewallRuleHTTP+"'") < 2 ||
		strings.Count(enableScript, "delete rule name='"+LANFirewallRuleHTTPS+"'") < 2 {
		t.Fatalf("enable script must delete both rules in catch rollback:\n%s", enableScript)
	}
	for _, forbidden := range []string{"profile=any", "profile=public", "profile=domain"} {
		if strings.Contains(strings.ToLower(enableScript), forbidden) {
			t.Fatalf("enable script must not contain %q:\n%s", forbidden, enableScript)
		}
	}

	inspectScript := BuildInspectLANFirewallScript()
	if !strings.Contains(inspectScript, "-contains") || strings.Contains(inspectScript, "-ccontains") {
		t.Fatalf("inspect script should use case-insensitive -contains:\n%s", inspectScript)
	}

	disableScript := BuildDisableLANFirewallScript()
	for _, want := range []string{LANFirewallRuleHTTP, LANFirewallRuleHTTPS, "delete rule", "HNetCfg.FwPolicy2", "-contains", "exit 1", "exit 0"} {
		if !strings.Contains(disableScript, want) {
			t.Fatalf("disable script missing %q:\n%s", want, disableScript)
		}
	}
}

func TestEncodePowerShellUTF16LERoundTrip(t *testing.T) {
	script := "Write-Output 'Halo HavenAMP'"
	encoded := EncodePowerShellUTF16LE(script)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("base64 decode error: %v", err)
	}
	if len(raw)%2 != 0 {
		t.Fatalf("UTF-16LE byte length must be even, got %d", len(raw))
	}
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	decoded := string(utf16.Decode(u16))
	if decoded != script {
		t.Fatalf("decoded = %q, want %q", decoded, script)
	}
}

func TestParseLANFirewallStatusJSON(t *testing.T) {
	exe := `C:\HavenAMP\runtime\bin\nginx\nginx.exe`

	t.Run("both rules match private profile strictly", func(t *testing.T) {
		raw := `[
			{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"80","ApplicationName":"c:\\havenamp\\runtime\\bin\\nginx\\nginx.exe"},
			{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}
		]`
		st, err := ParseLANFirewallStatusJSON(raw, exe, 80, 443)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Enabled || !st.HTTPMatched || !st.HTTPSMatched {
			t.Fatalf("expected enabled=true with both matched, got %+v", st)
		}
	})

	t.Run("case-insensitive rule name matching", func(t *testing.T) {
		raw := `[
			{"Name":"havenamp-nginx-lan-http","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"},
			{"Name":"HAVENAMP-NGINX-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}
		]`
		st, err := ParseLANFirewallStatusJSON(raw, exe, 80, 443)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Enabled || !st.HTTPMatched || !st.HTTPSMatched {
			t.Fatalf("expected case-insensitive match to enable both rules, got %+v", st)
		}
	})

	rejectCases := []struct {
		name string
		raw  string
	}{
		{"empty array", `[]`},
		{"single object only http", `{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}`},
		{"public profile rejected", `[{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":4,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"},{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}]`},
		{"private plus public rejected", `[{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":6,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"},{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}]`},
		{"any profile rejected", `[{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":2147483647,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"},{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}]`},
		{"wrong port rejected", `[{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"8080","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"},{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}]`},
		{"wrong exe rejected", `[{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\Other\\nginx.exe"},{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}]`},
		{"disabled rule rejected", `[{"Name":"HavenAMP-Nginx-LAN-HTTP","Enabled":false,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"80","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"},{"Name":"HavenAMP-Nginx-LAN-HTTPS","Enabled":true,"Direction":1,"Action":1,"Profiles":2,"Protocol":6,"LocalPorts":"443","ApplicationName":"C:\\HavenAMP\\runtime\\bin\\nginx\\nginx.exe"}]`},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := ParseLANFirewallStatusJSON(tc.raw, exe, 80, 443)
			if err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if st.Enabled {
				t.Fatalf("expected enabled=false for %s, got %+v", tc.name, st)
			}
			if st.Message == "" {
				t.Fatalf("expected informative message for %s", tc.name)
			}
		})
	}

	if _, err := ParseLANFirewallStatusJSON("not-json", exe, 80, 443); err == nil {
		t.Fatalf("malformed JSON should return error")
	}
}

func TestExportedFirewallFunctionsViaStubs(t *testing.T) {
	exe := createStubNginxExe(t)

	prevInspect := runInspectFirewallScriptFn
	prevElevated := runElevatedFirewallScriptFn
	t.Cleanup(func() {
		runInspectFirewallScriptFn = prevInspect
		runElevatedFirewallScriptFn = prevElevated
	})

	runInspectFirewallScriptFn = func(ctx context.Context, script string) (string, error) {
		if !strings.Contains(script, "HNetCfg.FwPolicy2") {
			t.Fatalf("unexpected inspect script: %s", script)
		}
		return `[]`, nil
	}
	st, err := InspectLANFirewallStatus(context.Background(), exe, 80, 443)
	if err != nil {
		t.Fatalf("InspectLANFirewallStatus error: %v", err)
	}
	if st.Enabled {
		t.Fatalf("expected Enabled=false for empty rule list")
	}

	var captured string
	runElevatedFirewallScriptFn = func(ctx context.Context, script string) error {
		captured = script
		return nil
	}
	if err := EnableLANFirewallRules(context.Background(), exe, 80, 443); err != nil {
		t.Fatalf("EnableLANFirewallRules error: %v", err)
	}
	if !strings.Contains(captured, "profile=private") {
		t.Fatalf("EnableLANFirewallRules did not pass private profile script: %s", captured)
	}

	if err := DisableLANFirewallRules(context.Background()); err != nil {
		t.Fatalf("DisableLANFirewallRules error: %v", err)
	}
	if !strings.Contains(captured, "delete rule") {
		t.Fatalf("DisableLANFirewallRules did not pass delete rule script: %s", captured)
	}

	runElevatedFirewallScriptFn = func(ctx context.Context, script string) error {
		return ErrFirewallUACCancelled
	}
	if err := EnableLANFirewallRules(context.Background(), exe, 80, 443); !errors.Is(err, ErrFirewallUACCancelled) {
		t.Fatalf("expected ErrFirewallUACCancelled, got %v", err)
	}
}

func TestMapWin32UACErrorMapsErrorCancelled(t *testing.T) {
	for _, errCase := range []error{
		syscall.Errno(1223),
		windows.ERROR_CANCELLED,
		fmt.Errorf("dibungkus: %w", syscall.Errno(1223)),
	} {
		if got := mapWin32UACError(errCase); !errors.Is(got, ErrUACCancelled) {
			t.Fatalf("error %v seharusnya dipetakan menjadi ErrUACCancelled, dapat %v", errCase, got)
		}
	}

	if got := mapWin32UACError(windows.ERROR_FILE_NOT_FOUND); errors.Is(got, ErrUACCancelled) {
		t.Fatalf("ERROR_FILE_NOT_FOUND tidak boleh dipetakan menjadi ErrUACCancelled")
	}
}

func TestWaitProcessHandleExitCodeAndCancel(t *testing.T) {
	openHandle := func(cmd *exec.Cmd) windows.Handle {
		t.Helper()
		if err := cmd.Start(); err != nil {
			t.Fatalf("gagal menjalankan proses uji: %v", err)
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("OpenProcess gagal: %v", err)
		}
		return h
	}

	okCmd := exec.Command("cmd.exe", "/c", "exit", "0")
	okHandle := openHandle(okCmd)
	err := waitProcessHandle(context.Background(), okHandle, "uji")
	_ = windows.CloseHandle(okHandle)
	_ = okCmd.Wait()
	if err != nil {
		t.Fatalf("waitProcessHandle untuk exit 0 seharusnya nil, dapat %v", err)
	}

	failCmd := exec.Command("cmd.exe", "/c", "exit", "7")
	failHandle := openHandle(failCmd)
	err = waitProcessHandle(context.Background(), failHandle, "uji")
	_ = windows.CloseHandle(failHandle)
	_ = failCmd.Wait()
	if err == nil || !strings.Contains(err.Error(), "exit code 7") {
		t.Fatalf("waitProcessHandle untuk exit 7 tidak sesuai: %v", err)
	}

	slowCmd := exec.Command("ping.exe", "-n", "10", "127.0.0.1")
	slowHandle := openHandle(slowCmd)
	t.Cleanup(func() {
		_ = windows.CloseHandle(slowHandle)
		if slowCmd.Process != nil {
			_ = slowCmd.Process.Kill()
		}
		_ = slowCmd.Wait()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	err = waitProcessHandle(ctx, slowHandle, "uji")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitProcessHandle timeout seharusnya mengembalikan DeadlineExceeded, dapat %v", err)
	}
}
