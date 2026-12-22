//go:build windows

package share

import (
    "archive/zip"
    "bytes"
    "context"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "net/http"
    "net/http/httptest"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "sync"
    "sync/atomic"
    "syscall"
    "testing"
    "time"

    "havenamp/internal/core"
)

func TestExtractTryCloudflareURL(t *testing.T) {
    bannerLine := "2026-12-03T10:00:01Z INF |  https://quiet-marble-otter.trycloudflare.com  |"
    url, ok := ExtractTryCloudflareURL(bannerLine)
    if !ok || url != "https://quiet-marble-otter.trycloudflare.com" {
        t.Fatalf("gagal mengekstrak URL trycloudflare: dapat (%q, %v)", url, ok)
    }

    if _, ok := ExtractTryCloudflareURL("2026-12-03T10:00:01Z INF Requesting new quick Tunnel..."); ok {
        t.Fatalf("baris tanpa URL seharusnya tidak cocok")
    }
}

func TestBuildTunnelArgsHTTPAndHTTPS(t *testing.T) {
    httpArgs := strings.Join(BuildTunnelArgs(StartOptions{
        TargetURL:  "http://127.0.0.1:80",
        OriginHost: "uks-digital.test",
        UseHTTPS:   false,
    }), " ")

    for _, want := range []string{
        "tunnel",
        "--no-autoupdate",
        "--edge-ip-version 4",
        "--protocol http2",
        "--url http://127.0.0.1:80",
        "--http-host-header uks-digital.test",
    } {
        if !strings.Contains(httpArgs, want) {
            t.Fatalf("argumen HTTP tidak memuat %q: %s", want, httpArgs)
        }
    }
    if strings.Contains(httpArgs, "--no-tls-verify") {
        t.Fatalf("argumen HTTP tidak boleh menyertakan --no-tls-verify: %s", httpArgs)
    }

    httpsArgs := strings.Join(BuildTunnelArgs(StartOptions{
        TargetURL:  "https://127.0.0.1:443",
        OriginHost: "uks-digital.test",
        UseHTTPS:   true,
    }), " ")

    for _, want := range []string{
        "--url https://127.0.0.1:443",
        "--http-host-header uks-digital.test",
        "--origin-server-name uks-digital.test",
        "--no-tls-verify",
    } {
        if !strings.Contains(httpsArgs, want) {
            t.Fatalf("argumen HTTPS tidak memuat %q: %s", want, httpsArgs)
        }
    }
}

func TestManagerStartCaptureURLAndStopWithMockProcess(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    logsDir := filepath.Join(tmp, "logs")

    // Siapkan stub binary cloudflared agar FindBinary() menemukan file tanpa akses internet.
    stubBin := filepath.Join(binDir, "cloudflared", "cloudflared.exe")
    if err := os.MkdirAll(filepath.Dir(stubBin), 0o755); err != nil {
        t.Fatalf("gagal membuat folder stub cloudflared: %v", err)
    }
    if err := os.WriteFile(stubBin, []byte("MZ-stub"), 0o644); err != nil {
        t.Fatalf("gagal membuat stub cloudflared.exe: %v", err)
    }

    mgr := NewManager(binDir, logsDir)
    mgr.startTimeout = 8 * time.Second
    mgr.buildCmd = func(_ string, _ StartOptions) *exec.Cmd {
        cmd := exec.Command("cmd.exe", "/C", "echo https://demo-havenamp-test.trycloudflare.com & ping -n 20 127.0.0.1 >nul")
        cmd.SysProcAttr = &syscall.SysProcAttr{
            HideWindow:    true,
            CreationFlags: core.CreateNoWindowFlag,
        }
        return cmd
    }
    t.Cleanup(func() {
        _ = mgr.StopAll()
    })

    info, err := mgr.Start(context.Background(), StartOptions{
        ProjectID:  "prj_demo",
        Domain:     "demo.test",
        TargetURL:  "http://127.0.0.1:80",
        OriginHost: "demo.test",
    })
    if err != nil {
        t.Fatalf("Manager.Start gagal: %v", err)
    }
    if !info.Running || info.PublicURL != "https://demo-havenamp-test.trycloudflare.com" || info.PID <= 0 {
        t.Fatalf("hasil Manager.Start tidak sesuai: %+v", info)
    }

    status := mgr.Status()
    if !status.Installed || status.ActiveCount != 1 {
        t.Fatalf("Status setelah start tidak sesuai: %+v", status)
    }

    if err := mgr.StopAll(); err != nil {
        t.Fatalf("StopAll gagal: %v", err)
    }
    if after := mgr.Status(); after.ActiveCount != 0 {
        t.Fatalf("semua tunnel seharusnya berhenti setelah StopAll: %+v", after)
    }
}

