package installer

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
	"path/filepath"
	"strings"
	"testing"
)

func makeValidMailpitPEBytes(tag string) []byte {
	buf := make([]byte, 128)
	buf[0] = 'M'
	buf[1] = 'Z'
	copy(buf[2:], tag)
	return buf
}

func buildInMemoryZip(t *testing.T, entries map[string][]byte) ([]byte, string) {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}

	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func assertOnlyMailpitBinaryInDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	if len(entries) != 1 || entries[0].Name() != "mailpit.exe" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected only mailpit.exe in %s, found %v", dir, names)
	}
}

func TestInstallLatestMailpitSuccessAndAtomicReplace(t *testing.T) {
	destDir := filepath.Join(t.TempDir(), "bin", "mailpit")
	destExe := filepath.Join(destDir, "mailpit.exe")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("mkdir destDir: %v", err)
	}
	if err := os.WriteFile(destExe, makeValidMailpitPEBytes("OLD-MAILPIT"), 0o644); err != nil {
		t.Fatalf("seed old mailpit.exe: %v", err)
	}

	newPE := makeValidMailpitPEBytes("NEW-MAILPIT-v1.24.0")
	zipBytes, zipHash := buildInMemoryZip(t, map[string][]byte{
		"mailpit.exe": newPE,
		"README.md":   []byte("Mailpit release notes"),
	})

	var srvURL string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/axllent/mailpit/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.24.0",
				"html_url": "https://github.com/axllent/mailpit/releases/tag/v1.24.0",
				"assets": []map[string]any{
					{
						"name":                 MailpitWindowsAssetName,
						"browser_download_url": srvURL + "/download/" + MailpitWindowsAssetName,
					},
					{
						"name":                 MailpitChecksumsAssetName,
						"browser_download_url": srvURL + "/download/" + MailpitChecksumsAssetName,
					},
				},
			})
		case "/download/" + MailpitChecksumsAssetName:
			_, _ = w.Write([]byte(zipHash + "  " + MailpitWindowsAssetName + "\n"))
		case "/download/" + MailpitWindowsAssetName:
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	res, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
		APIURL:       srv.URL + "/repos/axllent/mailpit/releases/latest",
		AllowedHosts: []string{"127.0.0.1"},
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("InstallLatestMailpit failed: %v", err)
	}
	if res.Version != "v1.24.0" || res.BinaryPath != destExe || res.SHA256 != zipHash {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.ReleaseURL != "https://github.com/axllent/mailpit/releases/tag/v1.24.0" {
		t.Fatalf("unexpected releaseURL: %q", res.ReleaseURL)
	}

	got, err := os.ReadFile(destExe)
	if err != nil {
		t.Fatalf("read installed mailpit.exe: %v", err)
	}
	if !bytes.Equal(got, newPE) {
		t.Fatalf("installed binary content mismatch")
	}
	assertOnlyMailpitBinaryInDir(t, destDir)

	// Invalid html_url falls back to MailpitReleasesPageURL.
	var srv2URL string
	srv2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.24.1",
				"html_url": "http://insecure.example/release",
				"assets": []map[string]any{
					{"name": MailpitWindowsAssetName, "browser_download_url": srv2URL + "/zip"},
					{"name": MailpitChecksumsAssetName, "browser_download_url": srv2URL + "/sum"},
				},
			})
		case "/sum":
			_, _ = w.Write([]byte(zipHash + "  " + MailpitWindowsAssetName + "\n"))
		case "/zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv2.Close()
	srv2URL = srv2.URL

	res2, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
		APIURL:       srv2.URL + "/latest",
		AllowedHosts: []string{"127.0.0.1"},
		HTTPClient:   srv2.Client(),
	})
	if err != nil {
		t.Fatalf("InstallLatestMailpit fallback releaseURL failed: %v", err)
	}
	if res2.ReleaseURL != MailpitReleasesPageURL {
		t.Fatalf("expected fallback ReleaseURL %q, got %q", MailpitReleasesPageURL, res2.ReleaseURL)
	}
	assertOnlyMailpitBinaryInDir(t, destDir)
}

func TestInstallLatestMailpitRejectsSHA256MismatchWithoutCorruptingExisting(t *testing.T) {
	destDir := filepath.Join(t.TempDir(), "bin", "mailpit")
	destExe := filepath.Join(destDir, "mailpit.exe")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("mkdir destDir: %v", err)
	}
	oldPE := makeValidMailpitPEBytes("KEEP-EXISTING-MAILPIT")
	if err := os.WriteFile(destExe, oldPE, 0o644); err != nil {
		t.Fatalf("seed old mailpit.exe: %v", err)
	}

	zipBytes, _ := buildInMemoryZip(t, map[string][]byte{
		"mailpit.exe": makeValidMailpitPEBytes("NEW-MAILPIT"),
	})
	wrongHash := strings.Repeat("a", 64)

	var srvURL string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.24.0",
				"html_url": "https://github.com/axllent/mailpit/releases/tag/v1.24.0",
				"assets": []map[string]any{
					{"name": MailpitWindowsAssetName, "browser_download_url": srvURL + "/zip"},
					{"name": MailpitChecksumsAssetName, "browser_download_url": srvURL + "/sum"},
				},
			})
		case "/sum":
			_, _ = w.Write([]byte(wrongHash + "  " + MailpitWindowsAssetName + "\n"))
		case "/zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	_, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
		APIURL:       srv.URL + "/latest",
		AllowedHosts: []string{"127.0.0.1"},
		HTTPClient:   srv.Client(),
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "checksum") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}

	got, readErr := os.ReadFile(destExe)
	if readErr != nil || !bytes.Equal(got, oldPE) {
		t.Fatalf("existing mailpit.exe was modified or lost on SHA-256 mismatch: readErr=%v", readErr)
	}
	assertOnlyMailpitBinaryInDir(t, destDir)
}

