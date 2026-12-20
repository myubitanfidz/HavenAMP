import {
  type FormEvent,
  memo,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { AppLogcatModal, type AppLogcatTarget } from "../components/AppLogcatModal";
import { LANStatusBar } from "../components/LANStatusBar";
import { type ApkModalState, MobileApkModal } from "../components/MobileApkModal";
import { NewProjectModal } from "../components/NewProjectModal";
import { ProjectLANBox } from "../components/ProjectLANBox";
import {
  formatDevServerButtonState,
  formatDevServerErrorSnippet,
  formatDevServerRuntimeLabel,
  formatDevServerStatusBadge,
} from "../lib/devServerHelpers";
import {
  formatMobileProjectTypeLabel,
  formatRunOnDeviceLabel,
  resolveActiveOnlineTarget,
  resolveActiveTargetSerial,
} from "../lib/deviceHelpers";
import {
  buildProjectLANUrl,
  countActiveLANProjects,
  countStaleLANProjects,
  hasProjectLANIPMismatch,
} from "../lib/lanAccessHelpers";
import { isPhpOrLaravelProject } from "../lib/mailpitHelpers";
import { summarizeOutputDrawer } from "../lib/outputPhpExtHelpers";
import {
  PHP_VERSION_GLOBAL,
  formatFastCGIEndpoint,
  formatPHPVersionLabel,
  resolveDomainPHPStatus,
} from "../lib/phpVersionHelpers";
import {
  formatProxyBadge,
  formatProxyUpstream,
  isProxyProject,
  validateProxyPort,
} from "../lib/projectProxyHelpers";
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

function CloudflareHelpDetails() {
  return (
    <details className="tunnel-help">
      <summary className="tunnel-help-summary">? Bantuan &amp; Domain Sendiri</summary>
      <div className="tunnel-help-body">
        <ul className="tunnel-help-list">
          <li>
            <strong>Cloudflare Quick Tunnel (<span className="mono">trycloudflare.com</span>):</strong>{" "}
            Gratis tanpa akun atau token, menghasilkan URL HTTPS sementara yang berubah tiap sesi,
            dan hanya aktif selama laptop menyala serta <span className="mono">HavenAMP</span> + Nginx
            berjalan.
          </li>
          <li>
            <strong>Jika gagal dibuka perangkat lain:</strong> Tunggu 5–15 detik propagasi DNS
            awal, aktifkan <em>Secure DNS</em> (Cloudflare <span className="mono">1.1.1.1</span>{" "}
            atau Google DNS) di browser penerima, atau uji lewat data seluler/tethering; bila
            Wi-Fi memblokir Cloudflare, beralih ke provider <strong>ngrok</strong>.
          </li>
          <li>
            <strong>Pakai domain sendiri (Cloudflare Zero Trust):</strong> Gunakan akun{" "}
            <span className="mono">dash.cloudflare.com</span> paket Free + arahkan nameserver
            domain &rarr; buka{" "}
            <em>Zero Trust &gt; Networks &gt; Tunnels &gt; Create a tunnel</em> &rarr; jalankan{" "}
            <code className="mono">cloudflared tunnel run --token &lt;TOKEN&gt;</code> (atau pasang
            service) &rarr; tambah <em>Public Hostname</em> subdomain ke{" "}
            <span className="mono">HTTP</span> <code className="mono">127.0.0.1:80</code>{" "}
            (sesuaikan port HTTP <span className="mono">HavenAMP</span>), lalu isi{" "}
            <strong>HTTP Host Header</strong> sesuai domain lokal proyek (mis.{" "}
            <code className="mono">proyek.test</code>) di{" "}
            <em>Additional application settings &gt; HTTP Settings</em>.
          </li>
        </ul>
      </div>
    </details>
  );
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

interface ProjectOutputDrawerProps {
  title: string;
  rawOutput?: string;
  fallbackError?: string;
  refreshing: boolean;
  onRefresh: () => void;
  onCopy: (text: string) => void;
  onClose: () => void;
}

function ProjectOutputDrawer({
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
}

interface ProjectsViewProps {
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
  const [newModalMounted, setNewModalMounted] = useState(false);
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
  const [editingProxyId, setEditingProxyId] = useState<string | null>(null);
  const [editingProxyPort, setEditingProxyPort] = useState("");
  const [editingProxyError, setEditingProxyError] = useState<string | null>(null);
  const editingProxyInputRef = useRef<HTMLInputElement | null>(null);
  const focusProxyInputAfterBusyRef = useRef(false);
  const ngrokTokenInputRef = useRef<HTMLInputElement | null>(null);
  const mountedRef = useRef(true);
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

  useEffect(() => {
    if (busyKey === null && focusProxyInputAfterBusyRef.current) {
      focusProxyInputAfterBusyRef.current = false;
      editingProxyInputRef.current?.focus();
    }
  }, [busyKey]);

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

  const closeProxyPortEditor = useCallback(() => {
    setEditingProxyId(null);
    setEditingProxyPort("");
    setEditingProxyError(null);
  }, []);

  const handleToggleProxyPortEditor = useCallback(
    (project: Project) => {
      if (editingProxyId === project.id) {
        closeProxyPortEditor();
        return;
      }
      setEditingProxyId(project.id);
      setEditingProxyPort(
        typeof project.proxyPort === "number" && project.proxyPort > 0
          ? String(project.proxyPort)
          : ""
      );
      setEditingProxyError(null);
      window.requestAnimationFrame(() => {
        editingProxyInputRef.current?.focus();
      });
    },
    [closeProxyPortEditor, editingProxyId]
  );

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
    if (!hasRunningOpenDevDrawer) {
      return;
    }
    const timer = window.setInterval(() => {
      if (!document.hidden && devServerInFlightCountRef.current === 0) {
        void loadDevServerStatuses();
      }
    }, 1500);
    return () => {
      window.clearInterval(timer);
    };
  }, [hasRunningOpenDevDrawer, loadDevServerStatuses]);

  useEffect(() => {
    if (!hasRunningOpenQueueDrawer) {
      return;
    }
    const timer = window.setInterval(() => {
      if (!document.hidden && queueInFlightCountRef.current === 0) {
        void loadQueueStatuses();
      }
    }, 1500);
    return () => {
      window.clearInterval(timer);
    };
  }, [hasRunningOpenQueueDrawer, loadQueueStatuses]);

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

  const handleToggleShare = async (project: Project) => {
    const activeTunnel = tunnelByProject.get(project.id);
    setBusyKey(`share-${project.id}`);
    try {
      if (activeTunnel) {
        await havenampApi.StopProjectShare(project.id);
        onNotify("ok", `Share publik untuk ${project.domain} dihentikan.`);
      } else {
        const tunnel = await havenampApi.StartProjectShareWithProvider(project.id, selectedProvider);
        onNotify("ok", `Proyek ${project.domain} aktif di ${tunnel.publicUrl}`);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleSyncFullEnv = async (project: Project) => {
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
  };

  const handleOpenProjectTerminal = async (project: Project) => {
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
  };

  const handleToggleQueueWorker = async (project: Project, enabled: boolean) => {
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
  };

  const handleToggleDevServer = async (project: Project, enabled: boolean) => {
    if (isBusy) {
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
  };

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

  const handleCopyURL = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url);
      onNotify("ok", `URL disalin: ${url}`);
    } catch {
      onNotify("warn", `Salin manual URL berikut: ${url}`);
    }
  };

  const handleToggleSSL = async (project: Project) => {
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
  };

  const handleRelocate = async (project: Project) => {
    setBusyKey(`relocate-${project.id}`);
    try {
      const newFolder = await havenampApi.PickFolderDialog(`Pindahkan Lokasi ${project.domain}`);
      if (!newFolder) {
        return;
      }
      const res = await havenampApi.RelocateProject(project.id, newFolder);
      onProjectsChange(res.projects);
      if (editingProxyId === project.id) {
        closeProxyPortEditor();
      }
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
  };

  const handleRemove = async (project: Project) => {
    setBusyKey(`remove-${project.id}`);
    try {
      const res = await havenampApi.RemoveProject(project.id);
      onProjectsChange(res.projects);
      if (editingProxyId === project.id) {
        closeProxyPortEditor();
      }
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
  };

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

  const handleSaveProxyPort = async (e: FormEvent<HTMLFormElement>, project: Project) => {
    e.preventDefault();
    if (isBusy) {
      return;
    }
    const validation = validateProxyPort(editingProxyPort, nginxPorts.http, nginxPorts.https);
    if (validation.port === null) {
      setEditingProxyError(validation.error);
      editingProxyInputRef.current?.focus();
      return;
    }
    setBusyKey(`proxy-port-${project.id}`);
    setEditingProxyError(null);
    try {
      const res = await updateProjectProxyPort(project.id, validation.port);
      if (!mountedRef.current) {
        return;
      }
      const tone = res.success ? (res.warnings?.length ? "warn" : "ok") : "err";
      onNotify(tone, res.message);
      if (res.success) {
        onProjectsChange(
          projects.map((p) => (p.id === project.id ? { ...p, proxyPort: validation.port } : p))
        );
        closeProxyPortEditor();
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
      } else {
        setEditingProxyError(res.message);
        focusProxyInputAfterBusyRef.current = true;
      }
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      setEditingProxyError(msg);
      onNotify("err", msg);
      focusProxyInputAfterBusyRef.current = true;
    } finally {
      if (mountedRef.current) {
        setBusyKey(null);
      }
    }
  };

  const handleChangeProjectPHPVersion = async (project: Project, nextVersionId: string) => {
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
  };

  const handleRunOnDevice = async (project: Project, mobileInfo: ProjectMobileInfo) => {
    if (isBusy || !mobileInfo.applicationId || mobileInfo.buildStatus?.running) {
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
          deviceName: res.deviceName || activeTargetName || res.serial || serial || "Target Device",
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
  };

  const handleOpenLogcat = (mobileInfo: ProjectMobileInfo) => {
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
  };

  const handleCancelMobileBuild = async (project: Project) => {
    if (isBusy) {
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
        res.message || (res.success ? "Build cancellation requested." : "Failed to cancel build.")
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
  };

  const runLANAction = async (key: string, action: () => Promise<ActionResult>) => {
    if (isBusy) {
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
  };

  const activeLANCount = useMemo(() => countActiveLANProjects(projects), [projects]);
  const staleLANCount = useMemo(
    () => countStaleLANProjects(projects, lanState?.currentIp),
    [projects, lanState?.currentIp]
  );
  const lanHttpPort = lanState?.httpPort || nginxPorts.http;
  const lanHttpsPort = lanState?.httpsPort || nginxPorts.https;

  const activeTargetSerial = resolveActiveTargetSerial(mobileDevicesState);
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
            onClick={() => {
              setNewModalMounted(true);
              setNewModalOpen(true);
            }}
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
              const isProxy = isProxyProject(project);
              const upstream = formatProxyUpstream(project.proxyPort);
              const editingThisProxy = editingProxyId === project.id;
              const savingProxyPort = busyKey === `proxy-port-${project.id}`;
              const activeTunnel = tunnelByProject.get(project.id);
              const sharingThis = busyKey === `share-${project.id}`;
              const changingPHP = busyKey === `php-${project.id}`;
              const syncingEnv = busyKey === `full-env-${project.id}`;
              const openingTerminal = busyKey === `terminal-${project.id}`;
              const togglingQueue = busyKey === `queue-${project.id}`;
              const queueStatus = queueStatuses[project.id];
              const queueRunning = Boolean(queueStatus?.running);
              const showQueueControl =
                !isProxy &&
                (project.framework === "laravel" ||
                  queueRunning ||
                  Boolean(queueStatus?.lastError || queueStatus?.lastOutput));
              const devStatus = isProxy ? devServerStatuses[project.id] : undefined;
              const devRunning = Boolean(devStatus?.running);
              const showDevOutputControl =
                isProxy &&
                (Boolean(devStatus?.supported) ||
                  devRunning ||
                  Boolean(devStatus?.lastOutput || devStatus?.lastError));
              const devDrawerOpen = Boolean(openOutputDrawers[`${project.id}:devserver`]);
              const queueDrawerOpen = Boolean(openOutputDrawers[`${project.id}:queue`]);
              const togglingDevServer = busyKey === `devserver-${project.id}`;
              const devBadge = isProxy ? formatDevServerStatusBadge(devStatus) : null;
              const devRuntimeLabel = isProxy ? formatDevServerRuntimeLabel(devStatus?.runtime) : "";
              const devPresetLabel =
                [devRuntimeLabel, devStatus?.commandLabel].filter(Boolean).join(" · ") ||
                "Dev Server";
              const devErrorSnippet =
                isProxy && !devRunning ? formatDevServerErrorSnippet(devStatus) : "";
              const mobileInfo = mobileInfos[project.id];
              const mobileTypeLabel = formatMobileProjectTypeLabel(mobileInfo?.projectType);
              const runningMobile = busyKey === `run-mobile-${project.id}`;
              const mobileBuildRunning = Boolean(mobileInfo?.buildStatus?.running);
              const cancelingMobileBuild = busyKey === `cancel-mobile-${project.id}`;
              const mobileBuildStage = mobileInfo?.buildStatus?.stage;
              const mobileBuildLabel =
                mobileBuildStage === "installing"
                  ? "Installing..."
                  : mobileBuildStage === "launching"
                    ? "Launching..."
                    : "Building...";
              const tunnelProvider: ShareProvider = activeTunnel?.provider ?? "cloudflare";
              const isLANActive = Boolean(project.lanAccess);
              const isLANStale = hasProjectLANIPMismatch(project, lanState?.currentIp);
              const togglingLAN = busyKey === `lan-${project.id}`;
              const lanUrl = isLANActive
                ? buildProjectLANUrl(project, lanHttpPort, lanHttpsPort, "")
                : null;
              const phpVersions = phpOverview?.versions ?? [];
              const phpStatus = resolveDomainPHPStatus(project.phpVersion, phpOverview);
              const globalPHPInfo =
                phpVersions.find((v) => v.isGlobal) ??
                phpVersions.find((v) => v.id === phpOverview?.globalVersionId) ??
                phpVersions[0];

              return (
                <div className="row-item project-item" key={project.id}>
                  <div className="project-item-title-row">
                    <span
                      className="mono project-domain"
                      title={`${project.sslEnabled ? "https://" : "http://"}${project.domain}`}
                    >
                      {project.sslEnabled ? "https://" : "http://"}
                      {project.domain}
                    </span>
                    <span className={`pill ${project.sslEnabled ? "pill-ok" : "pill-muted"}`}>
                      {project.sslEnabled ? "HTTPS" : "HTTP"}
                    </span>
                    {isLANActive && (
                      <span
                        className={`pill ${isLANStale ? "pill-warn" : "pill-ok"}`}
                        title={
                          isLANStale
                            ? `IP LAN tersimpan (${project.lanIp || "kosong"}) berbeda dari IP laptop saat ini (${lanState?.currentIp ?? ""}). Klik Sync LAN IP.`
                            : lanUrl
                              ? `Akses LAN aktif di ${lanUrl}`
                              : "Akses LAN aktif"
                        }
                      >
                        <span
                          className={`dot ${isLANStale ? "dot-warn" : "dot-ok"}`}
                          aria-hidden="true"
                        />
                        {isLANStale ? "LAN IP Stale" : "LAN"}
                      </span>
                    )}
                    {isProxy ? (
                      <span
                        className="pill pill-accent mono tabular"
                        title={`Reverse Proxy ke http://${upstream}`}
                      >
                        {formatProxyBadge(project.proxyPort)}
                      </span>
                    ) : (
                      <span className="pill pill-muted">{project.framework}</span>
                    )}
                    {isProxy && (devStatus?.supported || devRunning) && devRunning && devBadge && (
                      <span
                        className={`pill pill-${devBadge.tone} mono tabular`}
                        title={devPresetLabel}
                      >
                        <span className="dot dot-ok" aria-hidden="true" />
                        {devBadge.label}
                      </span>
                    )}
                    {mobileInfo?.isMobile && mobileTypeLabel && (
                      <span className="pill pill-accent">{mobileTypeLabel}</span>
                    )}
                    {mobileInfo?.isMobile && mobileInfo.applicationId && (
                      <span
                        className="pill pill-muted mono project-mobile-appid"
                        title={`Application ID: ${mobileInfo.applicationId}`}
                      >
                        {mobileInfo.applicationId}
                      </span>
                    )}
                    {mobileInfo?.isMobile && mobileBuildRunning && (
                      <span className="pill pill-warn" role="status" aria-live="polite">
                        <span className="diag-spinner" aria-hidden="true" />
                        <span>{mobileBuildLabel}</span>
                      </span>
                    )}
                    {!isProxy && phpVersions.length > 0 && (
                      <span
                        className={`pill mono ${
                          phpStatus.missingOverride
                            ? "pill-warn"
                            : phpStatus.running
                              ? "pill-ok"
                              : "pill-muted"
                        }`}
                        title={
                          phpStatus.missingOverride
                            ? `Versi PHP override ${phpStatus.selection} tidak ditemukan`
                            : `${phpStatus.effectiveLabel} · FastCGI ${phpStatus.endpoint} (${
                                phpStatus.mode === "global" ? "mengikuti Global" : "override domain"
                              })`
                        }
                      >
                        <span
                          className={`dot ${
                            phpStatus.running && !phpStatus.missingOverride ? "dot-ok" : "dot-off"
                          }`}
                        />
                        {phpStatus.effectiveLabel} · {phpStatus.endpoint}
                      </span>
                    )}
                  </div>

                  <div className="project-item-paths">
                    <div className="mono muted project-path-text" title={project.rootPath}>
                      {project.rootPath}
                    </div>

                    {isProxy ? (
                      <>
                        <div className="project-path-row muted">
                          <span className="project-path-label">Upstream:</span>
                          <span
                            className="mono subtle project-path-text tabular"
                            title={upstream === "-" ? "-" : `http://${upstream}`}
                          >
                            {upstream === "-" ? "-" : `http://${upstream}`}
                          </span>
                        </div>
                        {devStatus && !devStatus.supported && (
                          <div className="project-devserver-hint muted">
                            {devStatus.reason ||
                              "Preset Dev Server otomatis belum terdeteksi (package.json, go.mod, atau manage.py) — jalankan server manual di target port."}
                          </div>
                        )}
                      </>
                    ) : (
                      <div className="project-path-row muted">
                        <span className="project-path-label">Document root:</span>
                        <span
                          className="mono subtle project-path-text"
                          title={project.documentRoot}
                        >
                          {project.documentRoot}
                        </span>
                      </div>
                    )}
                  </div>

                  <div className="btn-row project-item-actions">
                    {!isProxy && phpVersions.length > 0 && (
                      <select
                        className="input-select input-select-sm mono project-php-select"
                        aria-label={`Versi PHP untuk ${project.domain}`}
                        title="Pilih versi PHP untuk domain ini"
                        value={phpStatus.selection}
                        disabled={isBusy}
                        onChange={(e) =>
                          void handleChangeProjectPHPVersion(project, e.target.value)
                        }
                      >
                        <option value={PHP_VERSION_GLOBAL}>
                          Global (
                          {globalPHPInfo ? formatPHPVersionLabel(globalPHPInfo) : "Default"})
                        </option>
                        {phpVersions.map((v) => (
                          <option key={v.id} value={v.id}>
                            {formatPHPVersionLabel(v)} ({formatFastCGIEndpoint(v.port)})
                          </option>
                        ))}
                        {phpStatus.missingOverride && (
                          <option value={phpStatus.selection}>
                            {phpStatus.selection} (Tidak ada)
                          </option>
                        )}
                      </select>
                    )}
                    {!isProxy && changingPHP && (
                      <span className="diag-spinner" aria-hidden="true" />
                    )}
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      onClick={() =>
                        havenampApi
                          .OpenProjectInBrowser(project.domain)
                          .catch((err) => onNotify("err", formatError(err)))
                      }
                    >
                      Open
                    </button>
                    {isProxy && (
                      <button
                        type="button"
                        className={`btn btn-sm ${editingThisProxy ? "btn-primary" : "btn-ghost"}`}
                        disabled={isBusy}
                        aria-expanded={editingThisProxy}
                        onClick={() => handleToggleProxyPortEditor(project)}
                      >
                        Edit Port
                      </button>
                    )}
                    {mobileInfo?.isMobile && (
                      <>
                        <button
                          type="button"
                          className="btn btn-sm btn-success project-btn-run-device"
                          disabled={isBusy || !mobileInfo.applicationId || mobileBuildRunning}
                          aria-busy={runningMobile || mobileBuildRunning}
                          title={
                            !mobileInfo.applicationId
                              ? "Application ID not detected for this project"
                              : mobileBuildRunning
                                ? `${mobileBuildLabel} in progress for ${mobileInfo.applicationId}`
                                : activeTargetSerial
                                  ? `Launch ${mobileInfo.applicationId} on ${activeTargetSerial}`
                                  : `Launch ${mobileInfo.applicationId} on active Android device`
                          }
                          onClick={() => void handleRunOnDevice(project, mobileInfo)}
                        >
                          <span className="project-btn-run-device-label">
                            {formatRunOnDeviceLabel(mobileDevicesState, runningMobile)}
                          </span>
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost project-btn-logcat"
                          disabled={!mobileInfo.applicationId}
                          title={
                            !mobileInfo.applicationId
                              ? "Application ID not detected for this project"
                              : activeTargetSerial
                                ? `Stream logcat for ${mobileInfo.applicationId} on ${activeTargetSerial}`
                                : `Stream logcat for ${mobileInfo.applicationId}`
                          }
                          onClick={() => handleOpenLogcat(mobileInfo)}
                        >
                          Logcat
                        </button>
                        {mobileBuildRunning && (
                          <button
                            type="button"
                            className="btn btn-sm btn-danger-ghost"
                            disabled={isBusy}
                            aria-busy={cancelingMobileBuild}
                            onClick={() => void handleCancelMobileBuild(project)}
                          >
                            {cancelingMobileBuild ? "Canceling..." : "Cancel Build"}
                          </button>
                        )}
                      </>
                    )}
                    <button
                      type="button"
                      className={`btn btn-sm ${activeTunnel ? "btn-danger-ghost" : "btn-success"}`}
                      disabled={isBusy || (!activeTunnel && !selectedProviderReady)}
                      title={!activeTunnel ? shareDisabledReason : undefined}
                      onClick={() => void handleToggleShare(project)}
                    >
                      {sharingThis
                        ? activeTunnel
                          ? "Stopping..."
                          : "Starting..."
                        : activeTunnel
                          ? "Stop Share"
                          : "Share"}
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      disabled={isBusy}
                      onClick={() => handleToggleSSL(project)}
                    >
                      {project.sslEnabled ? "Disable HTTPS" : "Enable HTTPS"}
                    </button>
                    <button
                      type="button"
                      role="switch"
                      aria-checked={isLANActive}
                      aria-busy={togglingLAN}
                      aria-label={`Sakelar LAN Access untuk ${project.domain}`}
                      className={`btn btn-sm btn-ghost btn-project-lan ${
                        isLANActive ? "btn-project-lan-active" : ""
                      }`}
                      disabled={isBusy}
                      title={
                        isLANActive
                          ? "Nonaktifkan akses Wi-Fi LAN (sslip.io) untuk proyek ini"
                          : "Aktifkan akses Wi-Fi LAN (sslip.io) agar bisa dibuka dari HP di Wi-Fi yang sama"
                      }
                      onClick={() =>
                        void runLANAction(`lan-${project.id}`, () =>
                          toggleProjectLANAccess(project.id, !isLANActive)
                        )
                      }
                    >
                      <span className="btn-project-queue-left">
                        <span
                          className={`dot ${
                            isLANActive ? (isLANStale ? "dot-warn" : "dot-ok") : "dot-off"
                          }`}
                          aria-hidden="true"
                        />
                        <span>LAN Access</span>
                      </span>
                      <span className="lan-state-label mono">
                        {togglingLAN ? "Saving..." : isLANActive ? "On" : "Off"}
                      </span>
                    </button>
                    {!isProxy && isPhpOrLaravelProject(project.framework) && (
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost btn-project-sync-env"
                        disabled={isBusy}
                        aria-busy={syncingEnv}
                        title="Sinkronkan APP_URL, DB_* (buat database bila MySQL aktif), dan MAIL_* di .env proyek"
                        onClick={() => void handleSyncFullEnv(project)}
                      >
                        {syncingEnv ? "Syncing..." : "Sync Full .env"}
                      </button>
                    )}
                    {showQueueControl && (
                      <button
                        type="button"
                        role="switch"
                        aria-checked={queueRunning}
                        aria-busy={togglingQueue}
                        aria-label={`Sakelar Queue Worker untuk ${project.domain}`}
                        className={`btn btn-sm btn-ghost btn-project-queue ${
                          queueRunning ? "btn-project-queue-running" : ""
                        }`}
                        disabled={isBusy}
                        title={
                          queueRunning
                            ? `Queue Worker aktif (PID ${queueStatus?.pid ?? "-"}, ${
                                queueStatus?.phpVersion ?? "PHP"
                              }). Klik untuk menghentikan.`
                            : "Jalankan php artisan queue:work on-demand di bawah Windows Job Object"
                        }
                        onClick={() => void handleToggleQueueWorker(project, !queueRunning)}
                      >
                        <span className="btn-project-queue-left">
                          <span className={`dot ${queueRunning ? "dot-ok" : "dot-off"}`} />
                          <span>Queue Worker</span>
                        </span>
                        <span className="queue-state-label mono">
                          {togglingQueue
                            ? queueRunning
                              ? "Stopping..."
                              : "Starting..."
                            : queueRunning
                              ? "Running"
                              : "Stopped"}
                        </span>
                      </button>
                    )}
                    {isProxy && (devStatus?.supported || devRunning) && (
                      <button
                        type="button"
                        role="switch"
                        aria-checked={devRunning}
                        aria-busy={togglingDevServer}
                        aria-label={`Sakelar Dev Server untuk ${project.domain}`}
                        className={`btn btn-sm btn-ghost btn-project-devserver ${
                          devRunning ? "btn-project-devserver-running" : ""
                        }`}
                        disabled={isBusy}
                        title={
                          devRunning
                            ? `${devPresetLabel} aktif${
                                devStatus?.pid && devStatus.pid > 0 ? ` (PID ${devStatus.pid})` : ""
                              }. Klik untuk menghentikan.`
                            : `Jalankan ${devPresetLabel} on-demand di bawah Windows Job Object`
                        }
                        onClick={() => void handleToggleDevServer(project, !devRunning)}
                      >
                        <span className="btn-project-queue-left">
                          <span
                            className={`dot ${devRunning ? "dot-ok" : "dot-off"}`}
                            aria-hidden="true"
                          />
                          <span>Dev Server</span>
                          {devStatus?.commandLabel && (
                            <span className="devserver-cmd-label mono">
                              {devStatus.commandLabel}
                            </span>
                          )}
                        </span>
                        <span className="queue-state-label mono">
                          {formatDevServerButtonState(devStatus, togglingDevServer)}
                        </span>
                      </button>
                    )}
                    {showDevOutputControl && (
                      <button
                        type="button"
                        className={`btn btn-sm btn-ghost btn-project-output ${
                          devDrawerOpen ? "is-open" : ""
                        }`}
                        aria-expanded={devDrawerOpen}
                        aria-label={`Tampilkan output Dev Server untuk ${project.domain}`}
                        onClick={() => handleToggleOutputDrawer(project.id, "devserver")}
                      >
                        Output
                      </button>
                    )}
                    {showQueueControl && (
                      <button
                        type="button"
                        className={`btn btn-sm btn-ghost btn-project-output ${
                          queueDrawerOpen ? "is-open" : ""
                        }`}
                        aria-expanded={queueDrawerOpen}
                        aria-label={`Tampilkan output Queue Worker untuk ${project.domain}`}
                        onClick={() => handleToggleOutputDrawer(project.id, "queue")}
                      >
                        Output
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      onClick={() =>
                        havenampApi
                          .OpenFolderInExplorer(project.rootPath)
                          .catch((err) => onNotify("err", formatError(err)))
                      }
                    >
                      Folder
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost btn-project-terminal"
                      disabled={isBusy}
                      aria-busy={openingTerminal}
                      title={
                        isProxy
                          ? "Buka PowerShell di folder proyek"
                          : "Buka PowerShell terisolasi di folder proyek dengan versi PHP proyek"
                      }
                      aria-label={`Buka Terminal untuk ${project.domain}`}
                      onClick={() => void handleOpenProjectTerminal(project)}
                    >
                      <svg
                        width="14"
                        height="14"
                        viewBox="0 0 16 16"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="1.5"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        aria-hidden="true"
                      >
                        <rect x="1.5" y="2.5" width="13" height="11" rx="2" />
                        <path d="M4.5 6.2 6.8 8 4.5 9.8" />
                        <path d="M8.5 10h3" />
                      </svg>
                      <span>{openingTerminal ? "Opening..." : "Terminal"}</span>
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost btn-icon-compact"
                      title="Buka di VS Code"
                      aria-label={`Buka ${project.domain} di VS Code`}
                      onClick={() =>
                        havenampApi
                          .OpenProjectInVSCode(project.rootPath)
                          .catch((err) => onNotify("err", formatError(err)))
                      }
                    >
                      <svg
                        width="14"
                        height="14"
                        viewBox="0 0 16 16"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="1.5"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        aria-hidden="true"
                      >
                        <path d="M5.5 4.5 2 8l3.5 3.5" />
                        <path d="M10.5 4.5 14 8l-3.5 3.5" />
                        <path d="M9 3.5 7 12.5" />
                      </svg>
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      disabled={isBusy}
                      onClick={() => handleRelocate(project)}
                    >
                      Relocate
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-danger-ghost"
                      disabled={isBusy}
                      onClick={() => handleRemove(project)}
                    >
                      Remove
                    </button>
                  </div>

                  {isProxy && editingThisProxy && (
                    <form
                      className="proxy-port-inline-form"
                      onSubmit={(e) => void handleSaveProxyPort(e, project)}
                      noValidate
                    >
                      <div className="proxy-port-inline-row">
                        <span className="project-path-label muted">Target baru:</span>
                        <div
                          className={`proxy-port-input-group proxy-port-inline-group${
                            editingProxyError ? " is-invalid" : ""
                          }`}
                        >
                          <span className="proxy-port-prefix mono" aria-hidden="true">
                            127.0.0.1:
                          </span>
                          <input
                            ref={editingProxyInputRef}
                            type="text"
                            inputMode="numeric"
                            className="proxy-port-input proxy-port-inline-input mono tabular"
                            placeholder="5173"
                            aria-label={`Port target reverse proxy untuk ${project.domain}`}
                            aria-invalid={editingProxyError ? "true" : undefined}
                            aria-describedby={`proxy-port-err-${project.id}`}
                            value={editingProxyPort}
                            disabled={isBusy}
                            autoCorrect="off"
                            autoCapitalize="none"
                            spellCheck={false}
                            onChange={(e) => {
                              setEditingProxyPort(e.target.value);
                              if (editingProxyError) {
                                setEditingProxyError(null);
                              }
                            }}
                            onBlur={() => {
                              setEditingProxyError(
                                validateProxyPort(
                                  editingProxyPort,
                                  nginxPorts.http,
                                  nginxPorts.https
                                ).error
                              );
                            }}
                          />
                        </div>
                        <button
                          type="submit"
                          className="btn btn-sm btn-primary"
                          disabled={isBusy}
                          aria-busy={savingProxyPort}
                        >
                          {savingProxyPort ? "Menyimpan..." : "Simpan"}
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost"
                          disabled={isBusy}
                          onClick={closeProxyPortEditor}
                        >
                          Batal
                        </button>
                      </div>
                      <div
                        id={`proxy-port-err-${project.id}`}
                        className="proxy-port-inline-error"
                        role={editingProxyError ? "alert" : "status"}
                        aria-live="polite"
                      >
                        {editingProxyError ?? ""}
                      </div>
                    </form>
                  )}

                  {!isProxy && !queueRunning && queueStatus?.lastError && (
                    <div className="project-queue-error mono" role="status">
                      <strong>Queue Worker berhenti:</strong> {queueStatus.lastError}
                    </div>
                  )}

                  {isProxy && devErrorSnippet && (
                    <div className="project-devserver-error mono" role="status">
                      <strong>Dev Server berhenti:</strong> {devErrorSnippet}
                    </div>
                  )}

                  {isProxy && devDrawerOpen && (
                    <ProjectOutputDrawer
                      title="Dev Server Output"
                      rawOutput={devStatus?.lastOutput}
                      fallbackError={devStatus?.lastError}
                      refreshing={refreshingOutputKind.devserver}
                      onRefresh={() => void loadDevServerStatuses(true)}
                      onCopy={(text) => void handleCopyOutput(text)}
                      onClose={() => handleCloseOutputDrawer(project.id, "devserver")}
                    />
                  )}

                  {!isProxy && queueDrawerOpen && (
                    <ProjectOutputDrawer
                      title="Queue Worker Output"
                      rawOutput={queueStatus?.lastOutput}
                      fallbackError={queueStatus?.lastError}
                      refreshing={refreshingOutputKind.queue}
                      onRefresh={() => void loadQueueStatuses(true)}
                      onCopy={(text) => void handleCopyOutput(text)}
                      onClose={() => handleCloseOutputDrawer(project.id, "queue")}
                    />
                  )}

                  {isLANActive && (
                    <ProjectLANBox
                      project={project}
                      currentIp={lanState?.currentIp ?? ""}
                      httpPort={lanHttpPort}
                      httpsPort={lanHttpsPort}
                      onCopyURL={(url) => void handleCopyURL(url)}
                    />
                  )}

                  {activeTunnel && (
                    <div className="tunnel-box">
                      <div className="tunnel-box-row">
                        <div className="tunnel-meta">
                          <span className="pill pill-ok" style={{ flexShrink: 0 }}>
                            <span className="dot dot-ok" />
                            {tunnelProvider === "ngrok"
                              ? "ngrok active"
                              : "Cloudflare active (HTTP/2)"}
                          </span>
                          <span
                            className="mono tunnel-url scrollable-mono"
                            title={activeTunnel.publicUrl}
                          >
                            {activeTunnel.publicUrl}
                          </span>
                        </div>
                        <div className="btn-row tunnel-actions">
                          <button
                            type="button"
                            className="btn btn-xs btn-ghost"
                            onClick={() => void handleCopyURL(activeTunnel.publicUrl)}
                          >
                            Copy URL
                          </button>
                          <button
                            type="button"
                            className="btn btn-xs btn-primary"
                            onClick={() =>
                              havenampApi
                                .OpenExternalURL(activeTunnel.publicUrl)
                                .catch((err) => onNotify("err", formatError(err)))
                            }
                          >
                            Open Public URL
                          </button>
                        </div>
                      </div>

                      {tunnelProvider === "ngrok" ? (
                        <div className="tunnel-note muted">
                          Catatan plan gratis ngrok: pengunjung pertama akan melihat layar
                          konfirmasi <strong>Visit Site</strong>.
                        </div>
                      ) : (
                        <CloudflareHelpDetails />
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {(newModalOpen || newModalMounted) && (
        <NewProjectModal
          open={newModalOpen}
          onClose={() => setNewModalOpen(false)}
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
      )}

      {apkModal && (
        <MobileApkModal
          modal={apkModal}
          canBuild={mobileInfos[apkModal.projectId]?.canBuild !== false}
          onUpdate={setApkModal}
          onClose={() => setApkModal(null)}
          onRefreshMobileInfos={loadMobileInfos}
          onNotify={onNotify}
        />
      )}

      {logcatTarget && (
        <AppLogcatModal
          key={`${logcatTarget.serial}:${logcatTarget.initialAppId ?? ""}`}
          target={logcatTarget}
          onClose={() => setLogcatTarget(null)}
          onNotify={onNotify}
        />
      )}
    </div>
  );
});