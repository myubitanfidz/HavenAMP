package config

import (
    "encoding/json"
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "testing"
)

func TestValidateAppConfig(t *testing.T) {
    valid := DefaultAppConfig()
    if err := Validate(valid); err != nil {
        t.Fatalf("DefaultAppConfig seharusnya valid, dapat error: %v", err)
    }

    clashHTTPS := DefaultAppConfig()
    clashHTTPS.Ports.HTTPS = 80
    if err := Validate(clashHTTPS); err == nil {
        t.Fatalf("bentrok port HTTP dan HTTPS seharusnya ditolak")
    }

    clashPHPRange := DefaultAppConfig()
    clashPHPRange.Ports.PHPCGIBase = 3304
    clashPHPRange.PHPPoolWorkers = 4 // mencakup 3304, 3305, 3306 (bentrok MySQL)
    if err := Validate(clashPHPRange); err == nil {
        t.Fatalf("bentrok rentang port PHP dengan MySQL seharusnya ditolak")
    }

    tooManyWorkers := DefaultAppConfig()
    tooManyWorkers.PHPPoolWorkers = 32
    if err := Validate(tooManyWorkers); err == nil {
        t.Fatalf("worker PHP melebihi batas maksimal seharusnya ditolak")
    }

    overflowPort := DefaultAppConfig()
    overflowPort.Ports.PHPCGIBase = 65534
    overflowPort.PHPPoolWorkers = 4
    if err := Validate(overflowPort); err == nil {
        t.Fatalf("rentang port PHP melebihi 65535 seharusnya ditolak")
    }

    validNgrok := DefaultAppConfig()
    validNgrok.ShareProvider = ProviderNgrok
    if err := Validate(validNgrok); err != nil {
        t.Fatalf("ShareProvider ngrok seharusnya valid, dapat error: %v", err)
    }

    emptyProvider := DefaultAppConfig()
    emptyProvider.ShareProvider = ""
    if err := Validate(emptyProvider); err != nil {
        t.Fatalf("ShareProvider kosong seharusnya valid sebagai bawaan, dapat error: %v", err)
    }

    invalidProvider := DefaultAppConfig()
    invalidProvider.ShareProvider = "localtunnel"
    if err := Validate(invalidProvider); err == nil {
        t.Fatalf("ShareProvider tidak dikenal seharusnya ditolak oleh Validate")
    }

    for _, okProfile := range []string{"", "balanced", "low", " LOW ", "Balanced"} {
        c := DefaultAppConfig()
        c.MemoryProfile = okProfile
        if err := Validate(c); err != nil {
            t.Fatalf("MemoryProfile %q seharusnya valid, dapat error: %v", okProfile, err)
        }
    }

    invalidProfile := DefaultAppConfig()
    invalidProfile.MemoryProfile = "ultra"
    if err := Validate(invalidProfile); err == nil {
        t.Fatalf("MemoryProfile tidak dikenal seharusnya ditolak oleh Validate")
    }
}

func TestSaveLoadRoundTripsShareProviderAndHidesNgrokTokenFromJSONMarshal(t *testing.T) {
    tmpDir := t.TempDir()
    cfgPath := filepath.Join(tmpDir, "config", "app.json")

    const secretToken = "2abcXYZ_secret_ngrok_token_987654321"
    cfg := DefaultAppConfig()
    cfg.ShareProvider = "  NGROK  "
    cfg.SetNgrokAuthToken("  " + secretToken + "  ")

    if !cfg.HasNgrokAuthToken() || cfg.NgrokAuthToken() != secretToken {
        t.Fatalf("SetNgrokAuthToken tidak menyimpan token yang sudah di-trim dengan benar")
    }

    ipcBytes, err := json.Marshal(cfg)
    if err != nil {
        t.Fatalf("json.Marshal(AppConfig) gagal: %v", err)
    }
    if strings.Contains(string(ipcBytes), secretToken) || strings.Contains(string(ipcBytes), "ngrokAuthToken") {
        t.Fatalf("json.Marshal(AppConfig) TIDAK BOLEH membocorkan ngrokAuthToken ke UI: %s", string(ipcBytes))
    }

    if err := Save(cfgPath, cfg); err != nil {
        t.Fatalf("Save gagal: %v", err)
    }

    loaded, err := Load(cfgPath)
    if err != nil {
        t.Fatalf("Load gagal: %v", err)
    }
    if loaded.ShareProvider != ProviderNgrok {
        t.Fatalf("ShareProvider setelah Load = %q, harap %q", loaded.ShareProvider, ProviderNgrok)
    }
    if !loaded.HasNgrokAuthToken() || loaded.NgrokAuthToken() != secretToken {
        t.Fatalf("NgrokAuthToken setelah Load tidak cocok: has=%v got=%q", loaded.HasNgrokAuthToken(), loaded.NgrokAuthToken())
    }

    loadedIPCBytes, err := json.Marshal(loaded)
    if err != nil {
        t.Fatalf("json.Marshal(loaded) gagal: %v", err)
    }
    if strings.Contains(string(loadedIPCBytes), secretToken) || strings.Contains(string(loadedIPCBytes), "ngrokAuthToken") {
        t.Fatalf("json.Marshal(loaded) membocorkan ngrokAuthToken: %s", string(loadedIPCBytes))
    }
}

