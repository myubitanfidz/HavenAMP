import type {
  AppearanceFitMode,
  AppearanceMode,
  AppearanceSettings,
  AppearanceSettingsInput,
} from "../types/appearance";

export const MIN_PANEL_OPACITY = 0.35;
export const MAX_PANEL_OPACITY = 1.0;
export const DEFAULT_PANEL_OPACITY_SOLID = 1.0;
export const DEFAULT_PANEL_OPACITY_CUSTOM = 0.92;

export const MIN_OVERLAY_DIM = 0.0;
export const MAX_OVERLAY_DIM = 0.85;
export const DEFAULT_OVERLAY_DIM = 0.35;

export const MIN_BACKDROP_BLUR = 0;
export const MAX_BACKDROP_BLUR = 24;
export const DEFAULT_BACKDROP_BLUR = 8;

export const DEFAULT_APPEARANCE_SETTINGS: AppearanceSettings = {
  mode: "default",
  fileName: "",
  mediaUrl: "",
  panelOpacity: DEFAULT_PANEL_OPACITY_SOLID,
  overlayDim: DEFAULT_OVERLAY_DIM,
  backdropBlur: DEFAULT_BACKDROP_BLUR,
  fitMode: "cover",
  warning: "",
};

function clampNumber(value: unknown, min: number, max: number, fallback: number): number {
  const num = typeof value === "number" ? value : Number(value);
  if (!Number.isFinite(num)) {
    return fallback;
  }
  const clamped = Math.min(max, Math.max(min, num));
  return Math.round(clamped * 100) / 100;
}

export function clampPanelOpacity(
  value: unknown,
  fallback: number = DEFAULT_PANEL_OPACITY_CUSTOM
): number {
  return clampNumber(value, MIN_PANEL_OPACITY, MAX_PANEL_OPACITY, fallback);
}

export function clampOverlayDim(value: unknown): number {
  return clampNumber(value, MIN_OVERLAY_DIM, MAX_OVERLAY_DIM, DEFAULT_OVERLAY_DIM);
}

export function clampBackdropBlur(value: unknown): number {
  const num = typeof value === "number" ? value : Number(value);
  if (!Number.isFinite(num)) {
    return DEFAULT_BACKDROP_BLUR;
  }
  return Math.min(MAX_BACKDROP_BLUR, Math.max(MIN_BACKDROP_BLUR, Math.round(num)));
}

export function normalizeAppearanceMode(raw: unknown): AppearanceMode {
  if (raw === "image" || raw === "video") {
    return raw;
  }
  return "default";
}

export function normalizeFitMode(raw: unknown): AppearanceFitMode {
  return raw === "contain" ? "contain" : "cover";
}

export function isCustomBackgroundActive(settings: AppearanceSettings): boolean {
  return (
    (settings.mode === "image" || settings.mode === "video") &&
    settings.fileName.trim() !== "" &&
    settings.mediaUrl.trim() !== ""
  );
}

export function normalizeAppearanceSettings(
  raw: Partial<AppearanceSettings> | null | undefined
): AppearanceSettings {
  if (!raw) {
    return { ...DEFAULT_APPEARANCE_SETTINGS };
  }

  const mode = normalizeAppearanceMode(raw.mode);
  const fileName = typeof raw.fileName === "string" ? raw.fileName.trim() : "";
  const mediaUrl = typeof raw.mediaUrl === "string" ? raw.mediaUrl.trim() : "";
  const overlayDim = clampOverlayDim(raw.overlayDim);
  const backdropBlur = clampBackdropBlur(raw.backdropBlur);
  const fitMode = normalizeFitMode(raw.fitMode);

  if (mode === "default" || !fileName || !mediaUrl) {
    return {
      mode: "default",
      fileName: "",
      mediaUrl: "",
      panelOpacity: DEFAULT_PANEL_OPACITY_SOLID,
      overlayDim,
      backdropBlur,
      fitMode,
      warning: "",
    };
  }

  return {
    mode,
    fileName,
    mediaUrl,
    panelOpacity: clampPanelOpacity(raw.panelOpacity, DEFAULT_PANEL_OPACITY_CUSTOM),
    overlayDim,
    backdropBlur,
    fitMode,
    warning: typeof raw.warning === "string" ? raw.warning.trim() : "",
  };
}

export function toAppearanceSettingsInput(
  settings: AppearanceSettings
): AppearanceSettingsInput {
  return {
    mode: normalizeAppearanceMode(settings.mode),
    panelOpacity:
      settings.mode === "default"
        ? DEFAULT_PANEL_OPACITY_SOLID
        : clampPanelOpacity(settings.panelOpacity, DEFAULT_PANEL_OPACITY_CUSTOM),
    overlayDim: clampOverlayDim(settings.overlayDim),
    backdropBlur: clampBackdropBlur(settings.backdropBlur),
    fitMode: normalizeFitMode(settings.fitMode),
  };
}

export function buildAppearanceCssVars(
  settings: AppearanceSettings
): Record<string, string> {
  const opacity = isCustomBackgroundActive(settings)
    ? clampPanelOpacity(settings.panelOpacity, DEFAULT_PANEL_OPACITY_CUSTOM)
    : DEFAULT_PANEL_OPACITY_SOLID;
  return {
    "--haven-panel-opacity": String(opacity),
  };
}
