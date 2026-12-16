import assert from "node:assert/strict";
import test from "node:test";
import {
  APPEARANCE_CONTRAST_PRESETS,
  DEFAULT_APPEARANCE_SETTINGS,
  DEFAULT_BACKDROP_BLUR,
  DEFAULT_OVERLAY_DIM,
  DEFAULT_PANEL_OPACITY_CUSTOM,
  DEFAULT_PANEL_OPACITY_SOLID,
  MAX_BACKDROP_BLUR,
  MAX_OVERLAY_DIM,
  MAX_PANEL_OPACITY,
  MIN_BACKDROP_BLUR,
  MIN_OVERLAY_DIM,
  MIN_PANEL_OPACITY,
  applyContrastPreset,
  buildAppearanceCssVars,
  clampBackdropBlur,
  clampOverlayDim,
  clampPanelOpacity,
  getActiveContrastPresetId,
  isCustomBackgroundActive,
  normalizeAppearanceMode,
  normalizeAppearanceSettings,
  normalizeFitMode,
  toAppearanceSettingsInput,
} from "../src/lib/appearanceHelpers.ts";

test("clamping helpers enforce min/max bounds and handle NaN/Infinity", () => {
  assert.equal(clampPanelOpacity(0.1), MIN_PANEL_OPACITY);
  assert.equal(clampPanelOpacity(1.5), MAX_PANEL_OPACITY);
  assert.equal(clampPanelOpacity(0.845), 0.85);
  assert.equal(clampPanelOpacity(Number.NaN), DEFAULT_PANEL_OPACITY_CUSTOM);
  assert.equal(clampPanelOpacity(Number.POSITIVE_INFINITY, 0.9), 0.9);

  assert.equal(clampOverlayDim(-0.2), MIN_OVERLAY_DIM);
  assert.equal(clampOverlayDim(0.99), MAX_OVERLAY_DIM);
  assert.equal(clampOverlayDim(Number.NaN), DEFAULT_OVERLAY_DIM);

  assert.equal(clampBackdropBlur(-5), MIN_BACKDROP_BLUR);
  assert.equal(clampBackdropBlur(40), MAX_BACKDROP_BLUR);
  assert.equal(clampBackdropBlur(7.6), 8);
  assert.equal(clampBackdropBlur(Number.NaN), DEFAULT_BACKDROP_BLUR);
});

test("mode and fitMode normalization fall back safely", () => {
  assert.equal(normalizeAppearanceMode("image"), "image");
  assert.equal(normalizeAppearanceMode("video"), "video");
  assert.equal(normalizeAppearanceMode("unknown"), "default");

  assert.equal(normalizeFitMode("contain"), "contain");
  assert.equal(normalizeFitMode("cover"), "cover");
  assert.equal(normalizeFitMode("stretch"), "cover");
});

test("normalizeAppearanceSettings falls back to solid default when media is incomplete", () => {
  assert.deepEqual(normalizeAppearanceSettings(null), DEFAULT_APPEARANCE_SETTINGS);

  const missingFile = normalizeAppearanceSettings({
    mode: "image",
    fileName: "",
    mediaUrl: "/__havenamp_bg/bg-1.png",
    panelOpacity: 0.7,
    overlayDim: 0.5,
    backdropBlur: 12,
    fitMode: "contain",
    warning: "stale warning",
  });
  assert.equal(missingFile.mode, "default");
  assert.equal(missingFile.fileName, "");
  assert.equal(missingFile.mediaUrl, "");
  assert.equal(missingFile.panelOpacity, DEFAULT_PANEL_OPACITY_SOLID);
  assert.equal(missingFile.overlayDim, 0.5);
  assert.equal(missingFile.backdropBlur, 12);
  assert.equal(missingFile.fitMode, "contain");
  assert.equal(missingFile.warning, "");
  assert.equal(isCustomBackgroundActive(missingFile), false);
});

