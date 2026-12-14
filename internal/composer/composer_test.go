package composer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validFakePhar = "#!/usr/bin/env php\n<?php\nPhar::mapPhar('composer.phar');\n__HALT_COMPILER(); ?>\n"

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestEnsureDownloadsValidatesAndCreatesWrapper(t *testing.T) {
	pharHash := sha256Hex([]byte(validFakePhar))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/composer.phar.sha256sum":
			_, _ = w.Write([]byte(pharHash + "  composer.phar\n"))
		case "/composer.phar":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(validFakePhar)))
			_, _ = w.Write([]byte(validFakePhar))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := filepath.Join(t.TempDir(), "composer")
	mgr := NewManager(dir, filepath.Join(t.TempDir(), "php", "php.exe"))
	mgr.downloadURL = srv.URL + "/composer.phar"
	mgr.checksumURL = srv.URL + "/composer.phar.sha256sum"

	var events []Progress
	pharPath, err := mgr.Ensure(context.Background(), func(p Progress) {
		events = append(events, p)
	})
	if err != nil {
		t.Fatalf("Ensure failed: %v", err)
	}
	if pharPath != mgr.PharPath() {
		t.Fatalf("unexpected phar path: got %q, want %q", pharPath, mgr.PharPath())
	}
	if !mgr.IsInstalled() {
		t.Fatalf("IsInstalled should be true after Ensure")
	}

	wrapperRaw, err := os.ReadFile(mgr.WrapperPath())
	if err != nil {
		t.Fatalf("read composer.bat failed: %v", err)
	}
	wantWrapper := "@echo off\r\n\"%~dp0..\\php\\current\\php.exe\" \"%~dp0composer.phar\" %*\r\n"
	if string(wrapperRaw) != wantWrapper {
		t.Fatalf("unexpected wrapper content:\ngot:  %q\nwant: %q", string(wrapperRaw), wantWrapper)
	}

	if len(events) == 0 || events[len(events)-1].Percent != 100 || events[len(events)-1].Stage != "downloading" {
		t.Fatalf("expected final 100%% downloading progress event, got %+v", events)
	}
}

func TestEnsureSkipsDownloadWhenValidPharExists(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	mgr := NewManager(dir, "")
	mgr.downloadURL = srv.URL

	if err := os.WriteFile(mgr.PharPath(), []byte(validFakePhar), 0o644); err != nil {
		t.Fatalf("write preinstalled phar: %v", err)
	}

	got, err := mgr.Ensure(context.Background(), nil)
	if err != nil {
		t.Fatalf("Ensure with valid existing phar failed: %v", err)
	}
	if got != mgr.PharPath() {
		t.Fatalf("got %q, want %q", got, mgr.PharPath())
	}
	if called {
		t.Fatalf("should not download when valid composer.phar already exists")
	}
	if _, err := os.Stat(mgr.WrapperPath()); err != nil {
		t.Fatalf("composer.bat should be ensured even when phar pre-exists: %v", err)
	}
}

func TestEnsureRejectsInvalidPharAndOversizedDownload(t *testing.T) {
	t.Run("invalid phar payload", func(t *testing.T) {
		badPayload := []byte("not a valid phar archive")
		badHash := sha256Hex(badPayload)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, ".sha256sum") {
				_, _ = w.Write([]byte(badHash + "  composer.phar\n"))
				return
			}
			_, _ = w.Write(badPayload)
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), "")
		mgr.downloadURL = srv.URL + "/composer.phar"
		mgr.checksumURL = srv.URL + "/composer.phar.sha256sum"

		if _, err := mgr.Ensure(context.Background(), nil); err == nil {
			t.Fatalf("Ensure should reject non-phar payload")
		}
		if mgr.IsInstalled() {
			t.Fatalf("composer.phar must not exist after validation failure")
		}
		if _, err := os.Stat(mgr.PharPath() + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("temporary .tmp file should be cleaned up")
		}
	})

	t.Run("exceeds maxBytes", func(t *testing.T) {
		payload := []byte(validFakePhar + strings.Repeat("A", 512))
		payloadHash := sha256Hex(payload)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, ".sha256sum") {
				_, _ = w.Write([]byte(payloadHash + "  composer.phar\n"))
				return
			}
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), "")
		mgr.downloadURL = srv.URL + "/composer.phar"
		mgr.checksumURL = srv.URL + "/composer.phar.sha256sum"
		mgr.maxBytes = 100

		if _, err := mgr.Ensure(context.Background(), nil); err == nil {
			t.Fatalf("Ensure should fail when payload exceeds maxBytes")
		}
		if mgr.IsInstalled() {
			t.Fatalf("composer.phar must not be saved when size limit exceeded")
		}
	})
}

