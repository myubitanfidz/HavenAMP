package diagnostics

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEvaluateHostsAndHelper(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		snap            HostsHelperSnapshot
		wantStatus      Status
		wantCanSelfHeal bool
		wantAdmin       bool
	}{
		{
			name: "PE valid dan domain tersinkron dengan komentar serta tab campuran",
			snap: HostsHelperSnapshot{
				HelperPath:  `C:\HavenAMP\havenamp-hosts.exe`,
				HelperValid: true,
				HostsPath:   `C:\Windows\System32\drivers\etc\hosts`,
				HostsContent: "# Windows default\r\n" +
					"127.0.0.1\tlocalhost   # loopback\r\n" +
					"# Managed by HavenAMP (START)\r\n" +
					"127.0.0.1 \t  app-satu.test\t# comment inline\r\n" +
					"127.0.0.1   db.test\r\n" +
					"# Managed by HavenAMP (END)\r\n",
				ExpectedDomains: []string{"app-satu.test", "db.test"},
			},
			wantStatus:      StatusHealthy,
			wantCanSelfHeal: false,
			wantAdmin:       true,
		},
		{
			name: "domain baru belum tercatat di file hosts",
			snap: HostsHelperSnapshot{
				HelperPath:      `C:\HavenAMP\havenamp-hosts.exe`,
				HelperValid:     true,
				HostsPath:       `C:\Windows\System32\drivers\etc\hosts`,
				HostsContent:    "127.0.0.1   app-satu.test\n",
				ExpectedDomains: []string{"app-satu.test", "baru.test"},
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "duplikat atau bentrok IP pada file hosts",
			snap: HostsHelperSnapshot{
				HelperPath:  `C:\HavenAMP\havenamp-hosts.exe`,
				HelperValid: true,
				HostsPath:   `C:\Windows\System32\drivers\etc\hosts`,
				HostsContent: "192.168.1.50\tapp-satu.test\n" +
					"127.0.0.1   app-satu.test\n",
				ExpectedDomains: []string{"app-satu.test"},
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "helper hilang atau korup tidak bisa self-heal",
			snap: HostsHelperSnapshot{
				HelperPath:      `C:\HavenAMP\havenamp-hosts.exe`,
				HelperValid:     false,
				HelperErr:       "binary helper tidak memiliki header PE MZ yang valid",
				ExpectedDomains: []string{"app-satu.test"},
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: false,
			wantAdmin:       false,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := EvaluateHostsAndHelper(tc.snap)
			if got.ID != CheckIDHostsHelper {
				t.Errorf("ID = %q, want %q", got.ID, CheckIDHostsHelper)
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q (summary=%q details=%v)", got.Status, tc.wantStatus, got.Summary, got.Details)
			}
			if got.CanSelfHeal != tc.wantCanSelfHeal {
				t.Errorf("CanSelfHeal = %v, want %v", got.CanSelfHeal, tc.wantCanSelfHeal)
			}
			if got.RequiresAdmin != tc.wantAdmin {
				t.Errorf("RequiresAdmin = %v, want %v", got.RequiresAdmin, tc.wantAdmin)
			}
			if got.Details == nil {
				t.Errorf("Details must never be nil")
			}
		})
	}
}

func TestProbeHostsAndHelperPEValidation(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	hostsFile := filepath.Join(tmp, "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1\tportal.test\r\n"), 0o644); err != nil {
		t.Fatalf("WriteFile hosts: %v", err)
	}

	validPE := filepath.Join(tmp, "havenamp-hosts.exe")
	if err := os.WriteFile(validPE, []byte("MZ\x90\x00stub-pe"), 0o644); err != nil {
		t.Fatalf("WriteFile validPE: %v", err)
	}
	resValid := ProbeHostsAndHelper(validPE, hostsFile, []string{"portal.test"})
	if resValid.Status != StatusHealthy {
		t.Fatalf("ProbeHostsAndHelper valid PE = %q (%v), want healthy", resValid.Status, resValid.Details)
	}

	nonPE := filepath.Join(tmp, "corrupt-hosts.exe")
	if err := os.WriteFile(nonPE, []byte("ELF-not-pe"), 0o644); err != nil {
		t.Fatalf("WriteFile nonPE: %v", err)
	}
	resCorrupt := ProbeHostsAndHelper(nonPE, hostsFile, []string{"portal.test"})
	if resCorrupt.Status != StatusCritical || resCorrupt.CanSelfHeal {
		t.Fatalf("ProbeHostsAndHelper corrupt PE = status %q canSelfHeal=%v, want critical/false", resCorrupt.Status, resCorrupt.CanSelfHeal)
	}

	resMissing := ProbeHostsAndHelper(filepath.Join(tmp, "missing.exe"), hostsFile, []string{"portal.test"})
	if resMissing.Status != StatusCritical || resMissing.CanSelfHeal {
		t.Fatalf("ProbeHostsAndHelper missing PE = status %q canSelfHeal=%v, want critical/false", resMissing.Status, resMissing.CanSelfHeal)
	}
}