func TestValidateAndRoundTripPHPVersionPorts(t *testing.T) {
    clashHTTP := DefaultAppConfig()
    clashHTTP.PHPVersionPorts = map[string]int{"php-8.1": 80}
    if err := Validate(clashHTTP); err == nil {
        t.Fatalf("bentrok port PHP versi dengan HTTP seharusnya ditolak")
    }

    clashMySQL := DefaultAppConfig()
    clashMySQL.PHPVersionPorts = map[string]int{"php-8.2": 3306}
    if err := Validate(clashMySQL); err == nil {
        t.Fatalf("bentrok port PHP versi dengan MySQL seharusnya ditolak")
    }

    dupPorts := DefaultAppConfig()
    dupPorts.PHPVersionPorts = map[string]int{"php-8.1": 9081, "php-8.2": 9081}
    if err := Validate(dupPorts); err == nil {
        t.Fatalf("port duplikat antar versi PHP seharusnya ditolak")
    }

    valid := DefaultAppConfig()
    valid.ActivePHPVersion = "  php-8.2  "
    valid.PHPVersionPorts = map[string]int{
        "php-8.1": 9081,
        "php-8.2": 9082,
    }
    valid.PHPVersionDirs = map[string]string{
        "php-8.3": `D:\php-8.3`,
    }
    if err := Validate(valid); err != nil {
        t.Fatalf("konfigurasi PHPVersionPorts valid seharusnya lolos, dapat: %v", err)
    }

    cfgPath := filepath.Join(t.TempDir(), "config", "app.json")
    if err := Save(cfgPath, valid); err != nil {
        t.Fatalf("Save gagal: %v", err)
    }
    loaded, err := Load(cfgPath)
    if err != nil {
        t.Fatalf("Load gagal: %v", err)
    }
    if loaded.ActivePHPVersion != "php-8.2" {
        t.Fatalf("ActivePHPVersion setelah Load = %q, harap php-8.2", loaded.ActivePHPVersion)
    }
    if loaded.PHPVersionPorts["php-8.1"] != 9081 || loaded.PHPVersionPorts["php-8.2"] != 9082 {
        t.Fatalf("PHPVersionPorts setelah Load tidak cocok: %+v", loaded.PHPVersionPorts)
    }
    if loaded.PHPVersionDirs["php-8.3"] != `D:\php-8.3` {
        t.Fatalf("PHPVersionDirs setelah Load tidak cocok: %+v", loaded.PHPVersionDirs)
    }
}

