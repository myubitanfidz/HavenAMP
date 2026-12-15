package diagnostics

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIsValidCheckID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		id   CheckID
		want bool
	}{
		{name: "ntfs acl", id: CheckIDNTFSACL, want: true},
		{name: "ssl root ca", id: CheckIDSSLRootCA, want: true},
		{name: "port conflicts", id: CheckIDPortConflicts, want: true},
		{name: "hosts helper", id: CheckIDHostsHelper, want: true},
		{name: "empty", id: "", want: false},
		{name: "path traversal", id: "../hosts", want: false},
		{name: "unknown id", id: "mysql_backup", want: false},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsValidCheckID(tc.id); got != tc.want {
				t.Errorf("IsValidCheckID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestAllowedCheckIDsReturnsDefensiveCopy(t *testing.T) {
	t.Parallel()

	first := AllowedCheckIDs()
	if len(first) != 4 {
		t.Fatalf("len(AllowedCheckIDs()) = %d, want 4", len(first))
	}
	first[0] = "mutated"

	second := AllowedCheckIDs()
	if second[0] != CheckIDNTFSACL {
		t.Fatalf("AllowedCheckIDs() slice was mutated externally: got %q", second[0])
	}
}

func TestComputeOverallStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		items []CheckItem
		want  Status
	}{
		{name: "empty list", items: nil, want: StatusHealthy},
		{name: "all healthy", items: []CheckItem{{ID: CheckIDNTFSACL, Status: StatusHealthy}, {ID: CheckIDSSLRootCA, Status: StatusHealthy}}, want: StatusHealthy},
		{name: "warning escalates over healthy", items: []CheckItem{{ID: CheckIDNTFSACL, Status: StatusHealthy}, {ID: CheckIDPortConflicts, Status: StatusWarning}}, want: StatusWarning},
		{name: "critical overrides warning", items: []CheckItem{{ID: CheckIDPortConflicts, Status: StatusWarning}, {ID: CheckIDHostsHelper, Status: StatusCritical}}, want: StatusCritical},
		{name: "unknown status does not hide issue", items: []CheckItem{{ID: CheckIDNTFSACL, Status: Status("unexpected")}}, want: StatusWarning},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ComputeOverallStatus(tc.items); got != tc.want {
				t.Errorf("ComputeOverallStatus() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestContractJSONKeys(t *testing.T) {
	t.Parallel()

	res := HealResult{
		CheckID: CheckIDPortConflicts,
		Healed:  true,
		Message: "Port diperbarui",
		Recheck: CheckItem{
			ID:              CheckIDPortConflicts,
			Title:           "Konflik Port",
			Status:          StatusHealthy,
			Summary:         "Port 8080 tersedia",
			Details:         []string{"Port 80 dipakai PID 4"},
			CanSelfHeal:     true,
			RequiresAdmin:   false,
			SuggestedAction: "Gunakan port 8080",
			SuggestedPort:   8080,
		},
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(HealResult) failed: %v", err)
	}

	encoded := string(raw)
	requiredKeys := []string{
		`"checkId":"port_conflicts"`,
		`"healed":true`,
		`"recheck":{`,
		`"canSelfHeal":true`,
		`"requiresAdmin":false`,
		`"suggestedAction":"Gunakan port 8080"`,
		`"suggestedPort":8080`,
	}
	for _, key := range requiredKeys {
		if !strings.Contains(encoded, key) {
			t.Errorf("serialized HealResult missing %s; got %s", key, encoded)
		}
	}
}
