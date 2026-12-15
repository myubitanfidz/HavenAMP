import { memo, useEffect, useId, useState } from "react";
import { getStatusMeta } from "../lib/diagnosticsHelpers";
import type { DiagnosticCheckID, DiagnosticCheckItem, DiagnosticStatus } from "../types/diagnostics";

export interface DiagnosticHealFeedback {
  tone: "ok" | "warn" | "err";
  message: string;
}

interface DiagnosticCardProps {
  item: DiagnosticCheckItem;
  healing: boolean;
  disabled: boolean;
  healFeedback?: DiagnosticHealFeedback | null;
  onSelfHeal: (checkId: DiagnosticCheckID) => void;
}

function StatusIcon({ status }: { status: DiagnosticStatus }) {
  if (status === "critical") {
    return (
      <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <circle cx="12" cy="12" r="10" />
        <path d="m15 9-6 6" />
        <path d="m9 9 6 6" />
      </svg>
    );
  }
  if (status === "warning") {
    return (
      <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" />
        <path d="M12 9v4" />
        <path d="M12 17h.01" />
      </svg>
    );
  }
  return (
    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="12" cy="12" r="10" />
      <path d="m9 12 2 2 4-4" />
    </svg>
  );
}

function UacShieldIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z" />
      <path d="M12 8v8" />
      <path d="M8 12h8" />
    </svg>
  );
}

function ChevronIcon() {
  return (
    <svg className="diag-chevron" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="m6 9 6 6 6-6" />
    </svg>
  );
}

export const DiagnosticCard = memo(function DiagnosticCard({
  item,
  healing,
  disabled,
  healFeedback,
  onSelfHeal,
}: DiagnosticCardProps) {
  const [expanded, setExpanded] = useState(
    () => item.status === "warning" || item.status === "critical"
  );
  const detailsId = useId();
  const statusMeta = getStatusMeta(item.status);

  useEffect(() => {
    setExpanded(item.status === "warning" || item.status === "critical");
  }, [item.id, item.status]);

  const detailsText =
    item.details.length > 0 ? item.details.join("\n") : "Tidak ada detail tambahan.";

  return (
    <article className={`diag-card ${statusMeta.colorClass}`}>
      <div className="diag-card-header">
        <div className="diag-card-title-group">
          <h3 className="diag-card-title">{item.title}</h3>
          <span className={`pill pill-round diag-status-pill ${statusMeta.colorClass}`}>
            <StatusIcon status={item.status} />
            <span>{statusMeta.label}</span>
          </span>
        </div>

        <button
          type="button"
          className="btn btn-xs btn-ghost diag-toggle-btn"
          aria-expanded={expanded}
          aria-controls={detailsId}
          onClick={() => setExpanded((prev) => !prev)}
        >
          <span>{expanded ? "Sembunyikan Detail" : "Lihat Detail"}</span>
          <ChevronIcon />
        </button>
      </div>

      <p className="diag-card-summary">{item.summary}</p>

      <div
        id={detailsId}
        className="diag-details-collapse"
        data-open={expanded ? "true" : "false"}
        aria-hidden={!expanded}
        {...(!expanded ? ({ inert: "" } as Record<string, string>) : {})}
      >
        <div className="diag-details-collapse-inner">
          <pre className="diag-details-box">{detailsText}</pre>
        </div>
      </div>

      {healFeedback ? (
        <div className={`diag-feedback diag-feedback-${healFeedback.tone}`} role="status">
          {healFeedback.message}
        </div>
      ) : null}

      {item.status !== "healthy" ? (
        <div className="diag-card-footer">
          {item.canSelfHeal ? (
            <div className="diag-action-row">
              <button
                type="button"
                className="btn btn-sm btn-primary diag-action-btn"
                disabled={disabled || healing}
                onClick={() => onSelfHeal(item.id)}
              >
                {healing ? (
                  <>
                    <span className="diag-spinner" aria-hidden="true" />
                    <span>Memperbaiki...</span>
                  </>
                ) : item.requiresAdmin ? (
                  <>
                    <UacShieldIcon />
                    <span>Perbaiki (Admin)</span>
                  </>
                ) : (
                  <span>Perbaiki Otomatis</span>
                )}
              </button>
              {item.requiresAdmin ? (
                <span className="diag-uac-note">
                  Akan memunculkan dialog elevasi UAC Windows (Administrator).
                </span>
              ) : null}
            </div>
          ) : (
            <div className="diag-manual-action">
              <span className="diag-manual-label">Anjuran Perbaikan Manual:</span>{" "}
              <span>
                {item.suggestedAction?.trim() ||
                  "Tinjau detail di atas untuk melakukan perbaikan manual."}
              </span>
            </div>
          )}
        </div>
      ) : null}
    </article>
  );
});