func TestAppVersionSyncedAcrossBuildFiles(t *testing.T) {
    rootDir := filepath.Join("..", "..")

    wailsRaw, err := os.ReadFile(filepath.Join(rootDir, "wails.json"))
    if err != nil {
        t.Fatalf("gagal membaca wails.json: %v", err)
    }
    var wailsCfg struct {
        Info struct {
            ProductVersion string `json:"productVersion"`
        } `json:"info"`
    }
    if err := json.Unmarshal(wailsRaw, &wailsCfg); err != nil {
        t.Fatalf("gagal parse wails.json: %v", err)
    }
    if wailsCfg.Info.ProductVersion != AppVersion {
        t.Fatalf("wails.json info.productVersion = %q, harap %q", wailsCfg.Info.ProductVersion, AppVersion)
    }

    buildRaw, err := os.ReadFile(filepath.Join(rootDir, "build.ps1"))
    if err != nil {
        t.Fatalf("gagal membaca build.ps1: %v", err)
    }
    psRe := regexp.MustCompile(`\[string\]\$Version\s*=\s*"([^"]+)"`)
    psMatch := psRe.FindStringSubmatch(string(buildRaw))
    if len(psMatch) < 2 {
        t.Fatalf("tidak menemukan parameter default $Version di build.ps1")
    }
    if psMatch[1] != AppVersion {
        t.Fatalf("build.ps1 default $Version = %q, harap %q", psMatch[1], AppVersion)
    }

    issRaw, err := os.ReadFile(filepath.Join(rootDir, "installer", "havenamp.iss"))
    if err != nil {
        t.Fatalf("gagal membaca installer/havenamp.iss: %v", err)
    }
    issRe := regexp.MustCompile(`#define\s+AppVersion\s+"([^"]+)"`)
    issMatch := issRe.FindStringSubmatch(string(issRaw))
    if len(issMatch) < 2 {
        t.Fatalf("tidak menemukan #define AppVersion di installer/havenamp.iss")
    }
    if issMatch[1] != AppVersion {
        t.Fatalf("installer/havenamp.iss AppVersion = %q, harap %q", issMatch[1], AppVersion)
    }
}

func TestMemoryProfileBackwardCompatAndEffectivePHPWorkers(t *testing.T) {
    tmpDir := t.TempDir()
    legacyPath := filepath.Join(tmpDir, "config", "legacy.json")
    if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
        t.Fatalf("gagal membuat direktori uji: %v", err)
    }
    legacyJSON := `{"version":"1.0.0","activeWebServer":"nginx","ports":{"http":80,"https":443,"mysql":3306,"phpCgiBase":9001},"phpPoolWorkers":6}`
    if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
        t.Fatalf("gagal menulis legacy.json: %v", err)
    }

    loaded, err := Load(legacyPath)
    if err != nil {
        t.Fatalf("Load legacy.json gagal: %v", err)
    }
    if loaded.MemoryProfile != MemoryProfileBalanced {
        t.Fatalf("legacy app.json tanpa memoryProfile harus normal ke %q, dapat %q", MemoryProfileBalanced, loaded.MemoryProfile)
    }

    wsPath := filepath.Join(tmpDir, "config", "ws.json")
    if err := os.WriteFile(wsPath, []byte(`{"memoryProfile":"   "}`), 0o600); err != nil {
        t.Fatalf("gagal menulis ws.json: %v", err)
    }
    loadedWS, err := Load(wsPath)
    if err != nil {
        t.Fatalf("Load ws.json gagal: %v", err)
    }
    if loadedWS.MemoryProfile != MemoryProfileBalanced {
        t.Fatalf("memoryProfile whitespace harus normal ke %q, dapat %q", MemoryProfileBalanced, loadedWS.MemoryProfile)
    }

    lowCfg := DefaultAppConfig()
    lowCfg.MemoryProfile = "  LOW  "
    lowCfg.PHPPoolWorkers = 8
    lowPath := filepath.Join(tmpDir, "config", "low.json")
    if err := Save(lowPath, lowCfg); err != nil {
        t.Fatalf("Save lowCfg gagal: %v", err)
    }
    loadedLow, err := Load(lowPath)
    if err != nil {
        t.Fatalf("Load lowCfg gagal: %v", err)
    }
    if loadedLow.MemoryProfile != MemoryProfileLow {
        t.Fatalf("MemoryProfile setelah Save/Load = %q, harap %q", loadedLow.MemoryProfile, MemoryProfileLow)
    }
    if loadedLow.PHPPoolWorkers != 8 {
        t.Fatalf("PHPPoolWorkers tersimpan tidak boleh tertimpa, dapat %d harap 8", loadedLow.PHPPoolWorkers)
    }

    // Uji EffectivePHPWorkers untuk batas bawah, batas atas, dan mode low tanpa mutasi.
    cases := []struct {
        name string
        cfg  AppConfig
        want int
    }{
        {name: "clamp-min", cfg: AppConfig{PHPPoolWorkers: 0, MemoryProfile: MemoryProfileBalanced}, want: MinPHPWorkers},
        {name: "clamp-max", cfg: AppConfig{PHPPoolWorkers: 99, MemoryProfile: MemoryProfileBalanced}, want: MaxPHPWorkers},
        {name: "balanced-4", cfg: AppConfig{PHPPoolWorkers: 4, MemoryProfile: MemoryProfileBalanced}, want: 4},
        {name: "low-caps-8", cfg: AppConfig{PHPPoolWorkers: 8, MemoryProfile: " LOW "}, want: LowMemoryMaxPHPWorkers},
        {name: "low-keeps-1", cfg: AppConfig{PHPPoolWorkers: 1, MemoryProfile: MemoryProfileLow}, want: 1},
        {name: "low-keeps-2", cfg: AppConfig{PHPPoolWorkers: 2, MemoryProfile: MemoryProfileLow}, want: 2},
    }
    for _, tc := range cases {
        orig := tc.cfg.PHPPoolWorkers
        if got := EffectivePHPWorkers(tc.cfg); got != tc.want {
            t.Fatalf("%s: EffectivePHPWorkers = %d, harap %d", tc.name, got, tc.want)
        }
        if tc.cfg.PHPPoolWorkers != orig {
            t.Fatalf("%s: EffectivePHPWorkers mengubah PHPPoolWorkers dari %d ke %d", tc.name, orig, tc.cfg.PHPPoolWorkers)
        }
    }
}