func TestManagerFindBinaryCachesAndInvalidatesOnRemove(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    logsDir := filepath.Join(tmp, "logs")
    stubBin := filepath.Join(binDir, "cloudflared", "cloudflared.exe")
    if err := os.MkdirAll(filepath.Dir(stubBin), 0o755); err != nil {
        t.Fatalf("gagal membuat folder stub: %v", err)
    }
    if err := os.WriteFile(stubBin, []byte("MZ-stub"), 0o644); err != nil {
        t.Fatalf("gagal menulis stub: %v", err)
    }

    mgr := NewManager(binDir, logsDir)
    got := mgr.FindBinary()
    if got != stubBin {
        t.Fatalf("FindBinary() = %q, harap %q", got, stubBin)
    }
    if mgr.cachedBinPath != stubBin {
        t.Fatalf("cache binary seharusnya terisi %q, dapat %q", stubBin, mgr.cachedBinPath)
    }

    // Hapus file dan pastikan cache tidak lagi mengembalikan path yang sudah hilang.
    if err := os.Remove(stubBin); err != nil {
        t.Fatalf("gagal menghapus stub: %v", err)
    }
    t.Setenv("PATH", tmp)
    gotAfterRemove := mgr.FindBinary()
    if gotAfterRemove != "" {
        t.Fatalf("FindBinary() setelah file dihapus seharusnya kosong, dapat %q", gotAfterRemove)
    }
    if mgr.cachedMissUntil.IsZero() {
        t.Fatalf("cachedMissUntil seharusnya terisi saat binary tidak ditemukan")
    }
}

func BenchmarkManagerFindBinaryCached(b *testing.B) {
    tmp := b.TempDir()
    binDir := filepath.Join(tmp, "bin")
    stubBin := filepath.Join(binDir, "cloudflared", "cloudflared.exe")
    if err := os.MkdirAll(filepath.Dir(stubBin), 0o755); err != nil {
        b.Fatal(err)
    }
    if err := os.WriteFile(stubBin, []byte("MZ-stub"), 0o644); err != nil {
        b.Fatal(err)
    }

    mgr := NewManager(binDir, filepath.Join(tmp, "logs"))
    _ = mgr.FindBinary()

    b.ReportAllocs()
    for b.Loop() {
        if mgr.FindBinary() == "" {
            b.Fatal("expected cached binary path")
        }
    }
}

func TestManagerConcurrentStartSameProjectPreventsDuplicateSpawn(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    stubBin := filepath.Join(binDir, "cloudflared", "cloudflared.exe")
    if err := os.MkdirAll(filepath.Dir(stubBin), 0o755); err != nil {
        t.Fatalf("gagal membuat folder stub: %v", err)
    }
    if err := os.WriteFile(stubBin, []byte("MZ-stub"), 0o644); err != nil {
        t.Fatalf("gagal menulis stub: %v", err)
    }

    mgr := NewManager(binDir, filepath.Join(tmp, "logs"))
    mgr.startTimeout = 5 * time.Second
    var spawns atomic.Int32
    mgr.buildCmd = func(_ string, _ StartOptions) *exec.Cmd {
        spawns.Add(1)
        cmd := exec.Command("cmd.exe", "/C", "echo https://race-guard-test.trycloudflare.com && ping -n 20 127.0.0.1 >nul")
        cmd.SysProcAttr = &syscall.SysProcAttr{
            HideWindow:    true,
            CreationFlags: core.CreateNoWindowFlag,
        }
        return cmd
    }
    t.Cleanup(func() {
        _ = mgr.StopAll()
    })

    opts := StartOptions{
        ProjectID: "proj-race",
        Domain:    "race.test",
        TargetURL: "http://127.0.0.1:80",
    }

    const callers = 4
    var wg sync.WaitGroup
    errs := make([]error, callers)
    gate := make(chan struct{})
    wg.Add(callers)
    for i := 0; i < callers; i++ {
        go func(idx int) {
            defer wg.Done()
            <-gate
            _, errs[idx] = mgr.Start(context.Background(), opts)
        }(i)
    }
    close(gate)
    wg.Wait()

    if got := spawns.Load(); got != 1 {
        t.Fatalf("buildCmd seharusnya hanya dipanggil 1x untuk ProjectID sama, dapat %d (errs=%v)", got, errs)
    }
}

func testSHA256Hex(b []byte) string {
    sum := sha256.Sum256(b)
    return hex.EncodeToString(sum[:])
}

