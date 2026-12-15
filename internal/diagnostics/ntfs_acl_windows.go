//go:build windows

package diagnostics

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"havenamp/internal/sys"
)

// ProbeNTFSACLWindows inspects the Win32 security descriptors of HavenAMP's hardened runtime directories.
func ProbeNTFSACLWindows(runtimeRoot string) []ACLTargetInspection {
	dirs := sys.SensitiveRuntimeDirs(runtimeRoot)
	targets := make([]ACLTargetInspection, 0, len(dirs))

	for _, dir := range dirs {
		optional := strings.EqualFold(filepath.Base(dir), "ngrok")
		targets = append(targets, inspectPathSecurityWindows(dir, optional))
	}
	return targets
}

func inspectPathSecurityWindows(path string, optional bool) ACLTargetInspection {
	res := ACLTargetInspection{
		Path:     path,
		Optional: optional,
	}

	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res
		}
		res.Exists = true
		res.Error = err.Error()
		return res
	}
	res.Exists = true

	if info.Mode()&os.ModeSymlink != 0 {
		res.Error = "target berupa symlink"
		return res
	}

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			res.UnsupportedFS = true
			return res
		}
		res.Error = err.Error()
		return res
	}

	ctrl, _, err := sd.Control()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.DACLProtected = (ctrl & windows.SE_DACL_PROTECTED) != 0

	dacl, _, err := sd.DACL()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if dacl == nil {
		res.NullDACL = true
		return res
	}

	res.Entries = make([]ACLEntry, 0, dacl.AceCount)
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil {
			continue
		}
		aceType := ace.Header.AceType
		if aceType != windows.ACCESS_ALLOWED_ACE_TYPE && aceType != windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() {
			continue
		}
		res.Entries = append(res.Entries, ACLEntry{
			SID:   sid.String(),
			Mask:  uint32(ace.Mask),
			Allow: aceType == windows.ACCESS_ALLOWED_ACE_TYPE,
		})
	}

	return res
}
