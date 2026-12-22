import { memo, useEffect, useMemo, useState } from "react";
import {
  DIAGNOSTIC_CHECK_ORDER,
  applyHealResultToReport,
  formatDiagnosticTime,
  summarizeStatusCounts,
} from "../lib/diagnosticsHelpers";
import { portConflictKey } from "../lib/portConflictHelpers";
import {
  formatError,
  runDiagnosticSelfHeal,
  stopExternalPortProcess,
} from "../lib/wailsBridge";
import type { DiagnosticCheckID, DiagnosticReport, DiagnosticStatus } from "../types/diagnostics";
import { DiagnosticCard, type DiagnosticHealFeedback } from "./DiagnosticCard";
import { LogCleanerCard } from "./LogCleanerCard";
import "../styles/diagnostics.css";

interface DiagnosticsViewProps {
  report: DiagnosticReport | null;
  scanning: boolean;
  scanError: string | null;
  onScan: () => Promise<void>;
  onReportChange: (report: DiagnosticReport) => void;
  onRefreshDashboard?: () => Promise<void> | void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

function getBannerHeading(status: DiagnosticStatus): string {
  switch (status) {
    case "critical":
      return "Status Sistem: Tindakan Diperlukan";
    case "warning":
      return "Status Sistem: Perlu Perhatian";
    case "healthy":
      return "Status Sistem: Sistem Sehat";
  }
}

export const DiagnosticsView = memo(function DiagnosticsView({
  report,
  scanning,
  scanError,
  onScan,
  onReportChange,
  onRefreshDashboard,
  onNotify,
}: DiagnosticsViewProps) {
  const [healingId, setHealingId] = useState<DiagnosticCheckID | null>(null);
  const [busyConflictKey, setBusyConflictKey] = useState<string | null>(null);
  const [feedbackById, setFeedbackById] = useState<
    Partial<Record<DiagnosticCheckID, DiagnosticHealFeedback>>
  >({});

  useEffect(() => {
    if (!report && !scanning && !scanError) {
      void onScan();
    }
  }, [onScan, report, scanError, scanning]);

  const orderedItems = useMemo(() => {
    if (!report) {
      return [];
    }
    const orderIndex = new Map<string, number>(
      DIAGNOSTIC_CHECK_ORDER.map((id, idx) => [id, idx])
    );
    return [...report.items].sort((a, b) => {
      const idxA = orderIndex.get(a.id) ?? Number.MAX_SAFE_INTEGER;
      const idxB = orderIndex.get(b.id) ?? Number.MAX_SAFE_INTEGER;
      return idxA - idxB;
    });
  }, [report]);

  const counts = useMemo(
    () => summarizeStatusCounts(report?.items ?? []),
    [report?.items]
  );

  const handleRescan = async () => {
    if (scanning || healingId !== null) {
      return;
    }
    setFeedbackById({});
    await onScan();
  };

  const handleSelfHeal = async (checkId: DiagnosticCheckID) => {
    if (healingId !== null || scanning || !report) {
      return;
    }
    setHealingId(checkId);
    setFeedbackById((prev) => {
      if (!(checkId in prev)) {
        return prev;
      }
      const next = { ...prev };
      delete next[checkId];
      return next;
    });

    try {
      const result = await runDiagnosticSelfHeal(checkId);
      const nextReport = applyHealResultToReport(report, result);
      onReportChange(nextReport);

      const tone: DiagnosticHealFeedback["tone"] = result.healed ? "ok" : "warn";
      setFeedbackById((prev) => ({
        ...prev,
        [checkId]: { tone, message: result.message },
      }));
      onNotify(tone, result.message);

      if (result.healed) {
        void onRefreshDashboard?.();
      }
    } catch (err) {
      const msg = formatError(err);
      setFeedbackById((prev) => ({
        ...prev,
        [checkId]: { tone: "err", message: msg },
      }));
      onNotify("err", msg);
    } finally {
      setHealingId(null);
    }
  };

  const handleStopConflictProcess = async (pid: number, port: number) => {
    if (busyConflictKey !== null || healingId !== null || scanning) {
      return;
    }
    const key = portConflictKey(port, pid);
    setBusyConflictKey(key);
    try {
      const res = await stopExternalPortProcess(pid, port);
      const tone: DiagnosticHealFeedback["tone"] = res.success
        ? res.warnings?.length
          ? "warn"
          : "ok"
        : "err";
      const message = res.warnings?.length
        ? `${res.message} ${res.warnings.join(" ")}`
        : res.message;
      setFeedbackById((prev) => ({
        ...prev,
        port_conflicts: { tone, message },
      }));
      onNotify(tone, message);
      if (res.success) {
        await onScan();
        void onRefreshDashboard?.();
      }
    } catch (err) {
      const msg = formatError(err);
      setFeedbackById((prev) => ({
        ...prev,
        port_conflicts: { tone: "err", message: msg },
      }));
      onNotify("err", msg);
    } finally {
      setBusyConflictKey(null);
    }
  };

  const showInitialSkeleton = !report && scanning;
  const showInitialError = !report && !scanning && scanError !== null;

  return (
    <div className="page diag-page">
      <p className="sr-only" role="status">
        {scanning ? "Memindai diagnostik sistem..." : ""}
      </p>

      <header className="page-header diag-header">
        <div>
          <h2 className="page-title">Diagnostik &amp; Self-Heal</h2>
          <p className="page-desc">
            Pemeriksaan keamanan NTFS ACL, Root CA SSL, konflik port, dan helper file hosts secara lokal.
          </p>
        </div>

        <div className="diag-header-actions">
          <span className="diag-timestamp tabular">
            Terakhir diperiksa: {report ? formatDiagnosticTime(report.checkedAt) : "—"}
          </span>
          <button
            type="button"
            className="btn btn-primary diag-rescan-btn"
            disabled={scanning || healingId !== null}
            onClick={() => void handleRescan()}
          >
            {scanning ? (
              <>
                <span className="diag-spinner" aria-hidden="true" />
                <span>Memindai...</span>
              </>
            ) : (
              <span>Pindai Ulang</span>
            )}
          </button>
        </div>
      </header>

      {showInitialSkeleton ? (
        <div className="diag-skeleton-group" aria-busy="true" aria-hidden="true">
          <div className="diag-skeleton-banner">
            <div className="diag-skeleton-bar diag-skeleton-bar-lg" />
            <div className="diag-summary-pills">
              <span className="diag-skeleton-pill" />
              <span className="diag-skeleton-pill" />
              <span className="diag-skeleton-pill" />
            </div>
          </div>

          <div className="diag-card-list">
            {DIAGNOSTIC_CHECK_ORDER.map((id) => (
              <div key={id} className="diag-skeleton-card">
                <div className="diag-skeleton-card-head">
                  <div className="diag-skeleton-bar diag-skeleton-bar-title" />
                  <div className="diag-skeleton-pill" />
                </div>
                <div className="diag-skeleton-bar diag-skeleton-bar-summary" />
                <div className="diag-skeleton-bar diag-skeleton-bar-short" />
              </div>
            ))}
          </div>
        </div>
      ) : null}

      {showInitialError ? (
        <div className="notice notice-err" role="alert">
          <div>
            <strong>Gagal menjalankan diagnostik.</strong>{" "}
            <span>{scanError}</span>
          </div>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void handleRescan()}
          >
            Coba Lagi
          </button>
        </div>
      ) : null}

      {report ? (
        <>
          <section
            className={`diag-summary-banner diag-status-${report.overallStatus}`}
            aria-label="Ringkasan status diagnostik"
          >
            <div className="diag-summary-title">{getBannerHeading(report.overallStatus)}</div>
            <div className="diag-summary-pills">
              <span className="pill pill-round pill-err tabular">{counts.critical} Kritis</span>
              <span className="pill pill-round pill-warn tabular">{counts.warning} Peringatan</span>
              <span className="pill pill-round pill-ok tabular">{counts.healthy} Sehat</span>
            </div>
          </section>

          <section className="diag-card-list" aria-label="Daftar pemeriksaan diagnostik">
            {orderedItems.map((item) => (
              <DiagnosticCard
                key={item.id}
                item={item}
                healing={healingId === item.id}
                disabled={scanning || healingId !== null || busyConflictKey !== null}
                busyConflictKey={busyConflictKey}
                healFeedback={feedbackById[item.id] ?? null}
                onSelfHeal={(id) => void handleSelfHeal(id)}
                onStopConflictProcess={handleStopConflictProcess}
              />
            ))}
          </section>
        </>
      ) : null}

      <LogCleanerCard onNotify={onNotify} />
    </div>
  );
});
