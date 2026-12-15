package appearance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultRemoveRetries    = 5
	defaultRemoveRetryDelay = 50 * time.Millisecond
)

// Manager mengelola penyimpanan konfigurasi tampilan dan berkas media latar terisolasi.
type Manager struct {
	mu                    sync.RWMutex
	baseDir               string
	bgDir                 string
	configPath            string
	now                   func() time.Time
	removeRetries         int
	removeRetryDelay      time.Duration
	videoWarningThreshold int64
	removeFileFn          func(string) error
}

// NewManager membuat Manager yang menyimpan data tampilan di bawah <dataDir>/appearance/.
func NewManager(dataDir string) *Manager {
	cleaned := filepath.Clean(strings.TrimSpace(dataDir))
	if cleaned == "." || cleaned == "" {
		cleaned = "data"
	}
	baseDir := filepath.Join(cleaned, "appearance")
	return &Manager{
		baseDir:               baseDir,
		bgDir:                 filepath.Join(baseDir, "backgrounds"),
		configPath:            filepath.Join(baseDir, "settings.json"),
		now:                   time.Now,
		removeRetries:         defaultRemoveRetries,
		removeRetryDelay:      defaultRemoveRetryDelay,
		videoWarningThreshold: VideoWarningThresholdBytes,
		removeFileFn:          os.Remove,
	}
}

// BackgroundsDir mengembalikan path direktori terisolasi untuk berkas latar belakang.
func (m *Manager) BackgroundsDir() string {
	return m.bgDir
}

// ConfigPath mengembalikan path berkas settings.json tampilan.
func (m *Manager) ConfigPath() string {
	return m.configPath
}

// Get membaca konfigurasi tampilan aktif atau mengembalikan default solid bila belum ada/hilang.
func (m *Manager) Get() (Settings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.loadVerifiedLocked()
}