func TestDownloadBinaryAtomicSaveAndRejectsNonPE(t *testing.T) {
    t.Run("atomic save valid PE with SHA-256 verification and progress callback", func(t *testing.T) {
        payload := append([]byte{'M', 'Z'}, bytes.Repeat([]byte{'A'}, 4094)...)
        payloadHash := testSHA256Hex(payload)
        var srv *httptest.Server
        srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            switch r.URL.Path {
            case "/releases/latest":
                w.Header().Set("Content-Type", "application/json")
                _ = json.NewEncoder(w).Encode(map[string]any{
                    "body": "cloudflared-windows-amd64.exe: " + payloadHash + "\n",
                    "assets": []map[string]any{
                        {
                            "name":                 cloudflaredAssetName,
                            "browser_download_url": srv.URL + "/download/" + cloudflaredAssetName,
                            "digest":               "sha256:" + payloadHash,
                        },
                    },
                })
            case "/download/" + cloudflaredAssetName:
                w.WriteHeader(http.StatusOK)
                _, _ = w.Write(payload)
            default:
                http.NotFound(w, r)
            }
        }))
        defer srv.Close()

        tmp := t.TempDir()
        mgr := NewManager(filepath.Join(tmp, "bin"), filepath.Join(tmp, "logs"))
        mgr.cloudflaredReleaseAPIURL = srv.URL + "/releases/latest"
        mgr.allowLoopbackHTTP = true
        mgr.httpClient = srv.Client()
        mgr.minBinaryBytes = 1024

        var gotProgress []DownloadProgress
        var statusEmitted atomic.Bool
        var mu sync.Mutex
        mgr.SetCallbacks(
            func(st Status) {
                if st.Installed {
                    statusEmitted.Store(true)
                }
            },
            func(p DownloadProgress) {
                mu.Lock()
                gotProgress = append(gotProgress, p)
                mu.Unlock()
            },
        )

        dst, err := mgr.DownloadBinary(context.Background())
        if err != nil {
            t.Fatalf("DownloadBinary gagal: %v", err)
        }
        data, err := os.ReadFile(dst)
        if err != nil || !bytes.Equal(data, payload) {
            t.Fatalf("isi binary hasil unduhan tidak cocok (err=%v, len=%d)", err, len(data))
        }
        entries, err := os.ReadDir(filepath.Dir(dst))
        if err != nil {
            t.Fatalf("gagal membaca direktori target: %v", err)
        }
        for _, e := range entries {
            if strings.HasSuffix(e.Name(), ".tmp") {
                t.Fatalf("file sementara tertinggal setelah atomic rename: %s", e.Name())
            }
        }
        mu.Lock()
        defer mu.Unlock()
        if len(gotProgress) == 0 || gotProgress[len(gotProgress)-1].Percent != 100 {
            t.Fatalf("progres unduhan tidak mencapai 100%%: %+v", gotProgress)
        }
        if !statusEmitted.Load() {
            t.Fatalf("callback status Installed tidak dipicu setelah unduhan selesai")
        }
    })

    t.Run("rejects non-PE payload and cleans temp file", func(t *testing.T) {
        payload := bytes.Repeat([]byte("<html>error</html>"), 128)
        payloadHash := testSHA256Hex(payload)
        var srv *httptest.Server
        srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            if r.URL.Path == "/releases/latest" {
                w.Header().Set("Content-Type", "application/json")
                _ = json.NewEncoder(w).Encode(map[string]any{
                    "body": "cloudflared-windows-amd64.exe: " + payloadHash + "\n",
                    "assets": []map[string]any{
                        {
                            "name":                 cloudflaredAssetName,
                            "browser_download_url": srv.URL + "/download/" + cloudflaredAssetName,
                        },
                    },
                })
                return
            }
            w.WriteHeader(http.StatusOK)
            _, _ = w.Write(payload)
        }))
        defer srv.Close()

        tmp := t.TempDir()
        mgr := NewManager(filepath.Join(tmp, "bin"), filepath.Join(tmp, "logs"))
        mgr.cloudflaredReleaseAPIURL = srv.URL + "/releases/latest"
        mgr.allowLoopbackHTTP = true
        mgr.httpClient = srv.Client()
        mgr.minBinaryBytes = 1024

        if _, err := mgr.DownloadBinary(context.Background()); err == nil {
            t.Fatalf("DownloadBinary seharusnya menolak payload non-PE")
        }
        if _, err := os.Stat(mgr.ManagedBinaryPath()); !os.IsNotExist(err) {
            t.Fatalf("file tujuan tidak boleh terbuat saat payload non-PE ditolak")
        }
        entries, err := os.ReadDir(filepath.Dir(mgr.ManagedBinaryPath()))
        if err != nil {
            t.Fatalf("gagal membaca direktori target: %v", err)
        }
        if len(entries) != 0 {
            t.Fatalf("direktori target seharusnya bersih dari file sementara, ditemukan %d file", len(entries))
        }
    })

    t.Run("fail-closed on SHA-256 mismatch, missing checksum, non-200, and unsafe redirect", func(t *testing.T) {
        payload := append([]byte{'M', 'Z'}, bytes.Repeat([]byte{'B'}, 4094)...)
        wrongHash := strings.Repeat("f", 64)

        // 1. Hash tidak cocok -> fail-closed & bersihkan file temp
        var mismatchSrv *httptest.Server
        mismatchSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            if r.URL.Path == "/releases/latest" {
                _ = json.NewEncoder(w).Encode(map[string]any{
                    "assets": []map[string]any{
                        {
                            "name":                 cloudflaredAssetName,
                            "browser_download_url": mismatchSrv.URL + "/bin.exe",
                            "digest":               "sha256:" + wrongHash,
                        },
                    },
                })
                return
            }
            _, _ = w.Write(payload)
        }))
        defer mismatchSrv.Close()

        tmp1 := t.TempDir()
        mgr1 := NewManager(filepath.Join(tmp1, "bin"), filepath.Join(tmp1, "logs"))
        mgr1.cloudflaredReleaseAPIURL = mismatchSrv.URL + "/releases/latest"
        mgr1.allowLoopbackHTTP = true
        mgr1.httpClient = mismatchSrv.Client()
        mgr1.minBinaryBytes = 1024

        if _, err := mgr1.DownloadBinary(context.Background()); err == nil || !strings.Contains(strings.ToLower(err.Error()), "checksum") {
            t.Fatalf("seharusnya gagal dengan error checksum mismatch, dapat: %v", err)
        }
        if entries, _ := os.ReadDir(filepath.Dir(mgr1.ManagedBinaryPath())); len(entries) != 0 {
            t.Fatalf("file sementara tertinggal saat hash tidak cocok: %d file", len(entries))
        }

        // 2. Checksum hilang pada rilis -> fail-closed
        var missingHashSrv *httptest.Server
        missingHashSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            _ = json.NewEncoder(w).Encode(map[string]any{
                "body": "release notes without any sha256",
                "assets": []map[string]any{
                    {
                        "name":                 cloudflaredAssetName,
                        "browser_download_url": missingHashSrv.URL + "/bin.exe",
                    },
                },
            })
        }))
        defer missingHashSrv.Close()

        tmp2 := t.TempDir()
        mgr2 := NewManager(filepath.Join(tmp2, "bin"), filepath.Join(tmp2, "logs"))
        mgr2.cloudflaredReleaseAPIURL = missingHashSrv.URL + "/releases/latest"
        mgr2.allowLoopbackHTTP = true
        mgr2.httpClient = missingHashSrv.Client()
        if _, err := mgr2.DownloadBinary(context.Background()); err == nil {
            t.Fatal("seharusnya fail-closed saat checksum cloudflared tidak tersedia")
        }

        // 3. Status HTTP non-200 pada unduhan binary -> ditolak
        var non200Srv *httptest.Server
        non200Srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            if r.URL.Path == "/releases/latest" {
                _ = json.NewEncoder(w).Encode(map[string]any{
                    "assets": []map[string]any{
                        {
                            "name":                 cloudflaredAssetName,
                            "browser_download_url": non200Srv.URL + "/bin.exe",
                            "digest":               "sha256:" + testSHA256Hex(payload),
                        },
                    },
                })
                return
            }
            w.WriteHeader(http.StatusBadGateway)
            _, _ = w.Write([]byte("<html>502</html>"))
        }))
        defer non200Srv.Close()

        tmp3 := t.TempDir()
        mgr3 := NewManager(filepath.Join(tmp3, "bin"), filepath.Join(tmp3, "logs"))
        mgr3.cloudflaredReleaseAPIURL = non200Srv.URL + "/releases/latest"
        mgr3.allowLoopbackHTTP = true
        mgr3.httpClient = non200Srv.Client()
        if _, err := mgr3.DownloadBinary(context.Background()); err == nil || !strings.Contains(err.Error(), "502") {
            t.Fatalf("seharusnya menolak HTTP 502, dapat: %v", err)
        }

        // 4. URL non-HTTPS / host tak dikenal ditolak oleh guard
        if err := validateTunnelDownloadURL("http://github.com/cloudflare/cloudflared", cloudflaredAllowedHosts, false); err == nil {
            t.Fatal("skema HTTP non-loopback seharusnya ditolak")
        }
        if err := validateTunnelDownloadURL("https://evil.example.com/cloudflared.exe", cloudflaredAllowedHosts, false); err == nil {
            t.Fatal("host di luar allowlist seharusnya ditolak")
        }
    })
}

