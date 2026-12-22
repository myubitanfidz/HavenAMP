//go:build windows

package drivers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"havenamp/internal/core"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDetectDevServerPreset(t *testing.T) {
	t.Run("node package managers and script precedence", func(t *testing.T) {
		cases := []struct {
			name      string
			lockfile  string
			pkgJSON   string
			wantPM    string
			wantArg   string
			wantLabel string
		}{
			{
				name:      "npm prefers dev over start",
				pkgJSON:   `{"scripts":{"dev":"vite","start":"node server.js"}}`,
				wantPM:    "npm",
				wantArg:   "dev",
				wantLabel: "npm run dev",
			},
			{
				name:      "pnpm falls back to start when dev is blank",
				lockfile:  "pnpm-lock.yaml",
				pkgJSON:   `{"scripts":{"dev":"   ","start":"next start"}}`,
				wantPM:    "pnpm",
				wantArg:   "start",
				wantLabel: "pnpm run start",
			},
			{
				name:      "yarn detected from yarn.lock",
				lockfile:  "yarn.lock",
				pkgJSON:   `{"scripts":{"dev":"nuxt dev"}}`,
				wantPM:    "yarn",
				wantArg:   "dev",
				wantLabel: "yarn run dev",
			},
			{
				name:      "bun detected from bun.lock",
				lockfile:  "bun.lock",
				pkgJSON:   `{"scripts":{"dev":"bun --hot src/index.ts"}}`,
				wantPM:    "bun",
				wantArg:   "dev",
				wantLabel: "bun run dev",
			},
			{
				name:      "bun detected from bun.lockb",
				lockfile:  "bun.lockb",
				pkgJSON:   `{"scripts":{"start":"bun src/index.ts"}}`,
				wantPM:    "bun",
				wantArg:   "start",
				wantLabel: "bun run start",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				writeTestFile(t, filepath.Join(dir, "package.json"), tc.pkgJSON)
				if tc.lockfile != "" {
					writeTestFile(t, filepath.Join(dir, tc.lockfile), "lock")
				}
				got := DetectDevServerPreset(dir, 5173)
				if !got.Supported || got.Runtime != "node" || got.BinaryName != tc.wantPM || got.CommandLabel != tc.wantLabel {
					t.Fatalf("unexpected preset: %+v", got)
				}
				if !reflect.DeepEqual(got.Args, []string{"run", tc.wantArg}) {
					t.Fatalf("args = %v, want [run %s]", got.Args, tc.wantArg)
				}
			})
		}
	})

	t.Run("package.json without dev or start is unsupported", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"build":"vite build"}}`)
		got := DetectDevServerPreset(dir, 3000)
		if got.Supported || got.Reason == "" {
			t.Fatalf("expected unsupported with reason, got %+v", got)
		}
	})

	t.Run("invalid and oversized package.json are rejected gracefully", func(t *testing.T) {
		badDir := t.TempDir()
		writeTestFile(t, filepath.Join(badDir, "package.json"), `{invalid`)
		if got := DetectDevServerPreset(badDir, 3000); got.Supported || got.Reason == "" {
			t.Fatalf("expected unsupported for invalid json, got %+v", got)
		}

		bigDir := t.TempDir()
		big := bytes.Repeat([]byte("a"), devServerMaxMetaBytes+10)
		if err := os.WriteFile(filepath.Join(bigDir, "package.json"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := DetectDevServerPreset(bigDir, 3000); got.Supported || got.Reason == "" {
			t.Fatalf("expected unsupported for oversized package.json, got %+v", got)
		}
	})

	t.Run("go requires both go.mod and main.go", func(t *testing.T) {
		onlyMod := t.TempDir()
		writeTestFile(t, filepath.Join(onlyMod, "go.mod"), "module example.test/app\n")
		if got := DetectDevServerPreset(onlyMod, 8080); got.Supported {
			t.Fatalf("go.mod without main.go must be unsupported, got %+v", got)
		}

		fullGo := t.TempDir()
		writeTestFile(t, filepath.Join(fullGo, "go.mod"), "module example.test/app\n")
		writeTestFile(t, filepath.Join(fullGo, "main.go"), "package main\nfunc main() {}\n")
		got := DetectDevServerPreset(fullGo, 8080)
		if !got.Supported || got.Runtime != "go" || got.BinaryName != "go" || got.CommandLabel != "go run ." {
			t.Fatalf("unexpected go preset: %+v", got)
		}
		if !reflect.DeepEqual(got.Args, []string{"run", "."}) {
			t.Fatalf("go args = %v, want [run .]", got.Args)
		}
	})

	t.Run("django venv preference and port fallback", func(t *testing.T) {
		venvDir := t.TempDir()
		writeTestFile(t, filepath.Join(venvDir, "manage.py"), "# django")
		venvPy := filepath.Join(venvDir, "venv", "Scripts", "python.exe")
		dotVenvPy := filepath.Join(venvDir, ".venv", "Scripts", "python.exe")
		writeTestFile(t, venvPy, "py")
		writeTestFile(t, dotVenvPy, "py")
		got := DetectDevServerPreset(venvDir, 8010)
		if !got.Supported || got.Runtime != "python" || got.BinaryPath != venvPy || got.BinaryName != "" {
			t.Fatalf("expected venv python preference, got %+v", got)
		}
		if !reflect.DeepEqual(got.Args, []string{"manage.py", "runserver", "127.0.0.1:8010"}) {
			t.Fatalf("django args = %v", got.Args)
		}

		dotVenvDir := t.TempDir()
		writeTestFile(t, filepath.Join(dotVenvDir, "manage.py"), "# django")
		dotPy := filepath.Join(dotVenvDir, ".venv", "Scripts", "python.exe")
		writeTestFile(t, dotPy, "py")
		got = DetectDevServerPreset(dotVenvDir, 0)
		if !got.Supported || got.BinaryPath != dotPy {
			t.Fatalf("expected .venv python, got %+v", got)
		}
		if !reflect.DeepEqual(got.Args, []string{"manage.py", "runserver", "127.0.0.1:8000"}) {
			t.Fatalf("expected default port 8000, got %v", got.Args)
		}

		pathDir := t.TempDir()
		writeTestFile(t, filepath.Join(pathDir, "manage.py"), "# django")
		got = DetectDevServerPreset(pathDir, 70000)
		if !got.Supported || got.BinaryPath != "" || got.BinaryName != "python.exe" {
			t.Fatalf("expected PATH python fallback, got %+v", got)
		}
		if !reflect.DeepEqual(got.Args, []string{"manage.py", "runserver", "127.0.0.1:8000"}) {
			t.Fatalf("expected default port 8000 for out-of-range port, got %v", got.Args)
		}
	})

	t.Run("unsupported and invalid directories", func(t *testing.T) {
		empty := t.TempDir()
		if got := DetectDevServerPreset(empty, 3000); got.Supported || got.Reason == "" {
			t.Fatalf("expected unsupported for empty dir, got %+v", got)
		}
		for _, bad := range []string{"", "   ", empty + "\n", filepath.Join(empty, "missing")} {
			if got := DetectDevServerPreset(bad, 3000); got.Supported || got.Reason == "" {
				t.Fatalf("expected unsupported for %q, got %+v", bad, got)
			}
		}
	})
}

func TestBuildDevServerEnv(t *testing.T) {
	base := []string{"FOO=bar", "browser=chrome", "Port=9999", "KEEP=1"}
	got := BuildDevServerEnv(base, 5173)
	want := []string{"FOO=bar", "KEEP=1", "BROWSER=none", "PORT=5173"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildDevServerEnv(5173) = %v, want %v", got, want)
	}
	if base[1] != "browser=chrome" || base[2] != "Port=9999" {
		t.Fatalf("BuildDevServerEnv mutated input slice: %v", base)
	}

	gotZero := BuildDevServerEnv(base, 0)
	wantZero := []string{"FOO=bar", "Port=9999", "KEEP=1", "BROWSER=none"}
	if !reflect.DeepEqual(gotZero, wantZero) {
		t.Fatalf("BuildDevServerEnv(0) = %v, want %v", gotZero, wantZero)
	}
}

func TestValidateSafeCmdScriptPathAndBuildCommand(t *testing.T) {
	for _, bad := range []string{
		"",
		"   ",
		`C:\tools\npm"evil.cmd`,
		`C:\tools\%PATH%\npm.cmd`,
		"C:\\tools\\npm\r.cmd",
		"C:\\tools\\npm\n.cmd",
		"C:\\tools\\npm\x00.cmd",
	} {
		if err := ValidateSafeCmdScriptPath(bad); err == nil {
			t.Errorf("ValidateSafeCmdScriptPath(%q) expected error", bad)
		}
	}
	if err := ValidateSafeCmdScriptPath(`C:\Program Files\nodejs\npm.cmd`); err != nil {
		t.Fatalf("unexpected error for safe path: %v", err)
	}

	dir := t.TempDir()
	env := []string{"BROWSER=none", "PORT=3000"}
	getenv := func(k string) string {
		if k == "SystemRoot" {
			return `C:\Windows`
		}
		return ""
	}

	// Native .exe runs directly without cmd.exe.
	exeCmd, err := BuildDevServerCommand(context.Background(), dir, `C:\go\bin\go.exe`, []string{"run", "."}, env, getenv)
	if err != nil {
		t.Fatalf("BuildDevServerCommand exe failed: %v", err)
	}
	if !strings.EqualFold(exeCmd.Path, `C:\go\bin\go.exe`) {
		t.Fatalf("exeCmd.Path = %q, want go.exe", exeCmd.Path)
	}
	if exeCmd.Dir != filepath.Clean(dir) || !reflect.DeepEqual(exeCmd.Env, env) {
		t.Fatalf("exeCmd Dir/Env mismatch: dir=%q env=%v", exeCmd.Dir, exeCmd.Env)
	}
	if exeCmd.SysProcAttr == nil || !exeCmd.SysProcAttr.HideWindow || exeCmd.SysProcAttr.CreationFlags != core.CreateNoWindowFlag || exeCmd.SysProcAttr.CmdLine != "" {
		t.Fatalf("exeCmd SysProcAttr mismatch: %+v", exeCmd.SysProcAttr)
	}

	// .cmd runs via System32\cmd.exe /d /v:off /s /c with SysProcAttr.CmdLine.
	cmdScript := `C:\Program Files\nodejs\npm.cmd`
	shimCmd, err := BuildDevServerCommand(context.Background(), dir, cmdScript, []string{"run", "dev"}, env, getenv)
	if err != nil {
		t.Fatalf("BuildDevServerCommand cmd failed: %v", err)
	}
	wantCmdExe := filepath.Join(`C:\Windows`, "System32", "cmd.exe")
	if !strings.EqualFold(shimCmd.Path, wantCmdExe) {
		t.Fatalf("shimCmd.Path = %q, want %q", shimCmd.Path, wantCmdExe)
	}
	wantCmdLine := `"` + wantCmdExe + `" /d /v:off /s /c ""` + cmdScript + `" run dev"`
	if shimCmd.SysProcAttr == nil || !shimCmd.SysProcAttr.HideWindow || shimCmd.SysProcAttr.CreationFlags != core.CreateNoWindowFlag || shimCmd.SysProcAttr.CmdLine != wantCmdLine {
		t.Fatalf("shimCmd.SysProcAttr mismatch: got=%+v wantCmdLine=%q", shimCmd.SysProcAttr, wantCmdLine)
	}

	// Unsafe .cmd paths and args must be rejected.
	if _, err := BuildDevServerCommand(context.Background(), dir, `C:\tools\%ENV%\npm.cmd`, []string{"run", "dev"}, env, getenv); err == nil {
		t.Fatal("expected error for %% in .cmd path")
	}
	if _, err := BuildDevServerCommand(context.Background(), dir, `C:\tools\npm"x.cmd`, []string{"run", "dev"}, env, getenv); err == nil {
		t.Fatal("expected error for quote in .cmd path")
	}
	for _, badArg := range []string{`dev"evil`, `%COMSPEC%`, "dev\n", "dev\r", "dev\x00"} {
		if _, err := BuildDevServerCommand(context.Background(), dir, cmdScript, []string{"run", badArg}, env, getenv); err == nil {
			t.Errorf("expected error for unsafe cmd arg %q", badArg)
		}
	}
	if _, err := BuildDevServerCommand(context.Background(), "", `C:\go\bin\go.exe`, nil, env, getenv); err == nil {
		t.Fatal("expected error for empty workDir")
	}
	if _, err := BuildDevServerCommand(context.Background(), dir, `-evil.exe`, nil, env, getenv); err == nil {
		t.Fatal("expected error for flag-like binary")
	}
}