// SetBackgroundFromFile memvalidasi berkas sumber, menyalinnya ke slot baru, menyimpan config,
// lalu menghapus berkas latar lama tanpa memodifikasi atau menghapus berkas sumber pengguna.
func (m *Manager) SetBackgroundFromFile(srcPath string) (Settings, error) {
	media, size, err := ValidateSourceMediaFile(srcPath)
	if err != nil {
		return Settings{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	prev, err := m.loadVerifiedLocked()
	if err != nil {
		return Settings{}, err
	}

	if err := os.MkdirAll(m.bgDir, 0o755); err != nil {
		return Settings{}, fmt.Errorf("gagal membuat folder latar belakang: %w", err)
	}

	newFileName, dstPath, err := m.copyToUniqueSlot(srcPath, media.Ext)
	if err != nil {
		return Settings{}, err
	}

	opacity := clampPanelOpacity(prev.PanelOpacity, DefaultPanelOpacityCustom)
	if prev.Mode == ModeDefault && prev.PanelOpacity >= 0.999 {
		opacity = DefaultPanelOpacityCustom
	}

	warning := ""
	if media.Mode == ModeVideo && m.videoWarningThreshold > 0 && size > m.videoWarningThreshold {
		sizeMB := float64(size) / (1024 * 1024)
		warning = fmt.Sprintf("Ukuran video %.1f MB melebihi 50 MB; pemutaran dapat memakai lebih banyak memori dan GPU.", sizeMB)
	}

	next := Settings{
		Mode:         media.Mode,
		FileName:     newFileName,
		MediaURL:     MediaURLPrefix + newFileName,
		PanelOpacity: opacity,
		OverlayDim:   clampOverlayDim(prev.OverlayDim),
		BackdropBlur: clampBlur(prev.BackdropBlur),
		FitMode:      normalizeFitMode(prev.FitMode),
		Warning:      warning,
	}

	if err := m.saveLocked(next); err != nil {
		_ = m.removeFile(dstPath)
		return Settings{}, err
	}

	// Hapus berkas latar lama setelah konfigurasi baru tersimpan; kegagalan sementara akibat
	// kunci file Windows akan dibersihkan ulang pada SweepOrphans saat startup berikutnya.
	_, _ = m.removeNonActiveLocked(newFileName)

	return next, nil
}

// Update memperbarui nilai slider/fitMode atau beralih ke mode default sambil menghapus media lama.
func (m *Manager) Update(input SettingsInput) (Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	prev, err := m.loadVerifiedLocked()
	if err != nil {
		return Settings{}, err
	}

	if normalizeMode(input.Mode) == ModeDefault {
		next := Settings{
			Mode:         ModeDefault,
			FileName:     "",
			MediaURL:     "",
			PanelOpacity: DefaultPanelOpacitySolid,
			OverlayDim:   clampOverlayDim(input.OverlayDim),
			BackdropBlur: clampBlur(input.BackdropBlur),
			FitMode:      normalizeFitMode(input.FitMode),
			Warning:      "",
		}
		if err := m.saveLocked(next); err != nil {
			return Settings{}, err
		}
		_, _ = m.removeNonActiveLocked("")
		return next, nil
	}

	if prev.Mode == ModeDefault || prev.FileName == "" || !m.bgFileExists(prev.FileName) {
		next := Settings{
			Mode:         ModeDefault,
			FileName:     "",
			MediaURL:     "",
			PanelOpacity: DefaultPanelOpacitySolid,
			OverlayDim:   clampOverlayDim(input.OverlayDim),
			BackdropBlur: clampBlur(input.BackdropBlur),
			FitMode:      normalizeFitMode(input.FitMode),
			Warning:      "",
		}
		if err := m.saveLocked(next); err != nil {
			return Settings{}, err
		}
		return next, nil
	}

	next := Settings{
		Mode:         prev.Mode,
		FileName:     prev.FileName,
		MediaURL:     MediaURLPrefix + prev.FileName,
		PanelOpacity: clampPanelOpacity(input.PanelOpacity, DefaultPanelOpacityCustom),
		OverlayDim:   clampOverlayDim(input.OverlayDim),
		BackdropBlur: clampBlur(input.BackdropBlur),
		FitMode:      normalizeFitMode(input.FitMode),
		Warning:      prev.Warning,
	}
	if err := m.saveLocked(next); err != nil {
		return Settings{}, err
	}
	return next, nil
}

// Reset mengembalikan tampilan ke default solid dan mengosongkan seluruh berkas latar lokal.
func (m *Manager) Reset() (Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	def := DefaultSettings()
	if err := m.saveLocked(def); err != nil {
		return Settings{}, err
	}
	_, _ = m.removeNonActiveLocked("")
	return def, nil
}

// SweepOrphans memindai folder latar internal dan menghapus seluruh berkas selain fileName aktif.
func (m *Manager) SweepOrphans() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, err := m.loadVerifiedLocked()
	if err != nil {
		return 0, err
	}
	keep := ""
	if cur.Mode != ModeDefault && cur.FileName != "" {
		keep = cur.FileName
	}
	return m.removeNonActiveLocked(keep)
}

// ResolveActiveFile mengembalikan path absolut dan MIME type bila name adalah berkas latar aktif.
func (m *Manager) ResolveActiveFile(name string) (string, string, bool) {
	if !IsSafeFileName(name) {
		return "", "", false
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	cur, err := m.loadVerifiedLocked()
	if err != nil {
		return "", "", false
	}
	if cur.Mode == ModeDefault || cur.FileName == "" || cur.FileName != name {
		return "", "", false
	}

	cleanDir := filepath.Clean(m.bgDir)
	fullPath := filepath.Clean(filepath.Join(cleanDir, name))
	if !strings.HasPrefix(fullPath, cleanDir+string(os.PathSeparator)) {
		return "", "", false
	}
	return fullPath, ContentTypeForFileName(name), true
}

func (m *Manager) loadVerifiedLocked() (Settings, error) {
	def := DefaultSettings()
	raw, err := os.ReadFile(m.configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return def, nil
		}
		return Settings{}, fmt.Errorf("gagal membaca konfigurasi tampilan: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return def, nil
	}

	var loaded Settings
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return Settings{}, fmt.Errorf("format JSON konfigurasi tampilan rusak: %w", err)
	}

	mode := normalizeMode(loaded.Mode)
	loaded.FitMode = normalizeFitMode(loaded.FitMode)
	loaded.OverlayDim = clampOverlayDim(loaded.OverlayDim)
	loaded.BackdropBlur = clampBlur(loaded.BackdropBlur)

	if mode == ModeDefault || !IsSafeFileName(loaded.FileName) || !m.bgFileExists(loaded.FileName) {
		loaded.Mode = ModeDefault
		loaded.FileName = ""
		loaded.MediaURL = ""
		loaded.PanelOpacity = DefaultPanelOpacitySolid
		loaded.Warning = ""
		return loaded, nil
	}

	loaded.Mode = mode
	loaded.MediaURL = MediaURLPrefix + loaded.FileName
	loaded.PanelOpacity = clampPanelOpacity(loaded.PanelOpacity, DefaultPanelOpacityCustom)
	return loaded, nil
}

func (m *Manager) saveLocked(s Settings) error {
	if err := os.MkdirAll(m.baseDir, 0o755); err != nil {
		return fmt.Errorf("gagal membuat direktori konfigurasi tampilan: %w", err)
	}
	payload, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("gagal menyusun JSON konfigurasi tampilan: %w", err)
	}
	payload = append(payload, '\n')

	tmpPath := m.configPath + ".tmp"
	if err := os.WriteFile(tmpPath, payload, 0o600); err != nil {
		return fmt.Errorf("gagal menulis file sementara konfigurasi tampilan: %w", err)
	}
	if err := os.Rename(tmpPath, m.configPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("gagal menyimpan konfigurasi tampilan secara atomik: %w", err)
	}
	return nil
}

