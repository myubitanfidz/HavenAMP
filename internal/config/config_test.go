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

func TestMailpitConfigBackwardCompatRoundTripAndValidation(t *testing.T) {
    def := DefaultAppConfig()
    if def.MailpitSMTPPort != DefaultMailpitSMTPPort ||
        def.MailpitHTTPPort != DefaultMailpitHTTPPort ||
        def.MailpitStorageMode != MailpitStoragePersistent ||
        def.MailpitMaxMessages != DefaultMailpitMaxMessages {
        t.Fatalf("default Mailpit tidak sesuai: %+v", def)
    }

    tmpDir := t.TempDir()
    legacyPath := filepath.Join(tmpDir, "config", "legacy-mailpit.json")
    if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
        t.Fatalf("gagal membuat direktori uji: %v", err)
    }
    legacyJSON := `{"version":"1.0.0","activeWebServer":"nginx","ports":{"http":80,"https":443,"mysql":3306,"phpCgiBase":9001},"phpPoolWorkers":4}`
    if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
        t.Fatalf("gagal menulis legacy-mailpit.json: %v", err)
    }

    loadedLegacy, err := Load(legacyPath)
    if err != nil {
        t.Fatalf("Load legacy-mailpit.json gagal: %v", err)
    }
    if loadedLegacy.MailpitSMTPPort != DefaultMailpitSMTPPort ||
        loadedLegacy.MailpitHTTPPort != DefaultMailpitHTTPPort ||
        loadedLegacy.MailpitStorageMode != MailpitStoragePersistent ||
        loadedLegacy.MailpitMaxMessages != DefaultMailpitMaxMessages {
        t.Fatalf("app.json lama gagal normalisasi default Mailpit: %+v", loadedLegacy)
    }
    if err := Validate(loadedLegacy); err != nil {
        t.Fatalf("hasil Load app.json lama harus valid: %v", err)
    }

    zeroPath := filepath.Join(tmpDir, "config", "zero-mailpit.json")
    zeroJSON := `{"mailpitSmtpPort":0,"mailpitHttpPort":0,"mailpitStorageMode":"  ","mailpitMaxMessages":0}`
    if err := os.WriteFile(zeroPath, []byte(zeroJSON), 0o600); err != nil {
        t.Fatalf("gagal menulis zero-mailpit.json: %v", err)
    }
    loadedZero, err := Load(zeroPath)
    if err != nil {
        t.Fatalf("Load zero-mailpit.json gagal: %v", err)
    }
    if loadedZero.MailpitSMTPPort != DefaultMailpitSMTPPort ||
        loadedZero.MailpitHTTPPort != DefaultMailpitHTTPPort ||
        loadedZero.MailpitStorageMode != MailpitStoragePersistent ||
        loadedZero.MailpitMaxMessages != DefaultMailpitMaxMessages {
        t.Fatalf("field nol/kosong Mailpit gagal normalisasi default: %+v", loadedZero)
    }

    custom := DefaultAppConfig()
    custom.MailpitSMTPPort = 1026
    custom.MailpitHTTPPort = 8026
    custom.MailpitStorageMode = "  EPHEMERAL  "
    custom.MailpitMaxMessages = 2000
    if err := Validate(custom); err != nil {
        t.Fatalf("konfigurasi Mailpit valid ditolak: %v", err)
    }

    customPath := filepath.Join(tmpDir, "config", "custom-mailpit.json")
    if err := Save(customPath, custom); err != nil {
        t.Fatalf("Save custom Mailpit gagal: %v", err)
    }
    loadedCustom, err := Load(customPath)
    if err != nil {
        t.Fatalf("Load custom Mailpit gagal: %v", err)
    }
    if loadedCustom.MailpitSMTPPort != 1026 ||
        loadedCustom.MailpitHTTPPort != 8026 ||
        loadedCustom.MailpitStorageMode != MailpitStorageEphemeral ||
        loadedCustom.MailpitMaxMessages != 2000 {
        t.Fatalf("round-trip Mailpit tidak cocok: %+v", loadedCustom)
    }

    invalidCases := []struct {
        name string
        edit func(*AppConfig)
    }{
        {"smtp-zero", func(c *AppConfig) { c.MailpitSMTPPort = 0 }},
        {"smtp-overflow", func(c *AppConfig) { c.MailpitSMTPPort = 65536 }},
        {"http-zero", func(c *AppConfig) { c.MailpitHTTPPort = 0 }},
        {"http-overflow", func(c *AppConfig) { c.MailpitHTTPPort = 65536 }},
        {"smtp-equals-http", func(c *AppConfig) { c.MailpitHTTPPort = c.MailpitSMTPPort }},
        {"clash-http", func(c *AppConfig) { c.MailpitHTTPPort = c.Ports.HTTP }},
        {"clash-https", func(c *AppConfig) { c.MailpitHTTPPort = c.Ports.HTTPS }},
        {"clash-mysql", func(c *AppConfig) { c.MailpitSMTPPort = c.Ports.MySQL }},
        {"clash-php-active", func(c *AppConfig) { c.MailpitSMTPPort = c.Ports.PHPCGIBase }},
        {"clash-php-max-range", func(c *AppConfig) { c.MailpitHTTPPort = c.Ports.PHPCGIBase + MaxPHPWorkers - 1 }},
        {"invalid-storage-mode", func(c *AppConfig) { c.MailpitStorageMode = "memory" }},
        {"max-messages-zero", func(c *AppConfig) { c.MailpitMaxMessages = 0 }},
        {"max-messages-over-limit", func(c *AppConfig) { c.MailpitMaxMessages = MaxMailpitMaxMessages + 1 }},
    }
    for _, tc := range invalidCases {
        c := DefaultAppConfig()
        tc.edit(&c)
        if err := Validate(c); err == nil {
            t.Fatalf("%s: Validate seharusnya menolak konfigurasi tidak valid: %+v", tc.name, c)
        }
    }

    for _, mode := range []string{"", MailpitStoragePersistent, MailpitStorageEphemeral, " EPHEMERAL "} {
        c := DefaultAppConfig()
        c.MailpitStorageMode = mode
        if err := Validate(c); err != nil {
            t.Fatalf("mode %q seharusnya valid, dapat error: %v", mode, err)
        }
    }
    for _, maxMsg := range []int{1, MaxMailpitMaxMessages} {
        c := DefaultAppConfig()
        c.MailpitMaxMessages = maxMsg
        if err := Validate(c); err != nil {
            t.Fatalf("MailpitMaxMessages %d seharusnya valid, dapat error: %v", maxMsg, err)
        }
    }
}

