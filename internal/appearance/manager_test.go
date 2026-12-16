package appearance

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sampleJPEG() []byte {
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
}

func samplePNG() []byte {
	return []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
}

func sampleGIF89() []byte {
	return []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
}

func sampleWebP() []byte {
	return []byte("RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00")
}

func sampleMP4(brand string) []byte {
	b := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p'}
	b = append(b, []byte(brand)...)
	b = append(b, make([]byte, 16)...)
	return b
}

func sampleWebM() []byte {
	b := []byte{0x1A, 0x45, 0xDF, 0xA3, 0x9F, 0x42, 0x86, 0x81, 0x01, 0x42, 0x82, 0x84}
	b = append(b, []byte("webm")...)
	b = append(b, make([]byte, 16)...)
	return b
}

func writeTempMediaFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", p, err)
	}
	return p
}

func countDirFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestDetectMediaMagic(t *testing.T) {
	tests := []struct {
		name     string
		header   []byte
		wantErr  bool
		wantMode string
		wantExt  string
		wantMIME string
	}{
		{name: "valid jpeg", header: sampleJPEG(), wantMode: ModeImage, wantExt: ".jpg", wantMIME: "image/jpeg"},
		{name: "valid png", header: samplePNG(), wantMode: ModeImage, wantExt: ".png", wantMIME: "image/png"},
		{name: "valid gif87a", header: []byte("GIF87a\x01\x00\x01\x00"), wantMode: ModeImage, wantExt: ".gif", wantMIME: "image/gif"},
		{name: "valid gif89a", header: sampleGIF89(), wantMode: ModeImage, wantExt: ".gif", wantMIME: "image/gif"},
		{name: "valid webp", header: sampleWebP(), wantMode: ModeImage, wantExt: ".webp", wantMIME: "image/webp"},
		{name: "valid mp4 isom", header: sampleMP4("isom"), wantMode: ModeVideo, wantExt: ".mp4", wantMIME: "video/mp4"},
		{name: "valid mp4 mp42", header: sampleMP4("mp42"), wantMode: ModeVideo, wantExt: ".mp4", wantMIME: "video/mp4"},
		{name: "valid webm", header: sampleWebM(), wantMode: ModeVideo, wantExt: ".webm", wantMIME: "video/webm"},
		{name: "reject empty", header: nil, wantErr: true},
		{name: "reject text disguised as png", header: []byte("not a png image"), wantErr: true},
		{name: "reject truncated png", header: []byte{0x89, 0x50, 0x4E}, wantErr: true},
		{name: "reject non-webm matroska", header: []byte{0x1A, 0x45, 0xDF, 0xA3, 0x42, 0x82, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a'}, wantErr: true},
		{name: "reject heic ftyp", header: sampleMP4("heic"), wantErr: true},
		{name: "reject avif ftyp", header: sampleMP4("avif"), wantErr: true},
		{name: "reject corrupt mp4 box size", header: []byte{0x00, 0x00, 0x00, 0x05, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectMediaMagic(tc.header)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Mode != tc.wantMode || got.Ext != tc.wantExt || got.ContentType != tc.wantMIME {
				t.Fatalf("got %+v, want mode=%s ext=%s mime=%s", got, tc.wantMode, tc.wantExt, tc.wantMIME)
			}
		})
	}
}

func TestManagerReplacementCleanupAndSourcePreservation(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	srcDir := filepath.Join(t.TempDir(), "user-pictures")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll srcDir: %v", err)
	}

	srcA := writeTempMediaFile(t, srcDir, "photo-a.png", samplePNG())
	srcB := writeTempMediaFile(t, srcDir, "video-b.mp4", sampleMP4("isom"))
	fake := writeTempMediaFile(t, srcDir, "corrupt.png", []byte("plain text fake png"))

	var tick atomic.Int64
	tick.Store(1700000000000000000)

	mgr := NewManager(dataDir)
	mgr.now = func() time.Time {
		return time.Unix(0, tick.Add(100))
	}
	mgr.removeRetryDelay = time.Millisecond

	// Initial state must be solid default.
	initial, err := mgr.Get()
	if err != nil {
		t.Fatalf("initial Get failed: %v", err)
	}
	if initial != DefaultSettings() {
		t.Fatalf("initial settings = %+v, want %+v", initial, DefaultSettings())
	}

	// Set A (image).
	setA, err := mgr.SetBackgroundFromFile(srcA)
	if err != nil {
		t.Fatalf("SetBackgroundFromFile(A) failed: %v", err)
	}
	if setA.Mode != ModeImage || setA.FileName == "" || setA.MediaURL != MediaURLPrefix+setA.FileName {
		t.Fatalf("unexpected setA: %+v", setA)
	}
	if setA.PanelOpacity != DefaultPanelOpacityCustom {
		t.Fatalf("panelOpacity = %v, want %v", setA.PanelOpacity, DefaultPanelOpacityCustom)
	}
	files := countDirFiles(t, mgr.BackgroundsDir())
	if len(files) != 1 || files[0] != setA.FileName {
		t.Fatalf("backgrounds after A = %v, want [%s]", files, setA.FileName)
	}

	// Invalid replacement must fail and leave A intact.
	if _, err := mgr.SetBackgroundFromFile(fake); err == nil {
		t.Fatalf("expected error for fake png")
	}
	afterFail, err := mgr.Get()
	if err != nil {
		t.Fatalf("Get after failed replacement: %v", err)
	}
	if afterFail.FileName != setA.FileName || afterFail.Mode != ModeImage {
		t.Fatalf("config changed after failed validation: %+v", afterFail)
	}
	files = countDirFiles(t, mgr.BackgroundsDir())
	if len(files) != 1 || files[0] != setA.FileName {
		t.Fatalf("backgrounds changed after failed validation: %v", files)
	}

	// Replace A -> B (video); A must be deleted, only B remains, and source files remain intact.
	setB, err := mgr.SetBackgroundFromFile(srcB)
	if err != nil {
		t.Fatalf("SetBackgroundFromFile(B) failed: %v", err)
	}
	if setB.Mode != ModeVideo || setB.FileName == setA.FileName {
		t.Fatalf("unexpected setB: %+v", setB)
	}
	files = countDirFiles(t, mgr.BackgroundsDir())
	if len(files) != 1 || files[0] != setB.FileName {
		t.Fatalf("backgrounds after B = %v, want [%s]", files, setB.FileName)
	}

	// Verify user source files were never modified or deleted.
	rawA, err := os.ReadFile(srcA)
	if err != nil || !bytes.Equal(rawA, samplePNG()) {
		t.Fatalf("source file A altered or removed: err=%v", err)
	}
	rawB, err := os.ReadFile(srcB)
	if err != nil || !bytes.Equal(rawB, sampleMP4("isom")) {
		t.Fatalf("source file B altered or removed: err=%v", err)
	}

	// Verify atomic settings.json has no .tmp leftover and no Base64 payload.
	if _, err := os.Stat(mgr.ConfigPath() + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected leftover .tmp config file")
	}
	cfgBytes, err := os.ReadFile(mgr.ConfigPath())
	if err != nil {
		t.Fatalf("ReadFile settings.json: %v", err)
	}
	if strings.Contains(string(cfgBytes), "data:image") || strings.Contains(string(cfgBytes), "base64") {
		t.Fatalf("settings.json should not store base64 data: %s", string(cfgBytes))
	}
	var parsed Settings
	if err := json.Unmarshal(cfgBytes, &parsed); err != nil {
		t.Fatalf("Unmarshal settings.json: %v", err)
	}
	if parsed.FileName != setB.FileName {
		t.Fatalf("persisted FileName = %q, want %q", parsed.FileName, setB.FileName)
	}
}

func TestManagerVideoWarningAndShortRetryCleanup(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	srcDir := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	largeVideoData := append(sampleMP4("mp42"), make([]byte, 128)...)
	srcVideo1 := writeTempMediaFile(t, srcDir, "v1.mp4", largeVideoData)
	srcVideo2 := writeTempMediaFile(t, srcDir, "v2.mp4", sampleMP4("isom"))

	mgr := NewManager(dataDir)
	mgr.videoWarningThreshold = 64
	mgr.removeRetries = 5
	mgr.removeRetryDelay = time.Millisecond

	var attempts atomic.Int32
	mgr.removeFileFn = func(p string) error {
		if attempts.Add(1) <= 2 {
			return errors.New("sharing violation")
		}
		return os.Remove(p)
	}

	st1, err := mgr.SetBackgroundFromFile(srcVideo1)
	if err != nil {
		t.Fatalf("SetBackgroundFromFile(v1): %v", err)
	}
	if st1.Warning == "" {
		t.Fatalf("expected warning for video > threshold")
	}

	time.Sleep(2 * time.Millisecond)
	st2, err := mgr.SetBackgroundFromFile(srcVideo2)
	if err != nil {
		t.Fatalf("SetBackgroundFromFile(v2): %v", err)
	}
	if st2.Warning != "" {
		t.Fatalf("unexpected warning for small video: %q", st2.Warning)
	}
	if attempts.Load() < 3 {
		t.Fatalf("expected retry attempts >= 3, got %d", attempts.Load())
	}
	files := countDirFiles(t, mgr.BackgroundsDir())
	if len(files) != 1 || files[0] != st2.FileName {
		t.Fatalf("expected only %s after retry cleanup, got %v", st2.FileName, files)
	}
}

func TestManagerSwitchToDefaultResetAndOrphanSweep(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	srcDir := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	srcImg := writeTempMediaFile(t, srcDir, "bg.webp", sampleWebP())

	mgr := NewManager(dataDir)
	mgr.removeRetryDelay = time.Millisecond

	st, err := mgr.SetBackgroundFromFile(srcImg)
	if err != nil {
		t.Fatalf("SetBackgroundFromFile: %v", err)
	}

	// Update sliders + fitMode and verify clamping.
	updated, err := mgr.Update(SettingsInput{
		Mode:         ModeImage,
		PanelOpacity: 0.1,  // clamps to 0.35
		OverlayDim:   0.99, // clamps to 0.85
		BackdropBlur: 99,   // clamps to 24
		FitMode:      FitContain,
	})
	if err != nil {
		t.Fatalf("Update sliders: %v", err)
	}
	if updated.PanelOpacity != MinPanelOpacity || updated.OverlayDim != MaxOverlayDim ||
		updated.BackdropBlur != MaxBackdropBlur || updated.FitMode != FitContain ||
		updated.FileName != st.FileName {
		t.Fatalf("unexpected clamped update: %+v", updated)
	}

	// Create orphan files alongside active file and verify SweepOrphans preserves only active.
	orphan1 := writeTempMediaFile(t, mgr.BackgroundsDir(), "bg-orphan-1.mp4", sampleMP4("isom"))
	orphan2 := writeTempMediaFile(t, mgr.BackgroundsDir(), "bg-orphan-2.png", samplePNG())
	removed, err := mgr.SweepOrphans()
	if err != nil {
		t.Fatalf("SweepOrphans: %v", err)
	}
	if removed != 2 {
		t.Fatalf("SweepOrphans removed = %d, want 2", removed)
	}
	if _, err := os.Stat(orphan1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan1 still exists")
	}
	if _, err := os.Stat(orphan2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan2 still exists")
	}
	files := countDirFiles(t, mgr.BackgroundsDir())
	if len(files) != 1 || files[0] != st.FileName {
		t.Fatalf("expected active file %s only, got %v", st.FileName, files)
	}

	// Switching to "default" via Update must clear all files.
	switchedDefault, err := mgr.Update(SettingsInput{
		Mode:         ModeDefault,
		PanelOpacity: 0.5,
		OverlayDim:   0.4,
		BackdropBlur: 12,
		FitMode:      FitCover,
	})
	if err != nil {
		t.Fatalf("Update to default: %v", err)
	}
	if switchedDefault.Mode != ModeDefault || switchedDefault.FileName != "" || switchedDefault.MediaURL != "" || switchedDefault.PanelOpacity != DefaultPanelOpacitySolid {
		t.Fatalf("unexpected default switch result: %+v", switchedDefault)
	}
	if files := countDirFiles(t, mgr.BackgroundsDir()); len(files) != 0 {
		t.Fatalf("expected 0 files after switching to default, got %v", files)
	}

	// Set again then call Reset(), verifying 0 files remain and all defaults restored.
	if _, err := mgr.SetBackgroundFromFile(srcImg); err != nil {
		t.Fatalf("SetBackgroundFromFile(2): %v", err)
	}
	_ = writeTempMediaFile(t, mgr.BackgroundsDir(), "extra-orphan.jpg", sampleJPEG())
	reset, err := mgr.Reset()
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if reset != DefaultSettings() {
		t.Fatalf("Reset = %+v, want %+v", reset, DefaultSettings())
	}
	if files := countDirFiles(t, mgr.BackgroundsDir()); len(files) != 0 {
		t.Fatalf("expected 0 files after Reset, got %v", files)
	}
}

func BenchmarkSweepOrphans(b *testing.B) {
	dataDir := filepath.Join(b.TempDir(), "data")
	srcDir := filepath.Join(b.TempDir(), "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}
	srcImg := filepath.Join(srcDir, "bg.png")
	if err := os.WriteFile(srcImg, samplePNG(), 0o644); err != nil {
		b.Fatalf("WriteFile: %v", err)
	}
	mgr := NewManager(dataDir)
	if _, err := mgr.SetBackgroundFromFile(srcImg); err != nil {
		b.Fatalf("SetBackgroundFromFile: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mgr.SweepOrphans(); err != nil {
			b.Fatalf("SweepOrphans: %v", err)
		}
	}
}