func TestExtractNgrokURL(t *testing.T) {
    cases := []struct {
        line   string
        want   string
        wantOK bool
    }{
        {
            line:   `t=2026-12-08T10:00:00+0700 lvl=info msg="started tunnel" obj=tunnels addr=http://127.0.0.1:80 url=https://demo-1234.ngrok-free.app`,
            want:   "https://demo-1234.ngrok-free.app",
            wantOK: true,
        },
        {
            line:   `lvl=info msg="started tunnel" url=https://Quiet-Otter-99.ngrok-free.dev`,
            want:   "https://quiet-otter-99.ngrok-free.dev",
            wantOK: true,
        },
        {
            line:   `lvl=info msg="started tunnel" url="https://team-portal.eu.ngrok.app"`,
            want:   "https://team-portal.eu.ngrok.app",
            wantOK: true,
        },
        {
            line:   `lvl=info msg="started tunnel" url=https://legacy-demo.ngrok.io`,
            want:   "https://legacy-demo.ngrok.io",
            wantOK: true,
        },
        {
            line:   `err="Install your authtoken: https://dashboard.ngrok.com/get-started/your-authtoken"`,
            want:   "",
            wantOK: false,
        },
        {
            line:   `err="see https://ngrok.com/docs/errors/err_ngrok_4018 for details"`,
            want:   "",
            wantOK: false,
        },
        {
            line:   `url=https://spoof.ngrok.apple.com`,
            want:   "",
            wantOK: false,
        },
    }

    for _, tc := range cases {
        got, ok := ExtractNgrokURL(tc.line)
        if ok != tc.wantOK || got != tc.want {
            t.Fatalf("ExtractNgrokURL(%q) = (%q, %v), harap (%q, %v)", tc.line, got, ok, tc.want, tc.wantOK)
        }
    }
}