func TestInstallLatestMailpitRejectsUntrustedHostAndNonHTTPS(t *testing.T) {
	destExe := filepath.Join(t.TempDir(), "bin", "mailpit", "mailpit.exe")

	if _, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
		APIURL:       "http://127.0.0.1/latest",
		AllowedHosts: []string{"127.0.0.1"},
	}); err == nil {
		t.Fatal("expected HTTP APIURL to be rejected")
	}

	if _, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
		APIURL: "https://evil.example/repos/axllent/mailpit/releases/latest",
	}); err == nil {
		t.Fatal("expected untrusted APIURL host to be rejected")
	}

	cases := []struct {
		name         string
		zipURL       string
		checksumsURL string
	}{
		{
			name:         "untrusted zip host",
			zipURL:       "https://evil.example/mailpit-windows-amd64.zip",
			checksumsURL: "https://127.0.0.1/checksums.txt",
		},
		{
			name:         "non-https zip scheme",
			zipURL:       "http://127.0.0.1/mailpit-windows-amd64.zip",
			checksumsURL: "https://127.0.0.1/checksums.txt",
		},
		{
			name:         "untrusted checksums host",
			zipURL:       "https://127.0.0.1/mailpit-windows-amd64.zip",
			checksumsURL: "https://evil.example/checksums.txt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v1.24.0",
					"assets": []map[string]any{
						{"name": MailpitWindowsAssetName, "browser_download_url": tc.zipURL},
						{"name": MailpitChecksumsAssetName, "browser_download_url": tc.checksumsURL},
					},
				})
			}))
			defer srv.Close()

			if _, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
				APIURL:       srv.URL + "/latest",
				AllowedHosts: []string{"127.0.0.1"},
				HTTPClient:   srv.Client(),
			}); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestInstallLatestMailpitRejectsZipSlipAndInvalidPE(t *testing.T) {
	cases := []struct {
		name      string
		entries   map[string][]byte
		errSubstr string
	}{
		{
			name: "zip-slip traversal entry",
			entries: map[string][]byte{
				"mailpit.exe": makeValidMailpitPEBytes("VALID-PE"),
				"../evil.exe": makeValidMailpitPEBytes("EVIL-PE"),
			},
			errSubstr: "unsafe zip entry",
		},
		{
			name: "non-PE mailpit.exe",
			entries: map[string][]byte{
				"mailpit.exe": []byte(strings.Repeat("NOT-MZ-", 16)),
			},
			errSubstr: "MZ",
		},
		{
			name: "truncated PE mailpit.exe",
			entries: map[string][]byte{
				"mailpit.exe": []byte("MZshort"),
			},
			errSubstr: "PE header too short",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			destDir := filepath.Join(t.TempDir(), "bin", "mailpit")
			destExe := filepath.Join(destDir, "mailpit.exe")
			if err := os.MkdirAll(destDir, 0o755); err != nil {
				t.Fatalf("mkdir destDir: %v", err)
			}
			oldPE := makeValidMailpitPEBytes("PRESERVED-MAILPIT")
			if err := os.WriteFile(destExe, oldPE, 0o644); err != nil {
				t.Fatalf("seed old mailpit.exe: %v", err)
			}

			zipBytes, zipHash := buildInMemoryZip(t, tc.entries)

			var srvURL string
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/latest":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name": "v1.24.0",
						"html_url": "https://github.com/axllent/mailpit/releases/tag/v1.24.0",
						"assets": []map[string]any{
							{"name": MailpitWindowsAssetName, "browser_download_url": srvURL + "/zip"},
							{"name": MailpitChecksumsAssetName, "browser_download_url": srvURL + "/sum"},
						},
					})
				case "/sum":
					_, _ = w.Write([]byte(zipHash + "  " + MailpitWindowsAssetName + "\n"))
				case "/zip":
					_, _ = w.Write(zipBytes)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			srvURL = srv.URL

			_, err := InstallLatestMailpit(context.Background(), destExe, MailpitInstallOptions{
				APIURL:       srv.URL + "/latest",
				AllowedHosts: []string{"127.0.0.1"},
				HTTPClient:   srv.Client(),
			})
			if err == nil || !strings.Contains(err.Error(), tc.errSubstr) {
				t.Fatalf("expected error containing %q, got %v", tc.errSubstr, err)
			}

			got, readErr := os.ReadFile(destExe)
			if readErr != nil || !bytes.Equal(got, oldPE) {
				t.Fatalf("existing mailpit.exe must stay intact after failure: readErr=%v", readErr)
			}
			assertOnlyMailpitBinaryInDir(t, destDir)
		})
	}
}
