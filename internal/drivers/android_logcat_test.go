//go:build windows

package drivers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
	"unsafe"

	"havenamp/internal/core"
)

func TestHelperExitProcess(t *testing.T) {
	rawCode := os.Getenv("HAVENAMP_TEST_EXIT_CODE")
	if rawCode == "" {
		return
	}
	code, err := strconv.Atoi(rawCode)
	if err != nil {
		os.Exit(2)
	}
	if msg := os.Getenv("HAVENAMP_TEST_STDERR"); msg != "" {
		_, _ = fmt.Fprintln(os.Stderr, msg)
	}
	os.Exit(code)
}

func exitErrorWithCode(t *testing.T, code int, stderrMsg string) (*exec.Cmd, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExitProcess$")
	cmd.Env = append(os.Environ(),
		"HAVENAMP_TEST_EXIT_CODE="+strconv.Itoa(code),
		"HAVENAMP_TEST_STDERR="+stderrMsg,
	)
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != code {
		t.Fatalf("expected *exec.ExitError code %d, got %v", code, err)
	}
	return cmd, err
}

func TestNormalizeLogcatFilter(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", LogcatFilterAll, false},
		{"   ", LogcatFilterAll, false},
		{"ALL", LogcatFilterAll, false},
		{" warn ", LogcatFilterWarn, false},
		{"Error", LogcatFilterError, false},
		{"debug", "", true},
		{"info", "", true},
		{"warn;rm", "", true},
	}
	for _, tc := range tests {
		got, err := NormalizeLogcatFilter(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("NormalizeLogcatFilter(%q) expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("NormalizeLogcatFilter(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeLogcatFilter(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParsePIDOutput(t *testing.T) {
	tests := []struct {
		raw  string
		pid  int
		ok   bool
	}{
		{"12345\n", 12345, true},
		{"  42   99  ", 42, true},
		{"0 17", 17, true},
		{"-5 21", 21, true},
		{"999999999999999999999999 88", 88, true},
		{"abc 12a 0", 0, false},
		{"", 0, false},
		{"   \r\n", 0, false},
	}
	for _, tc := range tests {
		pid, ok := ParsePIDOutput(tc.raw)
		if pid != tc.pid || ok != tc.ok {
			t.Fatalf("ParsePIDOutput(%q) = (%d, %v), want (%d, %v)", tc.raw, pid, ok, tc.pid, tc.ok)
		}
	}
}

func TestResolveAppPID(t *testing.T) {
	const adb = `C:\Sdk\platform-tools\adb.exe`
	const serial = "USB123"
	const appID = "com.example.demo"

	t.Run("single pid", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "23456\n", nil
			},
		}
		pid, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if err != nil || pid != 23456 {
			t.Fatalf("got (%d, %v), want (23456, nil)", pid, err)
		}
		want := recordedCall{binary: adb, args: []string{"-s", serial, "shell", "pidof", "-s", appID}}
		if len(r.runCalls) != 1 || !reflect.DeepEqual(r.runCalls[0], want) {
			t.Fatalf("calls = %v, want [%v]", r.runCalls, want)
		}
	})

	t.Run("multi pid picks first", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "1111 2222 3333\r\n", nil
			},
		}
		pid, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if err != nil || pid != 1111 {
			t.Fatalf("got (%d, %v), want (1111, nil)", pid, err)
		}
	})

	t.Run("fallback without -s flag on unknown option", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				if len(args) >= 5 && args[4] == "-s" {
					return "pidof: invalid option -- s\n", errors.New("exit status 1")
				}
				return "7890 7891\n", nil
			},
		}
		pid, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if err != nil || pid != 7890 {
			t.Fatalf("got (%d, %v), want (7890, nil)", pid, err)
		}
		if len(r.runCalls) != 2 {
			t.Fatalf("expected 2 calls, got %d: %v", len(r.runCalls), r.runCalls)
		}
		wantFallback := recordedCall{binary: adb, args: []string{"-s", serial, "shell", "pidof", appID}}
		if !reflect.DeepEqual(r.runCalls[1], wantFallback) {
			t.Fatalf("fallback call = %v, want %v", r.runCalls[1], wantFallback)
		}
	})

	t.Run("empty output returns ErrAppNotRunning", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "   \n", nil
			},
		}
		_, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if !errors.Is(err, ErrAppNotRunning) {
			t.Fatalf("got %v, want ErrAppNotRunning", err)
		}
	})

	t.Run("exit 1 with empty output returns ErrAppNotRunning", func(t *testing.T) {
		_, exit1 := exitErrorWithCode(t, 1, "")
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "", exit1
			},
		}
		_, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if !errors.Is(err, ErrAppNotRunning) {
			t.Fatalf("got %v, want ErrAppNotRunning", err)
		}
	})

	t.Run("cold-start daemon banner with exit 1 returns ErrAppNotRunning", func(t *testing.T) {
		_, exit1 := exitErrorWithCode(t, 1, "")
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "* daemon not running; starting now at tcp:5037\r\n* daemon started successfully\r\n", exit1
			},
		}
		_, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if !errors.Is(err, ErrAppNotRunning) {
			t.Fatalf("got %v, want ErrAppNotRunning", err)
		}
	})

	t.Run("cold-start daemon banner followed by PID returns PID", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "* daemon not running; starting now at tcp:5037\n* daemon started successfully\n23456\n", nil
			},
		}
		pid, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if err != nil || pid != 23456 {
			t.Fatalf("got (%d, %v), want (23456, nil)", pid, err)
		}
	})

	t.Run("non-exit1 errors with empty output are wrapped not ErrAppNotRunning", func(t *testing.T) {
		_, exit255 := exitErrorWithCode(t, 255, "")
		pathErr := &os.PathError{Op: "fork/exec", Path: adb, Err: os.ErrNotExist}
		cases := []struct {
			name string
			out  string
			err  error
		}{
			{"exit 255 empty", "", exit255},
			{"path error empty", "", pathErr},
			{"offline", "error: device offline", errors.New("exit status 1")},
			{"unauthorized", "error: device unauthorized.", nil},
			{"not found", "adb.exe: device 'USB123' not found", errors.New("exit status 1")},
			{"daemon line with transport error", "* daemon not running; error: cannot connect to daemon", nil},
			{"exec error", "", &exec.Error{Name: adb, Err: exec.ErrNotFound}},
			{"deadline exceeded", "", context.DeadlineExceeded},
			{"more than one", "error: more than one device/emulator", errors.New("exit status 1")},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := &fakeAndroidRunner{
					runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
						return tc.out, tc.err
					},
				}
				_, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if errors.Is(err, ErrAppNotRunning) {
					t.Fatalf("error %q wrongly mapped to ErrAppNotRunning: %v", tc.name, err)
				}
				if tc.err != nil && !errors.Is(err, tc.err) {
					t.Fatalf("expected wrapped error %v, got %v", tc.err, err)
				}
			})
		}
	})

	t.Run("non-numeric output returns error", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				return "not-a-number", nil
			},
		}
		_, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if err == nil || errors.Is(err, ErrAppNotRunning) {
			t.Fatalf("expected invalid PID error, got %v", err)
		}
	})

	t.Run("invalid inputs rejected before runner invocation", func(t *testing.T) {
		r := &fakeAndroidRunner{}
		if _, err := ResolveAppPID(context.Background(), r, "-bad.exe", serial, appID); err == nil {
			t.Fatal("expected invalid adbPath error")
		}
		if _, err := ResolveAppPID(context.Background(), r, adb+"\n", serial, appID); err == nil {
			t.Fatal("expected control char adbPath error")
		}
		if _, err := ResolveAppPID(context.Background(), r, adb, "-bad-serial", appID); err == nil {
			t.Fatal("expected invalid serial error")
		}
		if _, err := ResolveAppPID(context.Background(), r, adb, serial, "invalid app id"); err == nil {
			t.Fatal("expected invalid appID error")
		}
		if len(r.runCalls) != 0 {
			t.Fatalf("runner must not be called on invalid inputs, got %v", r.runCalls)
		}
	})

	t.Run("AndroidManager method checks ADBFound", func(t *testing.T) {
		m := &AndroidManager{Runner: &fakeAndroidRunner{}}
		if _, err := m.ResolveAppPID(context.Background(), MobileToolStatus{ADBFound: false}, serial, appID); err == nil {
			t.Fatal("expected error when ADB is missing")
		}
	})
}

