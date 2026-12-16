//go:build windows

package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/appearance"
)

func (a *App) appearanceManager() (*appearance.Manager, error) {
	a.stateMu.RLock()
	initErr := a.initErr
	mgr := a.appearanceMgr
	a.stateMu.RUnlock()

	if initErr != nil {
		return nil, initErr
	}
	if mgr == nil {
		return nil, errors.New("manajer tampilan belum diinisialisasi")
	}
	return mgr, nil
}

func (a *App) backgroundMediaHandler(next http.Handler) http.Handler {
	var (
		cachedMu      sync.RWMutex
		cachedMgr     *appearance.Manager
		cachedHandler http.Handler
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, appearance.MediaURLPrefix) {
			if next != nil {
				next.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
			return
		}

		mgr, err := a.appearanceManager()
		if err != nil {
			mgr = nil
		}

		cachedMu.RLock()
		h := cachedHandler
		same := cachedMgr == mgr && h != nil
		cachedMu.RUnlock()
		if !same {
			h = appearance.NewMediaHandler(mgr, next)
			cachedMu.Lock()
			cachedMgr = mgr
			cachedHandler = h
			cachedMu.Unlock()
		}
		h.ServeHTTP(w, r)
	})
}

func (a *App) runAppearanceOrphanSweep(ctx context.Context) {
	if a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	mgr, err := a.appearanceManager()
	if err != nil {
		return
	}
	a.appearanceMu.Lock()
	defer a.appearanceMu.Unlock()
	if a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	_, _ = mgr.SweepOrphans()
}

// GetAppearanceSettings mengembalikan konfigurasi latar belakang dan transparansi aktif.
func (a *App) GetAppearanceSettings() (appearance.Settings, error) {
	mgr, err := a.appearanceManager()
	if err != nil {
		return appearance.Settings{}, err
	}
	return mgr.Get()
}

// SelectBackgroundMedia membuka dialog file native untuk memilih foto/video latar belakang,
// memvalidasi magic bytes, menyalin ke folder terisolasi, dan menghapus berkas latar lama.
func (a *App) SelectBackgroundMedia() (appearance.Settings, error) {
	mgr, err := a.appearanceManager()
	if err != nil {
		return appearance.Settings{}, err
	}

	if !a.bgDialogOpen.CompareAndSwap(false, true) {
		return appearance.Settings{}, errors.New("dialog pemilihan latar belakang sedang terbuka")
	}
	defer a.bgDialogOpen.Store(false)

	var selectedPath string
	if a.pickBgMediaFn != nil {
		selectedPath, err = a.pickBgMediaFn(context.Background())
	} else {
		var ctx context.Context
		ctx, err = a.wailsContext()
		if err != nil {
			return appearance.Settings{}, err
		}
		selectedPath, err = wailsRuntime.OpenFileDialog(ctx, wailsRuntime.OpenDialogOptions{
			Title: "Pilih Foto atau Video Latar Belakang",
			Filters: []wailsRuntime.FileFilter{
				{
					DisplayName: "Foto & Video (*.jpg, *.jpeg, *.png, *.webp, *.gif, *.mp4, *.webm)",
					Pattern:     "*.jpg;*.jpeg;*.png;*.webp;*.gif;*.mp4;*.webm",
				},
				{
					DisplayName: "Gambar (*.jpg, *.jpeg, *.png, *.webp, *.gif)",
					Pattern:     "*.jpg;*.jpeg;*.png;*.webp;*.gif",
				},
				{
					DisplayName: "Video (*.mp4, *.webm)",
					Pattern:     "*.mp4;*.webm",
				},
			},
		})
	}
	if err != nil {
		return appearance.Settings{}, err
	}
	if selectedPath == "" {
		return mgr.Get()
	}

	a.appearanceMu.Lock()
	defer a.appearanceMu.Unlock()
	return mgr.SetBackgroundFromFile(selectedPath)
}

// UpdateAppearanceSettings memperbarui nilai slider tampilan, fitMode, atau beralih ke mode default.
func (a *App) UpdateAppearanceSettings(input appearance.SettingsInput) (appearance.Settings, error) {
	mgr, err := a.appearanceManager()
	if err != nil {
		return appearance.Settings{}, err
	}

	a.appearanceMu.Lock()
	defer a.appearanceMu.Unlock()
	return mgr.Update(input)
}

// ResetAppearanceSettings mengembalikan tampilan ke default solid dan mengosongkan berkas latar.
func (a *App) ResetAppearanceSettings() (appearance.Settings, error) {
	mgr, err := a.appearanceManager()
	if err != nil {
		return appearance.Settings{}, err
	}

	a.appearanceMu.Lock()
	defer a.appearanceMu.Unlock()
	return mgr.Reset()
}
