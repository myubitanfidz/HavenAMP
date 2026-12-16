import { memo, useEffect, useId, useRef, useState } from "react";
import {
  APPEARANCE_CONTRAST_PRESETS,
  DEFAULT_PANEL_OPACITY_SOLID,
  MAX_BACKDROP_BLUR,
  MAX_OVERLAY_DIM,
  MAX_PANEL_OPACITY,
  MIN_BACKDROP_BLUR,
  MIN_OVERLAY_DIM,
  MIN_PANEL_OPACITY,
  applyContrastPreset,
  getActiveContrastPresetId,
  isCustomBackgroundActive,
  normalizeAppearanceSettings,
  toAppearanceSettingsInput,
  type AppearanceContrastPresetId,
} from "../lib/appearanceHelpers";
import {
  formatError,
  resetAppearanceSettings,
  selectBackgroundMedia,
  updateAppearanceSettings,
} from "../lib/wailsBridge";
import type { AppearanceFitMode, AppearanceSettings } from "../types/appearance";

interface AppearanceSettingsCardProps {
  settings: AppearanceSettings;
  onChange: (next: AppearanceSettings) => void;
  onReleaseVideo: () => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const AppearanceSettingsCard = memo(function AppearanceSettingsCard({
  settings,
  onChange,
  onReleaseVideo,
  onNotify,
}: AppearanceSettingsCardProps) {
  const [busyAction, setBusyAction] = useState<"pick" | "reset" | "mode" | null>(null);
  const saveTimerRef = useRef<number | null>(null);
  const latestSettingsRef = useRef(settings);
  latestSettingsRef.current = settings;

  const opacityId = useId();
  const dimId = useId();
  const blurId = useId();

  useEffect(() => {
    return () => {
      if (saveTimerRef.current !== null) {
        window.clearTimeout(saveTimerRef.current);
      }
    };
  }, []);

  const clearPendingSave = () => {
    if (saveTimerRef.current !== null) {
      window.clearTimeout(saveTimerRef.current);
      saveTimerRef.current = null;
    }
  };

  const persistUpdate = async (next: AppearanceSettings) => {
    try {
      const saved = normalizeAppearanceSettings(
        await updateAppearanceSettings(toAppearanceSettingsInput(next))
      );
      onChange(saved);
    } catch (err) {
      onNotify("err", formatError(err));
    }
  };

  const scheduleSliderSave = (next: AppearanceSettings) => {
    onChange(next);
    clearPendingSave();
    saveTimerRef.current = window.setTimeout(() => {
      saveTimerRef.current = null;
      void persistUpdate(next);
    }, 160);
  };

  const handlePickMedia = async () => {
    if (busyAction !== null) {
      return;
    }
    clearPendingSave();
    setBusyAction("pick");
    if (settings.mode === "video") {
      onReleaseVideo();
    }
    try {
      const prevFile = settings.fileName;
      const updated = normalizeAppearanceSettings(await selectBackgroundMedia());
      onChange(updated);
      if (updated.fileName && updated.fileName !== prevFile) {
        if (updated.warning) {
          onNotify("warn", updated.warning);
        } else {
          onNotify("ok", "Latar belakang berhasil diperbarui.");
        }
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleSelectDefaultMode = async () => {
    if (busyAction !== null || settings.mode === "default") {
      return;
    }
    clearPendingSave();
    setBusyAction("mode");
    onReleaseVideo();
    try {
      const next: AppearanceSettings = {
        ...settings,
        mode: "default",
        fileName: "",
        mediaUrl: "",
        panelOpacity: DEFAULT_PANEL_OPACITY_SOLID,
        warning: "",
      };
      const saved = normalizeAppearanceSettings(
        await updateAppearanceSettings(toAppearanceSettingsInput(next))
      );
      onChange(saved);
      onNotify("ok", "Tampilan dikembalikan ke mode Default (Solid).");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleFitModeChange = async (fitMode: AppearanceFitMode) => {
    if (busyAction !== null || settings.fitMode === fitMode) {
      return;
    }
    clearPendingSave();
    const next: AppearanceSettings = { ...settings, fitMode };
    onChange(next);
    await persistUpdate(next);
  };

  const handleReset = async () => {
    if (busyAction !== null) {
      return;
    }
    clearPendingSave();
    setBusyAction("reset");
    onReleaseVideo();
    try {
      const reset = normalizeAppearanceSettings(await resetAppearanceSettings());
      onChange(reset);
      onNotify("ok", "Tampilan direset ke pengaturan default solid.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyAction(null);
    }
  };

  const customActive = isCustomBackgroundActive(settings);
  const isBusy = busyAction !== null;
  const activePresetId = getActiveContrastPresetId(settings);

  const handleApplyContrastPreset = async (presetId: AppearanceContrastPresetId) => {
    if (!customActive || busyAction !== null) {
      return;
    }
    clearPendingSave();
    const next = applyContrastPreset(latestSettingsRef.current, presetId);
    onChange(next);
    await persistUpdate(next);
  };

  return (
    <section className="panel" aria-label="Tampilan dan Latar Belakang">
      <div className="panel-header">
        <div>
          <h3 className="panel-title">Tampilan &amp; Latar Belakang</h3>
          <p className="panel-subtitle">
            Gunakan foto atau video lokal sebagai latar aplikasi dan atur transparansi panel.
          </p>
        </div>

        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={isBusy}
          onClick={() => void handleReset()}
        >
          {busyAction === "reset" ? "Mereset..." : "Reset Tampilan ke Default"}
        </button>
      </div>

      <div className="panel-body appearance-body">
        <div className="appearance-top-row">
          <div className="provider-switch" role="group" aria-label="Mode latar belakang">
            <button
              type="button"
              className={`provider-option ${!customActive ? "active" : ""}`}
              disabled={isBusy}
              onClick={() => void handleSelectDefaultMode()}
            >
              Default (Solid)
            </button>
            <button
              type="button"
              className={`provider-option ${customActive ? "active" : ""}`}
              disabled={isBusy}
              onClick={() => void handlePickMedia()}
            >
              Foto / Video Kustom
            </button>
          </div>

          <button
            type="button"
            className="btn btn-sm btn-primary"
            disabled={isBusy}
            onClick={() => void handlePickMedia()}
          >
            {busyAction === "pick"
              ? "Memilih Media..."
              : customActive
                ? "Ganti Foto / Video"
                : "Pilih Foto / Video"}
          </button>
        </div>

        {customActive ? (
          <div className="appearance-file-bar">
            <div className="appearance-file-meta">
              <span className="pill pill-round pill-info">
                {settings.mode === "video" ? "Video" : "Gambar"}
              </span>
              <span className="mono truncate" title={settings.fileName}>
                {settings.fileName}
              </span>
            </div>

            <div className="provider-switch" role="group" aria-label="Mode Pas latar">
              <button
                type="button"
                className={`provider-option ${settings.fitMode === "cover" ? "active" : ""}`}
                disabled={isBusy}
                onClick={() => void handleFitModeChange("cover")}
              >
                Cover
              </button>
              <button
                type="button"
                className={`provider-option ${settings.fitMode === "contain" ? "active" : ""}`}
                disabled={isBusy}
                onClick={() => void handleFitModeChange("contain")}
              >
                Contain
              </button>
            </div>
          </div>
        ) : (
          <p className="subtle" style={{ margin: 0, fontSize: 12 }}>
            Mode solid aktif. Pilih foto (<span className="mono">.jpg .png .webp .gif</span>) atau
            video (<span className="mono">.mp4 .webm</span>) untuk mengaktifkan kontrol transparansi
            dan blur.
          </p>
        )}

        {settings.warning ? (
          <div className="notice notice-warn" role="status">
            <span>{settings.warning}</span>
          </div>
        ) : null}

        <div className="appearance-presets-row">
          <span className="appearance-presets-label">Preset Kontras</span>
          <div
            className="provider-switch appearance-presets-group"
            role="group"
            aria-label="Preset kontras tampilan"
          >
            {APPEARANCE_CONTRAST_PRESETS.map((preset) => {
              const active = activePresetId === preset.id;
              return (
                <button
                  key={preset.id}
                  type="button"
                  className={`provider-option appearance-preset-btn ${active ? "active" : ""}`}
                  aria-pressed={active}
                  disabled={!customActive || isBusy}
                  onClick={() => void handleApplyContrastPreset(preset.id)}
                >
                  {preset.label}
                </button>
              );
            })}
          </div>
        </div>

        <div className="appearance-sliders">
          <div className="appearance-slider-field">
            <div className="appearance-slider-head">
              <label htmlFor={opacityId}>Transparansi Panel</label>
              <span className="mono tabular appearance-slider-val">
                {Math.round(settings.panelOpacity * 100)}%
              </span>
            </div>
            <input
              id={opacityId}
              type="range"
              className="appearance-range"
              min={MIN_PANEL_OPACITY}
              max={MAX_PANEL_OPACITY}
              step={0.01}
              disabled={!customActive || isBusy}
              value={settings.panelOpacity}
              onChange={(e) => {
                const val = Number.parseFloat(e.target.value);
                scheduleSliderSave({
                  ...latestSettingsRef.current,
                  panelOpacity: Number.isFinite(val) ? val : latestSettingsRef.current.panelOpacity,
                });
              }}
            />
          </div>

          <div className="appearance-slider-field">
            <div className="appearance-slider-head">
              <label htmlFor={dimId}>Dim Overlay</label>
              <span className="mono tabular appearance-slider-val">
                {Math.round(settings.overlayDim * 100)}%
              </span>
            </div>
            <input
              id={dimId}
              type="range"
              className="appearance-range"
              min={MIN_OVERLAY_DIM}
              max={MAX_OVERLAY_DIM}
              step={0.01}
              disabled={!customActive || isBusy}
              value={settings.overlayDim}
              onChange={(e) => {
                const val = Number.parseFloat(e.target.value);
                scheduleSliderSave({
                  ...latestSettingsRef.current,
                  overlayDim: Number.isFinite(val) ? val : latestSettingsRef.current.overlayDim,
                });
              }}
            />
          </div>

          <div className="appearance-slider-field">
            <div className="appearance-slider-head">
              <label htmlFor={blurId}>Blur Latar</label>
              <span className="mono tabular appearance-slider-val">{settings.backdropBlur} px</span>
            </div>
            <input
              id={blurId}
              type="range"
              className="appearance-range"
              min={MIN_BACKDROP_BLUR}
              max={MAX_BACKDROP_BLUR}
              step={1}
              disabled={!customActive || isBusy}
              value={settings.backdropBlur}
              onChange={(e) => {
                const val = Number.parseInt(e.target.value, 10);
                scheduleSliderSave({
                  ...latestSettingsRef.current,
                  backdropBlur: Number.isFinite(val) ? val : latestSettingsRef.current.backdropBlur,
                });
              }}
            />
          </div>
        </div>
      </div>
    </section>
  );
});
