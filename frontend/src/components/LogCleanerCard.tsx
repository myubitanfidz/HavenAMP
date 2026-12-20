import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { formatByteSize, summarizeLogCleanResult } from "../lib/importLogHelpers";
import { clearHavenAMPLogs, formatError, getLogDiskUsage } from "../lib/wailsBridge";
import type { LogCategoryId, LogCategoryUsage, LogDiskUsageReport } from "../types/havenamp";

interface LogCleanerCardProps {
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

const LOG_CATEGORY_ORDER: ReadonlyArray<{ category: LogCategoryId; label: string }> = [
  { category: "nginx", label: "Nginx" },
  { category: "php", label: "PHP" },
  { category: "mysql", label: "MySQL / MariaDB" },
  { category: "app", label: "HavenAMP & Tunnel" },
];

interface InlineFeedback {
  tone: "ok" | "warn" | "err";
  message: string;
}

export const LogCleanerCard = memo(function LogCleanerCard({ onNotify }: LogCleanerCardProps) {
  const [report, setReport] = useState<LogDiskUsageReport | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [cleaningTarget, setCleaningTarget] = useState<LogCategoryId | "all" | null>(null);
  const [confirmClearAll, setConfirmClearAll] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<InlineFeedback | null>(null);

  const mountedRef = useRef(true);
  const actionInFlightRef = useRef(false);

  const loadUsage = useCallback(
    async (isRefresh: boolean) => {
      if (isRefresh) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      setLoadError(null);
      try {
        const nextReport = await getLogDiskUsage();
        if (!mountedRef.current) {
          return;
        }
        setReport(nextReport);
      } catch (err) {
        if (!mountedRef.current) {
          return;
        }
        const msg = formatError(err);
        setLoadError(msg);
        onNotify("err", msg);
      } finally {
        if (mountedRef.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [onNotify]
  );

  useEffect(() => {
    mountedRef.current = true;
    void loadUsage(false);
    return () => {
      mountedRef.current = false;
    };
  }, [loadUsage]);

  const categories: LogCategoryUsage[] = useMemo(() => {
    const byId = new Map<LogCategoryId, LogCategoryUsage>();
    for (const item of report?.categories ?? []) {
      byId.set(item.category, item);
    }
    return LOG_CATEGORY_ORDER.map(({ category, label }) => {
      const existing = byId.get(category);
      return (
        existing ?? {
          category,
          label,
          fileCount: 0,
          sizeBytes: 0,
        }
      );
    });
  }, [report?.categories]);

  const busy = loading || refreshing || cleaningTarget !== null;
  const totalFiles = report?.totalFiles ?? 0;
  const totalBytes = report?.totalBytes ?? 0;

  const handleRefresh = () => {
    if (busy || actionInFlightRef.current) {
      return;
    }
    actionInFlightRef.current = true;
    setConfirmClearAll(false);
    void loadUsage(true).finally(() => {
      actionInFlightRef.current = false;
    });
  };

  const handleClear = async (target: LogCategoryId | "all") => {
    if (busy || actionInFlightRef.current) {
      return;
    }
    actionInFlightRef.current = true;
    setConfirmClearAll(false);
    setCleaningTarget(target);
    setFeedback(null);
    try {
      const categoriesArg: LogCategoryId[] = target === "all" ? [] : [target];
      const result = await clearHavenAMPLogs(categoriesArg);
      if (!mountedRef.current) {
        return;
      }
      const summary = summarizeLogCleanResult(result);
      setFeedback(summary);
      onNotify(summary.tone, summary.message);
      await loadUsage(true);
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      setFeedback({ tone: "err", message: msg });
      onNotify("err", msg);
    } finally {
      actionInFlightRef.current = false;
      if (mountedRef.current) {
        setCleaningTarget(null);
      }
    }
  };

  return (
    <section className="panel log-cleaner-card" aria-labelledby="log-cleaner-title">
      <div className="panel-header log-cleaner-header">
        <div>
          <div className="log-cleaner-title-row">
            <h3 id="log-cleaner-title" className="panel-title">
              Log &amp; Disk Cleaner
            </h3>
            <span className="pill pill-muted mono log-cleaner-total-pill">
              {loading ? "—" : `${formatByteSize(totalBytes)} · ${totalFiles} file`}
            </span>
          </div>
          <p className="panel-subtitle">
            Pindai dan bersihkan log Nginx, PHP, MySQL, dan HavenAMP sesuai permintaan.
          </p>
        </div>

        <div className="btn-row log-cleaner-actions">
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            disabled={busy}
            onClick={handleRefresh}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>

          {confirmClearAll ? (
            <>
              <button
                type="button"
                className="btn btn-sm btn-danger-ghost"
                disabled={busy || totalFiles === 0}
                onClick={() => void handleClear("all")}
              >
                {cleaningTarget === "all" ? "Clearing..." : "Confirm Clear All"}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                disabled={cleaningTarget !== null}
                onClick={() => setConfirmClearAll(false)}
              >
                Cancel
              </button>
            </>
          ) : (
            <button
              type="button"
              className="btn btn-sm btn-danger-ghost"
              disabled={busy || totalFiles === 0}
              onClick={() => setConfirmClearAll(true)}
            >
              Clear All Logs
            </button>
          )}
        </div>
      </div>

      <div className="panel-body log-cleaner-body">
        {loadError && !report ? (
          <div className="log-cleaner-empty" role="alert">
            <span className="log-cleaner-error-text">{loadError}</span>
            <button type="button" className="btn btn-xs btn-ghost" onClick={handleRefresh}>
              Retry
            </button>
          </div>
        ) : (
          <div className="log-cleaner-grid" aria-busy={loading}>
            {categories.map((item) => {
              const isClearingThis = cleaningTarget === item.category;
              return (
                <div key={item.category} className="log-cleaner-row">
                  <div className="log-cleaner-row-info">
                    <span className="log-cleaner-cat-label">{item.label}</span>
                    <span className="log-cleaner-cat-count mono">
                      {loading ? "—" : `${item.fileCount} file`}
                    </span>
                  </div>
                  <div className="log-cleaner-row-actions">
                    <span className="log-cleaner-cat-size mono">
                      {loading ? "—" : formatByteSize(item.sizeBytes)}
                    </span>
                    <button
                      type="button"
                      className="btn btn-xs btn-ghost log-cleaner-clear-btn"
                      disabled={busy || item.fileCount === 0}
                      onClick={() => void handleClear(item.category)}
                    >
                      {isClearingThis ? "Clearing..." : "Clear"}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}

        <div
          className={`log-cleaner-feedback${feedback ? ` is-${feedback.tone}` : ""}`}
          role="status"
          aria-live="polite"
        >
          {feedback ? feedback.message : ""}
        </div>
      </div>
    </section>
  );
});