func TestBuildNgrokArgs(t *testing.T) {
    cfgPath := `C:\HavenAMP\runtime\etc\ngrok\ngrok.yml`
    args := BuildNgrokArgs(StartOptions{
        Provider:   ProviderNgrok,
        TargetURL:  "http://127.0.0.1:8080",
        OriginHost: "toko.test",
        HTTPPort:   8080,
    }, cfgPath)

    joined := strings.Join(args, " ")
    for _, want := range []string{
        "http",
        "--config " + cfgPath,
        "--host-header=toko.test",
        "--log=stdout",
        "--log-format=logfmt",
        "http://127.0.0.1:8080",
    } {
        if !strings.Contains(joined, want) {
            t.Fatalf("BuildNgrokArgs tidak memuat %q: %v", want, args)
        }
    }
    if args[len(args)-1] != "http://127.0.0.1:8080" {
        t.Fatalf("argumen terakhir seharusnya target URL, dapat %q", args[len(args)-1])
    }

    fallbackArgs := BuildNgrokArgs(StartOptions{
        HTTPPort: 8888,
    }, "")
    fallbackJoined := strings.Join(fallbackArgs, " ")
    if !strings.Contains(fallbackJoined, "--host-header=127.0.0.1:8888") || fallbackArgs[len(fallbackArgs)-1] != "http://127.0.0.1:8888" {
        t.Fatalf("fallback HTTPPort BuildNgrokArgs tidak sesuai: %v", fallbackArgs)
    }
}

func TestValidateAndMaskNgrokAuthToken(t *testing.T) {
    validRaw := "  2abcDEF_1234567890-xyz.token  "
    got, err := ValidateNgrokAuthToken(validRaw)
    if err != nil || got != "2abcDEF_1234567890-xyz.token" {
        t.Fatalf("token valid ditolak: got=%q err=%v", got, err)
    }

    for _, bad := range []string{
        "",
        "   ",
        "short_token_123",
        strings.Repeat("a", 257),
        "2abc1234567890\"injection: true",
        "2abc1234567890\n  web_addr: 0.0.0.0:4040",
        "2abc1234567890 --config evil.yml",
    } {
        if _, err := ValidateNgrokAuthToken(bad); err == nil {
            t.Fatalf("ValidateNgrokAuthToken seharusnya menolak %q", bad)
        }
    }

    if m := MaskAuthToken(""); m != "" {
        t.Fatalf("MaskAuthToken kosong seharusnya kosong, dapat %q", m)
    }
    if m := MaskAuthToken("12345678"); m != "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022" {
        t.Fatalf("MaskAuthToken <=8 karakter seharusnya disamarkan penuh, dapat %q", m)
    }
    if m := MaskAuthToken("2abc123456789wxyz"); m != "2abc\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022wxyz" {
        t.Fatalf("MaskAuthToken = %q, harap %q", m, "2abc\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022wxyz")
    }
}

func TestConfigureNgrokAuthTokenWritesPortableConfigAndMasksStatus(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    logsDir := filepath.Join(tmp, "logs")
    etcDir := filepath.Join(tmp, "etc")

    mgr := NewManager(binDir, logsDir)
    mgr.SetEtcDir(etcDir)
    if err := mgr.SetProvider(ProviderNgrok); err != nil {
        t.Fatalf("SetProvider gagal: %v", err)
    }

    const token1 = "2abcFIRST_SECRET_TOKEN_1111"
    const token2 = "2xyzSECOND_SECRET_TOKEN_9999"

    if err := mgr.ConfigureNgrokAuthToken(token1); err != nil {
        t.Fatalf("ConfigureNgrokAuthToken pertama gagal: %v", err)
    }
    // Pastikan pembaruan ulang token (atomic overwrite di Windows) juga berhasil.
    if err := mgr.ConfigureNgrokAuthToken(token2); err != nil {
        t.Fatalf("ConfigureNgrokAuthToken kedua gagal: %v", err)
    }

    cfgPath := mgr.ManagedNgrokConfigPath()
    rawCfg, err := os.ReadFile(cfgPath)
    if err != nil {
        t.Fatalf("gagal membaca ngrok.yml: %v", err)
    }
    yamlStr := string(rawCfg)
    for _, want := range []string{
        `version: "3"`,
        `agent:`,
        `  authtoken: "` + token2 + `"`,
        `  web_addr: false`,
    } {
        if !strings.Contains(yamlStr, want) {
            t.Fatalf("ngrok.yml tidak memuat %q:\n%s", want, yamlStr)
        }
    }

    st := mgr.Status()
    if !st.NgrokAuthConfigured || st.NgrokAuthMasked != "2xyz\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u20229999" {
        t.Fatalf("Status auth ngrok tidak sesuai: %+v", st)
    }
    stJSON, err := json.Marshal(st)
    if err != nil {
        t.Fatalf("json.Marshal(Status) gagal: %v", err)
    }
    if strings.Contains(string(stJSON), token2) || strings.Contains(string(stJSON), token1) {
        t.Fatalf("Status JSON TIDAK BOLEH memuat raw token: %s", string(stJSON))
    }

    // Simulasi restart aplikasi: Manager baru harus mendeteksi ngrok.yml secara lazy.
    restartedMgr := NewManager(binDir, logsDir)
    restartedMgr.SetEtcDir(etcDir)
    restartedSt := restartedMgr.Status()
    if !restartedSt.NgrokAuthConfigured || restartedSt.NgrokAuthMasked != "2xyz\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u20229999" {
        t.Fatalf("Status setelah restart tidak memulihkan status auth ngrok: %+v", restartedSt)
    }

    // Simulasi cold-start NewApp() dengan SeedNgrokAuthToken: tidak boleh menulis ulang ngrok.yml yang sudah ada.
    cfgPath = restartedMgr.ManagedNgrokConfigPath()
    pastTime := time.Now().Add(-1 * time.Hour)
    if err := os.Chtimes(cfgPath, pastTime, pastTime); err != nil {
        t.Fatalf("Chtimes ngrok.yml: %v", err)
    }
    beforeInfo, err := os.Stat(cfgPath)
    if err != nil {
        t.Fatalf("Stat ngrok.yml: %v", err)
    }
    coldMgr := NewManager(binDir, logsDir)
    coldMgr.SetEtcDir(etcDir)
    if err := coldMgr.SeedNgrokAuthToken(token2); err != nil {
        t.Fatalf("SeedNgrokAuthToken gagal: %v", err)
    }
    afterInfo, err := os.Stat(cfgPath)
    if err != nil {
        t.Fatalf("Stat ngrok.yml sesudah seed: %v", err)
    }
    if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
        t.Fatalf("SeedNgrokAuthToken tidak boleh menulis ulang ngrok.yml jika file sudah ada")
    }
    if coldSt := coldMgr.Status(); !coldSt.NgrokAuthConfigured {
        t.Fatalf("SeedNgrokAuthToken harus memuat status token ke memori: %+v", coldSt)
    }
}

