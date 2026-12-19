import { memo } from "react";
import type { DiagnosticStatus } from "../types/diagnostics";
import type { DashboardState, NavPage } from "../types/havenamp";
import { HavenAMPLogo } from "./HavenAMPLogo";

interface SidebarProps {
  activePage: NavPage;
  onSelect: (page: NavPage) => void;
  dashboard: DashboardState | null;
  diagnosticStatus?: DiagnosticStatus | null;
  appVersion?: string;
  coldStartMs: number | null;
  onToggleMinimizeToTray: (enabled: boolean) => void;
  onOpenUpdater?: () => void;
  onQuitApp: () => void;
}

const NAV_ITEMS: Array<{ id: NavPage; label: string }> = [
  { id: "home", label: "Overview" },
  { id: "projects", label: "Projects" },
  { id: "database", label: "Database" },
  { id: "mailpit", label: "Local Mailpit" },
  { id: "devices", label: "Devices" },
  { id: "logs", label: "Logs & Ports" },
  { id: "diagnostics", label: "Diagnostik" },
  { id: "settings", label: "Settings" },
];

export const Sidebar = memo(function Sidebar({
  activePage,
  onSelect,
  dashboard,
  diagnosticStatus,
  appVersion,
  coldStartMs,
  onToggleMinimizeToTray,
  onOpenUpdater,
  onQuitApp,
}: SidebarProps) {
  const rawVersion = (dashboard?.appVersion || appVersion || "").trim().replace(/^v/i, "");
  const displayVersion = rawVersion ? `v${rawVersion}` : "...";
  const runningCount = dashboard?.services.filter((s) => s.running).length ?? 0;
  const totalServices = dashboard?.services.length ?? 3;
  const mysqlSvc = dashboard?.services.find((s) => s.id === "mysql");
  const mysqlRamText =
    mysqlSvc?.running && mysqlSvc.memoryMB > 0
      ? `${mysqlSvc.memoryMB.toFixed(1)} MB`
      : "-";
  const minimizeToTray = dashboard?.config.minimizeToTray ?? true;

  const readyDotClass = !dashboard
    ? "dot dot-muted"
    : dashboard.ready
      ? "dot dot-ok"
      : "dot dot-warn";
  const readyLabel = !dashboard ? "Loading..." : dashboard.ready ? "Ready" : "Setup needed";

  return (
    <aside className="sidebar">
      <div>
        <div className="brand">
          <div className="brand-row">
            <div className="brand-id">
              <HavenAMPLogo size={24} />
              <h1 className="brand-title">HavenAMP</h1>
            </div>
            <button
              type="button"
              className="brand-version brand-version-btn"
              onClick={onOpenUpdater}
              title="Cek pembaruan HavenAMP"
            >
              {displayVersion}
            </button>
          </div>
          <p className="brand-sub">Local stack panel</p>
        </div>

        <nav className="nav-list" aria-label="Main navigation">
          {NAV_ITEMS.map((item) => {
            const isActive = activePage === item.id;
            const badge =
              item.id === "projects"
                ? String(dashboard?.projectCount ?? 0)
                : item.id === "home"
                  ? `${runningCount}/${totalServices}`
                  : null;
            const showDiagDot =
              item.id === "diagnostics" &&
              (diagnosticStatus === "warning" || diagnosticStatus === "critical");

            return (
              <button
                key={item.id}
                type="button"
                className={`nav-item ${isActive ? "active" : ""}`}
                aria-current={isActive ? "page" : undefined}
                onClick={() => onSelect(item.id)}
              >
                <span className="nav-item-label">
                  {item.id === "devices" ? (
                    <svg
                      className="nav-item-icon"
                      width="15"
                      height="15"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      aria-hidden="true"
                    >
                      <rect x="6" y="2" width="12" height="20" rx="2.5" />
                      <line x1="12" y1="18" x2="12.01" y2="18" />
                    </svg>
                  ) : item.id === "diagnostics" ? (
                    <svg
                      className="nav-item-icon"
                      width="15"
                      height="15"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      aria-hidden="true"
                    >
                      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z" />
                      <path d="M7.5 12h2l1.5-3 2 6 1.5-3h2" />
                    </svg>
                  ) : null}
                  <span>{item.label}</span>
                </span>
                {badge !== null ? <span className="nav-badge">{badge}</span> : null}
                {showDiagDot ? (
                  <span
                    className={`diag-nav-dot diag-nav-dot-${diagnosticStatus}`}
                    aria-label={
                      diagnosticStatus === "critical"
                        ? "Diagnostik kritis"
                        : "Diagnostik peringatan"
                    }
                    title={
                      diagnosticStatus === "critical"
                        ? "Status diagnostik: Tindakan diperlukan"
                        : "Status diagnostik: Perlu perhatian"
                    }
                  />
                ) : null}
              </button>
            );
          })}
        </nav>
      </div>

      <div className="sidebar-footer">
        <div className="telemetry-list">
          <div className="telemetry-row" title="WebView load to first dashboard snapshot">
            <span className="telemetry-label">Cold start</span>
            <span className="telemetry-val">{coldStartMs !== null ? `${coldStartMs} ms` : "—"}</span>
          </div>
          <div className="telemetry-row" title="Live MySQL working set memory">
            <span className="telemetry-label">MySQL RAM</span>
            <span className="telemetry-val">{mysqlRamText}</span>
          </div>
          <div className="telemetry-row">
            <span className="telemetry-label">PHP</span>
            <span className="telemetry-val">{dashboard?.config.activePhpVersion || "—"}</span>
          </div>
        </div>

        <div className="sidebar-ready">
          <span className={readyDotClass} aria-hidden="true" />
          <span>{readyLabel}</span>
        </div>

        <div className="sidebar-controls">
          <label className="check-label">
            <input
              type="checkbox"
              checked={minimizeToTray}
              onChange={(e) => onToggleMinimizeToTray(e.target.checked)}
            />
            <span>Minimize to tray</span>
          </label>

          <button
            type="button"
            className="btn btn-xs btn-danger-ghost"
            onClick={onQuitApp}
          >
            Quit
          </button>
        </div>
      </div>
    </aside>
  );
});
