import {
  forwardRef,
  memo,
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
  type CSSProperties,
} from "react";
import { isCustomBackgroundActive } from "../lib/appearanceHelpers";
import type { AppearanceSettings } from "../types/appearance";
import type { MemoryProfile } from "../types/havenamp";

export interface BackgroundLayerHandle {
  releaseMedia: () => void;
}

interface BackgroundLayerProps {
  settings: AppearanceSettings;
  windowActive: boolean;
  memoryProfile?: MemoryProfile;
}

export const BackgroundLayer = memo(
  forwardRef<BackgroundLayerHandle, BackgroundLayerProps>(function BackgroundLayer(
    { settings, windowActive, memoryProfile = "balanced" },
    ref
  ) {
    const videoRef = useRef<HTMLVideoElement | null>(null);

    const releaseMedia = useCallback(() => {
      const video = videoRef.current;
      if (!video) {
        return;
      }
      try {
        video.pause();
        video.removeAttribute("src");
        video.load();
      } catch {
        // Ignore teardown errors when WebView2 already unloaded media.
      }
    }, []);

    useImperativeHandle(ref, () => ({ releaseMedia }), [releaseMedia]);

    useEffect(() => {
      if (settings.mode !== "video") {
        releaseMedia();
        return;
      }
      const video = videoRef.current;
      if (!video) {
        return;
      }

      const syncPlayback = () => {
        const shouldPlay =
          windowActive &&
          typeof document !== "undefined" &&
          !document.hidden &&
          (typeof document.hasFocus !== "function" || document.hasFocus());
        if (shouldPlay) {
          void video.play().catch(() => {});
        } else {
          video.pause();
        }
      };

      syncPlayback();
      document.addEventListener("visibilitychange", syncPlayback);
      window.addEventListener("blur", syncPlayback);
      window.addEventListener("focus", syncPlayback);

      return () => {
        document.removeEventListener("visibilitychange", syncPlayback);
        window.removeEventListener("blur", syncPlayback);
        window.removeEventListener("focus", syncPlayback);
      };
    }, [settings.mode, settings.mediaUrl, windowActive, releaseMedia]);

    // Lepaskan handle berkas lama sebelum ganti sumber video atau unmount agar Windows bebas kunci file.
    useEffect(() => {
      return () => {
        releaseMedia();
      };
    }, [settings.mode, settings.mediaUrl, releaseMedia]);

    if (!isCustomBackgroundActive(settings)) {
      return null;
    }

    // Pada profil low memory, nonaktifkan filter blur CSS untuk video guna menekan beban GPU compositor.
    const effectiveBlur =
      settings.mode === "video" && memoryProfile === "low" ? 0 : settings.backdropBlur;

    const mediaStyle: CSSProperties = {
      objectFit: settings.fitMode,
      filter: effectiveBlur > 0 ? `blur(${effectiveBlur}px)` : undefined,
      transform: settings.fitMode === "cover" && effectiveBlur > 0 ? "scale(1.05)" : undefined,
    };

    return (
      <div className="bg-layer" aria-hidden="true">
        {settings.mode === "image" ? (
          <img
            className="bg-layer-media"
            src={settings.mediaUrl}
            alt=""
            draggable={false}
            style={mediaStyle}
          />
        ) : (
          <video
            ref={videoRef}
            className="bg-layer-media"
            src={settings.mediaUrl}
            muted
            loop
            playsInline
            autoPlay
            preload="metadata"
            style={mediaStyle}
          />
        )}
        <div className="bg-layer-overlay" style={{ opacity: settings.overlayDim }} />
      </div>
    );
  })
);