func TestEffectiveProjectTypeAndValidateProxyPort(t *testing.T) {
    typeCases := []struct {
        raw  string
        want string
    }{
        {"", ProjectTypePHP},
        {"   ", ProjectTypePHP},
        {"php", ProjectTypePHP},
        {"PHP", ProjectTypePHP},
        {"unknown", ProjectTypePHP},
        {"proxy", ProjectTypeProxy},
        {" PROXY ", ProjectTypeProxy},
    }
    for _, tc := range typeCases {
        if got := EffectiveProjectType(tc.raw); got != tc.want {
            t.Fatalf("EffectiveProjectType(%q) = %q, harap %q", tc.raw, got, tc.want)
        }
    }

    if err := ValidateProxyPort(3000, 80, 443); err != nil {
        t.Fatalf("ValidateProxyPort(3000, 80, 443) seharusnya valid, dapat: %v", err)
    }
    for _, tc := range []struct {
        name  string
        port  int
        http  int
        https int
    }{
        {"zero", 0, 80, 443},
        {"negative", -1, 80, 443},
        {"overflow", 65536, 80, 443},
        {"collides-http", 80, 80, 443},
        {"collides-https", 443, 80, 443},
        {"collides-custom-http", 8080, 8080, 8443},
        {"collides-custom-https", 8443, 8080, 8443},
    } {
        if err := ValidateProxyPort(tc.port, tc.http, tc.https); err == nil {
            t.Fatalf("%s: ValidateProxyPort(%d, %d, %d) seharusnya ditolak", tc.name, tc.port, tc.http, tc.https)
        }
    }
}