func buildTestZipPayload(t *testing.T, entryName string, content []byte) []byte {
    t.Helper()
    var buf bytes.Buffer
    zw := zip.NewWriter(&buf)
    w, err := zw.Create(entryName)
    if err != nil {
        t.Fatalf("gagal membuat entri zip %q: %v", entryName, err)
    }
    if _, err := w.Write(content); err != nil {
        t.Fatalf("gagal menulis isi zip: %v", err)
    }
    if err := zw.Close(); err != nil {
        t.Fatalf("gagal menutup zip writer: %v", err)
    }
    return buf.Bytes()
}

func TestDownloadNgrokExtractsValidPEFromZip(t *testing.T) {
    exePayload := append([]byte{'M', 'Z'}, bytes.Repeat([]byte{'N'}, 4094)...)
    zipBytes := buildTestZipPayload(t, "ngrok.exe", exePayload)

    srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Content-Type", "application/zip")
        w.WriteHeader(http.StatusOK)
        _, _ = w.Write(zipBytes)
    }))
    defer srv.Close()

    tmp := t.TempDir()
    mgr := NewManager(filepath.Join(tmp, "bin"), filepath.Join(tmp, "logs"))
    mgr.SetEtcDir(filepath.Join(tmp, "etc"))
    _ = mgr.SetProvider(ProviderNgrok)
    mgr.ngrokDownloadURL = srv.URL
    mgr.allowLoopbackHTTP = true
    mgr.ngrokExpectedSHA256 = testSHA256Hex(zipBytes)
    mgr.httpClient = srv.Client()
    mgr.minBinaryBytes = 1024

    var stages []string
    var lastProg DownloadProgress
    var mu sync.Mutex
    mgr.SetCallbacks(nil, func(p DownloadProgress) {
        mu.Lock()
        stages = append(stages, p.Stage)
        lastProg = p
        mu.Unlock()
    })

    dst, err := mgr.DownloadNgrok(context.Background())
    if err != nil {
        t.Fatalf("DownloadNgrok gagal: %v", err)
    }
    if dst != mgr.ManagedNgrokBinaryPath() {
        t.Fatalf("dst = %q, harap %q", dst, mgr.ManagedNgrokBinaryPath())
    }

    extracted, err := os.ReadFile(dst)
    if err != nil || !bytes.Equal(extracted, exePayload) {
        t.Fatalf("binary ngrok.exe hasil ekstraksi tidak cocok (err=%v, len=%d)", err, len(extracted))
    }

    entries, err := os.ReadDir(filepath.Dir(dst))
    if err != nil {
        t.Fatalf("gagal membaca folder ngrok: %v", err)
    }
    for _, e := range entries {
        if strings.HasSuffix(e.Name(), ".tmp") {
            t.Fatalf("file sementara tertinggal di folder ngrok: %s", e.Name())
        }
    }

    st := mgr.Status()
    if !st.NgrokInstalled || !st.Installed || st.NgrokBinaryPath != dst {
        t.Fatalf("Status setelah DownloadNgrok tidak sesuai: %+v", st)
    }

    mu.Lock()
    defer mu.Unlock()
    if lastProg.Provider != ProviderNgrok || lastProg.Stage != "ready" || lastProg.Percent != 100 {
        t.Fatalf("progres akhir DownloadNgrok tidak sesuai: %+v (stages=%v)", lastProg, stages)
    }

    // Uji fail-closed bila ngrokExpectedSHA256 tidak cocok: tidak boleh mengekstrak ZIP dan temp harus terhapus.
    badTmp := t.TempDir()
    badMgr := NewManager(filepath.Join(badTmp, "bin"), filepath.Join(badTmp, "logs"))
    badMgr.ngrokDownloadURL = srv.URL
    badMgr.allowLoopbackHTTP = true
    badMgr.ngrokExpectedSHA256 = strings.Repeat("a", 64)
    badMgr.httpClient = srv.Client()
    badMgr.minBinaryBytes = 1024
    if _, err := badMgr.DownloadNgrok(context.Background()); err == nil || !strings.Contains(strings.ToLower(err.Error()), "checksum") {
        t.Fatalf("DownloadNgrok seharusnya menolak hash tidak cocok, dapat: %v", err)
    }
    if entries, _ := os.ReadDir(filepath.Dir(badMgr.ManagedNgrokBinaryPath())); len(entries) != 0 {
        t.Fatalf("folder ngrok seharusnya bersih dari file temp saat hash gagal, ditemukan %d file", len(entries))
    }
}

