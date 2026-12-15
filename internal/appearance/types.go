package appearance

import (
	"math"
	"strings"
)

const (
	ModeDefault = "default"
	ModeImage   = "image"
	ModeVideo   = "video"

	FitCover   = "cover"
	FitContain = "contain"

	MediaURLPrefix = "/__havenamp_bg/"

	MinPanelOpacity          = 0.35
	MaxPanelOpacity          = 1.0
	DefaultPanelOpacitySolid = 1.0
	DefaultPanelOpacityCustom = 0.92

	MinOverlayDim     = 0.0
	MaxOverlayDim     = 0.85
	DefaultOverlayDim = 0.35

	MinBackdropBlur     = 0
	MaxBackdropBlur     = 24
	DefaultBackdropBlur = 8

	VideoWarningThresholdBytes int64 = 50 * 1024 * 1024
)

// Settings menyimpan konfigurasi tampilan dan media latar belakang HavenAMP.
type Settings struct {
	Mode         string  `json:"mode"`
	FileName     string  `json:"fileName"`
	MediaURL     string  `json:"mediaUrl"`
	PanelOpacity float64 `json:"panelOpacity"`
	OverlayDim   float64 `json:"overlayDim"`
	BackdropBlur int     `json:"backdropBlur"`
	FitMode      string  `json:"fitMode"`
	Warning      string  `json:"warning,omitempty"`
}

// SettingsInput memuat pembaruan kontrol tampilan dari antarmuka pengguna.
type SettingsInput struct {
	Mode         string  `json:"mode"`
	PanelOpacity float64 `json:"panelOpacity"`
	OverlayDim   float64 `json:"overlayDim"`
	BackdropBlur int     `json:"backdropBlur"`
	FitMode      string  `json:"fitMode"`
}

// DefaultSettings mengembalikan konfigurasi tampilan solid bawaan.
func DefaultSettings() Settings {
	return Settings{
		Mode:         ModeDefault,
		FileName:     "",
		MediaURL:     "",
		PanelOpacity: DefaultPanelOpacitySolid,
		OverlayDim:   DefaultOverlayDim,
		BackdropBlur: DefaultBackdropBlur,
		FitMode:      FitCover,
		Warning:      "",
	}
}

func clampFloat(val, min, max, fallback float64) float64 {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		val = fallback
	}
	if val < min {
		val = min
	} else if val > max {
		val = max
	}
	return math.Round(val*100) / 100
}

func clampPanelOpacity(val, fallback float64) float64 {
	return clampFloat(val, MinPanelOpacity, MaxPanelOpacity, fallback)
}

func clampOverlayDim(val float64) float64 {
	return clampFloat(val, MinOverlayDim, MaxOverlayDim, DefaultOverlayDim)
}

func clampBlur(val int) int {
	if val < MinBackdropBlur {
		return MinBackdropBlur
	}
	if val > MaxBackdropBlur {
		return MaxBackdropBlur
	}
	return val
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ModeImage:
		return ModeImage
	case ModeVideo:
		return ModeVideo
	default:
		return ModeDefault
	}
}

func normalizeFitMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case FitContain:
		return FitContain
	default:
		return FitCover
	}
}
