package appearance

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaHandlerSecurityAndRangeStreaming(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	srcDir := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	videoPayload := append(sampleMP4("isom"), []byte("0123456789ABCDEFabcdef")...)
	srcVideo := writeTempMediaFile(t, srcDir, "clip.mp4", videoPayload)

	mgr := NewManager(dataDir)
	st, err := mgr.SetBackgroundFromFile(srcVideo)
	if err != nil {
		t.Fatalf("SetBackgroundFromFile: %v", err)
	}

	// Create an orphan file on disk that is NOT the active config file.
	orphanName := "bg-orphan-999.png"
	writeTempMediaFile(t, mgr.BackgroundsDir(), orphanName, samplePNG())

	nextCalled := false
	nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("next-ok"))
	})
	handler := NewMediaHandler(mgr, nextHandler)

	t.Run("chains non-background paths to next handler", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if !nextCalled || rec.Code != http.StatusTeapot {
			t.Fatalf("expected chained next handler 418, got called=%v code=%d", nextCalled, rec.Code)
		}
	})

	t.Run("rejects path traversal and unsafe names", func(t *testing.T) {
		badTargets := []string{
			"/__havenamp_bg/../settings.json",
			"/__havenamp_bg/%2e%2e/settings.json",
			"/__havenamp_bg/subdir/bg-1.png",
			"/__havenamp_bg/subdir%5cbg-1.png",
			"/__havenamp_bg/bg%00.png",
			"/__havenamp_bg/",
			"/__havenamp_bg/bg-1.exe",
		}
		for _, target := range badTargets {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.RequestURI = target
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("target %q returned %d, want 400", target, rec.Code)
			}
		}
	})

	t.Run("returns 404 for inactive or missing files", func(t *testing.T) {
		for _, path := range []string{
			MediaURLPrefix + orphanName,
			MediaURLPrefix + "bg-does-not-exist.mp4",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("path %q returned %d, want 404", path, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
		}
	})

	t.Run("rejects non-GET/HEAD methods", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, st.MediaURL, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST returned %d, want 405", rec.Code)
		}
	})

	t.Run("serves full active video with security headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, st.MediaURL, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET active media returned %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "video/mp4" {
			t.Fatalf("Content-Type = %q, want video/mp4", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if !bytes.Equal(rec.Body.Bytes(), videoPayload) {
			t.Fatalf("body mismatch: got %d bytes, want %d bytes", rec.Body.Len(), len(videoPayload))
		}
	})

	t.Run("supports HTTP Range streaming for video", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, st.MediaURL, nil)
		req.Header.Set("Range", "bytes=0-15")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("Range request returned %d, want 206", rec.Code)
		}
		if got := rec.Header().Get("Accept-Ranges"); got != "bytes" {
			t.Fatalf("Accept-Ranges = %q, want bytes", got)
		}
		if got := rec.Header().Get("Content-Range"); !strings.HasPrefix(got, "bytes 0-15/") {
			t.Fatalf("Content-Range = %q, want prefix 'bytes 0-15/'", got)
		}
		if !bytes.Equal(rec.Body.Bytes(), videoPayload[:16]) {
			t.Fatalf("range body = %x, want %x", rec.Body.Bytes(), videoPayload[:16])
		}
	})
}

func BenchmarkMediaHandlerRangeRequest(b *testing.B) {
	dataDir := filepath.Join(b.TempDir(), "data")
	srcDir := filepath.Join(b.TempDir(), "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}

	payload := append(sampleMP4("isom"), make([]byte, 256*1024-28)...)
	srcVideo := filepath.Join(srcDir, "bench.mp4")
	if err := os.WriteFile(srcVideo, payload, 0o644); err != nil {
		b.Fatalf("WriteFile: %v", err)
	}

	mgr := NewManager(dataDir)
	st, err := mgr.SetBackgroundFromFile(srcVideo)
	if err != nil {
		b.Fatalf("SetBackgroundFromFile: %v", err)
	}

	handler := NewMediaHandler(mgr, nil)
	req := httptest.NewRequest(http.MethodGet, st.MediaURL, nil)
	req.RequestURI = st.MediaURL
	req.Header.Set("Range", "bytes=0-65535")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusPartialContent {
			b.Fatalf("status = %d, want 206", rec.Code)
		}
	}
}