func TestEnsureSHA256IntegrityFailClosed(t *testing.T) {
	t.Run("hash mismatch deletes temp and fails closed", func(t *testing.T) {
		wrongHash := strings.Repeat("0", 64)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/composer.phar.sha256sum" {
				_, _ = w.Write([]byte(wrongHash + "  composer.phar\n"))
				return
			}
			_, _ = w.Write([]byte(validFakePhar))
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), "")
		mgr.downloadURL = srv.URL + "/composer.phar"
		mgr.checksumURL = srv.URL + "/composer.phar.sha256sum"

		_, err := mgr.Ensure(context.Background(), nil)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "checksum mismatch") {
			t.Fatalf("expected sha256 checksum mismatch error, got: %v", err)
		}
		if mgr.IsInstalled() {
			t.Fatal("composer.phar must not exist on hash mismatch")
		}
		if _, statErr := os.Stat(mgr.PharPath() + ".tmp"); !os.IsNotExist(statErr) {
			t.Fatalf("temp .tmp file must be removed on hash mismatch, statErr=%v", statErr)
		}
	})

	t.Run("missing or corrupt checksum fails closed", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			body   string
		}{
			{"404 missing", http.StatusNotFound, "not found"},
			{"html error page", http.StatusOK, "<html>502 Bad Gateway</html>"},
			{"wrong length hash", http.StatusOK, "deadbeef  composer.phar"},
			{"wrong filename", http.StatusOK, sha256Hex([]byte(validFakePhar)) + "  evil.phar"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/composer.phar.sha256sum" {
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(tc.body))
						return
					}
					_, _ = w.Write([]byte(validFakePhar))
				}))
				defer srv.Close()

				mgr := NewManager(t.TempDir(), "")
				mgr.downloadURL = srv.URL + "/composer.phar"
				mgr.checksumURL = srv.URL + "/composer.phar.sha256sum"

				if _, err := mgr.Ensure(context.Background(), nil); err == nil {
					t.Fatalf("expected fail-closed error for checksum case %q", tc.name)
				}
				if mgr.IsInstalled() {
					t.Fatal("composer.phar must not be installed when checksum is missing/corrupt")
				}
			})
		}
	})

	t.Run("non-200 HTTP status on phar rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/composer.phar.sha256sum" {
				_, _ = w.Write([]byte(sha256Hex([]byte(validFakePhar)) + "\n"))
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("service unavailable"))
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), "")
		mgr.downloadURL = srv.URL + "/composer.phar"
		mgr.checksumURL = srv.URL + "/composer.phar.sha256sum"

		if _, err := mgr.Ensure(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "status 503") {
			t.Fatalf("expected HTTP 503 error, got: %v", err)
		}
		if mgr.IsInstalled() {
			t.Fatal("composer.phar must not be saved on non-200 response")
		}
	})
}

func TestValidateDownloadURLAndRedirectGuard(t *testing.T) {
	allowed := []string{
		"https://getcomposer.org/download/latest-stable/composer.phar",
		"https://github.com/composer/composer/releases/download/2.8.0/composer.phar",
		"https://objects.githubusercontent.com/abc",
		"https://release-assets.githubusercontent.com/xyz",
		"http://127.0.0.1:8080/composer.phar",
		"http://localhost:9000/composer.phar",
	}
	for _, u := range allowed {
		if err := validateDownloadURL(u); err != nil {
			t.Fatalf("expected URL %q to be allowed, got: %v", u, err)
		}
	}

	rejected := []string{
		"",
		"http://getcomposer.org/composer.phar",
		"https://evil.example.com/composer.phar",
		"https://user:pass@getcomposer.org/composer.phar",
		"ftp://getcomposer.org/composer.phar",
	}
	for _, u := range rejected {
		if err := validateDownloadURL(u); err == nil {
			t.Fatalf("expected URL %q to be rejected", u)
		}
	}

	// Test redirect count limit (> 5 redirects rejected) and disallowed redirect host blocked.
	t.Run("too many redirects", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/loop", http.StatusFound)
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), "")
		mgr.downloadURL = srv.URL + "/start"
		mgr.checksumURL = srv.URL + "/start"
		if _, err := mgr.Ensure(context.Background(), nil); err == nil {
			t.Fatalf("expected error after exceeding max redirects")
		}
	})

	t.Run("redirect to disallowed host", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example.com/composer.phar", http.StatusFound)
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), "")
		mgr.downloadURL = srv.URL + "/start"
		mgr.checksumURL = srv.URL + "/start"
		if _, err := mgr.Ensure(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "redirect blocked") {
			t.Fatalf("expected redirect blocked error, got: %v", err)
		}
	})
}
