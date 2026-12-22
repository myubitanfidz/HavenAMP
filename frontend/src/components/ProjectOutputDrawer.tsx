import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { summarizeOutputDrawer } from "../lib/outputPhpExtHelpers";
import { getProjectDevServerStatuses, getProjectQueueStatuses } from "../lib/wailsBridge";
import type { ProjectDevServerStatus, ProjectQueueStatus } from "../types/havenamp";

export interface ProjectOutputDrawerProps {
  title: string;
  rawOutput?: string;
  fallbackError?: string;
  refreshing: boolean;
  onRefresh: () => void;
  onCopy: (text: string) => void;
  onClose: () => void;
}

export const ProjectOutputDrawer = memo(function ProjectOutputDrawer({
  title,
  rawOutput,
  fallbackError,
  refreshing,
  onRefresh,
  onCopy,
  onClose,
}: ProjectOutputDrawerProps) {
  const summary = summarizeOutputDrawer(rawOutput, fallbackError);
  const lineLabel = `${summary.lineCount} ${summary.lineCount === 1 ? "line" : "lines"}`;

  return (
    <section className="project-output-drawer" aria-label={title}>
      <div className="project-output-head">
        <div className="project-output-title-group">
          <span className="project-output-title">{title}</span>
          <span className="pill pill-muted mono tabular project-output-count">{lineLabel}</span>
        </div>
        <div className="project-output-actions">
          <button
            type="button"
            className="btn btn-xs btn-ghost"
            aria-busy={refreshing}
            onClick={onRefresh}
          >
            Refresh
          </button>
          <button
            type="button"
            className="btn btn-xs btn-ghost"
            disabled={summary.isEmpty}
            onClick={() => onCopy(summary.text)}
          >
            Copy
          </button>
          <button type="button" className="btn btn-xs btn-ghost" onClick={onClose}>
            Close
          </button>
        </div>
      </div>
      <div className="project-output-body" tabIndex={0}>
        {summary.isEmpty ? (
          <div className="project-output-empty">
            Belum ada output. Jalankan proses atau klik Refresh untuk memeriksa buffer 4 KB.
          </div>
        ) : (
          <pre className="project-output-pre">{summary.text}</pre>
        )}
      </div>
    </section>
  );
});

