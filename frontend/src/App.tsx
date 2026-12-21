import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from "react";
import { BackgroundLayer, type BackgroundLayerHandle } from "./components/BackgroundLayer";
import { Sidebar } from "./components/Sidebar";
import { ToastHost, type ToastHostHandle, type ToastTone } from "./components/ToastHost";
import {
  DEFAULT_APPEARANCE_SETTINGS,
  buildAppearanceCssVars,
  isCustomBackgroundActive,
  normalizeAppearanceSettings,
} from "./lib/appearanceHelpers";
import { isSupportedSQLDumpPath } from "./lib/importLogHelpers";
import {
  formatError,
  getAppearanceSettings,
  havenampApi,
  runDiagnostics,
  subscribeWailsEvent,
} from "./lib/wailsBridge";
import type { AppearanceSettings } from "./types/appearance";
import type { DiagnosticReport } from "./types/diagnostics";
import type {
  DashboardState,
  NavPage,
  Project,
  SSLStatus,
  ShareStatus,
} from "./types/havenamp";
import { HomeView } from "./views/HomeView";

const ProjectsView = lazy(() =>
  import("./views/ProjectsView").then((m) => ({ default: m.ProjectsView }))
);
const DatabaseView = lazy(() =>
  import("./views/DatabaseView").then((m) => ({ default: m.DatabaseView }))
);
const MailpitView = lazy(() =>
  import("./views/MailpitView").then((m) => ({ default: m.MailpitView }))
);
const DevicesView = lazy(() =>
  import("./views/DevicesView").then((m) => ({ default: m.DevicesView }))
);
const LogsPortsView = lazy(() =>
  import("./views/LogsPortsView").then((m) => ({ default: m.LogsPortsView }))
);
const DiagnosticsView = lazy(() =>
  import("./components/DiagnosticsView").then((m) => ({ default: m.DiagnosticsView }))
);
const SettingsView = lazy(() =>
  import("./views/SettingsView").then((m) => ({ default: m.SettingsView }))
);
const UpdateModal = lazy(() =>
  import("./components/UpdateModal").then((m) => ({ default: m.UpdateModal }))
);

interface TrayNoticeEvent {
  tone?: ToastTone;
  message?: string;
}

interface WindowVisibilityEvent {
  visible?: boolean;
}