func TestParseLogcatLine(t *testing.T) {
	t.Run("normal threadtime with colons in message", func(t *testing.T) {
		entry := ParseLogcatLine("12-20 08:54:18.123  1234  5678 E OkHttpClient: GET https://example.com:8443/v1: failed\r\n")
		if entry.Timestamp != "12-20 08:54:18.123" {
			t.Fatalf("timestamp = %q", entry.Timestamp)
		}
		if entry.Level != "E" {
			t.Fatalf("level = %q", entry.Level)
		}
		if entry.Tag != "OkHttpClient" {
			t.Fatalf("tag = %q", entry.Tag)
		}
		if entry.Message != "GET https://example.com:8443/v1: failed" {
			t.Fatalf("message = %q", entry.Message)
		}
	})

	t.Run("colon-less tag and message", func(t *testing.T) {
		entry := ParseLogcatLine("12-20 08:54:18.123  100  200 w MyTag   hello world")
		if entry.Level != "W" || entry.Tag != "MyTag" || entry.Message != "hello world" {
			t.Fatalf("unexpected entry: %+v", entry)
		}
	})

	t.Run("unknown level normalized to ?", func(t *testing.T) {
		entry := ParseLogcatLine("12-20 08:54:18.123  100  200 X WeirdTag: payload")
		if entry.Level != "?" || entry.Tag != "WeirdTag" || entry.Message != "payload" {
			t.Fatalf("unexpected entry: %+v", entry)
		}
	})

	t.Run("header line fallback", func(t *testing.T) {
		raw := "--------- beginning of main"
		entry := ParseLogcatLine(raw)
		if entry.Level != "?" || entry.Tag != "" || entry.Message != raw {
			t.Fatalf("unexpected header entry: %+v", entry)
		}
	})

	t.Run("control characters sanitized preserving tab", func(t *testing.T) {
		entry := ParseLogcatLine("12-20 08:54:18.123  100  200 I Tag: a\x00b\x1bc\td\x7fe")
		want := "a b c\td e"
		if entry.Message != want {
			t.Fatalf("message = %q, want %q", entry.Message, want)
		}
	})

	t.Run("truncates >1KB UTF-8 safely with ellipsis", func(t *testing.T) {
		// Each 'é' is 2 bytes; mix forces a potential mid-rune boundary if truncated naively.
		msg := strings.Repeat("é", 700)
		raw := "12-20 08:54:18.123  100  200 I Tag: " + msg
		entry := ParseLogcatLine(raw)
		if !utf8.ValidString(entry.Message) {
			t.Fatalf("truncated message is not valid UTF-8")
		}
		if !strings.HasSuffix(entry.Message, "...") {
			t.Fatalf("expected ellipsis suffix on truncated message, got len=%d", len(entry.Message))
		}
		if got := entryTextBytes(entry); got > LogcatMaxLineBytes {
			t.Fatalf("entryTextBytes = %d > %d", got, LogcatMaxLineBytes)
		}
	})
	t.Run("whitespace-padded 60KB line does not retain oversized backing array", func(t *testing.T) {
		raw := strings.Repeat(" ", 60*1024) + "12-20 08:54:18.123  100  200 I Tag: ok"
		entry := ParseLogcatLine(raw)
		if entry.Timestamp != "12-20 08:54:18.123" || entry.Level != "I" || entry.Tag != "Tag" || entry.Message != "ok" {
			t.Fatalf("unexpected entry: %+v", entry)
		}
		rawStart := uintptr(unsafe.Pointer(unsafe.StringData(raw)))
		rawEnd := rawStart + uintptr(len(raw))
		for name, s := range map[string]string{
			"timestamp": entry.Timestamp,
			"tag":       entry.Tag,
			"message":   entry.Message,
		} {
			ptr := uintptr(unsafe.Pointer(unsafe.StringData(s)))
			if ptr >= rawStart && ptr < rawEnd {
				t.Fatalf("%s retains backing array of 60KB raw input", name)
			}
		}
	})

	t.Run("sanitizeLogcatText clean ASCII skips builder allocation", func(t *testing.T) {
		clean := "12-20 08:54:18.123  100  200 I Tag: plain ascii\ttext"
		allocs := testing.AllocsPerRun(50, func() {
			got := sanitizeLogcatText(clean)
			if unsafe.StringData(got) != unsafe.StringData(clean) {
				t.Fatal("expected clean ASCII string returned without copy")
			}
		})
		if allocs != 0 {
			t.Fatalf("expected 0 allocs for clean ASCII, got %v", allocs)
		}
	})
}