func TestManagerNgrokStartStopCapturesURLAndRedactsAuthToken(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    logsDir := filepath.Join(tmp, "logs")
    etcDir := filepath.Join(tmp, "etc")

    stubNgrok := filepath.Join(binDir, "ngrok", "ngrok.exe")
    if err := os.MkdirAll(filepath.Dir(stubNgrok), 0o755); err != nil {
        t.Fatalf("gagal membuat folder stub ngrok: %v", err)
    }
    if err := os.WriteFile(stubNgrok, []byte("MZ-ngrok-stub"), 0o644); err != nil {
        t.Fatalf("gagal menulis stub ngrok.exe: %v", err)
    }

    const secretToken = "2ngrokSECRET_REDACT_CHECK_8899"
    mgr := NewManager(binDir, logsDir)
    mgr.SetEtcDir(etcDir)
    mgr.startTimeout = 8 * time.Second
    if err := mgr.ConfigureNgrokAuthToken(secretToken); err != nil {
        t.Fatalf("ConfigureNgrokAuthToken gagal: %v", err)
    }

    mgr.buildCmd = func(_ string, opts StartOptions) *exec.Cmd {
        if opts.Provider != ProviderNgrok {
            t.Errorf("opts.Provider = %q, harap %q", opts.Provider, ProviderNgrok)
        }
        script := "echo lvl=warn msg=\"auth check " + secretToken + " see https://dashboard.ngrok.com/get-started\" & " +
            "echo lvl=info msg=\"started tunnel\" url=https://demo-1234.ngrok-free.app & " +
            "ping -n 20 127.0.0.1 >nul"
        cmd := exec.Command("cmd.exe", "/C", script)
        cmd.SysProcAttr = &syscall.SysProcAttr{
            HideWindow:    true,
            CreationFlags: core.CreateNoWindowFlag,
        }
        return cmd
    }
    t.Cleanup(func() {
        _ = mgr.StopAll()
    })

    info, err := mgr.Start(context.Background(), StartOptions{
        Provider:   ProviderNgrok,
        ProjectID:  "prj_ngrok",
        Domain:     "shop.test",
        TargetURL:  "http://127.0.0.1:80",
        OriginHost: "shop.test",
        HTTPPort:   80,
    })
    if err != nil {
        t.Fatalf("Manager.Start(ngrok) gagal: %v", err)
    }
    if info.Provider != ProviderNgrok || info.PublicURL != "https://demo-1234.ngrok-free.app" || !info.Running {
        t.Fatalf("TunnelInfo ngrok tidak sesuai: %+v", info)
    }

    if err := mgr.Stop("prj_ngrok"); err != nil {
        t.Fatalf("Manager.Stop(prj_ngrok) gagal: %v", err)
    }
    if st := mgr.Status(); st.ActiveCount != 0 {
        t.Fatalf("ActiveCount seharusnya 0 setelah Stop, dapat %d", st.ActiveCount)
    }

    logBytes, err := os.ReadFile(filepath.Join(logsDir, "ngrok.log"))
    if err != nil {
        t.Fatalf("gagal membaca ngrok.log: %v", err)
    }
    logText := string(logBytes)
    if strings.Contains(logText, secretToken) {
        t.Fatalf("ngrok.log membocorkan raw authtoken: %s", logText)
    }
    if !strings.Contains(logText, "[REDACTED]") {
        t.Fatalf("ngrok.log seharusnya memuat penanda [REDACTED]: %s", logText)
    }

    // Uji kegagalan awal: pastikan error tailSummary juga menyensor raw authtoken.
    mgr.buildCmd = func(_ string, _ StartOptions) *exec.Cmd {
        cmd := exec.Command("cmd.exe", "/C", "echo fatal token="+secretToken+" rejected & exit /B 1")
        cmd.SysProcAttr = &syscall.SysProcAttr{
            HideWindow:    true,
            CreationFlags: core.CreateNoWindowFlag,
        }
        return cmd
    }
    _, failErr := mgr.Start(context.Background(), StartOptions{
        Provider:  ProviderNgrok,
        ProjectID: "prj_ngrok_fail",
        Domain:    "fail.test",
        TargetURL: "http://127.0.0.1:80",
    })
    if failErr == nil {
        t.Fatalf("Start seharusnya gagal ketika proses berhenti lebih awal")
    }
    if strings.Contains(failErr.Error(), secretToken) || !strings.Contains(failErr.Error(), "[REDACTED]") {
        t.Fatalf("pesan error tailSummary tidak menyensor token: %v", failErr)
    }
}