func TestAppConfigCloneIsolatesMaps(t *testing.T) {
    orig := DefaultAppConfig()
    orig.SetNgrokAuthToken("secret-token")
    orig.PHPVersionPorts = map[string]int{"php-8.2": 9082, "php-8.3": 9083}
    orig.PHPVersionDirs = map[string]string{"php-8.3": `D:\php-8.3`}

    cloned := orig.Clone()
    cloned.PHPVersionPorts["php-8.2"] = 9999
    cloned.PHPVersionPorts["php-8.4"] = 9084
    cloned.PHPVersionDirs["php-8.3"] = `E:\mutated`
    cloned.PHPVersionDirs["php-8.4"] = `E:\php-8.4`

    if orig.PHPVersionPorts["php-8.2"] != 9082 || len(orig.PHPVersionPorts) != 2 {
        t.Fatalf("mutating clone PHPVersionPorts leaked into original: %+v", orig.PHPVersionPorts)
    }
    if orig.PHPVersionDirs["php-8.3"] != `D:\php-8.3` || len(orig.PHPVersionDirs) != 1 {
        t.Fatalf("mutating clone PHPVersionDirs leaked into original: %+v", orig.PHPVersionDirs)
    }
    if cloned.NgrokAuthToken() != "secret-token" {
        t.Fatalf("Clone dropped ngrokAuthToken: got %q", cloned.NgrokAuthToken())
    }

    nilMaps := DefaultAppConfig().Clone()
    if nilMaps.PHPVersionPorts != nil || nilMaps.PHPVersionDirs != nil {
        t.Fatalf("Clone should preserve nil maps for omitempty JSON: %+v %+v", nilMaps.PHPVersionPorts, nilMaps.PHPVersionDirs)
    }
}

func TestConfigValidateMultiPHPWorkerRangeConflicts(t *testing.T) {
    cases := []struct {
        name  string
        build func() AppConfig
    }{
        {
            name: "single php worker range hits Mailpit HTTP port",
            build: func() AppConfig {
                c := DefaultAppConfig()
                c.PHPPoolWorkers = 4
                c.MailpitHTTPPort = 8025
                c.PHPVersionPorts = map[string]int{"php-8.3": 8023}
                return c
            },
        },
        {
            name: "active multi-php worker range hits Mailpit SMTP port",
            build: func() AppConfig {
                c := DefaultAppConfig()
                c.PHPPoolWorkers = 4
                c.MailpitSMTPPort = 1025
                c.ActivePHPVersion = "php-8.3"
                c.PHPVersionPorts = map[string]int{"php-8.2": 9082, "php-8.3": 1023}
                return c
            },
        },
        {
            name: "non-global php base port hits Mailpit HTTP port",
            build: func() AppConfig {
                c := DefaultAppConfig()
                c.ActivePHPVersion = "php-8.3"
                c.MailpitHTTPPort = 8025
                c.PHPVersionPorts = map[string]int{"php-8.2": 8025, "php-8.3": 9083}
                return c
            },
        },
        {
            name: "primary PHPCGIBase multi-worker range overlaps second php version",
            build: func() AppConfig {
                c := DefaultAppConfig()
                c.Ports.PHPCGIBase = 9001
                c.PHPPoolWorkers = 4 // 9001..9004
                c.ActivePHPVersion = "php-8.2"
                c.PHPVersionPorts = map[string]int{"php-8.2": 9001, "php-8.3": 9003}
                return c
            },
        },
        {
            name: "worker range exceeds 65535",
            build: func() AppConfig {
                c := DefaultAppConfig()
                c.PHPPoolWorkers = 4
                c.ActivePHPVersion = "php-8.3"
                c.PHPVersionPorts = map[string]int{"php-8.2": 9082, "php-8.3": 65534}
                return c
            },
        },
    }

    for _, tc := range cases {
        t.Run(tc.name, func(t *testing.T) {
            if err := Validate(tc.build()); err == nil {
                t.Fatalf("%s: expected Validate to reject conflict, got nil", tc.name)
            }
        })
    }
}