func TestBoundedLogcatBuffer(t *testing.T) {
	t.Run("200 entry cap and monotonic seq", func(t *testing.T) {
		buf := NewBoundedLogcatBuffer(0, 0)
		for i := 1; i <= LogcatMaxEntries+25; i++ {
			seq := buf.Append(LogcatEntry{
				Level:   "I",
				Tag:     "App",
				Message: fmt.Sprintf("line-%d", i),
			})
			if seq != uint64(i) {
				t.Fatalf("seq = %d, want %d", seq, i)
			}
		}
		snap, err := buf.Snapshot("")
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		if snap.LevelFilter != LogcatFilterAll {
			t.Fatalf("norm = %q", snap.LevelFilter)
		}
		if snap.TotalBuffered != LogcatMaxEntries || len(snap.Entries) != LogcatMaxEntries {
			t.Fatalf("total=%d len=%d, want %d", snap.TotalBuffered, len(snap.Entries), LogcatMaxEntries)
		}
		if snap.DroppedCount != 25 {
			t.Fatalf("dropped = %d, want 25", snap.DroppedCount)
		}
		if snap.Entries[0].Seq != 26 || snap.Entries[len(snap.Entries)-1].Seq != 225 {
			t.Fatalf("seq range = [%d..%d], want [26..225]", snap.Entries[0].Seq, snap.Entries[len(snap.Entries)-1].Seq)
		}
	})

	t.Run("32KB byte cap evicts oldest", func(t *testing.T) {
		buf := NewBoundedLogcatBuffer(LogcatMaxEntries, LogcatMaxBytes)
		payload := strings.Repeat("a", 900)
		for i := 0; i < 60; i++ {
			buf.Append(LogcatEntry{Level: "D", Tag: "Mem", Message: payload})
		}
		snap, err := buf.Snapshot("all")
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		sum := 0
		for _, e := range snap.Entries {
			sum += entryTextBytes(e)
		}
		if sum > LogcatMaxBytes {
			t.Fatalf("buffered bytes = %d > %d", sum, LogcatMaxBytes)
		}
		if snap.DroppedCount == 0 || snap.TotalBuffered == 0 || snap.TotalBuffered >= 60 {
			t.Fatalf("expected byte eviction: total=%d dropped=%d", snap.TotalBuffered, snap.DroppedCount)
		}
	})

	t.Run("giant line clamped to LogcatMaxLineBytes", func(t *testing.T) {
		buf := NewBoundedLogcatBuffer(10, LogcatMaxBytes)
		buf.Append(LogcatEntry{
			Level:   "E",
			Tag:     "Huge",
			Message: strings.Repeat("x", 5000),
		})
		snap, err := buf.Snapshot("all")
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		if len(snap.Entries) != 1 {
			t.Fatalf("len = %d, want 1", len(snap.Entries))
		}
		if got := entryTextBytes(snap.Entries[0]); got > LogcatMaxLineBytes {
			t.Fatalf("clamped entry bytes = %d > %d", got, LogcatMaxLineBytes)
		}
		if !strings.HasSuffix(snap.Entries[0].Message, "...") {
			t.Fatalf("expected ellipsis on giant line")
		}
	})

	t.Run("level filters and invalid filter", func(t *testing.T) {
		buf := NewBoundedLogcatBuffer(10, LogcatMaxBytes)
		for _, lvl := range []string{"V", "D", "I", "W", "E", "F", "?"} {
			buf.Append(LogcatEntry{Level: lvl, Message: lvl})
		}
		warnSnap, err := buf.Snapshot("warn")
		if err != nil || warnSnap.LevelFilter != LogcatFilterWarn || warnSnap.TotalBuffered != 7 || len(warnSnap.Entries) != 3 {
			t.Fatalf("warn snapshot mismatch: %+v err=%v", warnSnap, err)
		}
		errSnap, err := buf.Snapshot("error")
		if err != nil || errSnap.LevelFilter != LogcatFilterError || errSnap.TotalBuffered != 7 || len(errSnap.Entries) != 2 {
			t.Fatalf("error snapshot mismatch: %+v err=%v", errSnap, err)
		}
		badSnap, err := buf.Snapshot("verbose")
		if err == nil {
			t.Fatal("expected error for invalid filter")
		}
		if badSnap.Entries == nil || len(badSnap.Entries) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", badSnap.Entries)
		}
	})

	t.Run("Clear resets buffer and drops while keeping seq monotonic", func(t *testing.T) {
		buf := NewBoundedLogcatBuffer(2, LogcatMaxBytes)
		buf.Append(LogcatEntry{Level: "I", Message: "1"})
		buf.Append(LogcatEntry{Level: "I", Message: "2"})
		buf.Append(LogcatEntry{Level: "I", Message: "3"})
		buf.Clear()

		snap, err := buf.Snapshot("all")
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		if snap.Entries == nil || len(snap.Entries) != 0 || snap.TotalBuffered != 0 || snap.DroppedCount != 0 {
			t.Fatalf("after Clear: %+v", snap)
		}
		seq := buf.Append(LogcatEntry{Level: "I", Message: "4"})
		if seq != 4 {
			t.Fatalf("seq after Clear = %d, want 4", seq)
		}
	})
}

