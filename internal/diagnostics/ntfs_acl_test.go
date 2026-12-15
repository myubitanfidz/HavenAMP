package diagnostics

import (
	"testing"
)

func TestEvaluateNTFSACL(t *testing.T) {
	t.Parallel()

	const (
		readMask  uint32 = 0x00120089 // FILE_GENERIC_READ | FILE_GENERIC_EXECUTE
		writeMask uint32 = 0x00120116 // FILE_WRITE_DATA | FILE_APPEND_DATA | ...
	)

	tests := []struct {
		name            string
		targets         []ACLTargetInspection
		wantStatus      Status
		wantCanSelfHeal bool
		wantAdmin       bool
	}{
		{
			name: "terproteksi bersih tanpa Users/Everyone",
			targets: []ACLTargetInspection{
				{
					Path:          `C:\HavenAMP\runtime\config`,
					Exists:        true,
					DACLProtected: true,
					Entries: []ACLEntry{
						{SID: "S-1-5-18", Mask: 0x001F01FF, Allow: true},
						{SID: "S-1-5-32-544", Mask: 0x001F01FF, Allow: true},
					},
				},
				{
					Path:          `C:\HavenAMP\runtime\etc\ssl`,
					Exists:        true,
					DACLProtected: true,
				},
				{
					Path:     `C:\HavenAMP\runtime\etc\ngrok`,
					Exists:   false,
					Optional: true,
				},
			},
			wantStatus:      StatusHealthy,
			wantCanSelfHeal: false,
			wantAdmin:       true,
		},
		{
			name: "pewarisan ACL masih aktif",
			targets: []ACLTargetInspection{
				{
					Path:          `C:\HavenAMP\runtime\config`,
					Exists:        true,
					DACLProtected: false,
				},
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "Users memiliki izin tulis",
			targets: []ACLTargetInspection{
				{
					Path:          `C:\HavenAMP\runtime\etc\ssl`,
					Exists:        true,
					DACLProtected: true,
					Entries: []ACLEntry{
						{SID: SIDUsers, Mask: writeMask, Allow: true},
					},
				},
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "Everyone memiliki izin tulis",
			targets: []ACLTargetInspection{
				{
					Path:          `C:\HavenAMP\runtime\config`,
					Exists:        true,
					DACLProtected: true,
					Entries: []ACLEntry{
						{SID: SIDEveryone, Mask: 0x40000000, Allow: true},
					},
				},
			},
			wantStatus:      StatusCritical,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "Users hanya memiliki izin baca pada folder terproteksi",
			targets: []ACLTargetInspection{
				{
					Path:          `C:\HavenAMP\runtime\config`,
					Exists:        true,
					DACLProtected: true,
					Entries: []ACLEntry{
						{SID: SIDUsers, Mask: readMask, Allow: true},
					},
				},
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: true,
			wantAdmin:       true,
		},
		{
			name: "folder wajib belum ada",
			targets: []ACLTargetInspection{
				{
					Path:     `C:\HavenAMP\runtime\config`,
					Exists:   false,
					Optional: false,
				},
				{
					Path:          `C:\HavenAMP\runtime\etc\ssl`,
					Exists:        true,
					DACLProtected: true,
				},
			},
			wantStatus:      StatusWarning,
			wantCanSelfHeal: false,
			wantAdmin:       true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := EvaluateNTFSACL(tc.targets)
			if got.ID != CheckIDNTFSACL {
				t.Errorf("ID = %q, want %q", got.ID, CheckIDNTFSACL)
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
