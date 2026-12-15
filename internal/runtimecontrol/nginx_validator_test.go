package runtimecontrol

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseNginxTestOutput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		output   string
		exitErr  error
		want     NginxValidationResult
	}{
		{
			name: "valid syntax and test ok",
			output: "nginx: the configuration file C:/HavenAMP/runtime/etc/nginx/nginx.conf syntax is ok\n" +
				"nginx: configuration file C:/HavenAMP/runtime/etc/nginx/nginx.conf test is successful",
			exitErr: nil,
			want: NginxValidationResult{
				Valid: true,
			},
		},
		{
			name:    "windows path emerg error with line number",
			output:  "nginx: [emerg] unexpected end of file, expecting \";\" or \"}\" in C:\\HavenAMP\\runtime\\etc\\nginx\\sites-enabled\\app.conf:18\nnginx: configuration file test failed",
			exitErr: errors.New("exit status 1"),
			want: NginxValidationResult{
				Valid:        false,
				ErrorFile:    `C:\HavenAMP\runtime\etc\nginx\sites-enabled\app.conf`,
				ErrorLine:    18,
				ErrorMessage: `unexpected end of file, expecting ";" or "}"`,
			},
		},
		{
			name:    "error with timestamp and pid without line number",
			output:  "2026/12/15 11:00:00 [error] 1234#5678: invalid directive \"foo\" in \"C:\\HavenAMP\\runtime\\etc\\nginx\\nginx.conf\"",
			exitErr: errors.New("exit status 1"),
			want: NginxValidationResult{
				Valid:        false,
				ErrorFile:    `C:\HavenAMP\runtime\etc\nginx\nginx.conf`,
				ErrorLine:    0,
				ErrorMessage: `invalid directive "foo"`,
			},
		},
		{
			name:    "error without file or line",
			output:  "nginx: [emerg] could not build server_names_hash",
			exitErr: errors.New("exit status 1"),
			want: NginxValidationResult{
				Valid:        false,
				ErrorMessage: "could not build server_names_hash",
			},
		},
		{
			name:    "timeout error",
			output:  "",
			exitErr: context.DeadlineExceeded,
			want: NginxValidationResult{
				Valid:        false,
				ErrorMessage: "Validasi konfigurasi Nginx melebihi batas waktu (5 detik)",
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ParseNginxTestOutput(tc.output, tc.exitErr)
			if got.Valid != tc.want.Valid {
				t.Fatalf("Valid = %v, want %v (got=%+v)", got.Valid, tc.want.Valid, got)
			}
			if got.ErrorFile != tc.want.ErrorFile {
				t.Errorf("ErrorFile = %q, want %q", got.ErrorFile, tc.want.ErrorFile)
			}
			if got.ErrorLine != tc.want.ErrorLine {
				t.Errorf("ErrorLine = %d, want %d", got.ErrorLine, tc.want.ErrorLine)
			}
			if got.ErrorMessage != tc.want.ErrorMessage {
				t.Errorf("ErrorMessage = %q, want %q", got.ErrorMessage, tc.want.ErrorMessage)
			}
			if got.Output != strings.TrimSpace(tc.output) {
				t.Errorf("Output = %q, want %q", got.Output, strings.TrimSpace(tc.output))
			}
		})
	}
}

func TestValidateNginxConfigWithRunner(t *testing.T) {
	t.Parallel()

	var gotWorkDir, gotBin string
	var gotArgs []string
	var hadDeadline bool

	runner := func(ctx context.Context, workDir, binary string, args ...string) (string, error) {
		gotWorkDir = workDir
		gotBin = binary
		gotArgs = append([]string(nil), args...)
		_, hadDeadline = ctx.Deadline()
		return "nginx: the configuration file test.conf syntax is ok\nnginx: configuration file test.conf test is successful", nil
	}

	nginxBin := filepath.Join("C:\\", "HavenAMP", "runtime", "bin", "nginx", "nginx.exe")
	prefixDir := filepath.Join("C:\\", "HavenAMP", "runtime")
	confPath := filepath.Join("C:\\", "HavenAMP", "runtime", "etc", "nginx", "nginx.conf")

	res, err := ValidateNginxConfigWithRunner(context.Background(), runner, nginxBin, prefixDir, confPath)
	if err != nil {
		t.Fatalf("ValidateNginxConfigWithRunner returned error: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected Valid=true, got %+v", res)
	}
	if !hadDeadline {
		t.Errorf("expected context deadline to be enforced")
	}
	if gotBin != nginxBin || gotWorkDir != filepath.Dir(nginxBin) {
		t.Errorf("unexpected binary/workDir: bin=%q workDir=%q", gotBin, gotWorkDir)
	}
	wantArgs := []string{
		"-t",
		"-p", filepath.ToSlash(filepath.Clean(prefixDir)),
		"-c", filepath.ToSlash(filepath.Clean(confPath)),
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("args = %v, want %v", gotArgs, wantArgs)
	}
}
