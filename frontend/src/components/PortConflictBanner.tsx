import { memo, useState } from "react";
import { portConflictKey } from "../lib/portConflictHelpers";
import { formatError, havenampApi, stopExternalPortProcess } from "../lib/wailsBridge";
import type { PortConflictInfo, SettingsResult } from "../types/havenamp";
import { StopProcessAction } from "./StopProcessAction";

interface PortConflictBannerProps {
  conflicts: PortConflictInfo[];
  onResolved?: (result: SettingsResult) => Promise<void> | void;
  onProcessStopped?: () => Promise<void> | void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

/** Displays detected port conflicts with process attribution, safe stop, and 1-click safe-port switch. */
export const PortConflictBanner = memo(function PortConflictBanner({
  conflicts,
  onResolved,
  onProcessStopped,
  onNotify,
}: PortConflictBannerProps) {
  const [switching, setSwitching] = useState(false);
  const [confirmKey, setConfirmKey] = useState<string | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);

  if (conflicts.length === 0) {
    return null;
  }

  const handleSwitchSafePorts = async () => {
    if (switching || busyKey !== null) {
      return;
    }
    setSwitching(true);
    try {
      const res = await havenampApi.SwitchToSafePorts();
      if (res.warnings?.length) {
        onNotify("warn", `Port dipindahkan dengan catatan: ${res.warnings.join(" | ")}`);
      } else {
        onNotify("ok", "Port layanan berhasil dipindahkan ke port aman.");
      }
      await onResolved?.(res);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setSwitching(false);
    }
  };

  const handleStopProcess = async (item: PortConflictInfo) => {
    const key = portConflictKey(item.port, item.pid);
    if (busyKey !== null || switching) {
      return;
    }
    setBusyKey(key);
    try {
      const res = await stopExternalPortProcess(item.pid, item.port);
      if (res.success) {
        setConfirmKey(null);
        if (res.warnings?.length) {
          onNotify("warn", `${res.message} ${res.warnings.join(" ")}`);
        } else {
          onNotify("ok", res.message);
        }
        if (onProcessStopped) {
          await onProcessStopped();
        }
      } else {
        onNotify("err", res.message);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div className="notice notice-warn port-conflict-banner" role="alert">
      <div className="port-conflict-head">
        <div className="port-conflict-head-copy">
          <strong>Konflik Port Terdeteksi</strong>
          <span className="port-conflict-sub">
            Port berikut sedang dipakai proses lain di Windows.
          </span>
        </div>
        <button
          type="button"
          className="btn btn-sm btn-primary"
          disabled={switching || busyKey !== null}
          onClick={() => void handleSwitchSafePorts()}
        >
          {switching ? "Memindahkan..." : "Pindah ke Port Aman"}
        </button>
      </div>

      <ul className="port-conflict-list">
        {conflicts.map((item) => {
          const procLabel = item.processName?.trim() || "Proses lain";
          const pidLabel = item.pid > 0 ? `PID ${item.pid}` : "PID tidak diketahui";
          const key = portConflictKey(item.port, item.pid);
          return (
            <li key={`${item.serviceId}-${item.port}`} className="port-conflict-item">
              <div className="port-conflict-info">
                <span className="port-conflict-service">
                  <strong>{item.serviceName}</strong>{" "}
                  <span className="mono tabular">:{item.port}</span>
                </span>
                <span className="port-conflict-detail">
                  dipakai oleh{" "}
                  <span className="mono" title={item.executablePath || procLabel}>
                    {procLabel}
                  </span>{" "}
                  <span className="mono tabular">({pidLabel})</span>
                  {item.suggestedPort ? (
                    <>
                      {" "}
                      &rarr; Port aman:{" "}
                      <span className="mono tabular">:{item.suggestedPort}</span>
                    </>
                  ) : null}
                </span>
              </div>
              <StopProcessAction
                pid={item.pid}
                canTerminate={item.canTerminate}
                blockedReason={item.blockedReason}
                confirming={confirmKey === key}
                busy={busyKey === key}
                disabled={switching || busyKey !== null}
                onRequestConfirm={() => setConfirmKey(key)}
                onConfirm={() => void handleStopProcess(item)}
                onCancel={() => setConfirmKey(null)}
              />
            </li>
          );
        })}
      </ul>
    </div>
  );
});