func TestLightweightBehaviorFlagsBackwardCompatAndRoundTrip(t *testing.T) {
    def := DefaultAppConfig()
    if def.StartMinimized || def.AutoStartServices || def.SkipMySQLOnStartAll {
        t.Fatalf("DefaultAppConfig harus menonaktifkan seluruh flag Mode Ringan: %+v", def)
    }

    tmpDir := t.TempDir()
    legacyPath := filepath.Join(tmpDir, "config", "legacy-app.json")
    if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
        t.Fatalf("gagal membuat direktori uji: %v", err)
    }
    legacyJSON := `{"version":"1.0.0","activeWebServer":"nginx","ports":{"http":80,"https":443,"mysql":3306,"phpCgiBase":9001},"phpPoolWorkers":4,"syncUserPath":true,"minimizeToTray":true}`
    if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
        t.Fatalf("gagal menulis legacy-app.json: %v", err)
    }

    loadedLegacy, err := Load(legacyPath)
    if err != nil {
        t.Fatalf("Load legacy-app.json gagal: %v", err)
    }
    if loadedLegacy.StartMinimized || loadedLegacy.AutoStartServices || loadedLegacy.SkipMySQLOnStartAll {
        t.Fatalf("app.json lama harus menormalisasi flag baru ke false: %+v", loadedLegacy)
    }

    enabledCfg := DefaultAppConfig()
    enabledCfg.StartMinimized = true
    enabledCfg.AutoStartServices = true
    enabledCfg.SkipMySQLOnStartAll = true
    enabledPath := filepath.Join(tmpDir, "config", "enabled.json")
    if err := Save(enabledPath, enabledCfg); err != nil {
        t.Fatalf("Save enabledCfg gagal: %v", err)
    }

    rawEnabled, err := os.ReadFile(enabledPath)
    if err != nil {
        t.Fatalf("gagal membaca enabled.json: %v", err)
    }
    for _, key := range []string{`"startMinimized": true`, `"autoStartServices": true`, `"skipMysqlOnStartAll": true`} {
        if !strings.Contains(string(rawEnabled), key) {
            t.Fatalf("enabled.json harus memuat %s, isi: %s", key, string(rawEnabled))
        }
    }

    loadedEnabled, err := Load(enabledPath)
    if err != nil {
        t.Fatalf("Load enabled.json gagal: %v", err)
    }
    if !loadedEnabled.StartMinimized || !loadedEnabled.AutoStartServices || !loadedEnabled.SkipMySQLOnStartAll {
        t.Fatalf("round-trip flag Mode Ringan bernilai true gagal: %+v", loadedEnabled)
    }

    disabledCfg := loadedEnabled
    disabledCfg.StartMinimized = false
    disabledCfg.AutoStartServices = false
    disabledCfg.SkipMySQLOnStartAll = false
    if err := Save(enabledPath, disabledCfg); err != nil {
        t.Fatalf("Save disabledCfg gagal: %v", err)
    }
    loadedDisabled, err := Load(enabledPath)
    if err != nil {
        t.Fatalf("Load disabledCfg gagal: %v", err)
    }
    if loadedDisabled.StartMinimized || loadedDisabled.AutoStartServices || loadedDisabled.SkipMySQLOnStartAll {
        t.Fatalf("round-trip flag Mode Ringan bernilai false gagal: %+v", loadedDisabled)
    }
}
