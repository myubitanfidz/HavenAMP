import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { formatError, havenampApi } from "../lib/wailsBridge";
import type { LogSource, PortStatus } from "../types/havenamp";

const STACK_PROCESSES = new Set([
  "nginx",
  "nginx.exe",
  "php-cgi",
  "php-cgi.exe",
  "mysqld",
  "mysqld.exe",
]);

interface LogsPortsViewProps {
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
  windowVisible?: boolean;
}

export const LogsPortsView = memo(function LogsPortsView({ onNotify, windowVisible = true }: LogsPortsViewProps) {
  const [sources, setSources] = useState<LogSource[]>([]);
  const [activeSource, setActiveSource] = useState("nginx-error");
  const [lines, setLines] = useState<string[]>([]);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [ports, setPorts] = useState<PortStatus[]>([]);
  const [busyPort, setBusyPort] = useState<number | null>(null);
  const logInFlightRef = useRef(false);

  const loadLog = useCallback(
    async (sourceId: string, skipIfBusy = false) => {
      if (skipIfBusy && logInFlightRef.current) {
        return;
      }
      logInFlightRef.current = true;
      try {
        const res = await havenampApi.ReadLog(sourceId, 200);
        setLines((prev) => {
          if (
            prev.length === res.lines.length &&
            prev.every((line, idx) => line === res.lines[idx])
          ) {
            return prev;
          }
          return res.lines;
        });
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        logInFlightRef.current = false;
      }
    },
    [onNotify]
  );

  const loadPorts = useCallback(async () => {
    try {
      const list = await havenampApi.InspectCorePorts();
      setPorts(list);
    } catch (err) {
      onNotify("err", formatError(err));
    }
  }, [onNotify]);

  useEffect(() => {
    havenampApi
      .GetLogSources()
      .then((list) => {
        setSources(list);
        if (list.length > 0) {
          setActiveSource(list[0].id);
        }
      })
      .catch((err) => onNotify("err", formatError(err)));
    void loadPorts();
  }, [loadPorts, onNotify]);

  useEffect(() => {
    if (!windowVisible) {
      return;
    }
    void loadLog(activeSource);
    if (!autoRefresh) {
      return;
    }
    const timer = window.setInterval(() => {
      if (document.hidden || !windowVisible) {
        return;
      }
      void loadLog(activeSource, true);
    }, 2500);
    return () => window.clearInterval(timer);
  }, [activeSource, autoRefresh, loadLog, windowVisible]);

  const logText = useMemo(
    () => (lines.length > 0 ? lines.join("\n") : "No log entries yet for this source."),
    [lines]
  );

  const activeSourcePath = useMemo(
    () => sources.find((src) => src.id === activeSource)?.path || "-",
    [sources, activeSource]
  );

  const conflictCount = useMemo(
    () =>
      ports.filter(
        (item) =>
          item.inUse && !STACK_PROCESSES.has((item.processName ?? "").trim().toLowerCase())
      ).length,
    [ports]
  );

  const handleClearLog = async () => {
    try {
      await havenampApi.ClearLog(activeSource);
      setLines([]);
      onNotify("ok", "Log berhasil dikosongkan.");
    } catch (err) {
      onNotify("err", formatError(err));
    }
  };

  const handleFreePort = async (port: number) => {
    setBusyPort(port);
    try {
      await havenampApi.FreeConflictingPort(port);
      await loadPorts();
      onNotify("ok", `Port ${port} berhasil dibebaskan.`);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyPort(null);
    }
  };

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Logs & Ports</h2>
          <p className="page-desc">
            Inspect live service logs and detect Windows TCP port conflicts.
          </p>
        </div>
      </div>

      <section className="panel" style={{ marginBottom: 18 }}>
        <div className="log-toolbar">
          <div className="tab-bar" role="tablist" aria-label="Log sources">
            {sources.map((src) => (
              <button
                key={src.id}
                type="button"
                role="tab"
                aria-selected={activeSource === src.id}
                className={`tab-btn ${activeSource === src.id ? "active" : ""}`}
                onClick={() => setActiveSource(src.id)}
              >
                {src.label}
              </button>
            ))}
          </div>

          <div className="btn-row" style={{ alignItems: "center" }}>
            <label className="check-label">
              <input
                type="checkbox"
                checked={autoRefresh}
                onChange={(e) => setAutoRefresh(e.target.checked)}
              />
              <span>Auto-refresh</span>
            </label>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => loadLog(activeSource)}
            >
              Refresh
            </button>
            <button
              type="button"
              className="btn btn-sm btn-danger-ghost"
              onClick={handleClearLog}
            >
              Clear
            </button>
          </div>
        </div>

        <pre className="log-box">{logText}</pre>

        <div className="panel-footer">
          <span className="mono subtle truncate" title={activeSourcePath}>
            {activeSourcePath}
          </span>
          <span className="mono subtle tabular">{lines.length} lines</span>
        </div>
      </section>

      <section className="panel">
        <div className="panel-header">
          <div className="btn-row" style={{ alignItems: "center" }}>
            <h3 id="ports-table-title" className="panel-title">
              Core TCP Ports
            </h3>
            {conflictCount > 0 && (
              <span className="pill pill-err">
                {conflictCount} {conflictCount === 1 ? "conflict" : "conflicts"}
              </span>
            )}
          </div>
          <button type="button" className="btn btn-sm btn-ghost" onClick={loadPorts}>
            Rescan Ports
          </button>
        </div>

        <div
          className="table-wrapper"
          tabIndex={0}
          role="region"
          aria-labelledby="ports-table-title"
        >
          <table className="data-table">
            <thead>
              <tr>
                <th>Port</th>
                <th>Status</th>
                <th>PID</th>
                <th>Process</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {ports.map((item) => {
                const procName = (item.processName ?? "").trim().toLowerCase();
                const isStack = STACK_PROCESSES.has(procName);
                const isConflict = item.inUse && !isStack;
                const canKill = isConflict && (item.pid ?? 0) >= 5;

                return (
                  <tr key={item.port} className={isConflict ? "row-conflict" : undefined}>
                    <td className="mono tabular">{item.port}</td>
                    <td>
                      {!item.inUse ? (
                        <span className="pill pill-ok">Free</span>
                      ) : isStack ? (
                        <span className="pill pill-accent">In use (stack)</span>
                      ) : (
                        <span className="pill pill-err">Conflict</span>
                      )}
                    </td>
                    <td className="mono tabular">{item.pid || "-"}</td>
                    <td className="mono">{item.processName || "-"}</td>
                    <td>
                      {canKill ? (
                        <button
                          type="button"
                          className="btn btn-xs btn-danger-ghost"
                          disabled={busyPort === item.port}
                          onClick={() => handleFreePort(item.port)}
                        >
                          {busyPort === item.port ? "Stopping..." : "Kill Process"}
                        </button>
                      ) : (
                        <span className="subtle">-</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
});