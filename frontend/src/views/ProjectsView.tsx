import {
  type FormEvent,
  Suspense,
  lazy,
  memo,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import type { AppLogcatTarget } from "../components/AppLogcatModal";
import { LANStatusBar } from "../components/LANStatusBar";
import type { ApkModalState } from "../components/MobileApkModal";
import { CloudflareHelpDetails, ProjectCard } from "../components/ProjectCard";
import {
  formatRunOnDeviceLabel,
  resolveActiveOnlineTarget,
  resolveActiveTargetSerial,
} from "../lib/deviceHelpers";
import {
  countActiveLANProjects,
  countStaleLANProjects,
} from "../lib/lanAccessHelpers";
import { isProxyProject } from "../lib/projectProxyHelpers";
import {
  cancelProjectMobileBuild,
  formatError,
  getLANNetworkState,
  getMobileDevicesState,
  getPHPVersions,
  getProjectDevServerStatuses,
  getProjectMobileInfos,
  getProjectQueueStatuses,
  havenampApi,
  openProjectTerminal,
  runProjectOnDevice,
  setDomainPHPVersion,
  setLANFirewallAccess,
  subscribeWailsEvent,
  syncAllLANProjectIPs,
  syncProjectFullEnv,
  toggleProjectDevServer,
  toggleProjectLANAccess,
  toggleProjectQueueWorker,
  updateProjectProxyPort,
} from "../lib/wailsBridge";
import type {
  ActionResult,
  CreateProjectResult,
  LANNetworkState,
  MobileDevicesState,
  Project,
  ProjectDevServerStatus,
  ProjectMobileInfo,
  ProjectQueueStatus,
  ProjectSyncResult,
  SSLStatus,
  ShareDownloadProgress,
  ShareProvider,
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

function validateNgrokToken(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return "Masukkan authtoken ngrok terlebih dahulu.";
  }
  if (/\s/.test(trimmed)) {
    return "Tempel hanya kode authtoken tanpa spasi atau perintah CLI.";
  }
  return null;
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
  const [downloadProgress, setDownloadProgress] = useState<ShareDownloadProgress | null>(null);
  const [customDomain, setCustomDomain] = useState("");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [ngrokTokenInput, setNgrokTokenInput] = useState("");
  const [showNgrokToken, setShowNgrokToken] = useState(false);
  const [editingNgrokToken, setEditingNgrokToken] = useState(false);
  const [ngrokTokenDirty, setNgrokTokenDirty] = useState(false);
  const [ngrokTokenError, setNgrokTokenError] = useState<string | null>(null);
  const [phpOverview, setPhpOverview] = useState<PHPVersionsOverview | null>(null);
  const [queueStatuses, setQueueStatuses] = useState<Record<string, ProjectQueueStatus>>({});
  const [devServerStatuses, setDevServerStatuses] = useState<
    Record<string, ProjectDevServerStatus>
  >({});
  const [openOutputDrawers, setOpenOutputDrawers] = useState<Record<string, boolean>>({});
  const [refreshingOutputKind, setRefreshingOutputKind] = useState<{
    devserver: boolean;
    queue: boolean;
  }>({ devserver: false, queue: false });
  const [mobileInfos, setMobileInfos] = useState<Record<string, ProjectMobileInfo>>({});
  const [mobileDevicesState, setMobileDevicesState] = useState<MobileDevicesState | null>(null);
  const [lanState, setLanState] = useState<LANNetworkState | null>(null);
  const [apkModal, setApkModal] = useState<ApkModalState | null>(null);
  const [logcatTarget, setLogcatTarget] = useState<AppLogcatTarget | null>(null);
  const [nginxPorts, setNginxPorts] = useState<{ http: number; https: number }>({
    http: 80,
    https: 443,
  });
  const ngrokTokenInputRef = useRef<HTMLInputElement | null>(null);
  const mountedRef = useRef(true);
  const projectsRef = useRef(projects);
  projectsRef.current = projects;
  const isBusyRef = useRef(false);
  const mobileLoadSeqRef = useRef(0);
  const queueLoadSeqRef = useRef(0);
  const queueInFlightCountRef = useRef(0);
  const manualQueueInFlightRef = useRef(0);
  const devServerLoadSeqRef = useRef(0);
  const devServerInFlightCountRef = useRef(0);
  const manualDevServerInFlightRef = useRef(0);
  const lanLoadSeqRef = useRef(0);
  const projectsLoadSeqRef = useRef(0);
  const ngrokTokenId = useId();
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

  const loadPHPOverview = useCallback(async () => {
    try {
      setPhpOverview(await getPHPVersions());
    } catch {
      // Non-fatal if PHP discovery is unavailable.
    }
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

  const handleToggleOutputDrawer = useCallback(
    (projectId: string, kind: "devserver" | "queue") => {
      const key = `${projectId}:${kind}`;
      const opening = !openOutputDrawers[key];
      setOpenOutputDrawers((prev) => {
        if (Boolean(prev[key]) === opening) {
          return prev;
        }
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
    [loadDevServerStatuses, loadQueueStatuses, openOutputDrawers]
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

  const loadMobileInfos = useCallback(async () => {
    const seq = ++mobileLoadSeqRef.current;
    try {
      const infos = await getProjectMobileInfos();
      if (!mountedRef.current || seq !== mobileLoadSeqRef.current) {
        return;
      }
      setMobileInfos(infos);
      const hasMobile = Object.values(infos).some((info) => info?.isMobile);
      if (!hasMobile) {
        setMobileDevicesState(null);
        return;
      }
      try {
        const devicesState = await getMobileDevicesState();
        if (mountedRef.current && seq === mobileLoadSeqRef.current) {
          setMobileDevicesState(devicesState);
        }
      } catch {
        // Non-fatal when ADB or device scan is unavailable.
      }
    } catch {
      // Non-fatal when mobile info bridge is unavailable.
    }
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

  useEffect(() => {
    void loadPHPOverview();
    void loadQueueStatuses();
    void loadLANState();
  }, [loadLANState, loadPHPOverview, loadQueueStatuses]);

  useEffect(() => {
    void loadMobileInfos();
  }, [loadMobileInfos, projectsMobileKey]);

  useEffect(() => {
    void loadDevServerStatuses();
  }, [loadDevServerStatuses, projectsProxyKey]);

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

  useEffect(() => {
    if (!sharedLoaded) {
      void onRefreshShared();
    }
  }, [onRefreshShared, sharedLoaded]);

  useEffect(() => {
    if (
      shareStatus &&
      ((shareStatus.provider === "ngrok" && shareStatus.ngrokInstalled) ||
        (shareStatus.provider !== "ngrok" && shareStatus.cloudflareInstalled) ||
        shareStatus.installed)
    ) {
      setDownloadProgress(null);
    }
  }, [shareStatus]);

  useEffect(() => {
    return subscribeWailsEvent<ShareDownloadProgress>(
      "share:download-progress",
      (progress) => {
        if (!progress) {
          return;
        }
        setDownloadProgress(progress);
      }
    );
  }, []);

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

  const selectedProvider: ShareProvider = shareStatus?.provider ?? "cloudflare";
  const selectedProviderReady =
    selectedProvider === "ngrok"
      ? Boolean(shareStatus?.ngrokInstalled && shareStatus?.ngrokAuthConfigured)
      : Boolean(shareStatus?.cloudflareInstalled);

  const shareDisabledReason =
    selectedProvider === "ngrok"
      ? !shareStatus?.ngrokInstalled && !shareStatus?.ngrokAuthConfigured
        ? "Pasang ngrok.exe dan simpan authtoken terlebih dahulu"
        : !shareStatus?.ngrokInstalled
          ? "Pasang ngrok.exe terlebih dahulu"
          : !shareStatus?.ngrokAuthConfigured
            ? "Simpan authtoken ngrok terlebih dahulu"
            : undefined
      : !shareStatus?.cloudflareInstalled
        ? "Unduh cloudflared.exe terlebih dahulu"
        : undefined;

  const handleSelectProvider = async (nextProvider: ShareProvider) => {
    if (nextProvider === selectedProvider) {
      return;
    }
    setBusyKey("switch-provider");
    handleCancelEditNgrokToken();
    try {
      const next = await havenampApi.SetShareProvider(nextProvider);
      onShareStatusChange(next);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleDownloadCloudflared = async () => {
    setBusyKey("download-cf");
    setDownloadProgress(null);
    try {
      const next = await havenampApi.DownloadCloudflared();
      onShareStatusChange(next);
      onNotify("ok", "cloudflared.exe berhasil diunduh dan siap dipakai untuk Share Publik.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
      setDownloadProgress(null);
    }
  };

  const handleDownloadNgrok = async () => {
    setBusyKey("download-ngrok");
    setDownloadProgress(null);
    try {
      const next = await havenampApi.DownloadNgrok();
      onShareStatusChange(next);
      onNotify("ok", "ngrok.exe berhasil dipasang di runtime/bin/ngrok.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
      setDownloadProgress(null);
    }
  };

  const handleSaveNgrokToken = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const validationErr = validateNgrokToken(ngrokTokenInput);
    if (validationErr) {
      setNgrokTokenError(validationErr);
      ngrokTokenInputRef.current?.focus();
      return;
    }
    setBusyKey("save-ngrok-token");
    try {
      const next = await havenampApi.SaveNgrokAuthToken(ngrokTokenInput.trim());
      onShareStatusChange(next);
      setNgrokTokenInput("");
      setNgrokTokenDirty(false);
      setNgrokTokenError(null);
      setShowNgrokToken(false);
      setEditingNgrokToken(false);
      onNotify("ok", "Authtoken ngrok berhasil disimpan.");
    } catch (err) {
      const msg = formatError(err);
      setNgrokTokenError(msg);
      onNotify("err", msg);
      ngrokTokenInputRef.current?.focus();
    } finally {
      setBusyKey(null);
    }
  };

  const handleCancelEditNgrokToken = () => {
    setEditingNgrokToken(false);
    setNgrokTokenInput("");
    setNgrokTokenDirty(false);
    setNgrokTokenError(null);
    setShowNgrokToken(false);
  };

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

  const handleStopAllShares = async () => {
    setBusyKey("stop-all-shares");
    try {
      await havenampApi.StopAllShares();
      onNotify("ok", "Seluruh tunnel publik aktif telah dihentikan.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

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
        setOpenOutputDrawers((prev) => {
          const devKey = `${project.id}:devserver`;
          const queueKey = `${project.id}:queue`;
          if (!prev[devKey] && !prev[queueKey]) {
            return prev;
          }
          const next = { ...prev };
          delete next[devKey];
          delete next[queueKey];
          return next;
        });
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
    [activeLANCount, loadLANState, loadQueueStatuses, onNotify, onProjectsChange, onRefreshDashboard]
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

  const handleRunOnDevice = useCallback(
    async (project: Project, mobileInfo: ProjectMobileInfo) => {
      if (isBusyRef.current || !mobileInfo.applicationId || mobileInfo.buildStatus?.running) {
        return;
      }
      const target = resolveActiveOnlineTarget(mobileDevicesState);
      const serial = target?.serial ?? "";
      const activeTargetName = target?.name ?? "";

      setBusyKey(`run-mobile-${project.id}`);
      try {
        const res = await runProjectOnDevice(project.id, serial);
        if (!mountedRef.current) {
          return;
        }
        if (res.status === "launched") {
          onNotify("ok", res.message || `Launched ${mobileInfo.applicationId}.`);
        } else if (res.status === "apk_missing") {
          setApkModal({
            projectId: project.id,
            serial: res.serial || serial,
            deviceName:
              res.deviceName || activeTargetName || res.serial || serial || "Target Device",
            applicationId: res.applicationId || mobileInfo.applicationId,
            projectType: res.projectType || mobileInfo.projectType,
            detectedApkPath: res.detectedApkPath || mobileInfo.detectedApkPath,
            busyAction: null,
            canceling: false,
            error: "",
            hint: "",
          });
        } else if (res.status === "device_offline") {
          onNotify("warn", res.message || "Target Android device is offline.");
        } else {
          onNotify("err", res.message || "Failed to launch project on device.");
        }
      } catch (err) {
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
    [mobileDevicesState, onNotify]
  );

  const handleOpenLogcat = useCallback(
    (mobileInfo: ProjectMobileInfo) => {
      if (!mobileInfo.applicationId) {
        return;
      }
      const target = resolveActiveOnlineTarget(mobileDevicesState);
      if (!target) {
        onNotify(
          "warn",
          "Tidak ada perangkat Android online. Hubungkan perangkat di menu Devices terlebih dahulu."
        );
        return;
      }
      setLogcatTarget({
        serial: target.serial,
        deviceName: target.name || target.serial,
        initialAppId: mobileInfo.applicationId,
        autoStart: true,
      });
    },
    [mobileDevicesState, onNotify]
  );

  const handleCancelMobileBuild = useCallback(
    async (project: Project) => {
      if (isBusyRef.current) {
        return;
      }
      setBusyKey(`cancel-mobile-${project.id}`);
      try {
        const res = await cancelProjectMobileBuild(project.id);
        if (!mountedRef.current) {
          return;
        }
        onNotify(
          res.success ? (res.warnings?.length ? "warn" : "ok") : "err",
          res.message ||
            (res.success ? "Build cancellation requested." : "Failed to cancel build.")
        );
        await loadMobileInfos();
      } catch (err) {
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
    [loadMobileInfos, onNotify]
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

  const handleRefreshDevServerOutput = useCallback(() => {
    void loadDevServerStatuses(true);
  }, [loadDevServerStatuses]);

  const handleRefreshQueueOutput = useCallback(() => {
    void loadQueueStatuses(true);
  }, [loadQueueStatuses]);

  const staleLANCount = useMemo(
    () => countStaleLANProjects(projects, lanState?.currentIp),
    [projects, lanState?.currentIp]
  );
  const lanHttpPort = lanState?.httpPort || nginxPorts.http;
  const lanHttpsPort = lanState?.httpsPort || nginxPorts.https;
  const lanCurrentIp = lanState?.currentIp ?? "";

  const activeTargetSerial = resolveActiveTargetSerial(mobileDevicesState);
  const defaultRunOnDeviceLabel = formatRunOnDeviceLabel(mobileDevicesState, false);
  const rootCATrusted = Boolean(sslStatus?.rootTrusted);
  const showSSLTrustBanner = projects.some((p) => p.sslEnabled) && sslStatus !== null && !rootCATrusted;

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

      <div className={`notice share-notice ${selectedProviderReady ? "notice-info" : "notice-warn"}`}>
        <div className="share-notice-head">
          <div className="share-notice-title-group">
            <strong>Public Share Tunnel:</strong>
            <fieldset className="provider-switch" disabled={isBusy}>
              <legend className="sr-only">Pilih provider share publik</legend>
              <label
                className={`provider-option ${selectedProvider === "cloudflare" ? "active" : ""}`}
              >
                <input
                  type="radio"
                  className="sr-only"
                  name="share-provider"
                  value="cloudflare"
                  checked={selectedProvider === "cloudflare"}
                  onChange={() => void handleSelectProvider("cloudflare")}
                />
                <span>Cloudflare (Default)</span>
              </label>
              <label
                className={`provider-option ${selectedProvider === "ngrok" ? "active" : ""}`}
              >
                <input
                  type="radio"
                  className="sr-only"
                  name="share-provider"
                  value="ngrok"
                  checked={selectedProvider === "ngrok"}
                  onChange={() => void handleSelectProvider("ngrok")}
                />
                <span>ngrok</span>
              </label>
            </fieldset>
          </div>

          <div className="btn-row">
            {selectedProvider === "cloudflare" && !shareStatus?.cloudflareInstalled && (
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={isBusy}
                onClick={() => void handleDownloadCloudflared()}
              >
                {busyKey === "download-cf" ? "Downloading..." : "Download cloudflared"}
              </button>
            )}
            {selectedProvider === "ngrok" && !shareStatus?.ngrokInstalled && (
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={isBusy}
                onClick={() => void handleDownloadNgrok()}
              >
                {busyKey === "download-ngrok" ? "Memasang..." : "Install ngrok"}
              </button>
            )}
            {(shareStatus?.activeCount ?? 0) > 0 && (
              <button
                type="button"
                className="btn btn-sm btn-danger-ghost"
                disabled={isBusy}
                onClick={() => void handleStopAllShares()}
              >
                Stop All Tunnels
              </button>
            )}
          </div>
        </div>

        {selectedProvider === "cloudflare" ? (
          <>
            <div className="share-status-line">
              {shareStatus?.cloudflareInstalled ? (
                <span>
                  <span className="mono">cloudflared.exe</span> terpasang (
                  <span className="mono tabular">{shareStatus.activeCount}</span>{" "}
                  {shareStatus.activeCount === 1 ? "active tunnel" : "active tunnels"}).
                </span>
              ) : (
                <span>
                  <span className="mono">cloudflared.exe</span> belum terpasang. Unduh untuk
                  membagikan proyek lokal secara publik tanpa akun.
                </span>
              )}
            </div>

            {(busyKey === "download-cf" ||
              (downloadProgress !== null && downloadProgress.provider !== "ngrok")) && (
              <div className="progress-wrap">
                <div className="progress-meta">
                  <span>Downloading cloudflared.exe</span>
                  <span className="mono tabular">
                    {downloadProgress && downloadProgress.total > 0
                      ? `${downloadProgress.percent}%`
                      : downloadProgress && downloadProgress.downloaded > 0
                        ? `${(downloadProgress.downloaded / (1024 * 1024)).toFixed(1)} MB`
                        : "Connecting..."}
                  </span>
                </div>
                <progress
                  className="progress-bar"
                  aria-label="Downloading cloudflared.exe"
                  max={100}
                  {...(downloadProgress && downloadProgress.total > 0
                    ? { value: downloadProgress.percent }
                    : {})}
                />
              </div>
            )}

            <CloudflareHelpDetails />
          </>
        ) : (
          <>
            <div className="share-status-line">
              {shareStatus?.ngrokInstalled ? (
                <span>
                  <span className="mono">ngrok.exe</span> terpasang di{" "}
                  <span className="mono">runtime/bin/ngrok</span> (
                  <span className="mono tabular">{shareStatus.activeCount}</span>{" "}
                  {shareStatus.activeCount === 1 ? "active tunnel" : "active tunnels"}).
                </span>
              ) : (
                <span>
                  <span className="mono">ngrok.exe</span> belum terpasang di{" "}
                  <span className="mono">runtime/bin/ngrok</span>.
                </span>
              )}
            </div>

            {(busyKey === "download-ngrok" || downloadProgress?.provider === "ngrok") && (
              <div className="progress-wrap">
                <div className="progress-meta">
                  <span>
                    {downloadProgress?.stage === "extracting"
                      ? "Mengekstrak ngrok.exe..."
                      : "Mengunduh ngrok.exe..."}
                  </span>
                  <span className="mono tabular">
                    {downloadProgress?.stage === "extracting"
                      ? "ZIP"
                      : downloadProgress && downloadProgress.total > 0
                        ? `${downloadProgress.percent}% (${(
                            downloadProgress.downloaded /
                            (1024 * 1024)
                          ).toFixed(1)} MB)`
                        : downloadProgress && downloadProgress.downloaded > 0
                          ? `${(downloadProgress.downloaded / (1024 * 1024)).toFixed(1)} MB`
                          : "Menghubungkan..."}
                  </span>
                </div>
                <progress
                  className="progress-bar"
                  aria-label={
                    downloadProgress?.stage === "extracting"
                      ? "Mengekstrak ngrok.exe..."
                      : "Mengunduh ngrok.exe..."
                  }
                  max={100}
                  {...(downloadProgress &&
                  downloadProgress.total > 0 &&
                  downloadProgress.stage !== "extracting"
                    ? { value: downloadProgress.percent }
                    : {})}
                />
              </div>
            )}

            <div className="ngrok-setup-box">
              {!shareStatus?.ngrokAuthConfigured || editingNgrokToken ? (
                <ol className="ngrok-steps">
                  <li className="ngrok-step-item">
                    <div className="ngrok-step-row">
                      <span>
                        <strong>Langkah 1:</strong> Ambil authtoken gratis dari akun ngrok.
                      </span>
                      <button
                        type="button"
                        className="btn btn-xs btn-ghost"
                        onClick={() =>
                          havenampApi
                            .OpenExternalURL(
                              "https://dashboard.ngrok.com/get-started/your-authtoken"
                            )
                            .catch((err) => onNotify("err", formatError(err)))
                        }
                      >
                        Buka Dashboard Authtoken ngrok
                      </button>
                    </div>
                  </li>

                  <li className="ngrok-step-item">
                    <form
                      className="ngrok-token-form"
                      onSubmit={(e) => void handleSaveNgrokToken(e)}
                      noValidate
                    >
                      <label htmlFor={ngrokTokenId} className="ngrok-token-label">
                        <strong>Langkah 2:</strong> Authtoken ngrok
                      </label>
                      <div className="ngrok-token-row">
                        <input
                          ref={ngrokTokenInputRef}
                          id={ngrokTokenId}
                          name="ngrokAuthtoken"
                          type={showNgrokToken ? "text" : "password"}
                          className="input-text mono ngrok-token-input"
                          placeholder="2abc1234_..."
                          value={ngrokTokenInput}
                          autoComplete="off"
                          autoCorrect="off"
                          autoCapitalize="none"
                          spellCheck={false}
                          aria-invalid={ngrokTokenError ? "true" : undefined}
                          aria-describedby={ngrokTokenError ? `${ngrokTokenId}-err` : undefined}
                          onChange={(e) => {
                            setNgrokTokenInput(e.target.value);
                            setNgrokTokenDirty(true);
                            if (ngrokTokenError) {
                              setNgrokTokenError(null);
                            }
                          }}
                          onBlur={() => {
                            if (ngrokTokenDirty) {
                              setNgrokTokenError(validateNgrokToken(ngrokTokenInput));
                            }
                          }}
                        />
                        <button
                          type="button"
                          className="btn btn-xs btn-ghost"
                          aria-pressed={showNgrokToken}
                          onClick={() => setShowNgrokToken((v) => !v)}
                        >
                          {showNgrokToken ? "Sembunyikan" : "Tampilkan"}
                        </button>
                        <button type="submit" className="btn btn-sm btn-primary" disabled={isBusy}>
                          {busyKey === "save-ngrok-token" ? "Menyimpan..." : "Simpan Token"}
                        </button>
                        {shareStatus?.ngrokAuthConfigured && editingNgrokToken && (
                          <button
                            type="button"
                            className="btn btn-sm btn-ghost"
                            disabled={isBusy}
                            onClick={handleCancelEditNgrokToken}
                          >
                            Batal
                          </button>
                        )}
                      </div>
                      {ngrokTokenError && (
                        <div id={`${ngrokTokenId}-err`} className="field-error" role="alert">
                          {ngrokTokenError}
                        </div>
                      )}
                    </form>
                  </li>

                  <li className="ngrok-step-item">
                    <div className="ngrok-step-row">
                      <span>
                        <strong>Langkah 3:</strong> Status kesiapan:{" "}
                        <span
                          className={`pill ${
                            shareStatus?.ngrokInstalled && shareStatus?.ngrokAuthConfigured
                              ? "pill-ok"
                              : "pill-warn"
                          }`}
                        >
                          {shareStatus?.ngrokInstalled && shareStatus?.ngrokAuthConfigured
                            ? "Siap dipakai"
                            : !shareStatus?.ngrokInstalled && !shareStatus?.ngrokAuthConfigured
                              ? "Menunggu instalasi ngrok.exe & authtoken"
                              : !shareStatus?.ngrokInstalled
                                ? "Menunggu instalasi ngrok.exe"
                                : "Menunggu authtoken"}
                        </span>
                      </span>
                    </div>
                  </li>
                </ol>
              ) : (
                <div className="ngrok-ready-row">
                  <div className="ngrok-ready-meta">
                    <span>
                      Authtoken tersimpan (
                      <span className="mono">{shareStatus.ngrokAuthMasked || "••••••••"}</span>)
                    </span>
                    <span
                      className={`pill ${shareStatus.ngrokInstalled ? "pill-ok" : "pill-warn"}`}
                    >
                      {shareStatus.ngrokInstalled
                        ? "Siap dipakai"
                        : "Menunggu instalasi ngrok.exe"}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="btn btn-xs btn-ghost"
                    disabled={isBusy}
                    onClick={() => {
                      setEditingNgrokToken(true);
                      setNgrokTokenError(null);
                    }}
                  >
                    Ubah Token
                  </button>
                </div>
              )}

              <div className="ngrok-free-note muted">
                Catatan plan gratis ngrok: pengunjung pertama akan melihat layar konfirmasi
                &quot;Visit Site&quot; sebelum masuk ke proyek.
              </div>
            </div>
          </>
        )}
      </div>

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