func (m *Manager) copyToUniqueSlot(srcPath, ext string) (string, string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", "", fmt.Errorf("gagal membuka berkas sumber: %w", err)
	}
	defer src.Close()

	stamp := m.now().UnixNano()
	var dst *os.File
	var newFileName, dstPath string
	for i := 0; i < 64; i++ {
		candidate := fmt.Sprintf("bg-%d%s", stamp+int64(i), ext)
		candidatePath := filepath.Join(m.bgDir, candidate)
		f, openErr := os.OpenFile(candidatePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if openErr == nil {
			dst = f
			newFileName = candidate
			dstPath = candidatePath
			break
		}
		if !errors.Is(openErr, os.ErrExist) {
			return "", "", fmt.Errorf("gagal menyiapkan berkas latar baru: %w", openErr)
		}
	}
	if dst == nil {
		return "", "", errors.New("gagal menghasilkan nama berkas latar unik")
	}

	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return "", "", fmt.Errorf("gagal menyalin berkas latar: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return "", "", fmt.Errorf("gagal menutup berkas latar baru: %w", closeErr)
	}
	return newFileName, dstPath, nil
}

func (m *Manager) bgFileExists(name string) bool {
	if !IsSafeFileName(name) {
		return false
	}
	info, err := os.Stat(filepath.Join(m.bgDir, name))
	return err == nil && !info.IsDir() && info.Mode().IsRegular()
}

func (m *Manager) removeNonActiveLocked(keepName string) (int, error) {
	entries, err := os.ReadDir(m.bgDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("gagal memindai folder latar belakang: %w", err)
	}

	removed := 0
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		if keepName != "" && name == keepName {
			continue
		}
		target := filepath.Join(m.bgDir, name)
		var remErr error
		if entry.IsDir() {
			remErr = os.RemoveAll(target)
		} else {
			remErr = m.removeFileWithRetry(target)
		}
		if remErr != nil {
			errs = append(errs, remErr)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

func (m *Manager) removeFileWithRetry(path string) error {
	attempts := m.removeRetries
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		err := m.removeFile(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		lastErr = err
		if i < attempts-1 && m.removeRetryDelay > 0 {
			time.Sleep(m.removeRetryDelay)
		}
	}
	return lastErr
}

func (m *Manager) removeFile(path string) error {
	if m.removeFileFn != nil {
		return m.removeFileFn(path)
	}
	return os.Remove(path)
}
