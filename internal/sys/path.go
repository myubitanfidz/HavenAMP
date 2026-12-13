//go:build windows

package sys

import (
    "errors"
    "fmt"
    "path/filepath"
    "strings"
    "unsafe"

    "golang.org/x/sys/windows"
    "golang.org/x/sys/windows/registry"
)

var procSendMessageTimeout = user32DLL.NewProc("SendMessageTimeoutW")

const (
    userEnvSubKey   = "Environment"
    pathValueName   = "Path"
    hwndBroadcast   = uintptr(0xffff)
    wmSettingChange = uintptr(0x001a)
    smtoAbortIfHung = uintptr(0x0002)
    broadcastWaitMS = uintptr(5000)
)

// MergePathEntries menyisipkan desiredEntries ke bagian depan PATH pengguna,
// membersihkan entri lama yang masih berada di bawah managedRoot, dan menjaga
// seluruh entri PATH manual pengguna di luar managedRoot tetap utuh.
func MergePathEntries(currentPath string, desiredEntries []string, managedRoot string) (string, bool) {
    normalizedRoot := normalizeDirPrefix(managedRoot)

    result := make([]string, 0)
    seen := make(map[string]struct{})

    for _, entry := range desiredEntries {
        cleaned := cleanPathEntry(entry)
        if cleaned == "" {
            continue
        }
        key := pathKey(cleaned)
        if _, exists := seen[key]; exists {
            continue
        }
        seen[key] = struct{}{}
        result = append(result, cleaned)
    }

    for _, rawEntry := range strings.Split(currentPath, ";") {
        trimmed := strings.TrimSpace(rawEntry)
        if trimmed == "" {
            continue
        }

        // Bersihkan entri lama di bawah runtime/bin agar tidak menumpuk saat versi atau path berubah.
        if normalizedRoot != "" && isUnderManagedRoot(trimmed, normalizedRoot) {
            continue
        }

        key := pathKey(trimmed)
        if _, exists := seen[key]; exists {
            continue
        }
        seen[key] = struct{}{}
        result = append(result, trimmed)
    }

    updated := strings.Join(result, ";")
    return updated, updated != currentPath
}

// ReadUserPath membaca nilai Path milik user saat ini dari HKCU\Environment tanpa butuh izin Admin.
func ReadUserPath() (string, uint32, error) {
    key, err := registry.OpenKey(registry.CURRENT_USER, userEnvSubKey, registry.QUERY_VALUE)
    if err != nil {
        return "", 0, fmt.Errorf("gagal membuka registry HKCU\\%s: %w", userEnvSubKey, err)
    }
    defer func() {
        _ = key.Close()
    }()

    val, valType, err := key.GetStringValue(pathValueName)
    if err != nil {
        if errors.Is(err, registry.ErrNotExist) {
            return "", registry.EXPAND_SZ, nil
        }
        return "", 0, fmt.Errorf("gagal membaca nilai User PATH: %w", err)
    }

    return val, valType, nil
}

// SyncUserPath menyinkronkan jalur runtime aktif (PHP, MySQL) ke User PATH Windows
// lalu mengirim sinyal WM_SETTINGCHANGE agar terminal baru langsung mengenalinya.
func SyncUserPath(desiredEntries []string, managedRoot string) (bool, error) {
    key, err := registry.OpenKey(registry.CURRENT_USER, userEnvSubKey, registry.QUERY_VALUE|registry.SET_VALUE)
    if err != nil {
        return false, fmt.Errorf("gagal membuka registry HKCU\\%s untuk menulis: %w", userEnvSubKey, err)
    }
    defer func() {
        _ = key.Close()
    }()

    currentVal, valType, err := key.GetStringValue(pathValueName)
    if err != nil {
        if errors.Is(err, registry.ErrNotExist) {
            currentVal = ""
            valType = registry.EXPAND_SZ
        } else {
            return false, fmt.Errorf("gagal membaca User PATH saat sinkronisasi: %w", err)
        }
    }

    updatedVal, changed := MergePathEntries(currentVal, desiredEntries, managedRoot)
    if !changed {
        return false, nil
    }

    // Pertahankan tipe EXPAND_SZ agar variabel seperti %USERPROFILE% di PATH lain tetap diekspansi Windows.
    if valType == registry.EXPAND_SZ || strings.Contains(updatedVal, "%") {
        if err := key.SetExpandStringValue(pathValueName, updatedVal); err != nil {
            return false, fmt.Errorf("gagal menulis User PATH (EXPAND_SZ): %w", err)
        }
    } else {
        if err := key.SetStringValue(pathValueName, updatedVal); err != nil {
            return false, fmt.Errorf("gagal menulis User PATH (SZ): %w", err)
        }
    }

    _ = BroadcastEnvironmentChange()
    return true, nil
}

// RemoveManagedUserPaths menghapus seluruh entri milik HavenAMP di bawah managedRoot dari User PATH.
func RemoveManagedUserPaths(managedRoot string) (bool, error) {
    return SyncUserPath(nil, managedRoot)
}

// BroadcastEnvironmentChange memberi tahu Windows Explorer dan proses baru bahwa
// variabel lingkungan user telah diperbarui.
func BroadcastEnvironmentChange() error {
    envPtr, err := windows.UTF16PtrFromString("Environment")
    if err != nil {
        return err
    }

    if err := procSendMessageTimeout.Find(); err != nil {
        return fmt.Errorf("SendMessageTimeoutW tidak tersedia: %w", err)
    }

    var result uintptr
    ret, _, callErr := procSendMessageTimeout.Call(
        hwndBroadcast,
        wmSettingChange,
        0,
        uintptr(unsafe.Pointer(envPtr)),
        smtoAbortIfHung,
        broadcastWaitMS,
        uintptr(unsafe.Pointer(&result)),
    )
    if ret == 0 {
        return fmt.Errorf("gagal broadcast WM_SETTINGCHANGE: %w", callErr)
    }
    return nil
}

func cleanPathEntry(entry string) string {
    trimmed := strings.TrimSpace(entry)
    if trimmed == "" {
        return ""
    }
    if strings.Contains(trimmed, "%") {
        return strings.TrimRight(trimmed, `\/`)
    }
    return strings.TrimRight(filepath.Clean(trimmed), `\/`)
}

func pathKey(entry string) string {
    return strings.ToLower(strings.TrimRight(strings.TrimSpace(entry), `\/`))
}

func normalizeDirPrefix(dir string) string {
    cleaned := cleanPathEntry(dir)
    if cleaned == "" {
        return ""
    }
    return strings.ToLower(cleaned) + `\`
}

func isUnderManagedRoot(entry string, normalizedRootWithSlash string) bool {
    if strings.Contains(entry, "%") {
        return false
    }
    candidate := strings.ToLower(strings.TrimRight(filepath.Clean(entry), `\/`))
    rootNoSlash := strings.TrimRight(normalizedRootWithSlash, `\`)
    return candidate == rootNoSlash || strings.HasPrefix(candidate, normalizedRootWithSlash)
}