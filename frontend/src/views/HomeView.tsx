import { memo, useCallback, useEffect, useState } from "react";
import { PortConflictBanner } from "../components/PortConflictBanner";
import { formatError, havenampApi, subscribeWailsEvent } from "../lib/wailsBridge";
import type {
  DashboardState,
  NavPage,
  PortConflictInfo,
  Project,
  SSLStatus,
  ServiceStatus,
  SetupReport,
  ShareStatus,
} from "../types/havenamp";

interface HomeViewProps {
  dashboard: DashboardState | null;
  projects: Project[];
  sslStatus: SSLStatus | null;
  shareStatus: ShareStatus | null;
  onRefresh: () => Promise<void>;
  onRefreshShared: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
  onNavigate?: (page: NavPage) => void;
}

const SERVICE_LABELS: Record<string, string> = {
  nginx: "Nginx",
  php: "PHP",
  mysql: "MySQL",
};

function getServiceLabel(svc: ServiceStatus): string {
  return SERVICE_LABELS[svc.id] ?? svc.name;
}

function getPidSummary(pids: number[]): string {
  return pids.length > 0 ? `PID ${pids.join(", ")}` : "PID —";
}

export const HomeView = memo(function HomeView({
  dashboard,
  projects,
  sslStatus,
  shareStatus,
  onRefresh,
  onRefreshShared,
  onNotify,
  onNavigate,
}: HomeViewProps) {
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [setupReport, setSetupReport] = useState<SetupReport | null>(null);
  const [conflicts, setConflicts] = useState<PortConflictInfo[]>([]);

  const loadConflicts = useCallback(async () => {
    try {
      const list = await havenampApi.GetPortConflicts();
      setConflicts(Array.isArray(list) ? list : list ? [list] : []);
    } catch {
      // Non-fatal if conflict check is unavailable.
    }
  }, []);

  const hasDashboard = dashboard !== null;
  useEffect(() => {
    const unsubConflict = subscribeWailsEvent<PortConflictInfo[] | PortConflictInfo>(
      "havenamp:port-conflict",
      (payload) => {
        setConflicts(Array.isArray(payload) ? payload : payload ? [payload] : []);
      }
    );
    if (!hasDashboard) {
      return () => {
        unsubConflict();
      };
    }
    const timer = window.setTimeout(() => {
      void loadConflicts();
    }, 200);

    return () => {
      window.clearTimeout(timer);
      unsubConflict();
    };
  }, [hasDashboard, loadConflicts]);

  const runAction = async (key: string, fn: () => Promise<void>, checkConflicts = true) => {
    setBusyKey(key);
    try {
      await fn();
      await (checkConflicts ? Promise.all([onRefresh(), loadConflicts()]) : onRefresh());
    } catch (err) {
      onNotify("err", formatError(err));
      if (checkConflicts) {
        await loadConflicts();
      }
    } finally {
      setBusyKey(null);
    }
  };

  const handleStartAll = () =>
    runAction("start-all", async () => {
      const res = await havenampApi.StartAllServices();
      const detail = res.warnings?.length ? ` (${res.warnings.join(" | ")})` : "";
      onNotify(res.success ? "ok" : "warn", `${res.message}${detail}`);
    });

  const handleStopAll = () =>
    runAction("stop-all", async () => {
      const res = await havenampApi.StopAllServices();
      onNotify(res.success ? "ok" : "warn", res.message);
    });

  const handleOpenAdminer = () =>
    runAction(
      "adminer",
      async () => {
        const res = await havenampApi.OpenAdminer();
        if (res.message) {
          onNotify(res.success ? "ok" : "warn", res.message);
        }
      },
      false
    );

  const handleSetup = () =>
    runAction("setup", async () => {
      const report = await havenampApi.RunFirstTimeSetup();
      setSetupReport(report);
      await onRefreshShared();
      if (report.ready) {
        onNotify("ok", "First-run setup complete. Core services are ready.");
      } else {
        onNotify(
          "warn",
          `Setup finished with missing binaries: ${report.missingBinaries.join(", ")}`
        );
      }
    });

  const handleToggleShare = (project: Project, isSharing: boolean) =>
    runAction(
      `share-${project.id}`,
      async () => {
        if (isSharing) {
          await havenampApi.StopProjectShare(project.id);
          onNotify("ok", `Stopped tunnel for ${project.domain}`);
        } else {
          const tunnel = await havenampApi.StartProjectShare(project.id);
          onNotify("ok", `Sharing ${project.domain} at ${tunnel.publicUrl}`);
        }
      },
      false
    );

  const services = dashboard?.services ?? [];
  const totalServices = services.length;
  const runningCount = services.filter((s) => s.running).length;
  const ports = dashboard?.config.ports;
  const visibleProjects = projects.slice(0, 6);

  let statusPillClass = "pill-err";
  let statusDotClass = "dot-err";
  let statusLabel = "All services stopped";

  if (!dashboard) {
    statusPillClass = "pill-muted";
    statusDotClass = "dot-muted";
    statusLabel = "Checking...";
  } else if (!dashboard.ready) {
    statusPillClass = "pill-warn";
    statusDotClass = "dot-warn";
    statusLabel = `Missing binaries (${dashboard.missingBinaries.length})`;
  } else if (runningCount === totalServices && totalServices > 0) {
    statusPillClass = "pill-ok";
    statusDotClass = "dot-ok";
    statusLabel = "All services operational";
  } else if (runningCount > 0) {
    statusPillClass = "pill-warn";
    statusDotClass = "dot-warn";
    statusLabel = `${runningCount}/${totalServices} services running`;
  }

  let sslDotClass = "dot-muted";
  let sslLabel = "Pending";
  if (sslStatus) {
    if (sslStatus.rootTrusted) {
      sslDotClass = "dot-ok";
      sslLabel = "Trusted";
    } else if (sslStatus.rootExists) {
      sslDotClass = "dot-warn";
      sslLabel = "Untrusted";
    }
  }

  const helperAvailable = Boolean(dashboard?.helperAvailable);
  const isLowMemory = dashboard?.config.memoryProfile === "low";
  const configuredPHPWorkers = dashboard?.config.phpPoolWorkers ?? 0;
  const effectivePHPWorkers =
    configuredPHPWorkers > 0
      ? isLowMemory
        ? Math.min(configuredPHPWorkers, 2)
        : configuredPHPWorkers
      : 0;
  const tunnelSummary = shareStatus?.installed
    ? shareStatus.activeCount > 0
      ? `${shareStatus.activeCount} active (HTTP/2)`
      : "Ready"
    : "Not installed";

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
            <h2 className="page-title">Local Stack</h2>
            <span className={`pill pill-round ${statusPillClass}`}>
              <span className={`dot ${statusDotClass}`} />
              {statusLabel}
            </span>
            {isLowMemory && (
              <span
                className="pill pill-round pill-accent"
                title="Mode hemat RAM aktif: 48 MB InnoDB buffer pool, maks 2 worker PHP"
              >
                Low Memory
              </span>
            )}
          </div>
        </div>

        <div className="btn-row">
          {runningCount > 0 ? (
            <button
              type="button"
              className="btn btn-primary"
              disabled={busyKey !== null}
              onClick={handleStopAll}
            >
              {busyKey === "stop-all" ? "Stopping..." : "Stop All"}
            </button>
          ) : (
            <button
              type="button"
              className="btn btn-primary"
              disabled={busyKey !== null}
              onClick={handleStartAll}
            >
              {busyKey === "start-all" ? "Starting..." : "Start All"}
            </button>
          )}
          <button
            type="button"
            className="btn btn-ghost"
            disabled={busyKey !== null}
            onClick={handleOpenAdminer}
          >
            {busyKey === "adminer" ? "Opening..." : "Open db.test"}
          </button>
        </div>
      </div>

      {dashboard && !dashboard.ready && (
        <div className="notice notice-warn">
          <div>
            <strong>Missing server binaries:</strong>{" "}
            <span className="mono">{dashboard.missingBinaries.join(", ")}</span>
          </div>
          <button
            type="button"
            className="btn btn-sm btn-primary"
            disabled={busyKey !== null}
            onClick={handleSetup}
          >
            {busyKey === "setup" ? "Running..." : "Run Setup"}
          </button>
        </div>
      )}

      <PortConflictBanner
        conflicts={conflicts}
        onResolved={async () => {
          setConflicts([]);
          await Promise.all([onRefresh(), loadConflicts()]);
        }}
        onNotify={onNotify}
      />

      <section className="panel">
        <div className="panel-header">
          <h3 className="panel-title">Running Services</h3>
          <span className="mono muted">
            {runningCount}/{totalServices} active
          </span>
        </div>

        {services.map((svc) => {
          const dotClass = svc.running
            ? "dot-ok"
            : !svc.installed
              ? "dot-warn"
              : "dot-err";
          const versionText =
            svc.id === "php"
              ? dashboard?.config.activePhpVersion || (svc.version ? `php-${svc.version}` : "unassigned")
              : svc.version
                ? `v${svc.version}`
                : svc.installed
                  ? "binary ok"
                  : "missing";
          const pidSummary = getPidSummary(svc.pids);
          const ramText =
            svc.running && svc.memoryMB > 0 ? `${svc.memoryMB.toFixed(1)} MB` : "-";

          return (
            <div className="service-row" key={svc.id}>
              <div style={{ display: "flex", alignItems: "center", gap: 10, minWidth: 0, flex: 1 }}>
                <span className={`dot ${dotClass}`} />
                <div style={{ minWidth: 0, flex: 1 }}>
                  <div style={{ display: "flex", alignItems: "baseline", gap: 8, flexWrap: "wrap" }}>
                    <strong>{getServiceLabel(svc)}</strong>
                    <span className="service-ver mono">{versionText}</span>
                  </div>
                  <div className="service-meta mono" style={{ fontVariantNumeric: "tabular-nums" }}>
                    <span>:{svc.port}</span>
                    {svc.id === "nginx" && <span>SSL :{ports?.https ?? 443}</span>}
                    {svc.id === "php" && (
                      <span>
                        {effectivePHPWorkers} {effectivePHPWorkers === 1 ? "worker" : "workers"}
                        {isLowMemory && configuredPHPWorkers > effectivePHPWorkers
                          ? ` (cap ${effectivePHPWorkers}/${configuredPHPWorkers})`
                          : ""}
                      </span>
                    )}
                    <span>{pidSummary}</span>
                    <span>RAM {ramText}</span>
                  </div>
                  {svc.lastError && <div className="service-err">{svc.lastError}</div>}
                </div>
              </div>

              <div className="btn-row">
                {svc.running ? (
                  <>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      disabled={busyKey !== null}
                      onClick={() =>
                        runAction(`reload-${svc.id}`, async () => {
                          await havenampApi.ReloadService(svc.id);
                          onNotify("ok", `${getServiceLabel(svc)} restarted.`);
                        })
                      }
                    >
                      {busyKey === `reload-${svc.id}` ? "Restarting..." : "Restart"}
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-danger-ghost"
                      disabled={busyKey !== null}
                      onClick={() =>
                        runAction(`stop-${svc.id}`, async () => {
                          await havenampApi.StopService(svc.id);
                          onNotify("ok", `${getServiceLabel(svc)} stopped.`);
                        })
                      }
                    >
                      {busyKey === `stop-${svc.id}` ? "Stopping..." : "Stop"}
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    className="btn btn-sm btn-success"
                    disabled={busyKey !== null || !svc.installed}
                    onClick={() =>
                      runAction(`start-${svc.id}`, async () => {
                        await havenampApi.StartService(svc.id);
                        onNotify("ok", `${getServiceLabel(svc)} started on :${svc.port}.`);
                      })
                    }
                  >
                    {busyKey === `start-${svc.id}` ? "Starting..." : "Start"}
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </section>

      <div className="split-65-35">
        <section className="panel">
          <div className="panel-header">
            <div style={{ display: "flex", alignItems: "baseline", gap: 8 }}>
              <h3 className="panel-title">Active Projects</h3>
              <span className="mono muted">{dashboard?.projectCount ?? projects.length}</span>
            </div>
            <button
              type="button"
              className="btn btn-xs btn-ghost"
              onClick={() => onNavigate?.("projects")}
            >
              Manage all
            </button>
          </div>

          {projects.length === 0 ? (
            <div className="empty-state">No projects configured yet.</div>
          ) : (
            <div className="row-list">
              {visibleProjects.map((project) => {
                const activeTunnel = shareStatus?.tunnels.find(
                  (t) => t.projectId === project.id && t.running
                );
                const shareBusy = busyKey === `share-${project.id}`;
                const protocol = project.sslEnabled ? "https://" : "http://";

                return (
                  <div className="row-item" key={project.id}>
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div className="mono">{`${protocol}${project.domain}`}</div>
                      <div style={{ display: "flex", flexWrap: "wrap", gap: 6, marginTop: 4 }}>
                        <span className="pill pill-muted">{project.framework || "PHP"}</span>
                        <span className={`pill ${project.sslEnabled ? "pill-ok" : "pill-muted"}`}>
                          {project.sslEnabled ? "HTTPS" : "HTTP"}
                        </span>
                        {activeTunnel && <span className="pill pill-ok">HTTP/2</span>}
                      </div>
                    </div>

                    <div className="btn-row">
                      <button
                        type="button"
                        className={`btn btn-xs ${activeTunnel ? "btn-danger-ghost" : "btn-ghost"}`}
                        disabled={
                          busyKey !== null || (!activeTunnel && !shareStatus?.installed)
                        }
                        onClick={() => handleToggleShare(project, Boolean(activeTunnel))}
                      >
                        {shareBusy
                          ? activeTunnel
                            ? "Stopping..."
                            : "Sharing..."
                          : activeTunnel
                            ? "Stop"
                            : "Share"}
                      </button>
                      <button
                        type="button"
                        className="btn btn-xs btn-ghost"
                        disabled={busyKey !== null}
                        onClick={() =>
                          havenampApi
                            .OpenProjectInBrowser(project.domain)
                            .catch((err) => onNotify("err", formatError(err)))
                        }
                      >
                        Open
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {projects.length > 6 && (
            <div className="panel-footer">
              <button
                type="button"
                className="btn btn-xs btn-ghost"
                onClick={() => onNavigate?.("projects")}
              >
                +{projects.length - 6} more
              </button>
            </div>
          )}
        </section>

        <section className="panel">
          <div className="panel-header">
            <h3 className="panel-title">System Health</h3>
            <button
              type="button"
              className="btn btn-xs btn-ghost"
              onClick={() => onNavigate?.("logs")}
            >
              Logs &amp; Ports
            </button>
          </div>

          <div className="kv-list">
            <div className="kv-row">
              <span>Auto-SSL CA</span>
              <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                <span className={`dot ${sslDotClass}`} />
                {sslLabel}
              </span>
            </div>
            <div className="kv-row">
              <span>Hosts Helper</span>
              <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                <span className={`dot ${helperAvailable ? "dot-ok" : "dot-warn"}`} />
                {helperAvailable ? "Available" : "Missing"}
              </span>
            </div>
            <div className="kv-row">
              <span>Tunnel</span>
              <span>{tunnelSummary}</span>
            </div>
            <div className="kv-row">
              <span>Ports</span>
              <span className="mono">
                {ports
                  ? `${ports.http} / ${ports.https} / ${ports.mysql} (PHP ${ports.phpCgiBase})`
                  : "—"}
              </span>
            </div>
          </div>
        </section>
      </div>

      <footer className="util-strip">
        <div className="btn-row">
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            disabled={busyKey !== null}
            onClick={handleSetup}
          >
            {busyKey === "setup" ? "Setting up..." : "First-Run Setup"}
          </button>
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            onClick={() =>
              havenampApi.OpenTerminal().catch((err) => onNotify("err", formatError(err)))
            }
          >
            Open Terminal
          </button>
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            onClick={() =>
              havenampApi.OpenRuntimeFolder().catch((err) => onNotify("err", formatError(err)))
            }
          >
            Open Runtime Folder
          </button>
        </div>

        <span className="mono subtle">{dashboard?.runtimeRoot || ""}</span>

        {setupReport && (
          <div className="kv-list" style={{ width: "100%" }}>
            {setupReport.steps.map((step) => (
              <div className="kv-row" key={step.key}>
                <span>{step.title}</span>
                <span className="muted">{step.message}</span>
              </div>
            ))}
          </div>
        )}
      </footer>
    </div>
  );
});
