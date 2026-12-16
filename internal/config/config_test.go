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
