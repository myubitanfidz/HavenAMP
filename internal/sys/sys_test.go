//go:build windows

package sys

import (
    "errors"
    "os"
    "path/filepath"
    "reflect"
    "strings"
    "testing"
    "time"
)

func TestMergePathEntriesPreservesUserPathsAndPrunesManaged(t *testing.T) {
    managedRoot := `D:\HavenAMP\runtime\bin`
    existing := strings.Join([]string{
        `C:\Users\User\go\bin`,
        `D:\HavenAMP\runtime\bin\php\php-8.2`,
        `C:\Program Files\Git\cmd`,
        `%USERPROFILE%\AppData\Local\Programs\Python`,
    }, ";")

    desired := []string{
        `D:\HavenAMP\runtime\bin\php\current`,
        `D:\HavenAMP\runtime\bin\mysql\bin`,
        `D:\HavenAMP\runtime\bin\php\current\`, // Duplikat dengan trailing slash harus dibersihkan
    }

    merged, changed := MergePathEntries(existing, desired, managedRoot)
    if !changed {
        t.Fatalf("MergePathEntries seharusnya menandai adanya perubahan")
    }

    parts := strings.Split(merged, ";")
    expectedOrder := []string{
        `D:\HavenAMP\runtime\bin\php\current`,
        `D:\HavenAMP\runtime\bin\mysql\bin`,
        `C:\Users\User\go\bin`,
        `C:\Program Files\Git\cmd`,
        `%USERPROFILE%\AppData\Local\Programs\Python`,
    }

    if len(parts) != len(expectedOrder) {
        t.Fatalf("jumlah entri PATH tidak sesuai: dapat %v, harap %v", parts, expectedOrder)
    }
    for i := range expectedOrder {
        if parts[i] != expectedOrder[i] {
            t.Fatalf("entri indeks %d tidak cocok: dapat %q, harap %q", i, parts[i], expectedOrder[i])
        }
    }

    // Memanggil ulang dengan hasil yang sama harus idempoten (changed == false).
    _, secondChanged := MergePathEntries(merged, desired, managedRoot)
    if secondChanged {
        t.Fatalf("MergePathEntries seharusnya idempoten saat tidak ada perubahan")
    }
}

func TestPHPVersionDiscoveryAndJunctionSwitch(t *testing.T) {
    // Gunakan folder dengan spasi untuk memastikan mklink /J aman pada path berspasi.
    phpBase := filepath.Join(t.TempDir(), "my runtime", "bin", "php")
    php82 := filepath.Join(phpBase, "php-8.2")
    php83 := filepath.Join(phpBase, "php-8.3")

    for _, dir := range []string{php82, php83} {
        if err := os.MkdirAll(dir, 0o755); err != nil {
            t.Fatalf("gagal membuat folder PHP uji: %v", err)
        }
        if err := os.WriteFile(filepath.Join(dir, "php-cgi.exe"), []byte("stub"), 0o644); err != nil {
            t.Fatalf("gagal membuat stub php-cgi.exe: %v", err)
        }
        if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte(filepath.Base(dir)), 0o644); err != nil {
            t.Fatalf("gagal membuat marker.txt: %v", err)
        }
    }

    if _, err := SwitchPHPVersion(phpBase, "php-8.2"); err != nil {
        t.Fatalf("SwitchPHPVersion ke php-8.2 gagal: %v", err)
    }

    marker82, err := os.ReadFile(filepath.Join(phpBase, "current", "marker.txt"))
    if err != nil || string(marker82) != "php-8.2" {
        t.Fatalf("junction current tidak menunjuk ke php-8.2: %q (%v)", string(marker82), err)
    }

    // Pindah ke php-8.3 dan pastikan file di php-8.2 tetap utuh (tidak terhapus saat junction diganti).
    if _, err := SwitchPHPVersion(phpBase, "php-8.3"); err != nil {
        t.Fatalf("SwitchPHPVersion ke php-8.3 gagal: %v", err)
    }

    if !fileExists(filepath.Join(php82, "marker.txt")) {
        t.Fatalf("file di dalam target php-8.2 ikut terhapus saat junction diganti")
    }

    versions, err := ListPHPVersions(phpBase)
    if err != nil {
        t.Fatalf("ListPHPVersions gagal: %v", err)
    }
    if len(versions) != 2 {
        t.Fatalf("jumlah versi terdeteksi seharusnya 2, dapat %d", len(versions))
    }
    if versions[0].Name != "php-8.3" || !versions[0].Active {
        t.Fatalf("php-8.3 seharusnya berada paling atas dan berstatus Active: %+v", versions)
    }
    if versions[1].Name != "php-8.2" || versions[1].Active {
        t.Fatalf("php-8.2 seharusnya berstatus tidak aktif: %+v", versions)
    }
}

func TestPHPIniParseAndToggleExtensions(t *testing.T) {
    phpDir := t.TempDir()
    extDir := filepath.Join(phpDir, "ext")
    if err := os.MkdirAll(extDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder ext: %v", err)
    }
    for _, dll := range []string{"php_pdo_mysql.dll", "php_openssl.dll", "php_intl.dll"} {
        if err := os.WriteFile(filepath.Join(extDir, dll), []byte("dll"), 0o644); err != nil {
            t.Fatalf("gagal membuat stub %s: %v", dll, err)
        }
    }

    iniPath := filepath.Join(phpDir, "php.ini")
    sampleIni := strings.Join([]string{
        "[PHP]",
        "; Directory in which the loadable extensions reside.",
        ";extension_dir = \"./\"",
        "; On windows:",
        ";extension_dir = \"ext\"",
        "",
        ";extension=curl",
        "extension=openssl",
        ";extension=pdo_mysql",
        ";extension=msql.so",
        ";zend_extension=opcache",
    }, "\r\n") + "\r\n"

    if err := os.WriteFile(iniPath, []byte(sampleIni), 0o644); err != nil {
        t.Fatalf("gagal menulis php.ini uji: %v", err)
    }

    if err := SetPHPExtension(iniPath, "pdo_mysql", true); err != nil {
        t.Fatalf("gagal mengaktifkan pdo_mysql: %v", err)
    }
    if err := SetPHPExtension(iniPath, "openssl", false); err != nil {
        t.Fatalf("gagal menonaktifkan openssl: %v", err)
    }
    if err := SetPHPExtension(iniPath, "intl", true); err != nil {
        t.Fatalf("gagal menambah ekstensi intl: %v", err)
    }

    updatedRaw, err := os.ReadFile(iniPath)
    if err != nil {
        t.Fatalf("gagal membaca ulang php.ini: %v", err)
    }
    updated := string(updatedRaw)

    for _, mustExist := range []string{
        `extension_dir = "ext"`,
        "extension=pdo_mysql",
        ";extension=openssl",
        "extension=intl",
    } {
        if !strings.Contains(updated, mustExist) {
            t.Fatalf("php.ini tidak memuat %q:\n%s", mustExist, updated)
        }
    }

    parsed, err := ParsePHPExtensions(iniPath, phpDir)
    if err != nil {
        t.Fatalf("ParsePHPExtensions gagal: %v", err)
    }

    statusByName := make(map[string]PHPExtension)
    for _, ext := range parsed {
        statusByName[ext.Name] = ext
    }

    if !statusByName["pdo_mysql"].Enabled || !statusByName["pdo_mysql"].Available {
        t.Fatalf("pdo_mysql seharusnya Enabled dan Available: %+v", statusByName["pdo_mysql"])
    }
    if statusByName["openssl"].Enabled {
        t.Fatalf("openssl seharusnya tidak aktif setelah dimatikan: %+v", statusByName["openssl"])
    }
    if !statusByName["intl"].Enabled || !statusByName["intl"].Available {
        t.Fatalf("intl seharusnya Enabled dan Available: %+v", statusByName["intl"])
    }
    if _, hasUnixSo := statusByName["msql"]; hasUnixSo {
        t.Fatalf("contoh Unix msql.so seharusnya diabaikan di Windows")
    }
}

func TestEnsurePHPDevDefaultsTunesDefaultsAndPreservesCustomAndOpcacheBlock(t *testing.T) {
    iniPath := filepath.Join(t.TempDir(), "php.ini")
    initial := strings.Join([]string{
        "[PHP]",
        "post_max_size = 8M",
        ";extension_dir = \"./\"",
        ";extension_dir = \"ext\"",
        "upload_max_filesize = 2M",
        ";opcache.revalidate_freq=2",
        "; >>> HAVENAMP_OPCACHE_TUNING",
        "opcache.enable=1",
        "opcache.revalidate_freq=2",
        "; <<< HAVENAMP_OPCACHE_TUNING",
    }, "\r\n") + "\r\n"

    if err := os.WriteFile(iniPath, []byte(initial), 0o644); err != nil {
        t.Fatalf("gagal menulis php.ini uji: %v", err)
    }

    changed, err := EnsurePHPDevDefaults(iniPath)
    if err != nil {
        t.Fatalf("EnsurePHPDevDefaults gagal: %v", err)
    }
    if !changed {
        t.Fatalf("EnsurePHPDevDefaults seharusnya melaporkan perubahan pada pemanggilan pertama")
    }

    updatedRaw, err := os.ReadFile(iniPath)
    if err != nil {
        t.Fatalf("gagal membaca ulang php.ini: %v", err)
    }
    updated := string(updatedRaw)

    for _, want := range []string{
        `extension_dir = "ext"`,
        "upload_max_filesize = 64M",
        "post_max_size = 64M",
        "opcache.revalidate_freq = 0",
        "; >>> HAVENAMP_OPCACHE_TUNING",
        "opcache.enable=1",
        "; <<< HAVENAMP_OPCACHE_TUNING",
    } {
        if !strings.Contains(updated, want) {
            t.Fatalf("php.ini tidak memuat %q:\n%s", want, updated)
        }
    }

    changedAgain, err := EnsurePHPDevDefaults(iniPath)
    if err != nil || changedAgain {
        t.Fatalf("pemanggilan kedua seharusnya idempoten: changed=%v err=%v", changedAgain, err)
    }

    // Pastikan nilai kustom pengguna tidak ditimpa.
    custom := strings.Replace(updated, "upload_max_filesize = 64M", "upload_max_filesize = 256M", 1)
    if err := os.WriteFile(iniPath, []byte(custom), 0o644); err != nil {
        t.Fatalf("gagal menulis php.ini kustom: %v", err)
    }
    changedCustom, err := EnsurePHPDevDefaults(iniPath)
    if err != nil || changedCustom {
        t.Fatalf("nilai kustom pengguna seharusnya dipertahankan tanpa perubahan: changed=%v err=%v", changedCustom, err)
    }
    afterCustom, _ := os.ReadFile(iniPath)
    if !strings.Contains(string(afterCustom), "upload_max_filesize = 256M") {
        t.Fatalf("nilai kustom upload_max_filesize hilang:\n%s", string(afterCustom))
    }
}

func TestEnableAvailableExtensionsBatchWritePreservesCustomBlocks(t *testing.T) {
    phpDir := t.TempDir()
    extDir := filepath.Join(phpDir, "ext")
    if err := os.MkdirAll(extDir, 0o755); err != nil {
        t.Fatalf("gagal membuat folder ext: %v", err)
    }
    for _, dll := range []string{"php_curl.dll", "php_mbstring.dll", "php_pdo_mysql.dll"} {
        if err := os.WriteFile(filepath.Join(extDir, dll), []byte("dll"), 0o644); err != nil {
            t.Fatalf("gagal membuat stub %s: %v", dll, err)
        }
    }

    iniPath := filepath.Join(phpDir, "php.ini")
    initial := strings.Join([]string{
        "[PHP]",
        ";extension_dir = \"ext\"",
        ";extension=curl",
        ";extension=mbstring",
        ";extension=imagick",
        "; >>> HAVENAMP_OPCACHE_TUNING",
        "opcache.enable=1",
        "opcache.memory_consumption=128",
        "; <<< HAVENAMP_OPCACHE_TUNING",
    }, "\r\n") + "\r\n"

    if err := os.WriteFile(iniPath, []byte(initial), 0o644); err != nil {
        t.Fatalf("gagal menulis php.ini uji: %v", err)
    }

    enabled, err := EnableAvailableExtensions(iniPath, phpDir, []string{"curl", "mbstring", "pdo_mysql", "imagick"})
    if err != nil {
        t.Fatalf("EnableAvailableExtensions gagal: %v", err)
    }
    if len(enabled) != 3 {
        t.Fatalf("jumlah ekstensi aktif seharusnya 3, dapat %v", enabled)
    }

    updatedRaw, err := os.ReadFile(iniPath)
    if err != nil {
        t.Fatalf("gagal membaca php.ini hasil: %v", err)
    }
    updated := string(updatedRaw)
    for _, want := range []string{
        `extension_dir = "ext"`,
        "extension=curl",
        "extension=mbstring",
        "extension=pdo_mysql",
        ";extension=imagick",
        "; >>> HAVENAMP_OPCACHE_TUNING",
        "opcache.memory_consumption=128",
        "; <<< HAVENAMP_OPCACHE_TUNING",
    } {
        if !strings.Contains(updated, want) {
            t.Fatalf("php.ini hasil batch tidak memuat %q:\n%s", want, updated)
        }
    }

    infoBefore, err := os.Stat(iniPath)
    if err != nil {
        t.Fatalf("stat gagal: %v", err)
    }
    time.Sleep(25 * time.Millisecond)

    if _, err := EnableAvailableExtensions(iniPath, phpDir, []string{"curl", "mbstring", "pdo_mysql", "imagick"}); err != nil {
        t.Fatalf("pemanggilan kedua EnableAvailableExtensions gagal: %v", err)
    }
    infoAfter, err := os.Stat(iniPath)
    if err != nil {
        t.Fatalf("stat ulang gagal: %v", err)
    }
    if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
        t.Fatalf("php.ini tidak boleh ditulis ulang saat tidak ada perubahan: before=%v after=%v", infoBefore.ModTime(), infoAfter.ModTime())
    }
}

func TestValidateVersionFolderNameAndJunctionSecurity(t *testing.T) {
    for _, valid := range []string{"8.3.10", "php-8.4.1_nts"} {
        if err := validateVersionFolderName(valid); err != nil {
            t.Fatalf("nama versi valid %q ditolak: %v", valid, err)
        }
    }
    for _, bad := range []string{"", " ", "current", ".", "..", "../8.3", `8.3\..\x`, "8.3 & calc", "8.3|whoami", "8.3^x", "%TEMP%", "8.3(1)", `8.3"x`, " 8.3 "} {
        if err := validateVersionFolderName(bad); err == nil {
            t.Fatalf("nama versi berbahaya %q seharusnya ditolak", bad)
        }
    }

    tmp := t.TempDir()
    v1 := filepath.Join(tmp, "8.2")
    v2 := filepath.Join(tmp, "8.3")
    link := filepath.Join(tmp, "current")
    for _, d := range []string{v1, v2} {
        if err := os.MkdirAll(d, 0o755); err != nil {
            t.Fatalf("gagal membuat folder uji %s: %v", d, err)
        }
    }

    if err := CreateOrReplaceJunction(link, filepath.Join(tmp, "8.3 & calc")); err == nil {
        t.Fatalf("CreateOrReplaceJunction seharusnya menolak path dengan metakarakter shell")
    }

    if err := CreateOrReplaceJunction(link, v1); err != nil {
        t.Fatalf("gagal membuat junction awal: %v", err)
    }

    origRunner := runMklinkJunction
    t.Cleanup(func() { runMklinkJunction = origRunner })
    runMklinkJunction = func(absLink, absTarget string) error {
        if strings.EqualFold(filepath.Clean(absTarget), filepath.Clean(v2)) {
            return errors.New("simulasi gagal mklink")
        }
        return origRunner(absLink, absTarget)
    }

    if err := CreateOrReplaceJunction(link, v2); err == nil {
        t.Fatalf("CreateOrReplaceJunction seharusnya gagal saat mklink error")
    }
    restored, err := ReadJunctionTarget(link)
    if err != nil {
        t.Fatalf("junction lama gagal dipulihkan setelah rollback: %v", err)
    }
    if !strings.EqualFold(filepath.Clean(restored), filepath.Clean(v1)) {
        t.Fatalf("target rollback salah: dapat %q, ingin %q", restored, v1)
    }
}

