import { memo, useState } from "react";
import { formatError, validateNginxConfig } from "../lib/wailsBridge";
import type { NginxValidationResult } from "../types/runtimeControl";

interface NginxConfigCheckCardProps {
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

function fileBasename(rawPath?: string): string {
  const trimmed = (rawPath ?? "").trim();
  if (!trimmed) {
    return "";
  }
  const parts = trimmed.split(/[\\/]/);
  return parts[parts.length - 1] || trimmed;
}

export const NginxConfigCheckCard = memo(function NginxConfigCheckCard({
  onNotify,
}: NginxConfigCheckCardProps) {
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState<NginxValidationResult | null>(null);
  const [callError, setCallError] = useState<string | null>(null);

  const handleCheck = async () => {
    if (checking) {
      return;
    }
    setChecking(true);
    setCallError(null);
    try {
      const next = await validateNginxConfig();
      setResult(next);
      if (next.valid) {
        onNotify("ok", "Konfigurasi Nginx valid (nginx -t lulus).");
      } else {
        onNotify("warn", next.errorMessage || "Konfigurasi Nginx memiliki error sintaks.");
      }
    } catch (err) {
      const msg = formatError(err);
      setCallError(msg);
      onNotify("err", msg);
    } finally {
      setChecking(false);
    }
  };

  const baseName = fileBasename(result?.errorFile);
  const locationBadge =
    baseName && result?.errorLine
      ? `${baseName}:${result.errorLine}`
      : baseName || "";

  return (
    <section className="panel rc-panel" aria-label="Pra-validasi konfigurasi Nginx">
      <div className="panel-header">
        <div>
          <h3 className="panel-title">Validasi Konfigurasi Nginx</h3>
          <p className="panel-subtitle">
            Uji sintaks <span className="mono">nginx.conf</span> dan virtual host sebelum reload atau restart.
          </p>
        </div>

        <button
          type="button"
          className="btn btn-sm btn-primary rc-action-btn"
          disabled={checking}
          onClick={() => void handleCheck()}
        >
          {checking ? (
            <>
              <span className="diag-spinner" aria-hidden="true" />
              <span>Menguji...</span>
            </>
          ) : (
            <span>Uji Konfigurasi (nginx -t)</span>
          )}
        </button>
      </div>

      <div className="panel-body">
        <div className="rc-result-box" aria-live="polite">
          {callError ? (
            <div className="notice notice-err" role="alert">
              <span>{callError}</span>
            </div>
          ) : result ? (
            result.valid ? (
              <div className="rc-valid-box">
                <div className="rc-valid-head">
                  <span className="pill pill-round pill-ok">Valid</span>
                  <span className="rc-valid-text">
                    Sintaks konfigurasi Nginx valid dan siap untuk reload/restart.
                  </span>
                </div>
                {result.output ? (
                  <pre className="rc-mono-output">{result.output}</pre>
                ) : null}
              </div>
            ) : (
              <div className="rc-error-box" role="alert">
                <div className="rc-error-head">
                  <span className="pill pill-round pill-err">Error Sintaks</span>
                  {locationBadge ? (
                    <span className="pill pill-muted mono tabular" title={result.errorFile}>
                      {locationBadge}
                    </span>
                  ) : null}
                </div>
                {result.errorMessage ? (
                  <div className="rc-error-msg">{result.errorMessage}</div>
                ) : null}
                {result.output ? (
                  <pre className="rc-mono-output">{result.output}</pre>
                ) : null}
              </div>
            )
          ) : (
            <div className="rc-placeholder">
              Klik <span className="mono">Uji Konfigurasi (nginx -t)</span> untuk memeriksa sintaks tanpa menghentikan Nginx aktif.
            </div>
          )}
        </div>
      </div>
    </section>
  );
});