test("normalizeAppearanceSettings preserves valid video settings, warning, and CSS vars", () => {
  const active = normalizeAppearanceSettings({
    mode: "video",
    fileName: "bg-123.mp4",
    mediaUrl: "/__havenamp_bg/bg-123.mp4",
    panelOpacity: 0.2,
    overlayDim: 0.95,
    backdropBlur: 99,
    fitMode: "contain",
    warning: "Ukuran video melebihi 50 MB.",
  });

  assert.deepEqual(active, {
    mode: "video",
    fileName: "bg-123.mp4",
    mediaUrl: "/__havenamp_bg/bg-123.mp4",
    panelOpacity: MIN_PANEL_OPACITY,
    overlayDim: MAX_OVERLAY_DIM,
    backdropBlur: MAX_BACKDROP_BLUR,
    fitMode: "contain",
    warning: "Ukuran video melebihi 50 MB.",
  });
  assert.equal(isCustomBackgroundActive(active), true);
  assert.deepEqual(buildAppearanceCssVars(active), {
    "--haven-panel-opacity": String(MIN_PANEL_OPACITY),
  });
  assert.deepEqual(toAppearanceSettingsInput(active), {
    mode: "video",
    panelOpacity: MIN_PANEL_OPACITY,
    overlayDim: MAX_OVERLAY_DIM,
    backdropBlur: MAX_BACKDROP_BLUR,
    fitMode: "contain",
  });

  assert.deepEqual(buildAppearanceCssVars(DEFAULT_APPEARANCE_SETTINGS), {
    "--haven-panel-opacity": String(DEFAULT_PANEL_OPACITY_SOLID),
  });
});

test("APPEARANCE_CONTRAST_PRESETS stay within clamp bounds and GPU blur budget", () => {
  assert.deepEqual(
    APPEARANCE_CONTRAST_PRESETS.map((p) => p.id),
    ["subtle", "balanced", "high-contrast"]
  );
  for (const preset of APPEARANCE_CONTRAST_PRESETS) {
    assert.ok(
      preset.panelOpacity >= MIN_PANEL_OPACITY && preset.panelOpacity <= MAX_PANEL_OPACITY,
      `${preset.id} panelOpacity out of bounds`
    );
    assert.ok(
      preset.overlayDim >= MIN_OVERLAY_DIM && preset.overlayDim <= MAX_OVERLAY_DIM,
      `${preset.id} overlayDim out of bounds`
    );
    assert.ok(
      preset.backdropBlur >= MIN_BACKDROP_BLUR &&
        preset.backdropBlur <= MAX_BACKDROP_BLUR &&
        preset.backdropBlur < 20,
      `${preset.id} backdropBlur out of bounds or >=20`
    );
    assert.equal(clampPanelOpacity(preset.panelOpacity), preset.panelOpacity);
    assert.equal(clampOverlayDim(preset.overlayDim), preset.overlayDim);
    assert.equal(clampBackdropBlur(preset.backdropBlur), preset.backdropBlur);
  }
});

test("applyContrastPreset updates contrast sliders while preserving media metadata", () => {
  const base = {
    mode: "video",
    fileName: "bg-loop.mp4",
    mediaUrl: "/__havenamp_bg/bg-loop.mp4",
    panelOpacity: 0.92,
    overlayDim: 0.35,
    backdropBlur: 8,
    fitMode: "contain",
    warning: "Video besar",
  };

  const high = applyContrastPreset(base, "high-contrast");
  assert.deepEqual(high, {
    mode: "video",
    fileName: "bg-loop.mp4",
    mediaUrl: "/__havenamp_bg/bg-loop.mp4",
    panelOpacity: 0.96,
    overlayDim: 0.6,
    backdropBlur: 14,
    fitMode: "contain",
    warning: "Video besar",
  });
  assert.equal(base.panelOpacity, 0.92);

  const subtle = applyContrastPreset(base, "subtle");
  assert.equal(subtle.panelOpacity, 0.78);
  assert.equal(subtle.overlayDim, 0.2);
  assert.equal(subtle.backdropBlur, 4);
});

test("getActiveContrastPresetId matches active custom presets and returns null otherwise", () => {
  const imageBase = {
    mode: "image",
    fileName: "wall.webp",
    mediaUrl: "/__havenamp_bg/wall.webp",
    panelOpacity: 0.92,
    overlayDim: 0.35,
    backdropBlur: 8,
    fitMode: "cover",
    warning: "",
  };

  assert.equal(getActiveContrastPresetId(imageBase), "balanced");
  assert.equal(
    getActiveContrastPresetId(applyContrastPreset(imageBase, "subtle")),
    "subtle"
  );
  assert.equal(
    getActiveContrastPresetId(applyContrastPreset(imageBase, "high-contrast")),
    "high-contrast"
  );
  assert.equal(
    getActiveContrastPresetId({ ...imageBase, overlayDim: 0.4 }),
    null
  );
  assert.equal(
    getActiveContrastPresetId({
      ...DEFAULT_APPEARANCE_SETTINGS,
      panelOpacity: 0.92,
      overlayDim: 0.35,
      backdropBlur: 8,
    }),
    null
  );
});