func TestADBLogcatStreamWaitIncludesStderr(t *testing.T) {
	stderr := core.NewRingBuffer(mobileBuildTailBufferBytes)
	proc, err := core.StartCommandInJob(context.Background(), core.JobProcessSpec{
		Binary: os.Args[0],
		Args:   []string{"-test.run=^TestHelperExitProcess$"},
		Env: append(os.Environ(),
			"HAVENAMP_TEST_EXIT_CODE=1",
			"HAVENAMP_TEST_STDERR=adb: device offline",
		),
		Stderr: stderr,
	})
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	s := &adbLogcatStream{proc: proc, stderr: stderr}
	err = s.Wait()
	if err == nil {
		t.Fatal("expected wait error")
	}
	if !strings.Contains(err.Error(), "adb: device offline") {
		t.Fatalf("expected stderr in wait error, got %v", err)
	}
	var exitErr *core.JobExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode != 1 {
		t.Fatalf("expected wrapped *core.JobExitError(1), got %v", err)
	}
}

func TestStartADBLogcatStreamValidation(t *testing.T) {
	if _, err := StartADBLogcatStream(context.Background(), "-adb.exe", "USB123", 123); err == nil {
		t.Fatal("expected invalid adbPath error")
	}
	if _, err := StartADBLogcatStream(context.Background(), `C:\adb.exe`, "-bad", 123); err == nil {
		t.Fatal("expected invalid serial error")
	}
	if _, err := StartADBLogcatStream(context.Background(), `C:\adb.exe`, "USB123", 0); err == nil {
		t.Fatal("expected invalid pid error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := StartADBLogcatStream(ctx, `C:\adb.exe`, "USB123", 123); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestResolveAppPIDFallbackPS(t *testing.T) {
	const adb = `C:\Sdk\platform-tools\adb.exe`
	const serial = "USB123"
	const appID = "com.example.demo"

	t.Run("exit 127 falls back to ps -A and picks exact main process over :remote", func(t *testing.T) {
		_, exit127 := exitErrorWithCode(t, 127, "")
		psOut := strings.Join([]string{
			"USER           PID  PPID     VSZ    RSS WCHAN            ADDR S NAME",
			"u0_a210       1111   500 1234560  54321 SyS_epoll_wait      0 S com.example.demo:remote",
			"u0_a210       2222   500 1234560  54321 SyS_epoll_wait      0 S com.example.demo:push",
			"u0_a210       3333   500 1234560  98765 SyS_epoll_wait      0 S com.example.demo",
			"u0_a211       4444   500 1234560  11111 SyS_epoll_wait      0 S com.example.demo.other",
		}, "\n")

		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, "pidof"):
					return "/system/bin/sh: pidof: inaccessible or not found\n", exit127
				case joined == "-s USB123 shell ps -A":
					return psOut, nil
				}
				return "", errors.New("unexpected call: " + joined)
			},
		}

		pid, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if err != nil || pid != 3333 {
			t.Fatalf("ResolveAppPID fallback ps -A = (%d, %v), want (3333, nil)", pid, err)
		}
	})

	t.Run("ps -A rejected falls back to legacy ps and returns ErrAppNotRunning when only :remote exists", func(t *testing.T) {
		r := &fakeAndroidRunner{
			runFn: func(ctx context.Context, binary string, args ...string) (string, error) {
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, "pidof"):
					return "sh: pidof: not found\n", errors.New("exit status 127")
				case joined == "-s USB123 shell ps -A":
					return "bad pid '-A'\n", errors.New("exit status 1")
				case joined == "-s USB123 shell ps":
					return "USER PID PPID VSIZE RSS WCHAN PC NAME\nu0_a210 1111 500 100 50 0 0 com.example.demo:remote\n", nil
				}
				return "", errors.New("unexpected call: " + joined)
			},
		}

		_, err := ResolveAppPID(context.Background(), r, adb, serial, appID)
		if !errors.Is(err, ErrAppNotRunning) {
			t.Fatalf("expected ErrAppNotRunning when only :remote matches, got %v", err)
		}
	})
}
