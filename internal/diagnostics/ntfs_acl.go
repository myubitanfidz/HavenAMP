package diagnostics

import (
	"fmt"
	"strings"
)

const (
	// SIDUsers is the locale-independent well-known SID for the local Users group.
	SIDUsers = "S-1-5-32-545"
	// SIDEveryone is the locale-independent well-known SID for World / Everyone.
	SIDEveryone = "S-1-1-0"

	// aclWriteRightsMask covers Win32 file/directory write, delete, DAC/owner modification, and generic write bits.
	aclWriteRightsMask uint32 = 0x00000002 | // FILE_WRITE_DATA / FILE_ADD_FILE
		0x00000004 | // FILE_APPEND_DATA / FILE_ADD_SUBDIRECTORY
		0x00000010 | // FILE_WRITE_EA
		0x00000040 | // FILE_DELETE_CHILD
		0x00000100 | // FILE_WRITE_ATTRIBUTES
		0x00010000 | // DELETE
		0x00040000 | // WRITE_DAC
		0x00080000 | // WRITE_OWNER
		0x40000000 | // GENERIC_WRITE
		0x10000000 // GENERIC_ALL
)

// ACLEntry represents a parsed DACL ACE principal and access mask.
type ACLEntry struct {
	SID   string
	Mask  uint32
	Allow bool
}

// ACLTargetInspection captures the security descriptor state of a single filesystem path.
type ACLTargetInspection struct {
	Path          string
	Exists        bool
	Optional      bool
	UnsupportedFS bool
	DACLProtected bool
	NullDACL      bool
	Entries       []ACLEntry
	Error         string
}

// EvaluateNTFSACL evaluates inspected ACL targets without performing OS calls.
func EvaluateNTFSACL(targets []ACLTargetInspection) CheckItem {
	item := CheckItem{
		ID:            CheckIDNTFSACL,
		Title:         "Keamanan NTFS ACL",
		Details:       []string{},
		RequiresAdmin: true,
	}

	if len(targets) == 0 {
		item.Status = StatusWarning
		item.Summary = "Tidak ada target direktori sensitif yang diperiksa"
		return item
	}

	hasCritical := false
	hasWarning := false
	hasFixableIssue := false
	verifiedDirs := make([]string, 0, len(targets))

	for _, target := range targets {
		if !target.Exists {
			if target.Optional {
				continue
			}
			hasWarning = true
			item.Details = append(item.Details, fmt.Sprintf("Direktori belum tersedia: %s", target.Path))
			continue
		}

		if target.Error != "" {
			hasWarning = true
			item.Details = append(item.Details, fmt.Sprintf("Gagal memeriksa ACL %s: %s", target.Path, target.Error))
			continue
		}

		if target.UnsupportedFS {
			hasWarning = true
			item.Details = append(item.Details, fmt.Sprintf("Filesystem pada %s tidak mendukung NTFS ACL persisten", target.Path))
			continue
		}

		targetClean := true
		if target.NullDACL {
			hasCritical = true
			hasFixableIssue = true
			targetClean = false
			item.Details = append(item.Details, fmt.Sprintf("NULL DACL (akses penuh terbuka) pada %s", target.Path))
		} else if !target.DACLProtected {
			hasCritical = true
			hasFixableIssue = true
			targetClean = false
			item.Details = append(item.Details, fmt.Sprintf("Pewarisan ACL (inheritance) masih aktif pada %s", target.Path))
		}

		for _, entry := range target.Entries {
			if !entry.Allow {
				continue
			}
			label := principalLabelForSID(entry.SID)
			if label == "" {
				continue
			}
			if entry.Mask&aclWriteRightsMask != 0 {
				hasCritical = true
				hasFixableIssue = true
				targetClean = false
				item.Details = append(item.Details, fmt.Sprintf("%s memiliki izin tulis pada %s (mask 0x%08X)", label, target.Path, entry.Mask))
			} else if entry.Mask != 0 {
				hasWarning = true
				hasFixableIssue = true
				targetClean = false
				item.Details = append(item.Details, fmt.Sprintf("%s memiliki izin baca pada %s (mask 0x%08X)", label, target.Path, entry.Mask))
			}
		}

		if targetClean {
			verifiedDirs = append(verifiedDirs, target.Path)
		}
	}

	switch {
	case hasCritical:
		item.Status = StatusCritical
		item.Summary = "Ditemukan direktori runtime dengan ACL terbuka atau belum terproteksi"
		item.CanSelfHeal = true
		item.SuggestedAction = "Kunci ulang NTFS ACL direktori sensitif melalui havenamp-hosts.exe"
	case hasWarning:
		item.Status = StatusWarning
		if hasFixableIssue {
			item.Summary = "Izin baca non-admin atau kendala ACL terdeteksi pada direktori sensitif"
			item.CanSelfHeal = true
			item.SuggestedAction = "Kunci ulang NTFS ACL direktori sensitif melalui havenamp-hosts.exe"
		} else {
			item.Summary = "Sebagian direktori sensitif belum dibuat atau belum bisa diverifikasi"
			item.CanSelfHeal = false
		}
	default:
		item.Status = StatusHealthy
		item.Summary = fmt.Sprintf("Seluruh direktori sensitif (%d) terproteksi tanpa akses Users/Everyone", len(verifiedDirs))
		item.CanSelfHeal = false
		for _, dir := range verifiedDirs {
			item.Details = append(item.Details, fmt.Sprintf("Terproteksi (SE_DACL_PROTECTED): %s", dir))
		}
	}

	return item
}

func principalLabelForSID(sid string) string {
	switch strings.ToUpper(strings.TrimSpace(sid)) {
	case SIDUsers:
		return "Users (" + SIDUsers + ")"
	case SIDEveryone:
		return "Everyone (" + SIDEveryone + ")"
	default:
		return ""
	}
}
