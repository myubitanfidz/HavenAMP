import { formatLANFirewallStatus, isValidLANIPv4 } from "../lib/lanAccessHelpers";
import type { LANNetworkState } from "../types/havenamp";

interface LANStatusBarProps {
  lanState: LANNetworkState | null;
  staleLANCount: number;
  isBusy: boolean;
  busyKey: string | null;
  onSyncIPs: () => void;
  onToggleFirewall: (enabled: boolean) => void;
}

export function LANStatusBar({
  lanState,
  staleLANCount,
  isBusy,
  busyKey,
  onSyncIPs,
  onToggleFirewall,
}: LANStatusBarProps) {
  const currentIp = lanState?.currentIp;
  const hasValidLANIP = isValidLANIPv4(currentIp);
  const firewallStatus = formatLANFirewallStatus(lanState);
  const firewallLoadingTitle =
    lanState === null
      ? "Status Windows Firewall (Private) sedang dimuat. Tunggu hingga selesai."
      : firewallStatus.detail;

  return (
    <div className="lan-status-bar" role="status" aria-live="polite">
      <div className="lan-status-meta">
        <span className="lan-status-ip">
          <span className="muted">Wi-Fi LAN IP:</span>{" "}
          <span className="mono tabular">{currentIp || "Not detected"}</span>
        </span>
        {staleLANCount > 0 && hasValidLANIP && (
          <span
            className="pill pill-warn"
            title={`${staleLANCount} proyek memakai IP LAN lama. Klik Sync LAN IP untuk memperbarui ke ${currentIp}.`}
          >
            <span className="dot dot-warn" aria-hidden="true" />
            <span className="tabular">{staleLANCount}</span>{" "}
            {staleLANCount === 1 ? "stale project" : "stale projects"}
          </span>
        )}
        <span className={`pill pill-${firewallStatus.tone}`} title={firewallStatus.detail}>
          <span className={`dot dot-${firewallStatus.tone}`} aria-hidden="true" />
          {firewallStatus.label}
        </span>
      </div>

      <div className="btn-row lan-status-actions">
        {staleLANCount > 0 && hasValidLANIP && (
          <button
            type="button"
            className="btn btn-sm btn-primary lan-action-btn"
            disabled={isBusy}
            aria-busy={busyKey === "sync-lan-ip"}
            onClick={onSyncIPs}
          >
            {busyKey === "sync-lan-ip" ? "Syncing..." : "Sync LAN IP"}
          </button>
        )}
        <button
          type="button"
          className="btn btn-sm btn-ghost lan-action-btn"
          disabled={isBusy || lanState === null}
          aria-busy={busyKey === "lan-firewall"}
          title={firewallLoadingTitle}
          onClick={() => {
            if (lanState !== null) {
              onToggleFirewall(!lanState.firewallEnabled);
            }
          }}
        >
          {busyKey === "lan-firewall" ? "Updating..." : firewallStatus.actionLabel}
        </button>
      </div>
    </div>
  );
}
