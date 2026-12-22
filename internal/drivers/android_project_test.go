//go:build windows

package drivers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"havenamp/internal/core"
)

func TestMobileProjectValidators(t *testing.T) {
	// Application ID validation.
	for _, good := range []string{"com.example.app", "io.haven_amp.v2.demo", "a.b"} {
		if got, err := ValidateApplicationID("  " + good + "  "); err != nil || got != good {
			t.Errorf("ValidateApplicationID(%q) = (%q, %v), want (%q, nil)", good, got, err, good)
		}
	}
	tooLongID := "com." + strings.Repeat("a", 150)
	for _, bad := range []string{"", "singleword", "1com.example.app", "com.example.-bad", "com.example.app;id", "com.example.app\n", tooLongID, "-r"} {
		if _, err := ValidateApplicationID(bad); err == nil {
			t.Errorf("ValidateApplicationID(%q) expected error", bad)
		}
	}

	// APK path validation.
	tmp := t.TempDir()
	apkFile := filepath.Join(tmp, "app-debug.APK")
	if err := os.WriteFile(apkFile, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	txtFile := filepath.Join(tmp, "app.txt")
	if err := os.WriteFile(txtFile, []byte("txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	apkDir := filepath.Join(tmp, "dir.apk")
	if err := os.MkdirAll(apkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateAPKPath(apkFile); err != nil || got != filepath.Clean(apkFile) {
		t.Fatalf("ValidateAPKPath(%q) = (%q, %v)", apkFile, got, err)
	}
	for _, bad := range []string{"", "-r", "  -s.apk", apkFile + "\n", txtFile, apkDir, filepath.Join(tmp, "missing.apk")} {
		if _, err := ValidateAPKPath(bad); err == nil {
			t.Errorf("ValidateAPKPath(%q) expected error", bad)
		}
	}

	// Bridge ports validation (non-privileged 1024..65535 only).
	gotPorts, err := ValidateBridgePorts([]int{1024, 3306, 5173, 8000})
	if err != nil || !reflect.DeepEqual(gotPorts, []int{1024, 3306, 5173, 8000}) {
		t.Fatalf("ValidateBridgePorts valid = (%v, %v)", gotPorts, err)
	}
	for _, bad := range [][]int{
		nil,
		{},
		{0},
		{80},
		{443},
		{1023},
		{65536},
		{-1},
		{8000, 8000},
		{1024, 1025, 1026, 1027, 1028, 1029, 1030, 1031, 1032},
	} {
		if _, err := ValidateBridgePorts(bad); err == nil {
			t.Errorf("ValidateBridgePorts(%v) expected error", bad)
		}
	}
}

func TestParseGradleAndManifestAndPMList(t *testing.T) {
	kts := `
	android {
		// applicationId = "com.commented.line"
		/*
		   applicationId = "com.commented.block"
		*/
		namespace = "com.example.ns"
		defaultConfig {
			val apiUrl = "https://example.test/api" // keep quotes intact
			testApplicationId = "com.example.testrunner"
			applicationIdSuffix = ".debug"
			applicationId = "com.example.ktsapp"
		}
	}`
	if got := ParseGradleApplicationID(kts); got != "com.example.ktsapp" {
		t.Fatalf("kts ParseGradleApplicationID = %q, want com.example.ktsapp", got)
	}

	groovy := `
	android {
		namespace 'com.example.groovyns'
		defaultConfig {
			testApplicationId 'com.example.groovy.test'
			applicationId 'com.example.groovyapp'
			applicationIdSuffix '.staging'
		}
	}`
	if got := ParseGradleApplicationID(groovy); got != "com.example.groovyapp" {
		t.Fatalf("groovy ParseGradleApplicationID = %q, want com.example.groovyapp", got)
	}

	nsFallback := `
	android {
		// applicationId = "com.ignored.comment"
		namespace = "com.example.onlyns"
	}`
	if got := ParseGradleApplicationID(nsFallback); got != "com.example.onlyns" {
		t.Fatalf("namespace fallback = %q, want com.example.onlyns", got)
	}

	ktsDebugSuffix := `
	android {
		defaultConfig {
			applicationId = "com.example.ktsdebug"
		}
		buildTypes {
			release {
				applicationIdSuffix = ".release"
			}
			debug {
				if (true) {
					isDebuggable = true
				}
				applicationIdSuffix = ".debug"
			}
		}
	}`
	if got := ParseGradleApplicationID(ktsDebugSuffix); got != "com.example.ktsdebug.debug" {
		t.Fatalf("kts debug suffix = %q, want com.example.ktsdebug.debug", got)
	}

	groovyDebugSuffix := `
	android {
		defaultConfig {
			applicationId 'com.example.groovydebug'
		}
		buildTypes {
			debug {
				applicationIdSuffix '.debug'
			}
			release {
				applicationIdSuffix '.release'
			}
		}
	}`
	if got := ParseGradleApplicationID(groovyDebugSuffix); got != "com.example.groovydebug.debug" {
		t.Fatalf("groovy debug suffix = %q, want com.example.groovydebug.debug", got)
	}

	releaseOnlySuffix := `
	android {
		defaultConfig {
			applicationId = "com.example.relonly"
		}
		buildTypes {
			release {
				applicationIdSuffix = ".release"
			}
			debug {
				isDebuggable = true
			}
		}
	}`
	if got := ParseGradleApplicationID(releaseOnlySuffix); got != "com.example.relonly" {
		t.Fatalf("release-only suffix = %q, want com.example.relonly", got)
	}

	invalidDebugSuffix := `
	android {
		defaultConfig {
			applicationId = "com.example.badsuffix"
		}
		buildTypes {
			getByName("debug") {
				applicationIdSuffix = ".-invalid!"
			}
		}
	}`
	if got := ParseGradleApplicationID(invalidDebugSuffix); got != "com.example.badsuffix" {
		t.Fatalf("invalid debug suffix = %q, want com.example.badsuffix", got)
	}

	manifest := `
	<?xml version="1.0" encoding="utf-8"?>
	<!-- <manifest package="com.commented.manifest"> -->
	<manifest xmlns:android="http://schemas.android.com/apk/res/android"
	    package="com.example.manifestapp">
	    <application android:label="Demo" />
	</manifest>`
	if got := ParseManifestPackage(manifest); got != "com.example.manifestapp" {
		t.Fatalf("ParseManifestPackage = %q, want com.example.manifestapp", got)
	}

	pmOut := "package:com.example.app.debug\r\npackage:com.example.app.staging\r\n"
	if IsPackageInPMList(pmOut, "com.example.app") {
		t.Fatal("expected prefix false positive rejected")
	}
	if !IsPackageInPMList(pmOut+"package:com.example.app\r\n", "com.example.app") {
		t.Fatal("expected exact package match")
	}
	if IsPackageInPMList("package:bad", "bad") {
		t.Fatal("expected invalid appID rejected")
	}
}

func TestDetectMobileProjectAndLatestAPK(t *testing.T) {
	// Android Gradle with .kts and latest debug APK by ModTime.
	gradleDir := t.TempDir()
	mustWrite := func(rel, content string, mod time.Time) string {
		full := filepath.Join(gradleDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if !mod.IsZero() {
			if err := os.Chtimes(full, mod, mod); err != nil {
				t.Fatal(err)
			}
		}
		return full
	}
	t0 := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	mustWrite("gradlew.bat", "@echo off\n", t0)
	mustWrite("app/build.gradle.kts", `android { defaultConfig { applicationId = "com.haven.gradle" } }`, t0)
	mustWrite("app/build/outputs/apk/debug/old.apk", "old", t0)
	newest := mustWrite("app/build/outputs/apk/debug/new.apk", "new", t0.Add(10*time.Second))
	// Nested dir APK must be ignored (non-recursive).
	mustWrite("app/build/outputs/apk/debug/nested/ignored.apk", "nested", t0.Add(20*time.Second))

	info := DetectMobileProject(gradleDir)
	if !info.IsMobile || info.ProjectType != "android-gradle" || !info.CanBuild || info.ApplicationID != "com.haven.gradle" {
		t.Fatalf("unexpected gradle mobile info: %+v", info)
	}
	if info.DetectedAPKPath != filepath.Clean(newest) {
		t.Fatalf("DetectedAPKPath = %q, want %q", info.DetectedAPKPath, filepath.Clean(newest))
	}

	// Flutter fallback to AndroidManifest.xml and android/app/build/outputs/apk/debug.
	flutterDir := t.TempDir()
	writeFlutter := func(rel, content string) string {
		full := filepath.Join(flutterDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}
	writeFlutter("pubspec.yaml", "name: demo\n")
	writeFlutter("android/app/src/main/AndroidManifest.xml", `<manifest package="com.haven.flutter"></manifest>`)
	flutterAPK := writeFlutter("android/app/build/outputs/apk/debug/app-debug.apk", "apk")

	fInfo := DetectMobileProject(flutterDir)
	if !fInfo.IsMobile || fInfo.ProjectType != "flutter" || !fInfo.CanBuild || fInfo.ApplicationID != "com.haven.flutter" {
		t.Fatalf("unexpected flutter mobile info: %+v", fInfo)
	}
	if fInfo.DetectedAPKPath != filepath.Clean(flutterAPK) {
		t.Fatalf("flutter DetectedAPKPath = %q, want %q", fInfo.DetectedAPKPath, filepath.Clean(flutterAPK))
	}

	// Flutter: compare ModTime across both candidate dirs and skip release/profile/androidTest APKs.
	flutterCrossDir := t.TempDir()
	writeTimed := func(root, rel, content string, mod time.Time) string {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(full, mod, mod); err != nil {
			t.Fatal(err)
		}
		return filepath.Clean(full)
	}
	writeTimed(flutterCrossDir, "build/app/outputs/flutter-apk/app-debug.apk", "old-flutter", t0)
	writeTimed(flutterCrossDir, "build/app/outputs/flutter-apk/app-release.apk", "rel", t0.Add(60*time.Second))
	writeTimed(flutterCrossDir, "build/app/outputs/flutter-apk/app-profile.apk", "prof", t0.Add(60*time.Second))
	writeTimed(flutterCrossDir, "build/app/outputs/flutter-apk/app-androidTest.apk", "test", t0.Add(60*time.Second))
	newerGradleDebug := writeTimed(flutterCrossDir, "android/app/build/outputs/apk/debug/app-debug.apk", "new-gradle", t0.Add(30*time.Second))
	if got := FindLatestDebugAPK(flutterCrossDir, "flutter"); got != newerGradleDebug {
		t.Fatalf("cross-dir FindLatestDebugAPK = %q, want %q", got, newerGradleDebug)
	}

	// Tie-break prefers filenames containing "debug".
	tieDir := t.TempDir()
	writeTimed(tieDir, "app/build/outputs/apk/debug/aaa-custom.apk", "a", t0)
	tieDebug := writeTimed(tieDir, "app/build/outputs/apk/debug/zzz-debug.apk", "b", t0)
	if got := FindLatestDebugAPK(tieDir, "android-gradle"); got != tieDebug {
		t.Fatalf("tie-break FindLatestDebugAPK = %q, want %q", got, tieDebug)
	}

	// Non-mobile directory.
	webDir := t.TempDir()
	if wInfo := DetectMobileProject(webDir); wInfo.IsMobile || wInfo.CanBuild {
		t.Fatalf("expected non-mobile info, got %+v", wInfo)
	}
}

func TestADBAppOperations(t *testing.T) {
	tools := MobileToolStatus{ADBFound: true, ADBPath: `C:\Sdk\platform-tools\adb.exe`}
	tmp := t.TempDir()
	apk := filepath.Join(tmp, "app-debug.apk")
	if err := os.WriteFile(apk, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}

	var installHadLongDeadline bool
	runner := &fakeAndroidRunner{
		runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			switch {
			case joined == "-s USB1 shell pm list packages com.example.app":
				return "package:com.example.app.debug\n", nil
			case joined == "-s USB1 shell pm list packages com.example.ok":
				return "package:com.example.ok\n", nil
			case joined == "-s USB1 shell monkey -p com.example.ok -c android.intent.category.LAUNCHER 1":
				return "Events injected: 1", nil
			case joined == "-s USB1 shell monkey -p com.example.noact -c android.intent.category.LAUNCHER 1":
				return "** No activities found to run, monkey aborted.", nil
			case joined == "-s USB1 shell monkey -p com.example.aborted -c android.intent.category.LAUNCHER 1":
				return "** Monkey aborted due to error.", nil
			case strings.HasPrefix(joined, "-s USB1 install -r "):
				if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) > 60*time.Second {
					installHadLongDeadline = true
				}
				return "Success", nil
			case strings.HasPrefix(joined, "-s USB2 install -r "):
				return "adb: failed to install: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]", nil
			}
			return "", errors.New("unexpected args: " + joined)
		},
	}
	mgr := &AndroidManager{Runner: runner}

	installed, err := mgr.IsPackageInstalled(context.Background(), tools, "USB1", "com.example.app")
	if err != nil || installed {
		t.Fatalf("expected prefix non-match false, got (%v, %v)", installed, err)
	}
	installed, err = mgr.IsPackageInstalled(context.Background(), tools, "USB1", "com.example.ok")
	if err != nil || !installed {
		t.Fatalf("expected exact match true, got (%v, %v)", installed, err)
	}

	if err := mgr.LaunchApp(context.Background(), tools, "USB1", "com.example.ok"); err != nil {
		t.Fatalf("LaunchApp ok failed: %v", err)
	}
	if err := mgr.LaunchApp(context.Background(), tools, "USB1", "com.example.noact"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "no activities found") {
		t.Fatalf("expected no activities error, got %v", err)
	}
	if err := mgr.LaunchApp(context.Background(), tools, "USB1", "com.example.aborted"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "monkey aborted") {
		t.Fatalf("expected monkey aborted error, got %v", err)
	}

	if err := mgr.InstallAPK(context.Background(), tools, "USB1", apk); err != nil {
		t.Fatalf("InstallAPK ok failed: %v", err)
	}
	if !installHadLongDeadline {
		t.Fatal("expected InstallAPK to propagate ~120s context deadline")
	}
	if err := mgr.InstallAPK(context.Background(), tools, "USB2", apk); err == nil || !strings.Contains(strings.ToLower(err.Error()), "failure [") {
		t.Fatalf("expected failure [ error, got %v", err)
	}
	if err := mgr.InstallAPK(context.Background(), tools, "-s", apk); err == nil {
		t.Fatal("expected flag injection rejected")
	}
}

func TestBuildProjectDebugAPKAndTailBuffer(t *testing.T) {
	// Tail buffer caps output at 4096 bytes and retains the tail.
	buf := core.NewRingBuffer(mobileBuildTailBufferBytes)
	prefix := strings.Repeat("a", 5000)
	suffix := "END_TAIL_MARKER"
	_, _ = buf.Write([]byte(prefix + suffix))
	got := strings.TrimSpace(buf.String())
	if len(got) > mobileBuildTailBufferBytes || !strings.HasSuffix(got, suffix) {
		t.Fatalf("tail buffer len=%d suffixOK=%v", len(got), strings.HasSuffix(got, suffix))
	}

	// Android Gradle build success.
	gradleDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(gradleDir, "gradlew.bat"), []byte("@echo off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotBinary string
	var gotArgs []string
	wantCmdExe := `C:\Windows\System32\cmd.exe`
	mgr := &AndroidManager{
		Getenv: func(key string) string {
			if key == "SystemRoot" {
				return `C:\Windows`
			}
			return ""
		},
		BuildCommandFn: func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
			gotBinary = binary
			gotArgs = append([]string(nil), args...)
			apkPath := filepath.Join(workDir, "app", "build", "outputs", "apk", "debug", "app-debug.apk")
			if err := os.MkdirAll(filepath.Dir(apkPath), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(apkPath, []byte("apk"), 0o644); err != nil {
				return "", err
			}
			return "BUILD SUCCESSFUL", nil
		},
	}
	apk, err := mgr.BuildProjectDebugAPK(context.Background(), gradleDir, "android-gradle")
	if err != nil {
		t.Fatalf("android-gradle build failed: %v", err)
	}
	if gotBinary != wantCmdExe || !reflect.DeepEqual(gotArgs, []string{"/d", "/v:off", "/s", "/c", `.\gradlew.bat`, "assembleDebug", "--no-daemon"}) {
		t.Fatalf("unexpected gradle cmd: %s %v", gotBinary, gotArgs)
	}
	if !strings.HasSuffix(strings.ToLower(apk), "app-debug.apk") {
		t.Fatalf("unexpected apk path: %q", apk)
	}

	// Flutter build success.
	flutterDir := t.TempDir()
	mgr.LookPath = func(file string) (string, error) {
		if file == "flutter.bat" {
			return `C:\src\flutter\bin\flutter.bat`, nil
		}
		return "", os.ErrNotExist
	}
	mgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		gotBinary = binary
		gotArgs = append([]string(nil), args...)
		apkPath := filepath.Join(workDir, "build", "app", "outputs", "flutter-apk", "app-debug.apk")
		if err := os.MkdirAll(filepath.Dir(apkPath), 0o755); err != nil {
			return "", err
		}
		return "ok", os.WriteFile(apkPath, []byte("apk"), 0o644)
	}
	if _, err := mgr.BuildProjectDebugAPK(context.Background(), flutterDir, "flutter"); err != nil {
		t.Fatalf("flutter build failed: %v", err)
	}
	if gotBinary != wantCmdExe || !reflect.DeepEqual(gotArgs, []string{"/d", "/v:off", "/s", "/c", `C:\src\flutter\bin\flutter.bat`, "build", "apk", "--debug"}) {
		t.Fatalf("unexpected flutter cmd: %s %v", gotBinary, gotArgs)
	}

	// resolveFlutterBinary rejects '%' and '"' metacharacters.
	for _, bad := range []string{`C:\bad%PATH%\flutter.bat`, `C:\bad"quote\flutter.bat`} {
		badMgr := &AndroidManager{
			LookPath: func(file string) (string, error) {
				if file == "flutter.bat" {
					return bad, nil
				}
				return "", os.ErrNotExist
			},
		}
		if _, err := badMgr.resolveFlutterBinary(); err == nil {
			t.Fatalf("expected resolveFlutterBinary to reject %q", bad)
		}
	}

	// buildCmdExeCmdLine quotes script path with spaces, parentheses, and '&' safely.
	gotCmdLine, err := buildCmdExeCmdLine(wantCmdExe, `C:\Program Files (x86)\A & B\flutter.bat`, "build", "apk", "--debug")
	if err != nil {
		t.Fatalf("buildCmdExeCmdLine unexpected error: %v", err)
	}
	wantCmdLine := `"C:\Windows\System32\cmd.exe" /d /v:off /s /c ""C:\Program Files (x86)\A & B\flutter.bat" build apk --debug"`
	if gotCmdLine != wantCmdLine {
		t.Fatalf("buildCmdExeCmdLine = %q, want %q", gotCmdLine, wantCmdLine)
	}

	// Missing SystemRoot falls back to cmd.exe.
	if got := resolveCmdExe(func(string) string { return "" }); got != "cmd.exe" {
		t.Fatalf("resolveCmdExe fallback = %q, want cmd.exe", got)
	}

	// Missing output APK after exit 0.
	emptyGradle := t.TempDir()
	if err := os.WriteFile(filepath.Join(emptyGradle, "gradlew.bat"), []byte("@echo off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "done", nil
	}
	if _, err := mgr.BuildProjectDebugAPK(context.Background(), emptyGradle, "android-gradle"); err == nil || !strings.Contains(err.Error(), "no debug APK") {
		t.Fatalf("expected missing APK error, got %v", err)
	}

	// Build error preserves tail output.
	mgr.BuildCommandFn = func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		return "FAILURE: Build failed with an exception", errors.New("exit status 1")
	}
	if _, err := mgr.BuildProjectDebugAPK(context.Background(), emptyGradle, "android-gradle"); err == nil || !strings.Contains(err.Error(), "Build failed with an exception") {
		t.Fatalf("expected tail output in build error, got %v", err)
	}
}

func TestRunJobBoundedCommandSuccessAndCancel(t *testing.T) {
	out, err := runJobBoundedCommand(context.Background(), t.TempDir(), "cmd.exe", "/d", "/c", "echo job-ok")
	if err != nil || !strings.Contains(out, "job-ok") {
		t.Fatalf("runJobBoundedCommand success = (%q, %v)", out, err)
	}

	// Verify /d /v:off /s /c executes a .bat in a directory containing spaces, parentheses, and '&'.
	specialDir := filepath.Join(t.TempDir(), "SDK (v1) & Tools")
	if err := os.MkdirAll(specialDir, 0o755); err != nil {
		t.Fatal(err)
	}
	batPath := filepath.Join(specialDir, "mock.bat")
	if err := os.WriteFile(batPath, []byte("@echo off\r\necho batch-args=%1:%2\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdExe := resolveCmdExe(os.Getenv)
	batchOut, err := runJobBoundedCommand(context.Background(), t.TempDir(), cmdExe, "/d", "/v:off", "/s", "/c", batPath, "build", "apk")
	if err != nil || !strings.Contains(batchOut, "batch-args=build:apk") {
		t.Fatalf("runJobBoundedCommand batch special chars = (%q, %v)", batchOut, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err = runJobBoundedCommand(ctx, t.TempDir(), "cmd.exe", "/d", "/c", "ping -n 10 127.0.0.1 >nul")
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on cancel, got %v", err)
	}
}

func TestBuildCmdExeCmdLineQuotesEqualsSemicolonComma(t *testing.T) {
	cmdExe := `C:\Windows\System32\cmd.exe`
	script := `C:\tools\npm.cmd`

	got, err := buildCmdExeCmdLine(cmdExe, script, "--host=127.0.0.1", "a;b", "x,y", "plain")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `"C:\Windows\System32\cmd.exe" /d /v:off /s /c ""C:\tools\npm.cmd" "--host=127.0.0.1" "a;b" "x,y" plain"`
	if got != want {
		t.Fatalf("buildCmdExeCmdLine = %q, want %q", got, want)
	}

	for _, bad := range []string{"foo!bar", "line\nbreak", "cr\rval", "nul\x00byte", "esc\x1bseq", "tab\tchar", `has"quote`, "has%env%"} {
		if _, err := buildCmdExeCmdLine(cmdExe, script, bad); err == nil {
			t.Fatalf("expected buildCmdExeCmdLine to reject arg %q", bad)
		}
	}
	if _, err := buildCmdExeCmdLine(cmdExe, `C:\bad!dir\npm.cmd`, "run"); err == nil {
		t.Fatal("expected buildCmdExeCmdLine to reject '!' in scriptPath")
	}
	if _, err := buildCmdExeCmdLine("C:\\bad\x01\\cmd.exe", script, "run"); err == nil {
		t.Fatal("expected buildCmdExeCmdLine to reject control char in cmdExe")
	}
}

func TestParseGradleApplicationID(t *testing.T) {
	t.Run("prioritizes defaultConfig over earlier productFlavors", func(t *testing.T) {
		gradle := `
		android {
			productFlavors {
				create("staging") {
					applicationId = "com.example.wrongflavor"
				}
			}
			defaultConfig {
				applicationId = "com.example.mainapp"
			}
		}`
		if got := ParseGradleApplicationID(gradle); got != "com.example.mainapp" {
			t.Fatalf("ParseGradleApplicationID = %q, want com.example.mainapp", got)
		}
	})

	t.Run("supports Kotlin DSL getByName debug direct property suffix", func(t *testing.T) {
		gradle := `
		android {
			defaultConfig {
				applicationId = "com.example.shop"
			}
			buildTypes.getByName("debug").applicationIdSuffix = ".debug"
		}`
		if got := ParseGradleApplicationID(gradle); got != "com.example.shop.debug" {
			t.Fatalf("ParseGradleApplicationID = %q, want com.example.shop.debug", got)
		}
	})

	t.Run("supports Kotlin DSL buildTypes.debug.applicationIdSuffix", func(t *testing.T) {
		gradle := `
		android {
			defaultConfig {
				applicationId = "com.example.portal"
			}
			buildTypes.debug.applicationIdSuffix = ".dev"
		}`
		if got := ParseGradleApplicationID(gradle); got != "com.example.portal.dev" {
			t.Fatalf("ParseGradleApplicationID = %q, want com.example.portal.dev", got)
		}
	})

	t.Run("preserves Kotlin triple-quoted raw strings containing slashes and braces", func(t *testing.T) {
		gradle := "android {\n" +
			"    defaultConfig {\n" +
			"        val doc = \"\"\"https://example.test/api /* not a comment */ { }\"\"\"\n" +
			"        applicationId = \"com.example.rawstr\"\n" +
			"    }\n" +
			"    buildTypes {\n" +
			"        getByName(\"debug\") {\n" +
			"            applicationIdSuffix = \".debug\"\n" +
			"        }\n" +
			"    }\n" +
			"}\n"
		if got := ParseGradleApplicationID(gradle); got != "com.example.rawstr.debug" {
			t.Fatalf("ParseGradleApplicationID with triple-quoted raw string = %q, want com.example.rawstr.debug", got)
		}
	})

	t.Run("readSmallTextFile enforces 1MB cap and rejects symlinks or junctions", func(t *testing.T) {
		dir := t.TempDir()
		normal := filepath.Join(dir, "build.gradle.kts")
		if err := os.WriteFile(normal, []byte(`applicationId = "com.ok.app"`), 0o644); err != nil {
			t.Fatal(err)
		}
		if text, ok := readSmallTextFile(normal); !ok || !strings.Contains(text, "com.ok.app") {
			t.Fatalf("readSmallTextFile normal failed: ok=%v text=%q", ok, text)
		}

		oversized := filepath.Join(dir, "huge.gradle")
		if err := os.WriteFile(oversized, make([]byte, maxMobileMetaFileBytes+10), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok := readSmallTextFile(oversized); ok {
			t.Fatal("readSmallTextFile must reject files > 1MB")
		}

		sym := filepath.Join(dir, "sym.gradle")
		if err := os.Symlink(normal, sym); err == nil {
			if _, ok := readSmallTextFile(sym); ok {
				t.Fatal("readSmallTextFile must reject symlinks")
			}
		} else {
			// Fallback reparse-point check using directory junction if file symlink privilege is unavailable.
			subDir := filepath.Join(dir, "sub")
			_ = os.MkdirAll(subDir, 0o755)
			junc := filepath.Join(dir, "junc")
			if out, jErr := runHiddenCommand(context.Background(), dir, resolveCmdExe(os.Getenv), "/d", "/c", "mklink", "/J", junc, subDir); jErr == nil {
				_ = out
				if _, ok := readSmallTextFile(junc); ok {
					t.Fatal("readSmallTextFile must reject reparse point")
				}
			}
		}
	})
}