func TestManagerRejectsInvalidOriginHostAndHidesPendingTunnelURL(t *testing.T) {
    tmp := t.TempDir()
    mgr := NewManager(filepath.Join(tmp, "bin"), filepath.Join(tmp, "logs"))

    if _, err := mgr.Start(context.Background(), StartOptions{
        ProjectID:  "prj_flag_inject",
        Domain:     "app.test",
        TargetURL:  "http://127.0.0.1:80",
        OriginHost: "--malicious-flag",
    }); err == nil {
        t.Fatalf("Start seharusnya menolak OriginHost yang diawali tanda minus")
    }

    mgr.mu.Lock()
    mgr.tunnels["prj_pending"] = &activeTunnel{
        info: TunnelInfo{
            Provider:  ProviderCloudflare,
            ProjectID: "prj_pending",
            Domain:    "pending.test",
            PublicURL: "",
            Running:   true,
        },
        done: make(chan struct{}),
    }
    mgr.mu.Unlock()

    if st := mgr.Status(); st.ActiveCount != 0 || len(st.Tunnels) != 0 {
        t.Fatalf("Status() tidak boleh mengekspos tunnel sebelum PublicURL terbentuk, dapat: %+v", st)
    }
}

func TestManagerStopAllCancelsStartingTunnel(t *testing.T) {
    tmp := t.TempDir()
    binDir := filepath.Join(tmp, "bin")
    stubBin := filepath.Join(binDir, "cloudflared", "cloudflared.exe")
    if err := os.MkdirAll(filepath.Dir(stubBin), 0o755); err != nil {
        t.Fatal(err)
    }
    if err := os.WriteFile(stubBin, []byte("MZ-stub"), 0o644); err != nil {
        t.Fatal(err)
    }

    mgr := NewManager(binDir, filepath.Join(tmp, "logs"))
    mgr.startTimeout = 15 * time.Second

    startedCh := make(chan struct{})
    var once sync.Once
    mgr.buildCmd = func(_ string, _ StartOptions) *exec.Cmd {
        once.Do(func() { close(startedCh) })
        // Sleep without emitting a URL so tunnel remains in m.starting waiting on urlCh.
        cmd := exec.Command("cmd.exe", "/C", "ping -n 30 127.0.0.1 >nul")
        cmd.SysProcAttr = &syscall.SysProcAttr{
            HideWindow:    true,
            CreationFlags: core.CreateNoWindowFlag,
        }
        return cmd
    }
    t.Cleanup(func() { _ = mgr.StopAll() })

    startErrCh := make(chan error, 1)
    go func() {
        _, err := mgr.Start(context.Background(), StartOptions{
            ProjectID:  "prj_booting",
            Domain:     "booting.test",
            TargetURL:  "http://127.0.0.1:80",
            OriginHost: "booting.test",
        })
        startErrCh <- err
    }()

    select {
    case <-startedCh:
    case <-time.After(3 * time.Second):
        t.Fatal("buildCmd was not invoked in time")
    }

    // Wait briefly until process is registered in m.tunnels while still waiting in m.starting.
    deadline := time.Now().Add(3 * time.Second)
    var spawnedPID int
    for time.Now().Before(deadline) {
        mgr.mu.Lock()
        if entry, ok := mgr.tunnels["prj_booting"]; ok && entry.info.PID > 0 {
            spawnedPID = entry.info.PID
        }
        mgr.mu.Unlock()
        if spawnedPID > 0 {
            break
        }
        time.Sleep(15 * time.Millisecond)
    }
    if spawnedPID <= 0 {
        t.Fatal("expected booting tunnel PID to be registered")
    }

    if err := mgr.StopAll(); err != nil {
        t.Fatalf("StopAll failed: %v", err)
    }

    select {
    case startErr := <-startErrCh:
        if startErr == nil {
            t.Fatal("expected Manager.Start to fail when canceled by StopAll")
        }
    case <-time.After(5 * time.Second):
        t.Fatal("Manager.Start did not return after StopAll")
    }

    if st := mgr.Status(); st.ActiveCount != 0 {
        t.Fatalf("expected 0 active tunnels after StopAll, got %+v", st)
    }
    if _, alive, err := core.LookupProcessName(spawnedPID); err == nil && alive {
        t.Fatalf("booting tunnel PID %d survived StopAll", spawnedPID)
    }
}