export default function App() {
  const [page, setPage] = useState<NavPage>("home");
  const [dashboard, setDashboard] = useState<DashboardState | null>(null);
  const [projects, setProjects] = useState<Project[]>([]);
  const [sslStatus, setSslStatus] = useState<SSLStatus | null>(null);
  const [shareStatus, setShareStatus] = useState<ShareStatus | null>(null);
  const [sharedLoaded, setSharedLoaded] = useState(false);
  const [adminerAvailable, setAdminerAvailable] = useState<boolean | null>(null);
  const [updateModalOpen, setUpdateModalOpen] = useState(false);
  const [updateModalApplying, setUpdateModalApplying] = useState(false);
  const [droppedPaths, setDroppedPaths] = useState<string[]>([]);
  const [droppedSQLPath, setDroppedSQLPath] = useState<string | null>(null);
  const [droppedZipPath, setDroppedZipPath] = useState<string | null>(null);
  const [coldStartMs, setColdStartMs] = useState<number | null>(null);
  const [diagnosticsReport, setDiagnosticsReport] = useState<DiagnosticReport | null>(null);
  const [diagnosticsScanning, setDiagnosticsScanning] = useState(false);
  const [diagnosticsError, setDiagnosticsError] = useState<string | null>(null);
  const [windowVisible, setWindowVisible] = useState(true);
  const [docHidden, setDocHidden] = useState(() =>
    typeof document !== "undefined" ? document.hidden : false
  );
  const [appearance, setAppearance] = useState<AppearanceSettings>(DEFAULT_APPEARANCE_SETTINGS);
  const bgLayerRef = useRef<BackgroundLayerHandle | null>(null);
  const toastRef = useRef<ToastHostHandle | null>(null);
  const coldStartRecordedRef = useRef(false);
  const dashboardInFlightRef = useRef(false);
  const lastDashboardJsonRef = useRef("");
  const lastShareJsonRef = useRef("");
  const sharedInFlightRef = useRef<Promise<void> | null>(null);
  const sharedLoadedRef = useRef(false);
  const diagnosticsInFlightRef = useRef<Promise<void> | null>(null);
  const diagnosticsBgRanRef = useRef(false);
  const wasInactiveRef = useRef(false);

  const isWindowActive = windowVisible && !docHidden;

  const notify = useCallback((tone: ToastTone, message: string) => {
    toastRef.current?.show(tone, message);
  }, []);

  const applyShareStatus = useCallback((next: ShareStatus | null | undefined) => {
    if (!next) {
      return;
    }
    const serialized = JSON.stringify(next);
    if (serialized === lastShareJsonRef.current) {
      return;
    }
    lastShareJsonRef.current = serialized;
    setShareStatus(next);
  }, []);

  const runDiagnosticsScan = useCallback(
    async (silent = false) => {
      if (diagnosticsInFlightRef.current) {
        return diagnosticsInFlightRef.current;
      }
      setDiagnosticsScanning(true);
      setDiagnosticsError(null);
      const task = (async () => {
        try {
          const report = await runDiagnostics();
          setDiagnosticsReport(report);
        } catch (err) {
          const msg = formatError(err);
          setDiagnosticsError(msg);
          if (!silent) {
            notify("err", msg);
          }
        } finally {
          setDiagnosticsScanning(false);
          diagnosticsInFlightRef.current = null;
        }
      })();
      diagnosticsInFlightRef.current = task;
      return task;
    },
    [notify]
  );

  const refreshSharedState = useCallback(async () => {
    if (sharedInFlightRef.current) {
      return sharedInFlightRef.current;
    }
    const task = (async () => {
      const [projectsRes, sslRes, shareRes] = await Promise.allSettled([
        havenampApi.ListProjects(),
        havenampApi.GetSSLStatus(),
        havenampApi.GetShareStatus(),
      ]);
      if (projectsRes.status === "fulfilled") {
        setProjects(Array.isArray(projectsRes.value) ? projectsRes.value : []);
      }
      if (sslRes.status === "fulfilled") {
        setSslStatus(sslRes.value);
      }
      if (shareRes.status === "fulfilled") {
        applyShareStatus(shareRes.value);
      }
      sharedLoadedRef.current = true;
      setSharedLoaded(true);
    })().finally(() => {
      sharedInFlightRef.current = null;
    });
    sharedInFlightRef.current = task;
    return task;
  }, [applyShareStatus]);

  useEffect(() => {
    void getAppearanceSettings()
      .then((loaded) => setAppearance(normalizeAppearanceSettings(loaded)))
      .catch(() => {});
  }, []);

  useEffect(() => {
    const onVisChange = () => setDocHidden(document.hidden);
    document.addEventListener("visibilitychange", onVisChange);
    const unsubVis = subscribeWailsEvent<WindowVisibilityEvent>(
      "havenamp:window-visibility",
      (payload) => {
        if (typeof payload?.visible === "boolean") {
          setWindowVisible(payload.visible);
        }
      }
    );
    const unsubShare = subscribeWailsEvent<ShareStatus>("share:updated", (payload) => {
      applyShareStatus(payload);
    });
    return () => {
      document.removeEventListener("visibilitychange", onVisChange);
      unsubVis();
      unsubShare();
    };
  }, [applyShareStatus]);

  // Tunda pemuatan state sekunder sesudah dashboard frame pertama tampil agar cold-start hanya 1 IPC.
  useEffect(() => {
    if (!dashboard || sharedLoadedRef.current) {
      return;
    }
    if (page === "projects") {
      void refreshSharedState();
      return;
    }
    const timer = window.setTimeout(() => {
      void refreshSharedState();
    }, 120);
    return () => window.clearTimeout(timer);
  }, [dashboard, page, refreshSharedState]);

  // Tunda pemindaian diagnostik latar via requestIdleCallback (fallback 2000ms) agar bebas kontensi startup.
  useEffect(() => {
    if (!dashboard || diagnosticsBgRanRef.current) {
      return;
    }
    let cancelled = false;
    const trigger = () => {
      if (cancelled || diagnosticsBgRanRef.current) {
        return;
      }
      diagnosticsBgRanRef.current = true;
      void runDiagnosticsScan(true);
    };

    const hasIdleCallback = typeof window.requestIdleCallback === "function";
    let idleId: number | null = null;
    const timer = window.setTimeout(
      () => {
        if (cancelled) {
          return;
        }
        if (hasIdleCallback) {
          idleId = window.requestIdleCallback(trigger, { timeout: 2000 });
        } else {
          trigger();
        }
      },
      hasIdleCallback ? 600 : 2000
    );

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      if (idleId !== null && typeof window.cancelIdleCallback === "function") {
        window.cancelIdleCallback(idleId);
      }
    };
  }, [dashboard, runDiagnosticsScan]);

  useEffect(() => {
    if (!isWindowActive) {
      wasInactiveRef.current = true;
      return;
    }
    if (!wasInactiveRef.current || !sharedLoadedRef.current) {
      return;
    }
    wasInactiveRef.current = false;
    void havenampApi
      .GetShareStatus()
      .then((next) => applyShareStatus(next))
      .catch(() => {});
  }, [applyShareStatus, isWindowActive]);

  const refreshDashboard = useCallback(
    async (skipIfBusy = false) => {
      if (skipIfBusy && dashboardInFlightRef.current) {
        return;
      }
      dashboardInFlightRef.current = true;
      try {
        const state = await havenampApi.GetDashboardState();
        if (!coldStartRecordedRef.current) {
          coldStartRecordedRef.current = true;
          setColdStartMs(Math.max(1, Math.round(performance.now())));
        }
        const serialized = JSON.stringify(state);
        if (serialized !== lastDashboardJsonRef.current) {
          lastDashboardJsonRef.current = serialized;
          setDashboard(state);
        }
      } catch (err) {
        notify("err", formatError(err));
      } finally {
        dashboardInFlightRef.current = false;
      }
    },
    [notify]
  );

  useEffect(() => {
    if (!isWindowActive) {
      return;
    }
    void refreshDashboard();
    const timer = window.setInterval(() => {
      if (document.hidden || !isWindowActive) {
        return;
      }
      void refreshDashboard(true);
    }, 4000);
    return () => window.clearInterval(timer);
  }, [isWindowActive, refreshDashboard]);

  // Arahkan file .zip ke Modul & Versi, .sql / .sql.gz ke Database, dan folder ke Proyek.
  useEffect(() => {
    return subscribeWailsEvent<string[]>("havenamp:file-drop", (paths) => {
      if (!Array.isArray(paths) || paths.length === 0) {
        return;
      }
      const firstPath = paths[0];
      const lower = firstPath.toLowerCase();
      if (lower.endsWith(".zip") || (lower.endsWith(".php") && lower.includes("adminer"))) {
        setPage("settings");
        setDroppedZipPath(firstPath);
        return;
      }
      if (isSupportedSQLDumpPath(firstPath)) {
        setPage("database");
        setDroppedSQLPath(firstPath);
        return;
      }
      setPage("projects");
      setDroppedPaths(paths);
    });
  }, []);

  useEffect(() => {
    return subscribeWailsEvent<TrayNoticeEvent>("havenamp:state-changed", (payload) => {
      void refreshDashboard();
      if (payload?.message) {
        notify(payload.tone ?? "ok", payload.message);
      }
    });
  }, [notify, refreshDashboard]);

  const consumeDrop = useCallback(() => {
    setDroppedPaths([]);
  }, []);

  const consumeSQLDrop = useCallback(() => {
    setDroppedSQLPath(null);
  }, []);

  const consumeZipDrop = useCallback(() => {
    setDroppedZipPath(null);
  }, []);

  const handleToggleMinimizeToTray = useCallback(
    async (enabled: boolean) => {
      try {
        await havenampApi.SetMinimizeToTray(enabled);
        await refreshDashboard();
        notify(
          "ok",
          enabled
            ? "Tombol tutup akan menyembunyikan HavenAMP ke System Tray."
            : "Tombol tutup akan langsung menghentikan aplikasi."
        );
      } catch (err) {
        notify("err", formatError(err));
      }
    },
    [notify, refreshDashboard]
  );

  const handleQuitApp = useCallback(() => {
    havenampApi.QuitApp().catch((err) => notify("err", formatError(err)));
  }, [notify]);

  const handleOpenUpdater = useCallback(() => {
    setUpdateModalOpen(true);
  }, []);
  const handleCloseUpdater = useCallback(() => setUpdateModalOpen(false), []);
  const handleManualDiagnosticsScan = useCallback(() => {
    return runDiagnosticsScan(false);
  }, [runDiagnosticsScan]);
  const handleNavigateProjects = useCallback(() => setPage("projects"), []);
  const releaseBackgroundVideo = useCallback(() => {
    bgLayerRef.current?.releaseMedia();
  }, []);

  const currentAppVersion = dashboard?.appVersion || "";
  const memoryProfile = dashboard?.config.memoryProfile === "low" ? "low" : "balanced";
  const hasDashboard = dashboard !== null;
  const isReady = dashboard?.ready ?? false;
  const runningServiceCount = dashboard?.services.filter((s) => s.running).length ?? 0;
  const totalServiceCount = dashboard?.services.length ?? 3;
  const missingBinaryCount = dashboard?.missingBinaries.length ?? 0;
  const projectCount = dashboard?.projectCount ?? 0;
  const minimizeToTray = dashboard?.config.minimizeToTray ?? true;
  const activePhpVersion = dashboard?.config.activePhpVersion ?? "";
  const mysqlSvc = dashboard?.services.find((s) => s.id === "mysql");
  const mysqlRamText =
    mysqlSvc?.running && mysqlSvc.memoryMB > 0 ? `${mysqlSvc.memoryMB.toFixed(1)} MB` : "-";
  const customBgActive = isCustomBackgroundActive(appearance);
  const appearanceCssVars = useMemo(
    () => buildAppearanceCssVars(appearance) as CSSProperties,
    [appearance]
  );

  return (
    <div
      className={`app-shell ${customBgActive ? "has-custom-bg" : ""}`}
      style={appearanceCssVars}
    >
      <BackgroundLayer
        ref={bgLayerRef}
        settings={appearance}
        windowActive={isWindowActive}
        memoryProfile={memoryProfile}
      />
      <Sidebar
        activePage={page}
        onSelect={setPage}
        hasDashboard={hasDashboard}
        ready={isReady}
        runningServiceCount={runningServiceCount}
        totalServiceCount={totalServiceCount}
        missingBinaryCount={missingBinaryCount}
        projectCount={projectCount}
        minimizeToTray={minimizeToTray}
        activePhpVersion={activePhpVersion}
        mysqlRamText={mysqlRamText}
        diagnosticStatus={diagnosticsReport?.overallStatus ?? null}
        appVersion={currentAppVersion}
        coldStartMs={coldStartMs}
        onToggleMinimizeToTray={handleToggleMinimizeToTray}
        onOpenUpdater={handleOpenUpdater}
        onQuitApp={handleQuitApp}
      />

      <main className="main-area">
        <div className="content-scroll">
          {page === "home" ? (
            <HomeView
              dashboard={dashboard}
              projects={projects}
              sslStatus={sslStatus}
              shareStatus={shareStatus}
              onRefresh={refreshDashboard}
              onRefreshShared={refreshSharedState}
              onNotify={notify}
              onNavigate={setPage}
            />
          ) : (
            <Suspense
              fallback={
                <div className="page">
                  <div className="empty-state">Loading view...</div>
                </div>
              }
            >
              {page === "projects" && (
                <ProjectsView
                  windowVisible={isWindowActive}
                  projects={projects}
                  sslStatus={sslStatus}
                  shareStatus={shareStatus}
                  sharedLoaded={sharedLoaded}
                  onProjectsChange={setProjects}
                  onSslStatusChange={setSslStatus}
                  onShareStatusChange={applyShareStatus}
                  onRefreshShared={refreshSharedState}
                  droppedPaths={droppedPaths}
                  onConsumeDrop={consumeDrop}
                  onRefreshDashboard={refreshDashboard}
                  onNotify={notify}
                />
              )}
              {page === "database" && (
                <DatabaseView
                  windowVisible={isWindowActive}
                  droppedSQLPath={droppedSQLPath}
                  onConsumeSQLDrop={consumeSQLDrop}
                  onRefreshDashboard={refreshDashboard}
                  onAdminerStatusChange={setAdminerAvailable}
                  onNotify={notify}
                />
              )}
              {page === "mailpit" && (
                <MailpitView
                  activeNav={page}
                  windowVisible={isWindowActive}
                  onRefreshDashboard={refreshDashboard}
                  onNotify={notify}
                />
              )}
              {page === "devices" && (
                <DevicesView
                  windowVisible={isWindowActive}
                  onNotify={notify}
                  onRefreshDashboard={refreshDashboard}
                />
              )}
              {page === "logs" && (
                <LogsPortsView onNotify={notify} windowVisible={isWindowActive} />
              )}
              {page === "diagnostics" && (
                <DiagnosticsView
                  report={diagnosticsReport}
                  scanning={diagnosticsScanning}
                  scanError={diagnosticsError}
                  onScan={handleManualDiagnosticsScan}
                  onReportChange={setDiagnosticsReport}
                  onRefreshDashboard={refreshDashboard}
                  onNotify={notify}
                />
              )}
              {page === "settings" && (
                <SettingsView
                  runtimeRoot={dashboard?.runtimeRoot ?? ""}
                  appVersion={currentAppVersion}
                  httpPort={dashboard?.config.ports.http ?? 80}
                  adminerAvailable={adminerAvailable}
                  onAdminerStatusChange={setAdminerAvailable}
                  onSslStatusChange={setSslStatus}
                  droppedZipPath={droppedZipPath}
                  onConsumeZipDrop={consumeZipDrop}
                  onRefreshDashboard={refreshDashboard}
                  onOpenUpdater={handleOpenUpdater}
                  onNavigateProjects={handleNavigateProjects}
                  appearance={appearance}
                  onAppearanceChange={setAppearance}
                  onReleaseBackgroundVideo={releaseBackgroundVideo}
                  onNotify={notify}
                />
              )}
            </Suspense>
          )}
        </div>
      </main>

      {(updateModalOpen || updateModalApplying) && (
        <Suspense fallback={null}>
          <UpdateModal
            open={updateModalOpen}
            currentVersion={currentAppVersion}
            onClose={handleCloseUpdater}
            onApplyingChange={setUpdateModalApplying}
            onUpdated={refreshDashboard}
            onNotify={notify}
          />
        </Suspense>
      )}

      <ToastHost ref={toastRef} />
    </div>
  );
}