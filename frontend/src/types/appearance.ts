export type AppearanceMode = "default" | "image" | "video";

export type AppearanceFitMode = "cover" | "contain";

export interface AppearanceSettings {
  mode: AppearanceMode;
  fileName: string;
  mediaUrl: string;
  panelOpacity: number;
  overlayDim: number;
  backdropBlur: number;
  fitMode: AppearanceFitMode;
  warning?: string;
}

export interface AppearanceSettingsInput {
  mode: AppearanceMode;
  panelOpacity: number;
  overlayDim: number;
  backdropBlur: number;
  fitMode: AppearanceFitMode;
}
