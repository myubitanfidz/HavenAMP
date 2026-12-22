import {
  Suspense,
  lazy,
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { LANStatusBar } from "../components/LANStatusBar";
import { ProjectCard } from "../components/ProjectCard";
import { useProjectOutputDrawers } from "../components/ProjectOutputDrawer";
import {
  ShareTunnelBar,
  computeShareProviderReadiness,
} from "../components/ShareTunnelBar";
import {
  countActiveLANProjects,
  countStaleLANProjects,
} from "../lib/lanAccessHelpers";
import { useProjectMobileActions } from "../lib/useProjectMobileActions";
import {
  formatError,
  getLANNetworkState,
  getPHPVersions,
  havenampApi,
  openProjectTerminal,
  setDomainPHPVersion,
  setLANFirewallAccess,
  syncAllLANProjectIPs,
  syncProjectFullEnv,
  toggleProjectDevServer,
  toggleProjectLANAccess,
  toggleProjectQueueWorker,
  updateProjectProxyPort,
} from "../lib/wailsBridge";
import "../styles/projects.css";
import type {
  ActionResult,
  CreateProjectResult,
  LANNetworkState,
  Project,
  ProjectSyncResult,
  SSLStatus,
  ShareStatus,
  TunnelInfo,
} from "../types/havenamp";
import type { PHPVersionsOverview } from "../types/runtimeControl";

const NewProjectModal = lazy(() =>
  import("../components/NewProjectModal").then((m) => ({ default: m.NewProjectModal }))
);
const MobileApkModal = lazy(() =>
  import("../components/MobileApkModal").then((m) => ({ default: m.MobileApkModal }))
);
const AppLogcatModal = lazy(() =>
  import("../components/AppLogcatModal").then((m) => ({ default: m.AppLogcatModal }))
);

function getCardBusyAction(busyKey: string | null, projectId: string): string | null {
  if (!busyKey) {
    return null;
  }
  const suffix = `-${projectId}`;
  if (!busyKey.endsWith(suffix)) {
    return null;
  }
  return busyKey.slice(0, -suffix.length);
}

interface ProjectsViewProps {
  windowVisible?: boolean;
  projects: Project[];
  sslStatus: SSLStatus | null;
  shareStatus: ShareStatus | null;
  sharedLoaded: boolean;
  onProjectsChange: (projects: Project[]) => void;
  onSslStatusChange: (status: SSLStatus | null) => void;
  onShareStatusChange: (status: ShareStatus) => void;
  onRefreshShared: () => Promise<void>;
  droppedPaths: string[];
  onConsumeDrop: () => void;
  onRefreshDashboard: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const ProjectsView = memo(function ProjectsView({
  windowVisible = true,
  projects,
  sslStatus,
  shareStatus,
  sharedLoaded,
  onProjectsChange,
  onSslStatusChange,
  onShareStatusChange,
  onRefreshShared,
  droppedPaths,
  onConsumeDrop,
  onRefreshDashboard,
  onNotify,
}: ProjectsViewProps) {
  const [newModalOpen, setNewModalOpen] = useState(false);
  const [newModalCreating, setNewModalCreating] = useState(false);
  const [customDomain, setCustomDomain] = useState("");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [phpOverview, setPhpOverview] = useState<PHPVersionsOverview | null>(null);
  const [lanState, setLanState] = useState<LANNetworkState | null>(null);
  const [nginxPorts, setNginxPorts] = useState<{ http: number; https: number }>({
    http: 80,
    https: 443,
  });

  const mountedRef = useRef(true);
  const projectsRef = useRef(projects);
  projectsRef.current = projects;
  const isBusyRef = useRef(false);
  const lanLoadSeqRef = useRef(0);
  const projectsLoadSeqRef = useRef(0);
  const isBusy = busyKey !== null;
  isBusyRef.current = isBusy;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    void havenampApi
      .GetSettings()
      .then((cfg) => {
        if (cancelled || !cfg?.ports) {
          return;
        }
        setNginxPorts({
          http: cfg.ports.http > 0 ? cfg.ports.http : 80,
          https: cfg.ports.https > 0 ? cfg.ports.https : 443,
        });
      })
      .catch(() => {
        // Fallback to standard Nginx ports 80/443 when settings IPC is unavailable.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const projectsMobileKey = useMemo(
    () => projects.map((p) => `${p.id}:${p.rootPath}`).join("|"),
    [projects]
  );

  const projectsProxyKey = useMemo(
    () =>
      projects
        .map((p) => `${p.id}:${p.type ?? ""}:${p.rootPath}:${p.proxyPort ?? 0}`)
        .join("|"),
    [projects]
  );

  const {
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
  } = useProjectOutputDrawers({
    windowVisible,
    projectsProxyKey,
    onNotify,
  });

  const loadPHPOverview = useCallback(async () => {
    try {
      setPhpOverview(await getPHPVersions());
    } catch {
      // Non-fatal if PHP discovery is unavailable.
    }
  }, []);

  const loadLANState = useCallback(async () => {
    const seq = ++lanLoadSeqRef.current;
    try {
      const next = await getLANNetworkState();
      if (mountedRef.current && seq === lanLoadSeqRef.current) {
        setLanState(next);
      }
    } catch {
      // Non-fatal when LAN network bridge is unavailable.
    }
  }, []);

  const refreshProjectsAndLANState = useCallback(async (): Promise<string | null> => {
    const seq = ++projectsLoadSeqRef.current;
    const [listResult] = await Promise.all([
      havenampApi
        .ListProjects()
        .then((refreshed) => ({ ok: true as const, projects: refreshed }))
        .catch((err) => ({ ok: false as const, error: formatError(err) })),
      loadLANState(),
    ]);
    if (!listResult.ok) {
      return listResult.error;
    }
    if (mountedRef.current && seq === projectsLoadSeqRef.current) {
      onProjectsChange(listResult.projects);
    }
    return null;
  }, [loadLANState, onProjectsChange]);

  const {
    mobileInfos,
    apkModal,
    setApkModal,
    logcatTarget,
    setLogcatTarget,
    loadMobileInfos,
    handleRunOnDevice,
    handleOpenLogcat,
    handleCancelMobileBuild,
    activeTargetSerial,
    defaultRunOnDeviceLabel,
  } = useProjectMobileActions({
    projectsMobileKey,
    isBusyRef,
    mountedRef,
    setBusyKey,
    onNotify,
  });

  useEffect(() => {
    void loadPHPOverview();
    void loadLANState();
  }, [loadLANState, loadPHPOverview]);

  useEffect(() => {
    if (!sharedLoaded) {
      void onRefreshShared();
    }
  }, [onRefreshShared, sharedLoaded]);

  const tunnelByProject = useMemo(() => {
    const map = new Map<string, TunnelInfo>();
    for (const t of shareStatus?.tunnels ?? []) {
      map.set(t.projectId, t);
    }
    return map;
  }, [shareStatus]);

  const registerFolder = useCallback(
    async (folderPath: string, domainOverride: string) => {
      setBusyKey("add-project");
      try {
        const res = await havenampApi.AddProject(folderPath, domainOverride);
        onProjectsChange(res.projects);
        setCustomDomain("");
        await onRefreshDashboard();

        if (res.warning) {
          onNotify("warn", `Proyek ${res.project?.domain ?? ""} ditambahkan. ${res.warning}`);
        } else {
          onNotify("ok", `Proyek ${res.project?.domain ?? ""} siap diakses.`);
        }
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [onNotify, onProjectsChange, onRefreshDashboard]
  );

  useEffect(() => {
    if (droppedPaths.length === 0) {
      return;
    }
    const targetPath = droppedPaths[0];
    onConsumeDrop();
    void registerFolder(targetPath, "");
  }, [droppedPaths, onConsumeDrop, registerFolder]);

  const handlePickAndAdd = async () => {
    try {
      const folder = await havenampApi.PickFolderDialog("Pilih Folder Proyek Web");
      if (!folder) {
        return;
      }
      await registerFolder(folder, customDomain.trim());
    } catch (err) {
      onNotify("err", formatError(err));
    }
  };

  const handleTrustRootCA = async () => {
    setBusyKey("trust-ca");
    try {
      const next = await havenampApi.TrustLocalRootCA();
      onSslStatusChange(next);
      if (next.rootTrusted) {
        onNotify("ok", "Root CA lokal HavenAMP berhasil dipasang ke Windows Trusted Root Store.");
      } else {
        onNotify("warn", "Root CA tercetak, tetapi belum terdeteksi di Windows Root Store.");
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const { selectedProvider, selectedProviderReady, shareDisabledReason } = useMemo(
    () => computeShareProviderReadiness(shareStatus),
    [shareStatus]
  );

  const activeLANCount = useMemo(() => countActiveLANProjects(projects), [projects]);

  const handleToggleShare = useCallback(
    async (project: Project) => {
      const activeTunnel = tunnelByProject.get(project.id);
      setBusyKey(`share-${project.id}`);
      try {
        if (activeTunnel) {
          await havenampApi.StopProjectShare(project.id);
          onNotify("ok", `Share publik untuk ${project.domain} dihentikan.`);
        } else {
          const tunnel = await havenampApi.StartProjectShareWithProvider(
            project.id,
            selectedProvider
          );
          onNotify("ok", `Proyek ${project.domain} aktif di ${tunnel.publicUrl}`);
        }
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [onNotify, selectedProvider, tunnelByProject]
  );

  const handleSyncFullEnv = useCallback(
    async (project: Project) => {
      setBusyKey(`full-env-${project.id}`);
      try {
        const res = await syncProjectFullEnv(project.id);
        const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
        onNotify(tone, res.message);
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [onNotify]
  );

  const handleOpenProjectTerminal = useCallback(
    async (project: Project) => {
      setBusyKey(`terminal-${project.id}`);
      try {
        const res = await openProjectTerminal(project.id);
        const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
        onNotify(tone, res.message);
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [onNotify]
  );

  const handleToggleQueueWorker = useCallback(
    async (project: Project, enabled: boolean) => {
      setBusyKey(`queue-${project.id}`);
      try {
        const res = await toggleProjectQueueWorker(project.id, enabled);
        await loadQueueStatuses();
        const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
        onNotify(tone, res.message);
      } catch (err) {
        await loadQueueStatuses();
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [loadQueueStatuses, onNotify]
  );

  const handleToggleDevServer = useCallback(
    async (project: Project, enabled: boolean) => {
      if (isBusyRef.current) {
        return;
      }
      setBusyKey(`devserver-${project.id}`);
      try {
        const res = await toggleProjectDevServer(project.id, enabled);
        await loadDevServerStatuses();
        if (!mountedRef.current) {
          return;
        }
        const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
        onNotify(tone, res.message);
      } catch (err) {
        await loadDevServerStatuses();
        if (!mountedRef.current) {
          return;
        }
        onNotify("err", formatError(err));
      } finally {
        if (mountedRef.current) {
          setBusyKey(null);
        }
      }
    },
    [loadDevServerStatuses, onNotify]
  );

  const handleCopyURL = useCallback(
    async (url: string) => {
      try {
        await navigator.clipboard.writeText(url);
        onNotify("ok", `URL disalin: ${url}`);
      } catch {
        onNotify("warn", `Salin manual URL berikut: ${url}`);
      }
    },
    [onNotify]
  );

  const handleToggleSSL = useCallback(
    async (project: Project) => {
      setBusyKey(`ssl-${project.id}`);
      try {
        const nextEnabled = !project.sslEnabled;
        const res = await havenampApi.ToggleProjectSSL(project.id, nextEnabled);
        onProjectsChange(res.projects);
        const updatedSSL = await havenampApi.GetSSLStatus();
        onSslStatusChange(updatedSSL);
        if (project.lanAccess || activeLANCount > 0) {
          await loadLANState();
        }
        if (res.warning) {
          onNotify("warn", res.warning);
        } else {
          onNotify(
            "ok",
            nextEnabled
              ? `HTTPS aktif untuk https://${project.domain}`
              : `HTTPS dinonaktifkan untuk http://${project.domain}`
          );
        }
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [activeLANCount, loadLANState, onNotify, onProjectsChange, onSslStatusChange]
  );

  const handleRelocate = useCallback(
    async (project: Project) => {
      setBusyKey(`relocate-${project.id}`);
      try {
        const newFolder = await havenampApi.PickFolderDialog(`Pindahkan Lokasi ${project.domain}`);
        if (!newFolder) {
          return;
        }
        const res = await havenampApi.RelocateProject(project.id, newFolder);
        onProjectsChange(res.projects);
        await loadQueueStatuses();
        onNotify(
          res.warning ? "warn" : "ok",
          res.warning || `Lokasi folder ${project.domain} diperbarui.`
        );
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [loadQueueStatuses, onNotify, onProjectsChange]
  );

  const handleRemove = useCallback(
    async (project: Project) => {
      setBusyKey(`remove-${project.id}`);
      try {
        const res = await havenampApi.RemoveProject(project.id);
        onProjectsChange(res.projects);
        closeProjectOutputDrawers(project.id);
        await loadQueueStatuses();
        if (project.lanAccess || activeLANCount > 0) {
          await loadLANState();
        }
        await onRefreshDashboard();
        onNotify(
          res.warning ? "warn" : "ok",
          res.warning || `Proyek ${project.domain} dihapus dari daftar.`
        );
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [
      activeLANCount,
      closeProjectOutputDrawers,
      loadLANState,
      loadQueueStatuses,
      onNotify,
      onProjectsChange,
      onRefreshDashboard,
    ]
  );

  const handleSyncHosts = async () => {
    setBusyKey("sync-hosts");
    try {
      const res = await havenampApi.SyncAllVHostsAndHosts();
      onProjectsChange(res.projects);
      await loadPHPOverview();
      if (res.warning) {
        onNotify("warn", res.warning);
      } else {
        onNotify("ok", "Seluruh vhost Nginx dan file hosts Windows berhasil disinkronkan.");
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleSaveProxyPort = useCallback(
    async (project: Project, port: number): Promise<string | null> => {
      if (isBusyRef.current) {
        return null;
      }
      setBusyKey(`proxy-port-${project.id}`);
      try {
        const res = await updateProjectProxyPort(project.id, port);
        if (!mountedRef.current) {
          return null;
        }
        const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
        onNotify(tone, res.message);
        if (res.success) {
          onProjectsChange(
            projectsRef.current.map((p) => (p.id === project.id ? { ...p, proxyPort: port } : p))
          );
          try {
            const refreshed = await havenampApi.ListProjects();
            if (mountedRef.current) {
              onProjectsChange(refreshed);
            }
          } catch (refreshErr) {
            if (mountedRef.current) {
              onNotify(
                "warn",
                `Port diperbarui, tetapi gagal memuat ulang daftar proyek: ${formatError(refreshErr)}`
              );
            }
          }
          return null;
        }
        return res.message;
      } catch (err) {
        if (!mountedRef.current) {
          return null;
        }
        const msg = formatError(err);
        onNotify("err", msg);
        return msg;
      } finally {
        if (mountedRef.current) {
          setBusyKey(null);
        }
      }
    },
    [onNotify, onProjectsChange]
  );

  const handleChangeProjectPHPVersion = useCallback(
    async (project: Project, nextVersionId: string) => {
      setBusyKey(`php-${project.id}`);
      try {
        const res = await setDomainPHPVersion(project.id, nextVersionId);
        onProjectsChange(res.projects);
        setPhpOverview(res.overview);
        await loadQueueStatuses();
        await onRefreshDashboard();
        onNotify("ok", res.message);
      } catch (err) {
        onNotify("err", formatError(err));
      } finally {
        setBusyKey(null);
      }
    },
    [loadQueueStatuses, onNotify, onProjectsChange, onRefreshDashboard]
  );

  const runLANAction = useCallback(
    async (key: string, action: () => Promise<ActionResult>) => {
      if (isBusyRef.current) {
        return;
      }
      setBusyKey(key);
      try {
        const res = await action();
        const listError = mountedRef.current ? await refreshProjectsAndLANState() : null;
        if (!mountedRef.current) {
          return;
        }
        const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
        onNotify(tone, res.message);
        if (listError) {
          onNotify("warn", `Gagal memuat ulang daftar proyek: ${listError}`);
        }
      } catch (err) {
        const listError = mountedRef.current ? await refreshProjectsAndLANState() : null;
        if (!mountedRef.current) {
          return;
        }
        onNotify("err", formatError(err));
        if (listError) {
          onNotify("warn", `Gagal memuat ulang daftar proyek: ${listError}`);
        }
      } finally {
        if (mountedRef.current) {
          setBusyKey(null);
        }
      }
    },
    [onNotify, refreshProjectsAndLANState]
  );

  const handleToggleProjectLAN = useCallback(
    (project: Project, enabled: boolean) => {
      void runLANAction(`lan-${project.id}`, () => toggleProjectLANAccess(project.id, enabled));
    },
    [runLANAction]
  );

  const staleLANCount = useMemo(
    () => countStaleLANProjects(projects, lanState?.currentIp),
    [projects, lanState?.currentIp]
  );
  const lanHttpPort = lanState?.httpPort || nginxPorts.http;
  const lanHttpsPort = lanState?.httpsPort || nginxPorts.https;
  const lanCurrentIp = lanState?.currentIp ?? "";

  const rootCATrusted = Boolean(sslStatus?.rootTrusted);
  const showSSLTrustBanner =
    projects.some((p) => p.sslEnabled) && sslStatus !== null && !rootCATrusted;

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Projects</h2>
          <p className="page-desc">
            Cross-drive web project folders with .test vhosts, local HTTPS, and public tunnels.
          </p>
        </div>

        <div className="btn-row">
          <button
            type="button"
            className="btn btn-primary"
            disabled={isBusy}
            onClick={() => setNewModalOpen(true)}
          >
            + Proyek Baru
          </button>
          <button
            type="button"
            className="btn btn-ghost"
            disabled={isBusy}
            onClick={handleSyncHosts}
          >
            Sync Hosts & VHosts
          </button>
          <button
            type="button"
            className="btn btn-ghost"
            disabled={isBusy}
            onClick={handlePickAndAdd}
          >
            Add Project Folder
          </button>
        </div>
      </div>

      {!showSSLTrustBanner && (
        <div className={`notice ${sslStatus?.rootTrusted ? "notice-info" : "notice-warn"}`}>
          <div
            style={{
              display: "flex",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 12,
              flexWrap: "wrap",
            }}
          >
            <div>
              <strong>Auto-SSL CA: </strong>
              {sslStatus?.rootTrusted ? (
                <span>Windows trusts the local Root CA. Local HTTPS certificates are valid.</span>
              ) : (
                <span>
                  Local Root CA is not trusted by Windows yet for{" "}
                  <span className="mono">https://*.test</span>.
                </span>
              )}
            </div>
            {!sslStatus?.rootTrusted && (
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={isBusy}
                onClick={handleTrustRootCA}
              >
                {busyKey === "trust-ca" ? "Installing..." : "Trust Root CA"}
              </button>
            )}
          </div>
        </div>
      )}

      <ShareTunnelBar
        shareStatus={shareStatus}
        isBusy={isBusy}
        busyKey={busyKey}
        onBusyKeyChange={setBusyKey}
        onShareStatusChange={onShareStatusChange}
        onNotify={onNotify}
      />

      <div
        className={`dropzone ${dragging ? "dragging" : ""}`}
        onDragEnter={() => setDragging(true)}
        onDragOver={(e) => {
          e.preventDefault();
          setDragging(true);
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(e) => {
          e.preventDefault();
          setDragging(false);
        }}
      >
        <div style={{ fontWeight: 600, marginBottom: 4 }}>
          Drop a project folder from any drive
        </div>
        <div className="muted" style={{ marginBottom: 12 }}>
          Laravel roots auto-target <span className="mono">/public</span>. Optional custom domain
          before picking a folder:
        </div>
        <input
          type="text"
          className="input-text mono"
          style={{ width: 280 }}
          placeholder="example.test (optional)"
          aria-label="Custom domain (optional)"
          value={customDomain}
          onChange={(e) => setCustomDomain(e.target.value)}
        />
      </div>

      {showSSLTrustBanner && (
        <div className="notice notice-warn" role="alert">
          <div
            style={{
              display: "flex",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 12,
              flexWrap: "wrap",
            }}
          >
            <div>
              <strong>Sertifikat HTTPS Lokal Belum Dipercaya: </strong>
              <span>
                Proyek HTTPS aktif terdeteksi, tetapi Root CA lokal belum terpasang di Windows
                Trusted Root Store.
              </span>
            </div>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={isBusy}
              onClick={handleTrustRootCA}
            >
              {busyKey === "trust-ca"
                ? "Memasang..."
                : "Percayai Sertifikat HTTPS Sekarang"}
            </button>
          </div>
        </div>
      )}

      {activeLANCount > 0 && (
        <LANStatusBar
          lanState={lanState}
          staleLANCount={staleLANCount}
          isBusy={isBusy}
          busyKey={busyKey}
          onSyncIPs={() => void runLANAction("sync-lan-ip", syncAllLANProjectIPs)}
          onToggleFirewall={(enabled) =>
            void runLANAction("lan-firewall", () => setLANFirewallAccess(enabled))
          }
        />
      )}

      <div className="panel">
        <div className="panel-header">
          <span>Registered Projects</span>
          <span className="mono muted tabular">{projects.length}</span>
        </div>

        {projects.length === 0 ? (
          <div className="empty-state">
            No registered projects yet. Drop a folder above or click{" "}
            <strong>Add Project Folder</strong>.
          </div>
        ) : (
          <div className="row-list">
            {projects.map((project) => {
              const devDrawerOpen = Boolean(openOutputDrawers[`${project.id}:devserver`]);
              const queueDrawerOpen = Boolean(openOutputDrawers[`${project.id}:queue`]);
              return (
                <ProjectCard
                  key={project.id}
                  project={project}
                  isBusy={isBusy}
                  cardBusyAction={getCardBusyAction(busyKey, project.id)}
                  activeTunnel={tunnelByProject.get(project.id)}
                  queueStatus={queueStatuses[project.id]}
                  devStatus={devServerStatuses[project.id]}
                  devDrawerOpen={devDrawerOpen}
                  queueDrawerOpen={queueDrawerOpen}
                  refreshingDevOutput={devDrawerOpen && refreshingOutputKind.devserver}
                  refreshingQueueOutput={queueDrawerOpen && refreshingOutputKind.queue}
                  mobileInfo={mobileInfos[project.id]}
                  activeTargetSerial={activeTargetSerial}
                  defaultRunOnDeviceLabel={defaultRunOnDeviceLabel}
                  lanCurrentIp={lanCurrentIp}
                  lanHttpPort={lanHttpPort}
                  lanHttpsPort={lanHttpsPort}
                  nginxHttpPort={nginxPorts.http}
                  nginxHttpsPort={nginxPorts.https}
                  phpOverview={phpOverview}
                  selectedProviderReady={selectedProviderReady}
                  shareDisabledReason={shareDisabledReason}
                  onChangePHPVersion={handleChangeProjectPHPVersion}
                  onSaveProxyPort={handleSaveProxyPort}
                  onRunOnDevice={handleRunOnDevice}
                  onOpenLogcat={handleOpenLogcat}
                  onCancelMobileBuild={handleCancelMobileBuild}
                  onToggleShare={handleToggleShare}
                  onToggleSSL={handleToggleSSL}
                  onToggleLAN={handleToggleProjectLAN}
                  onSyncFullEnv={handleSyncFullEnv}
                  onToggleQueueWorker={handleToggleQueueWorker}
                  onToggleDevServer={handleToggleDevServer}
                  onToggleOutputDrawer={handleToggleOutputDrawer}
                  onCloseOutputDrawer={handleCloseOutputDrawer}
                  onRefreshDevServerOutput={handleRefreshDevServerOutput}
                  onRefreshQueueOutput={handleRefreshQueueOutput}
                  onCopyOutput={handleCopyOutput}
                  onCopyURL={handleCopyURL}
                  onOpenTerminal={handleOpenProjectTerminal}
                  onRelocate={handleRelocate}
                  onRemove={handleRemove}
                  onNotify={onNotify}
                />
              );
            })}
          </div>
        )}
      </div>

      {(newModalOpen || newModalCreating) && (
        <Suspense fallback={null}>
          <NewProjectModal
            open={newModalOpen}
            onClose={() => setNewModalOpen(false)}
            onCreatingChange={setNewModalCreating}
            nginxHttpPort={nginxPorts.http}
            nginxHttpsPort={nginxPorts.https}
            onCreated={async (res: CreateProjectResult) => {
              if (res.projects?.length) {
                onProjectsChange(res.projects);
              } else {
                await onRefreshShared();
              }
              await onRefreshDashboard();
            }}
            onProxyAdded={async (res: ProjectSyncResult) => {
              onProjectsChange(res.projects);
              await onRefreshDashboard();
            }}
            onNotify={onNotify}
          />
        </Suspense>
      )}

      {apkModal && (
        <Suspense fallback={null}>
          <MobileApkModal
            modal={apkModal}
            canBuild={mobileInfos[apkModal.projectId]?.canBuild !== false}
            onUpdate={setApkModal}
            onClose={() => setApkModal(null)}
            onRefreshMobileInfos={loadMobileInfos}
            onNotify={onNotify}
          />
        </Suspense>
      )}

      {logcatTarget && (
        <Suspense fallback={null}>
          <AppLogcatModal
            key={`${logcatTarget.serial}:${logcatTarget.initialAppId ?? ""}`}
            target={logcatTarget}
            windowVisible={windowVisible}
            onClose={() => setLogcatTarget(null)}
            onNotify={onNotify}
          />
        </Suspense>
      )}
    </div>
  );
});