func TestResolveDevServerBinary(t *testing.T) {
	dir := t.TempDir()
	npmCmd := filepath.Join(dir, "npm.cmd")
	goExe := filepath.Join(dir, "go.exe")
	pyExe := filepath.Join(dir, "python.exe")
	writeTestFile(t, npmCmd, "@echo off\r\n")
	writeTestFile(t, goExe, "bin")
	writeTestFile(t, pyExe, "bin")

	files := map[string]string{
		"npm.cmd":    npmCmd,
		"go.exe":     goExe,
		"python.exe": pyExe,
	}
	lookup := func(name string) (string, error) {
		if p, ok := files[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}

	got, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryName: "npm"}, lookup)
	if err != nil || got != npmCmd {
		t.Fatalf("resolve npm = (%q, %v), want %q", got, err, npmCmd)
	}
	got, err = ResolveDevServerBinary(ProjectDevServerPreset{BinaryName: "go"}, lookup)
	if err != nil || got != goExe {
		t.Fatalf("resolve go = (%q, %v), want %q", got, err, goExe)
	}
	got, err = ResolveDevServerBinary(ProjectDevServerPreset{BinaryName: "python.exe"}, lookup)
	if err != nil || got != pyExe {
		t.Fatalf("resolve python.exe = (%q, %v), want %q", got, err, pyExe)
	}
	got, err = ResolveDevServerBinary(ProjectDevServerPreset{BinaryPath: pyExe}, lookup)
	if err != nil || got != pyExe {
		t.Fatalf("resolve BinaryPath = (%q, %v), want %q", got, err, pyExe)
	}

	// Reject unlisted binary names.
	for _, disallowed := range []string{"cmd", "powershell", "pwsh", "bash", "sh", ""} {
		if _, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryName: disallowed}, lookup); err == nil {
			t.Errorf("expected rejection for unlisted binary %q", disallowed)
		}
	}

	// Reject unsafe .cmd path returned by lookPath.
	badLookup := func(name string) (string, error) {
		if name == "npm.cmd" {
			return filepath.Join(dir, "bad%name.cmd"), nil
		}
		return "", errors.New("not found")
	}
	if _, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryName: "npm"}, badLookup); err == nil {
		t.Fatal("expected rejection for unsafe .cmd path from lookPath")
	}

	// Reject directory as BinaryPath.
	if _, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryPath: dir}, lookup); err == nil {
		t.Fatal("expected rejection for directory BinaryPath")
	}

	// Reject relative or disallowed-extension BinaryPath and PATHEXT fallback.
	if _, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryPath: "python.exe"}, lookup); err == nil {
		t.Fatal("expected rejection for relative BinaryPath")
	}
	jsFile := filepath.Join(dir, "npm.js")
	if err := os.WriteFile(jsFile, []byte("console.log('hi')"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryPath: jsFile}, lookup); err == nil {
		t.Fatal("expected rejection for non-.exe/.cmd/.bat BinaryPath")
	}
	jsLookup := func(name string) (string, error) {
		return jsFile, nil
	}
	if _, err := ResolveDevServerBinary(ProjectDevServerPreset{BinaryName: "npm"}, jsLookup); err == nil {
		t.Fatal("expected rejection for non-allowlisted extension from lookPath")
	}

	// Reject empty/tainted SystemRoot for .cmd scripts.
	if _, err := BuildDevServerCommand(context.Background(), dir, npmCmd, []string{"run", "dev"}, nil, func(string) string { return "" }); err == nil {
		t.Fatal("expected rejection when SystemRoot is empty")
	}
	if _, err := BuildDevServerCommand(context.Background(), dir, npmCmd, []string{"run", "dev"}, nil, func(string) string { return `C:\Win%Bad` }); err == nil {
		t.Fatal("expected rejection when SystemRoot contains %")
	}

	// Accept UTF-8 BOM-prefixed package.json.
	bomDir := filepath.Join(dir, "bom-node")
	if err := os.MkdirAll(bomDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bomPkg := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"scripts":{"dev":"vite"}}`)...)
	if err := os.WriteFile(filepath.Join(bomDir, "package.json"), bomPkg, 0o644); err != nil {
		t.Fatal(err)
	}
	bomPreset := DetectDevServerPreset(bomDir, 5173)
	if !bomPreset.Supported || bomPreset.CommandLabel != "npm run dev" {
		t.Fatalf("UTF-8 BOM package.json should be detected, got %+v", bomPreset)
	}
}
