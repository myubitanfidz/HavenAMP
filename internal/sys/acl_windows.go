//go:build windows

package sys

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	// fileAllAccess setara dengan Win32 FILE_ALL_ACCESS (0x001F01FF) agar NTFS menyimpan
	// satu ACE gabungan per SID pada direktori tanpa memecah GENERIC_ALL menjadi dua ACE.
	fileAllAccess windows.ACCESS_MASK = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF
)

type restrictedSID struct {
	sid         *windows.SID
	trusteeType windows.TRUSTEE_TYPE
}

// RestrictPathACL mengunci DACL NTFS pada satu file atau direktori agar non-inherited
// (SE_DACL_PROTECTED) dan hanya memberi akses penuh kepada SYSTEM, Administrators,
// serta user Windows aktif (menghapus izin Users/Authenticated Users/Everyone).
func RestrictPathACL(path string) error {
	cleaned, info, err := validateACLTarget(path)
	if err != nil {
		return err
	}

	sids, err := resolveRestrictedSIDs()
	if err != nil {
		return err
	}

	inheritance := uint32(windows.NO_INHERITANCE)
	if info.IsDir() {
		inheritance = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()

	entries := make([]windows.EXPLICIT_ACCESS, 0, len(sids))
	for _, item := range sids {
		pinner.Pin(item.sid)
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileAllAccess,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  item.trusteeType,
				TrusteeValue: windows.TrusteeValueFromSID(item.sid),
			},
		})
	}

	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return fmt.Errorf("gagal menyusun NTFS DACL untuk %s: %w", cleaned, err)
	}

	secInfo := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION,
	)
	if err := windows.SetNamedSecurityInfo(cleaned, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		// Volume non-NTFS (mis. flashdisk FAT32/exFAT) tidak mendukung persistent ACL.
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return nil
		}
		return fmt.Errorf("gagal menerapkan NTFS ACL pada %s: %w", cleaned, err)
	}

	return nil
}

// RestrictTreeACL menerapkan pembatasan NTFS ACL secara rekursif dan idempoten pada
// sebuah direktori beserta seluruh file dan subdirektori di dalamnya (melewati symlink).
func RestrictTreeACL(dirPath string) error {
	cleaned, info, err := validateACLTarget(dirPath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("target ACL tree %s bukan direktori", cleaned)
	}

	if err := RestrictPathACL(cleaned); err != nil {
		return err
	}

	var errs []error
	walkErr := filepath.WalkDir(cleaned, func(entryPath string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			return nil
		}
		if entryPath == cleaned {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if aclErr := RestrictPathACL(entryPath); aclErr != nil {
			errs = append(errs, aclErr)
		}
		return nil
	})
	if walkErr != nil {
		errs = append(errs, walkErr)
	}

	return errors.Join(errs...)
}

// SensitiveRuntimeDirs mengembalikan daftar direktori sensitif terurut di bawah runtimeRoot
// yang dikunci ACL-nya oleh HavenAMP.
func SensitiveRuntimeDirs(runtimeRoot string) []string {
	cleanedRoot := filepath.Clean(strings.TrimSpace(runtimeRoot))
	return []string{
		filepath.Join(cleanedRoot, "config"),
		filepath.Join(cleanedRoot, "etc", "ssl"),
		filepath.Join(cleanedRoot, "etc", "ngrok"),
	}
}

// HardenSensitiveRuntimePaths mengunci ACL pada direktori sensitif runtime HavenAMP
// (config, etc/ssl, etc/ngrok) yang sudah ada di disk secara idempoten (aman untuk
// fresh install maupun upgrade dari v1.5.0).
func HardenSensitiveRuntimePaths(runtimeRoot string) error {
	trimmed := strings.TrimSpace(runtimeRoot)
	if trimmed == "" {
		return errors.New("path runtimeRoot tidak boleh kosong")
	}
	if isUNCPath(trimmed) {
		return fmt.Errorf("path jaringan UNC tidak diizinkan untuk ACL: %s", trimmed)
	}

	cleanedRoot := filepath.Clean(trimmed)
	sensitiveDirs := SensitiveRuntimeDirs(cleanedRoot)

	var errs []error
	for _, dir := range sensitiveDirs {
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("gagal memeriksa direktori sensitif %s: %w", dir, err))
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if err := RestrictTreeACL(dir); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func validateACLTarget(path string) (string, os.FileInfo, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", nil, errors.New("path target ACL tidak boleh kosong")
	}
	if isUNCPath(trimmed) {
		return "", nil, fmt.Errorf("path jaringan UNC tidak diizinkan untuk ACL: %s", trimmed)
	}

	cleaned := filepath.Clean(trimmed)
	if isUNCPath(cleaned) {
		return "", nil, fmt.Errorf("path jaringan UNC tidak diizinkan untuk ACL: %s", cleaned)
	}

	info, err := os.Lstat(cleaned)
	if err != nil {
		return "", nil, fmt.Errorf("target ACL %s tidak dapat diakses: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", nil, fmt.Errorf("menolak mengubah ACL pada symlink %s", cleaned)
	}
	return cleaned, info, nil
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func resolveRestrictedSIDs() ([]restrictedSID, error) {
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, fmt.Errorf("gagal menyelesaikan SID SYSTEM: %w", err)
	}
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, fmt.Errorf("gagal menyelesaikan SID Administrators: %w", err)
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || tokenUser == nil || tokenUser.User.Sid == nil {
		return nil, fmt.Errorf("gagal menyelesaikan SID user Windows aktif: %w", err)
	}

	sids := []restrictedSID{
		{sid: sysSID, trusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP},
		{sid: adminSID, trusteeType: windows.TRUSTEE_IS_ALIAS},
	}
	userSID := tokenUser.User.Sid
	if !userSID.Equals(sysSID) && !userSID.Equals(adminSID) {
		sids = append(sids, restrictedSID{sid: userSID, trusteeType: windows.TRUSTEE_IS_USER})
	}
	return sids, nil
}
