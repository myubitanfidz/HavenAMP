package diagnostics

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"havenamp/internal/vhost"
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
			name: "domain hanya terpetakan ke IPv6 ::1 tanpa IPv4 127.0.0.1",
			snap: HostsHelperSnapshot{
				HelperPath:      `C:\HavenAMP\havenamp-hosts.exe`,
				HelperValid:     true,
				HostsPath:       `C:\Windows\System32\drivers\etc\hosts`,
				HostsContent:    "::1\tapp-satu.test\n",
				ExpectedDomains: []string{"app-satu.test"},
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "domain campuran IPv4 127.0.0.1 dan IPv6 ::1",
			snap: HostsHelperSnapshot{
				HelperPath:  `C:\HavenAMP\havenamp-hosts.exe`,
				HelperValid: true,
				HostsPath:   `C:\Windows\System32\drivers\etc\hosts`,
				HostsContent: "127.0.0.1\tapp-satu.test\n" +
					"::1\tapp-satu.test\n",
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
			if strings.Contains(tc.name, "::1") && !strings.Contains(strings.Join(got.Details, "\n"), "127.0.0.1") {
				t.Errorf("Details seharusnya menyebut 127.0.0.1, dapat: %v", got.Details)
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

func TestHostsHelperSelfHealDeduplicatesUnmanagedEntries(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	helperPath := filepath.Join(tmp, "havenamp-hosts.exe")
	if err := os.WriteFile(helperPath, []byte("MZ\x90\x00stub-pe"), 0o644); err != nil {
		t.Fatalf("WriteFile helper: %v", err)
	}

	hostsPath := filepath.Join(tmp, "hosts")
	initialHosts := strings.Join([]string{
		"# Windows default",
		"127.0.0.1\tlocalhost",
		"127.0.0.1   ayyubitanfidz.test",
		"127.0.0.1   masyubi-web.test",
		"127.0.0.1   db.test",
		vhost.HostsBlockStart,
		"127.0.0.1   db.test",
		vhost.HostsBlockEnd,
	}, "\r\n") + "\r\n"
	if err := os.WriteFile(hostsPath, []byte(initialHosts), 0o644); err != nil {
		t.Fatalf("WriteFile hosts: %v", err)
	}

	expectedDomains := []string{"db.test"}
	engine := NewEngine(Deps{
		Probes: map[CheckID]ProbeFunc{
			CheckIDHostsHelper: func(ctx context.Context) (CheckItem, error) {
				return ProbeHostsAndHelper(helperPath, hostsPath, expectedDomains), nil
			},
		},
		Healers: map[CheckID]HealFunc{
			CheckIDHostsHelper: func(ctx context.Context) (string, error) {
				if err := vhost.SyncHostsFile(hostsPath, expectedDomains); err != nil {
					return "", err
				}
				return "File hosts disinkronkan", nil
			},
		},
	})

	ctx := context.Background()
	initial, err := engine.RunOne(ctx, CheckIDHostsHelper)
	if err != nil {
		t.Fatalf("RunOne awal gagal: %v", err)
	}
	if initial.Status != StatusWarning || !initial.CanSelfHeal {
		t.Fatalf("status awal = (%q, canSelfHeal=%v), want (%q, true)", initial.Status, initial.CanSelfHeal, StatusWarning)
	}
	if !strings.Contains(strings.Join(initial.Details, "\n"), "db.test (2x)") {
		t.Fatalf("detail awal seharusnya melaporkan db.test (2x), dapat: %v", initial.Details)
	}

	res, err := engine.SelfHeal(ctx, CheckIDHostsHelper)
	if err != nil {
		t.Fatalf("SelfHeal gagal: %v", err)
	}
	if !res.Healed {
		t.Fatalf("SelfHeal.Healed = false, want true (msg=%q recheck=%+v)", res.Message, res.Recheck)
	}
	if res.Recheck.Status != StatusHealthy || res.Recheck.CanSelfHeal {
		t.Fatalf("recheck setelah heal = (%q, canSelfHeal=%v), want (%q, false) details=%v", res.Recheck.Status, res.Recheck.CanSelfHeal, StatusHealthy, res.Recheck.Details)
	}
	for _, detail := range res.Recheck.Details {
		if strings.Contains(strings.ToLower(detail), "duplikat") {
			t.Fatalf("recheck tidak boleh masih memuat duplikat: %v", res.Recheck.Details)
		}
	}

	rawAfter, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("ReadFile hosts setelah heal: %v", err)
	}
	parsed := ParseHostsContent(string(rawAfter))
	if len(parsed["db.test"]) != 1 {
		t.Fatalf("jumlah entri db.test setelah heal = %d (%v), want 1", len(parsed["db.test"]), parsed["db.test"])
	}
	for _, preserved := range []string{"ayyubitanfidz.test", "masyubi-web.test", "localhost"} {
		ips := parsed[preserved]
		if len(ips) != 1 || ips[0] != "127.0.0.1" {
			t.Fatalf("entri %s tidak terjaga: %v", preserved, ips)
		}
	}
}

func TestHostsHelperSelfHealFixesIPv6OnlyAndPreservesLocalhost(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	helperPath := filepath.Join(tmp, "havenamp-hosts.exe")
	if err := os.WriteFile(helperPath, []byte("MZ\x90\x00stub-pe"), 0o644); err != nil {
		t.Fatalf("WriteFile helper: %v", err)
	}

	hostsPath := filepath.Join(tmp, "hosts")
	initialHosts := strings.Join([]string{
		"127.0.0.1\tlocalhost",
		"::1\tlocalhost",
		"::1\tipv6only.test",
		"::1\tmixed.test",
		"127.0.0.1\tmixed.test",
	}, "\r\n") + "\r\n"
	if err := os.WriteFile(hostsPath, []byte(initialHosts), 0o644); err != nil {
		t.Fatalf("WriteFile hosts: %v", err)
	}

	expectedDomains := []string{"ipv6only.test", "mixed.test"}
	engine := NewEngine(Deps{
		Probes: map[CheckID]ProbeFunc{
			CheckIDHostsHelper: func(ctx context.Context) (CheckItem, error) {
				return ProbeHostsAndHelper(helperPath, hostsPath, expectedDomains), nil
			},
		},
		Healers: map[CheckID]HealFunc{
			CheckIDHostsHelper: func(ctx context.Context) (string, error) {
				if err := vhost.SyncHostsFile(hostsPath, expectedDomains); err != nil {
					return "", err
				}
				return "File hosts disinkronkan", nil
			},
		},
	})

	ctx := context.Background()
	initial, err := engine.RunOne(ctx, CheckIDHostsHelper)
	if err != nil {
		t.Fatalf("RunOne awal gagal: %v", err)
	}
	if initial.Status != StatusWarning || !initial.CanSelfHeal {
		t.Fatalf("status awal = (%q, canSelfHeal=%v), want (%q, true)", initial.Status, initial.CanSelfHeal, StatusWarning)
	}
	joinedDetails := strings.Join(initial.Details, "\n")
	if !strings.Contains(joinedDetails, "127.0.0.1") {
		t.Fatalf("detail awal seharusnya menyebut 127.0.0.1, dapat: %v", initial.Details)
	}

	res, err := engine.SelfHeal(ctx, CheckIDHostsHelper)
	if err != nil {
		t.Fatalf("SelfHeal gagal: %v", err)
	}
	if !res.Healed {
		t.Fatalf("SelfHeal.Healed = false, want true (msg=%q recheck=%+v)", res.Message, res.Recheck)
	}
	if res.Recheck.Status != StatusHealthy || res.Recheck.CanSelfHeal {
		t.Fatalf("recheck setelah heal = (%q, canSelfHeal=%v), want (%q, false) details=%v", res.Recheck.Status, res.Recheck.CanSelfHeal, StatusHealthy, res.Recheck.Details)
	}

	rawAfter, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("ReadFile hosts setelah heal: %v", err)
	}
	parsed := ParseHostsContent(string(rawAfter))
	for _, domain := range expectedDomains {
		ips := parsed[domain]
		if len(ips) != 1 || ips[0] != "127.0.0.1" {
			t.Fatalf("entri %s setelah heal = %v, want [127.0.0.1]", domain, ips)
		}
	}
	localhostIPs := parsed["localhost"]
	if len(localhostIPs) != 2 || localhostIPs[0] != "127.0.0.1" || localhostIPs[1] != "::1" {
		t.Fatalf("entri localhost (termasuk ::1) tidak terjaga: %v", localhostIPs)
	}
}
