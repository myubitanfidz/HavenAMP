package runtimecontrol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIsSafeExtensionName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "simple name", input: "mbstring", want: true},
		{name: "with underscore", input: "pdo_mysql", want: true},
		{name: "with digit", input: "bz2", want: true},
		{name: "with hyphen", input: "zend-opcache", want: true},
		{name: "empty", input: "", want: false},
		{name: "leading digit", input: "2gd", want: false},
		{name: "dll suffix dot", input: "php_curl.dll", want: false},
		{name: "path traversal", input: "../evil", want: false},
		{name: "ini injection newline", input: "curl\nextension=evil", want: false},
		{name: "ini comment semicolon", input: "curl;evil", want: false},
		{name: "whitespace", input: "pdo mysql", want: false},
		{name: "too long", input: strings.Repeat("a", maxPHPExtensionNameLen+1), want: false},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsSafeExtensionName(tc.input); got != tc.want {
				t.Errorf("IsSafeExtensionName(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

func TestRuntimeControlJSONContract(t *testing.T) {
	t.Parallel()

	nginxRes := NginxValidationResult{
		Valid:        false,
		Output:       "nginx: [emerg] unexpected end of file",
		ErrorFile:    `C:\HavenAMP\runtime\nginx\conf\sites\app.conf`,
		ErrorLine:    18,
		ErrorMessage: "unexpected end of file",
	}
	rawNginx, err := json.Marshal(nginxRes)
	if err != nil {
		t.Fatalf("json.Marshal(NginxValidationResult) failed: %v", err)
	}
	for _, token := range []string{`"valid":false`, `"errorFile":`, `"errorLine":18`, `"errorMessage":"unexpected end of file"`} {
		if !strings.Contains(string(rawNginx), token) {
			t.Errorf("NginxValidationResult JSON missing %s; got %s", token, string(rawNginx))
		}
	}

	toggleRes := PHPExtensionToggleResult{
		Name:            "intl",
		Enabled:         true,
		Verified:        true,
		RestartRequired: true,
		Message:         "Ekstensi intl aktif dan terverifikasi",
	}
	rawToggle, err := json.Marshal(toggleRes)
	if err != nil {
		t.Fatalf("json.Marshal(PHPExtensionToggleResult) failed: %v", err)
	}
	for _, token := range []string{`"name":"intl"`, `"enabled":true`, `"verified":true`, `"restartRequired":true`} {
		if !strings.Contains(string(rawToggle), token) {
			t.Errorf("PHPExtensionToggleResult JSON missing %s; got %s", token, string(rawToggle))
		}
	}

	resetRes := PHPExtensionsResetResult{
		EnabledExtensions:  []string{"curl", "mbstring"},
		DisabledExtensions: []string{"xdebug"},
		Verified:           true,
		RestartRequired:    false,
		Message:            "Ekstensi PHP dikembalikan ke default",
	}
	rawReset, err := json.Marshal(resetRes)
	if err != nil {
		t.Fatalf("json.Marshal(PHPExtensionsResetResult) failed: %v", err)
	}
	for _, token := range []string{
		`"enabledExtensions":["curl","mbstring"]`,
		`"disabledExtensions":["xdebug"]`,
		`"verified":true`,
		`"restartRequired":false`,
		`"message":"Ekstensi PHP dikembalikan ke default"`,
	} {
		if !strings.Contains(string(rawReset), token) {
			t.Errorf("PHPExtensionsResetResult JSON missing %s; got %s", token, string(rawReset))
		}
	}

	copyRes := PHPExtensionsCopyResult{
		SourceVersionID:   "php-8.2",
		TargetVersionID:   "php-8.3",
		CopiedExtensions:  []string{"curl", "opcache"},
		SkippedExtensions: []string{},
		AlreadyEnabled:    []string{"mbstring"},
		Verified:          true,
		RestartRequired:   false,
		Message:           "ok",
	}
	rawCopy, err := json.Marshal(copyRes)
	if err != nil {
		t.Fatalf("json.Marshal(PHPExtensionsCopyResult) failed: %v", err)
	}
	for _, token := range []string{
		`"sourceVersionId":"php-8.2"`,
		`"targetVersionId":"php-8.3"`,
		`"copiedExtensions":["curl","opcache"]`,
		`"skippedExtensions":[]`,
		`"alreadyEnabled":["mbstring"]`,
		`"verified":true`,
		`"restartRequired":false`,
		`"message":"ok"`,
	} {
		if !strings.Contains(string(rawCopy), token) {
			t.Errorf("PHPExtensionsCopyResult JSON missing %s; got %s", token, string(rawCopy))
		}
	}
}