interface UseProjectOutputDrawersOptions {
  windowVisible: boolean;
  projectsProxyKey: string;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

/** Manages on-demand Queue Worker and Dev Server 4 KB output drawer state and tray-aware polling. */
export function useProjectOutputDrawers({
  windowVisible,
  projectsProxyKey,
  onNotify,
}: UseProjectOutputDrawersOptions) {
  const [queueStatuses, setQueueStatuses] = useState<Record<string, ProjectQueueStatus>>({});
  const [devServerStatuses, setDevServerStatuses] = useState<
    Record<string, ProjectDevServerStatus>
  >({});
  const [openOutputDrawers, setOpenOutputDrawers] = useState<Record<string, boolean>>({});
  const [refreshingOutputKind, setRefreshingOutputKind] = useState<{
    devserver: boolean;
    queue: boolean;
  }>({ devserver: false, queue: false });

  const mountedRef = useRef(true);
  const queueLoadSeqRef = useRef(0);
  const queueInFlightCountRef = useRef(0);
  const manualQueueInFlightRef = useRef(0);
  const devServerLoadSeqRef = useRef(0);
  const devServerInFlightCountRef = useRef(0);
  const manualDevServerInFlightRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadQueueStatuses = useCallback(async (fromManual = false) => {
    const seq = ++queueLoadSeqRef.current;
    queueInFlightCountRef.current += 1;
    if (fromManual) {
      manualQueueInFlightRef.current += 1;
      if (mountedRef.current) {
        setRefreshingOutputKind((prev) => (prev.queue ? prev : { ...prev, queue: true }));
      }
    }
    try {
      const next = await getProjectQueueStatuses();
      if (mountedRef.current && seq === queueLoadSeqRef.current) {
        setQueueStatuses(next);
      }
    } catch {
      // Non-fatal when queue status bridge is unavailable.
    } finally {
      queueInFlightCountRef.current = Math.max(0, queueInFlightCountRef.current - 1);
      if (fromManual) {
        manualQueueInFlightRef.current = Math.max(0, manualQueueInFlightRef.current - 1);
        if (manualQueueInFlightRef.current === 0 && mountedRef.current) {
          setRefreshingOutputKind((prev) => (prev.queue ? { ...prev, queue: false } : prev));
        }
      }
    }
  }, []);

  const loadDevServerStatuses = useCallback(async (fromManual = false) => {
    const seq = ++devServerLoadSeqRef.current;
    devServerInFlightCountRef.current += 1;
    if (fromManual) {
      manualDevServerInFlightRef.current += 1;
      if (mountedRef.current) {
        setRefreshingOutputKind((prev) => (prev.devserver ? prev : { ...prev, devserver: true }));
      }
    }
    try {
      const next = await getProjectDevServerStatuses();
      if (mountedRef.current && seq === devServerLoadSeqRef.current) {
        setDevServerStatuses(next);
      }
    } catch {
      // Non-fatal when dev server status bridge is unavailable.
    } finally {
      devServerInFlightCountRef.current = Math.max(0, devServerInFlightCountRef.current - 1);
      if (fromManual) {
        manualDevServerInFlightRef.current = Math.max(0, manualDevServerInFlightRef.current - 1);
        if (manualDevServerInFlightRef.current === 0 && mountedRef.current) {
          setRefreshingOutputKind((prev) => (prev.devserver ? { ...prev, devserver: false } : prev));
        }
      }
    }
  }, []);

  useEffect(() => {
    void loadQueueStatuses();
  }, [loadQueueStatuses]);

  useEffect(() => {
    void loadDevServerStatuses();
  }, [loadDevServerStatuses, projectsProxyKey]);

  const handleToggleOutputDrawer = useCallback(
    (projectId: string, kind: "devserver" | "queue") => {
      const key = `${projectId}:${kind}`;
      let opening = false;
      setOpenOutputDrawers((prev) => {
        opening = !prev[key];
        if (!opening) {
          const next = { ...prev };
          delete next[key];
          return next;
        }
        return { ...prev, [key]: true };
      });
      if (opening) {
        if (kind === "devserver") {
          void loadDevServerStatuses(true);
        } else {
          void loadQueueStatuses(true);
        }
      }
    },
    [loadDevServerStatuses, loadQueueStatuses]
  );

  const handleCloseOutputDrawer = useCallback((projectId: string, kind: "devserver" | "queue") => {
    const key = `${projectId}:${kind}`;
    setOpenOutputDrawers((prev) => {
      if (!prev[key]) {
        return prev;
      }
      const next = { ...prev };
      delete next[key];
      return next;
    });
  }, []);

  const closeProjectOutputDrawers = useCallback((projectId: string) => {
    setOpenOutputDrawers((prev) => {
      const devKey = `${projectId}:devserver`;
      const queueKey = `${projectId}:queue`;
      if (!prev[devKey] && !prev[queueKey]) {
        return prev;
      }
      const next = { ...prev };
      delete next[devKey];
      delete next[queueKey];
      return next;
    });
  }, []);

  const handleCopyOutput = useCallback(
    async (text: string) => {
      if (!text) {
        return;
      }
      try {
        await navigator.clipboard.writeText(text);
        onNotify("ok", "Output disalin ke clipboard.");
      } catch {
        onNotify("warn", "Gagal menyalin otomatis. Salin output secara manual.");
      }
    },
    [onNotify]
  );

  const hasRunningOpenDevDrawer = useMemo(
    () =>
      Object.entries(openOutputDrawers).some(([key, isOpen]) => {
        if (!isOpen || !key.endsWith(":devserver")) {
          return false;
        }
        const projectId = key.slice(0, -":devserver".length);
        return Boolean(devServerStatuses[projectId]?.running);
      }),
    [devServerStatuses, openOutputDrawers]
  );

  const hasRunningOpenQueueDrawer = useMemo(
    () =>
      Object.entries(openOutputDrawers).some(([key, isOpen]) => {
        if (!isOpen || !key.endsWith(":queue")) {
          return false;
        }
        const projectId = key.slice(0, -":queue".length);
        return Boolean(queueStatuses[projectId]?.running);
      }),
    [openOutputDrawers, queueStatuses]
  );

  useEffect(() => {
    if (!hasRunningOpenDevDrawer || !windowVisible) {
      return;
    }
    if (!document.hidden && devServerInFlightCountRef.current === 0) {
      void loadDevServerStatuses();
    }
    const timer = window.setInterval(() => {
      if (!windowVisible || document.hidden || devServerInFlightCountRef.current > 0) {
        return;
      }
      void loadDevServerStatuses();
    }, 1500);
    return () => {
      window.clearInterval(timer);
    };
  }, [hasRunningOpenDevDrawer, windowVisible, loadDevServerStatuses]);

  useEffect(() => {
    if (!hasRunningOpenQueueDrawer || !windowVisible) {
      return;
    }
    if (!document.hidden && queueInFlightCountRef.current === 0) {
      void loadQueueStatuses();
    }
    const timer = window.setInterval(() => {
      if (!windowVisible || document.hidden || queueInFlightCountRef.current > 0) {
        return;
      }
      void loadQueueStatuses();
    }, 1500);
    return () => {
      window.clearInterval(timer);
    };
  }, [hasRunningOpenQueueDrawer, windowVisible, loadQueueStatuses]);

  const handleRefreshDevServerOutput = useCallback(() => {
    void loadDevServerStatuses(true);
  }, [loadDevServerStatuses]);

  const handleRefreshQueueOutput = useCallback(() => {
    void loadQueueStatuses(true);
  }, [loadQueueStatuses]);

  return {
    queueStatuses,
    devServerStatuses,
    openOutputDrawers,
    refreshingOutputKind,
    loadQueueStatuses,
    loadDevServerStatuses,
    handleToggleOutputDrawer,
    handleCloseOutputDrawer,
    closeProjectOutputDrawers,
    handleCopyOutput,
    handleRefreshDevServerOutput,
    handleRefreshQueueOutput,
  };
}
