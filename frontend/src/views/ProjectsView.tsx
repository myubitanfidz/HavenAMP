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
import { type ApkModalState, MobileApkModal } from "../components/MobileApkModal";
import { NewProjectModal } from "../components/NewProjectModal";
import {
  formatMobileProjectTypeLabel,
  formatRunOnDeviceLabel,
  resolveActiveOnlineTarget,
  resolveActiveTargetSerial,
} from "../lib/deviceHelpers";
import { isPhpOrLaravelProject } from "../lib/mailpitHelpers";
import {
  PHP_VERSION_GLOBAL,
  formatFastCGIEndpoint,
  formatPHPVersionLabel,
  resolveDomainPHPStatus,
} from "../lib/phpVersionHelpers";
import {
  cancelProjectMobileBuild,
  formatError,
  getMobileDevicesState,
  getPHPVersions,
  getProjectMobileInfos,
  getProjectQueueStatuses,
  havenampApi,
  openProjectTerminal,
  runProjectOnDevice,
  setDomainPHPVersion,
  subscribeWailsEvent,
  syncProjectFullEnv,
  toggleProjectQueueWorker,
} from "../lib/wailsBridge";
import type {
  CreateProjectResult,
  MobileDevicesState,
  Project,
  ProjectMobileInfo,
  ProjectQueueStatus,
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
  const [mobileInfos, setMobileInfos] = useState<Record<string, ProjectMobileInfo>>({});
  const [mobileDevicesState, setMobileDevicesState] = useState<MobileDevicesState | null>(null);
  const [apkModal, setApkModal] = useState<ApkModalState | null>(null);
  const ngrokTokenInputRef = useRef<HTMLInputElement | null>(null);
  const mountedRef = useRef(true);
  const mobileLoadSeqRef = useRef(0);
  const ngrokTokenId = useId();

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadPHPOverview = useCallback(async () => {
    try {
      setPhpOverview(await getPHPVersions());
    } catch {
      // Non-fatal if PHP discovery is unavailable.
    }
  }, []);

  const loadQueueStatuses = useCallback(async () => {
    try {
      setQueueStatuses(await getProjectQueueStatuses());
    } catch {
      // Non-fatal when queue status bridge is unavailable.
    }
  }, []);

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

  useEffect(() => {
    void loadPHPOverview();
    void loadQueueStatuses();
  }, [loadPHPOverview, loadQueueStatuses]);

  useEffect(() => {
    void loadMobileInfos();
  }, [loadMobileInfos, projectsMobileKey]);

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
      await loadQueueStatuses();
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

  const isBusy = busyKey !== null;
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
              const activeTunnel = tunnelByProject.get(project.id);
              const sharingThis = busyKey === `share-${project.id}`;
              const changingPHP = busyKey === `php-${project.id}`;
              const syncingEnv = busyKey === `full-env-${project.id}`;
              const openingTerminal = busyKey === `terminal-${project.id}`;
              const togglingQueue = busyKey === `queue-${project.id}`;
              const queueStatus = queueStatuses[project.id];
              const queueRunning = Boolean(queueStatus?.running);
              const showQueueControl =
                project.framework === "laravel" || queueRunning || Boolean(queueStatus?.lastError);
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
                    <span className="pill pill-muted">{project.framework}</span>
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
                    {phpVersions.length > 0 && (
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

                    <div className="project-path-row muted">
                      <span className="project-path-label">Document root:</span>
                      <span
                        className="mono subtle project-path-text"
                        title={project.documentRoot}
                      >
                        {project.documentRoot}
                      </span>
                    </div>
                  </div>

                  <div className="btn-row project-item-actions">
                    {phpVersions.length > 0 && (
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
                    {changingPHP && <span className="diag-spinner" aria-hidden="true" />}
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
                          {formatRunOnDeviceLabel(mobileDevicesState, runningMobile)}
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
                    {isPhpOrLaravelProject(project.framework) && (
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
                      title="Buka PowerShell terisolasi di folder proyek dengan versi PHP proyek"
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

                  {!queueRunning && queueStatus?.lastError && (
                    <div className="project-queue-error mono" role="status">
                      <strong>Queue Worker berhenti:</strong> {queueStatus.lastError}
                    </div>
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
          onCreated={async (res: CreateProjectResult) => {
            if (res.projects?.length) {
              onProjectsChange(res.projects);
            } else {
              await onRefreshShared();
            }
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
    </div>
  );
});