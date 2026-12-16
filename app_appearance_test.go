//go:build windows

package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"havenamp/internal/appearance"
)

func TestAppAppearanceBindingsLifecycle(t *testing.T) {
	runtimeRoot := filepath.Join(t.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	srcDir := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	imgPath := filepath.Join(srcDir, "wall.png")
	if err := os.WriteFile(imgPath, pngBytes, 0o644); err != nil {
		t.Fatalf("WriteFile wall.png: %v", err)
	}
	badPath := filepath.Join(srcDir, "bad.png")
	if err := os.WriteFile(badPath, []byte("not-an-image"), 0o644); err != nil {
		t.Fatalf("WriteFile bad.png: %v", err)
	}

	// Default initial state.
	initial, err := app.GetAppearanceSettings()
	if err != nil {
		t.Fatalf("GetAppearanceSettings: %v", err)
	}
	if initial.Mode != appearance.ModeDefault || initial.MediaURL != "" {
		t.Fatalf("unexpected initial appearance: %+v", initial)
	}

	// Cancel dialog returns current settings without error.
	app.pickBgMediaFn = func(ctx context.Context) (string, error) {
		return "", nil
	}
	cancelled, err := app.SelectBackgroundMedia()
	if err != nil {
		t.Fatalf("SelectBackgroundMedia cancel returned error: %v", err)
	}
	if cancelled != initial {
		t.Fatalf("cancel modified settings: got %+v, want %+v", cancelled, initial)
	}

	// Select valid image.
	app.pickBgMediaFn = func(ctx context.Context) (string, error) {
		return imgPath, nil
	}
	selected, err := app.SelectBackgroundMedia()
	if err != nil {
		t.Fatalf("SelectBackgroundMedia valid failed: %v", err)
	}
	if selected.Mode != appearance.ModeImage || selected.FileName == "" || selected.MediaURL == "" {
		t.Fatalf("unexpected selected settings: %+v", selected)
	}

	// Invalid file keeps active background intact.
	app.pickBgMediaFn = func(ctx context.Context) (string, error) {
		return badPath, nil
	}
	if _, err := app.SelectBackgroundMedia(); err == nil {
		t.Fatalf("expected error selecting fake image")
	}

	// Verify backgroundMediaHandler serves the active image.
	req := httptest.NewRequest(http.MethodGet, selected.MediaURL, nil)
	rec := httptest.NewRecorder()
	app.backgroundMediaHandler(nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("backgroundMediaHandler status = %d, want 200", rec.Code)
	}

	// Update sliders concurrently under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, uErr := app.UpdateAppearanceSettings(appearance.SettingsInput{
				Mode:         appearance.ModeImage,
				PanelOpacity: 0.75,
				OverlayDim:   0.45,
				BackdropBlur: 10 + idx,
				FitMode:      appearance.FitContain,
			})
			if uErr != nil {
				t.Errorf("concurrent UpdateAppearanceSettings error: %v", uErr)
			}
		}(i)
	}
	wg.Wait()

	// Create orphan file and verify startup sweep cleans it while preserving active file.
	orphanPath := filepath.Join(app.appearanceMgr.BackgroundsDir(), "bg-stale-orphan.png")
	if err := os.WriteFile(orphanPath, pngBytes, 0o644); err != nil {
		t.Fatalf("WriteFile orphan: %v", err)
	}
	app.runAppearanceOrphanSweep(context.Background())
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan file should have been removed by startup sweep")
	}
	activePath := filepath.Join(app.appearanceMgr.BackgroundsDir(), selected.FileName)
	if _, err := os.Stat(activePath); err != nil {
		t.Fatalf("active file should remain after sweep: %v", err)
	}

	// Reset removes all background files and restores defaults.
	reset, err := app.ResetAppearanceSettings()
	if err != nil {
		t.Fatalf("ResetAppearanceSettings: %v", err)
	}
	if reset != appearance.DefaultSettings() {
		t.Fatalf("reset = %+v, want %+v", reset, appearance.DefaultSettings())
	}
	entries, err := os.ReadDir(app.appearanceMgr.BackgroundsDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadDir backgrounds: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 files after ResetAppearanceSettings, got %d", len(entries))
	}
}

func BenchmarkAppBackgroundMediaHandlerPassthrough(b *testing.B) {
	runtimeRoot := filepath.Join(b.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)
	nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := app.backgroundMediaHandler(nextHandler)
	req := httptest.NewRequest(http.MethodGet, "/assets/index.js", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d, want 200", rec.Code)
		}
	}
}

func BenchmarkAppBackgroundMediaHandlerRange(b *testing.B) {
	runtimeRoot := filepath.Join(b.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	srcDir := filepath.Join(b.TempDir(), "media")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}
	payload := make([]byte, 256*1024)
	copy(payload, []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})
	videoPath := filepath.Join(srcDir, "loop.mp4")
	if err := os.WriteFile(videoPath, payload, 0o644); err != nil {
		b.Fatalf("WriteFile: %v", err)
	}
	app.pickBgMediaFn = func(context.Context) (string, error) { return videoPath, nil }
	st, err := app.SelectBackgroundMedia()
	if err != nil {
		b.Fatalf("SelectBackgroundMedia: %v", err)
	}

	handler := app.backgroundMediaHandler(http.NotFoundHandler())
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