func TestPHPIniUnifiedHelpers(t *testing.T) {
    safeCases := []struct {
        input string
        want  bool
    }{
        {"curl", true},
        {"pdo_mysql", true},
        {"zend-opcache", true},
        {"", false},
        {"2gd", false},
        {"-bad", false},
        {"curl.dll", false},
        {"../evil", false},
        {"curl;evil", false},
        {strings.Repeat("a", MaxPHPExtensionNameLen), true},
        {strings.Repeat("a", MaxPHPExtensionNameLen+1), false},
    }
    for _, tc := range safeCases {
        if got := IsSafePHPExtensionName(tc.input); got != tc.want {
            t.Fatalf("IsSafePHPExtensionName(%q) = %v, want %v", tc.input, got, tc.want)
        }
    }

    normCases := []struct {
        raw    string
        want   string
        wantOK bool
    }{
        {"php_curl.dll", "curl", true},
        {"  PHP_PDO_MYSQL.DLL ", "pdo_mysql", true},
        {"modulename", "", false},
        {"msql.so", "", false},
        {"../evil.dll", "", false},
    }
    for _, tc := range normCases {
        got, ok := NormalizePHPExtensionToken(tc.raw)
        if ok != tc.wantOK || got != tc.want {
            t.Fatalf("NormalizePHPExtensionToken(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.wantOK)
        }
    }

    lines, sep := SplitLinesPreserveEnding("; header\r\nextension=php_curl.dll\r\n;extension=intl\r\n[Session]\r\n")
    if sep != "\r\n" {
        t.Fatalf("sep = %q, want CRLF", sep)
    }

    lines, _ = EnsurePHPExtensionDirLines(lines)
    lines, _ = MutatePHPExtensionLine(lines, "mbstring", true)
    lines, _ = MutatePHPExtensionLine(lines, "opcache", true)
    joined := strings.Join(lines, sep)
    wantOrder := "extension=php_curl.dll\r\n;extension=intl\r\nextension=mbstring\r\nzend_extension=opcache\r\n[Session]"
    if !strings.Contains(joined, wantOrder) {
        t.Fatalf("new extensions must be inserted right after lastExtLineIdx before [Session]:\n%s", joined)
    }

    // Even when commented as ;extension=opcache or ;extension=xdebug, enabling forces zend_extension=.
    wrongCommented := []string{";extension=opcache", ";extension=xdebug", "extension=opcache"}
    wrongCommented, changed := MutatePHPExtensionLine(wrongCommented, "opcache", true)
    if !changed || wrongCommented[2] != "zend_extension=opcache" {
        t.Fatalf("active extension=opcache must be upgraded to zend_extension=opcache, got %v (changed=%v)", wrongCommented, changed)
    }
    wrongCommented, changed = MutatePHPExtensionLine(wrongCommented, "xdebug", true)
    if !changed || wrongCommented[1] != "zend_extension=xdebug" {
        t.Fatalf("commented ;extension=xdebug must enable as zend_extension=xdebug, got %v (changed=%v)", wrongCommented, changed)
    }

    active := ParseActivePHPExtensions(wrongCommented)
    wantActive := map[string]bool{"opcache": true, "xdebug": true}
    if !reflect.DeepEqual(active, wantActive) {
        t.Fatalf("ParseActivePHPExtensions = %v, want %v", active, wantActive)
    }
}