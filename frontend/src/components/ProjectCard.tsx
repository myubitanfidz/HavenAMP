import { type FormEvent, memo, useEffect, useRef, useState } from "react";
import {
  formatDevServerButtonState,
  formatDevServerErrorSnippet,
  formatDevServerRuntimeLabel,
  formatDevServerStatusBadge,
} from "../lib/devServerHelpers";
import { formatMobileProjectTypeLabel } from "../lib/deviceHelpers";
import { buildProjectLANUrl, hasProjectLANIPMismatch } from "../lib/lanAccessHelpers";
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
import { formatError, havenampApi } from "../lib/wailsBridge";
import type {
  Project,
  ProjectDevServerStatus,
  ProjectMobileInfo,
  ProjectQueueStatus,
  ShareProvider,
  TunnelInfo,
} from "../types/havenamp";
import type { PHPVersionsOverview } from "../types/runtimeControl";
import { ProjectLANBox } from "./ProjectLANBox";

export function CloudflareHelpDetails() {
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

export interface ProjectCardProps {
  project: Project;
  isBusy: boolean;
  cardBusyAction: string | null;
  activeTunnel?: TunnelInfo;
  queueStatus?: ProjectQueueStatus;
  devStatus?: ProjectDevServerStatus;
  devDrawerOpen: boolean;
  queueDrawerOpen: boolean;
  refreshingDevOutput: boolean;
  refreshingQueueOutput: boolean;
  mobileInfo?: ProjectMobileInfo;
  activeTargetSerial: string;
  defaultRunOnDeviceLabel: string;
  lanCurrentIp: string;
  lanHttpPort: number;
  lanHttpsPort: number;
  nginxHttpPort: number;
  nginxHttpsPort: number;
  phpOverview: PHPVersionsOverview | null;
  selectedProviderReady: boolean;
  shareDisabledReason?: string;
  onChangePHPVersion: (project: Project, nextVersionId: string) => void;
  onSaveProxyPort: (project: Project, port: number) => Promise<string | null>;
  onRunOnDevice: (project: Project, mobileInfo: ProjectMobileInfo) => void;
  onOpenLogcat: (mobileInfo: ProjectMobileInfo) => void;
  onCancelMobileBuild: (project: Project) => void;
  onToggleShare: (project: Project) => void;
  onToggleSSL: (project: Project) => void;
  onToggleLAN: (project: Project, enabled: boolean) => void;
  onSyncFullEnv: (project: Project) => void;
  onToggleQueueWorker: (project: Project, enabled: boolean) => void;
  onToggleDevServer: (project: Project, enabled: boolean) => void;
  onToggleOutputDrawer: (projectId: string, kind: "devserver" | "queue") => void;
  onCloseOutputDrawer: (projectId: string, kind: "devserver" | "queue") => void;
  onRefreshDevServerOutput: () => void;
  onRefreshQueueOutput: () => void;
  onCopyOutput: (text: string) => void;
  onCopyURL: (url: string) => void;
  onOpenTerminal: (project: Project) => void;
  onRelocate: (project: Project) => void;
  onRemove: (project: Project) => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const ProjectCard = memo(function ProjectCard({
  project,
  isBusy,
  cardBusyAction,
  activeTunnel,
  queueStatus,
  devStatus,
  devDrawerOpen,
  queueDrawerOpen,
  refreshingDevOutput,
  refreshingQueueOutput,
  mobileInfo,
  activeTargetSerial,
  defaultRunOnDeviceLabel,
  lanCurrentIp,
  lanHttpPort,
  lanHttpsPort,
  nginxHttpPort,
  nginxHttpsPort,
  phpOverview,
  selectedProviderReady,
  shareDisabledReason,
  onChangePHPVersion,
  onSaveProxyPort,
  onRunOnDevice,
  onOpenLogcat,
  onCancelMobileBuild,
  onToggleShare,
  onToggleSSL,
  onToggleLAN,
  onSyncFullEnv,
  onToggleQueueWorker,
  onToggleDevServer,
  onToggleOutputDrawer,
  onCloseOutputDrawer,
  onRefreshDevServerOutput,
  onRefreshQueueOutput,
  onCopyOutput,
  onCopyURL,
  onOpenTerminal,
  onRelocate,
  onRemove,
  onNotify,
}: ProjectCardProps) {
  const [editingProxy, setEditingProxy] = useState(false);
  const [editingProxyPort, setEditingProxyPort] = useState("");
  const [editingProxyError, setEditingProxyError] = useState<string | null>(null);
  const editingProxyInputRef = useRef<HTMLInputElement | null>(null);
  const focusProxyInputAfterBusyRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setEditingProxy(false);
    setEditingProxyPort("");
    setEditingProxyError(null);
  }, [project.rootPath, project.proxyPort]);

  useEffect(() => {
    if (!isBusy && focusProxyInputAfterBusyRef.current) {
      focusProxyInputAfterBusyRef.current = false;
      editingProxyInputRef.current?.focus();
    }
  }, [isBusy]);

  const closeProxyPortEditor = () => {
    setEditingProxy(false);
    setEditingProxyPort("");
    setEditingProxyError(null);
  };

  const handleToggleProxyPortEditor = () => {
    if (editingProxy) {
      closeProxyPortEditor();
      return;
    }
    setEditingProxy(true);
    setEditingProxyPort(
      typeof project.proxyPort === "number" && project.proxyPort > 0
        ? String(project.proxyPort)
        : ""
    );
    setEditingProxyError(null);
    window.requestAnimationFrame(() => {
      editingProxyInputRef.current?.focus();
    });
  };

  const handleSubmitProxyPort = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (isBusy) {
      return;
    }
    const validation = validateProxyPort(editingProxyPort, nginxHttpPort, nginxHttpsPort);
    if (validation.port === null) {
      setEditingProxyError(validation.error);
      editingProxyInputRef.current?.focus();
      return;
    }
    setEditingProxyError(null);
    const errMsg = await onSaveProxyPort(project, validation.port);
    if (!mountedRef.current) {
      return;
    }
    if (errMsg === null) {
      closeProxyPortEditor();
    } else {
      setEditingProxyError(errMsg);
      focusProxyInputAfterBusyRef.current = true;
    }
  };

  const isProxy = isProxyProject(project);
  const upstream = formatProxyUpstream(project.proxyPort);
  const savingProxyPort = cardBusyAction === "proxy-port";
  const sharingThis = cardBusyAction === "share";
  const changingPHP = cardBusyAction === "php";
  const syncingEnv = cardBusyAction === "full-env";
  const openingTerminal = cardBusyAction === "terminal";
  const togglingQueue = cardBusyAction === "queue";
  const queueRunning = Boolean(queueStatus?.running);
  const showQueueControl =
    !isProxy &&
    (project.framework === "laravel" ||
      queueRunning ||
      Boolean(queueStatus?.lastError || queueStatus?.lastOutput));
  const devRunning = Boolean(devStatus?.running);
  const showDevOutputControl =
    isProxy &&
    (Boolean(devStatus?.supported) ||
      devRunning ||
      Boolean(devStatus?.lastOutput || devStatus?.lastError));
  const togglingDevServer = cardBusyAction === "devserver";
  const devBadge = isProxy ? formatDevServerStatusBadge(devStatus) : null;
  const devRuntimeLabel = isProxy ? formatDevServerRuntimeLabel(devStatus?.runtime) : "";
  const devPresetLabel =
    [devRuntimeLabel, devStatus?.commandLabel].filter(Boolean).join(" · ") || "Dev Server";
  const devErrorSnippet = isProxy && !devRunning ? formatDevServerErrorSnippet(devStatus) : "";
  const mobileTypeLabel = formatMobileProjectTypeLabel(mobileInfo?.projectType);
  const runningMobile = cardBusyAction === "run-mobile";
  const mobileBuildRunning = Boolean(mobileInfo?.buildStatus?.running);
  const cancelingMobileBuild = cardBusyAction === "cancel-mobile";
  const mobileBuildStage = mobileInfo?.buildStatus?.stage;
  const mobileBuildLabel =
    mobileBuildStage === "installing"
      ? "Installing..."
      : mobileBuildStage === "launching"
        ? "Launching..."
        : "Building...";
  const tunnelProvider: ShareProvider = activeTunnel?.provider ?? "cloudflare";
  const isLANActive = Boolean(project.lanAccess);
  const isLANStale = hasProjectLANIPMismatch(project, lanCurrentIp);
  const togglingLAN = cardBusyAction === "lan";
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
    <div className="row-item project-item project-card">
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
                ? `IP LAN tersimpan (${project.lanIp || "kosong"}) berbeda dari IP laptop saat ini (${lanCurrentIp}). Klik Sync LAN IP.`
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
            <span className="mono subtle project-path-text" title={project.documentRoot}>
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
            onChange={(e) => onChangePHPVersion(project, e.target.value)}
          >
            <option value={PHP_VERSION_GLOBAL}>
              Global ({globalPHPInfo ? formatPHPVersionLabel(globalPHPInfo) : "Default"})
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
        {!isProxy && changingPHP && <span className="diag-spinner" aria-hidden="true" />}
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
            className={`btn btn-sm ${editingProxy ? "btn-primary" : "btn-ghost"}`}
            disabled={isBusy}
            aria-expanded={editingProxy}
            onClick={handleToggleProxyPortEditor}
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
              onClick={() => onRunOnDevice(project, mobileInfo)}
            >
              <span className="project-btn-run-device-label">
                {runningMobile ? "Running..." : defaultRunOnDeviceLabel}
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
              onClick={() => onOpenLogcat(mobileInfo)}
            >
              Logcat
            </button>
            {mobileBuildRunning && (
              <button
                type="button"
                className="btn btn-sm btn-danger-ghost"
                disabled={isBusy}
                aria-busy={cancelingMobileBuild}
                onClick={() => onCancelMobileBuild(project)}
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
          onClick={() => onToggleShare(project)}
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
          onClick={() => onToggleSSL(project)}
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
          onClick={() => onToggleLAN(project, !isLANActive)}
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
            onClick={() => onSyncFullEnv(project)}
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
            onClick={() => onToggleQueueWorker(project, !queueRunning)}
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
            onClick={() => onToggleDevServer(project, !devRunning)}
          >
            <span className="btn-project-queue-left">
              <span
                className={`dot ${devRunning ? "dot-ok" : "dot-off"}`}
                aria-hidden="true"
              />
              <span>Dev Server</span>
              {devStatus?.commandLabel && (
                <span className="devserver-cmd-label mono">{devStatus.commandLabel}</span>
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
            onClick={() => onToggleOutputDrawer(project.id, "devserver")}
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
            onClick={() => onToggleOutputDrawer(project.id, "queue")}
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
          onClick={() => onOpenTerminal(project)}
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
          onClick={() => onRelocate(project)}
        >
          Relocate
        </button>
        <button
          type="button"
          className="btn btn-sm btn-danger-ghost"
          disabled={isBusy}
          onClick={() => onRemove(project)}
        >
          Remove
        </button>
      </div>

      {isProxy && editingProxy && (
        <form
          className="proxy-port-inline-form"
          onSubmit={(e) => void handleSubmitProxyPort(e)}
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
                    validateProxyPort(editingProxyPort, nginxHttpPort, nginxHttpsPort).error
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
          refreshing={refreshingDevOutput}
          onRefresh={onRefreshDevServerOutput}
          onCopy={onCopyOutput}
          onClose={() => onCloseOutputDrawer(project.id, "devserver")}
        />
      )}

      {!isProxy && queueDrawerOpen && (
        <ProjectOutputDrawer
          title="Queue Worker Output"
          rawOutput={queueStatus?.lastOutput}
          fallbackError={queueStatus?.lastError}
          refreshing={refreshingQueueOutput}
          onRefresh={onRefreshQueueOutput}
          onCopy={onCopyOutput}
          onClose={() => onCloseOutputDrawer(project.id, "queue")}
        />
      )}

      {isLANActive && (
        <ProjectLANBox
          project={project}
          currentIp={lanCurrentIp}
          httpPort={lanHttpPort}
          httpsPort={lanHttpsPort}
          onCopyURL={onCopyURL}
        />
      )}

      {activeTunnel && (
        <div className="tunnel-box">
          <div className="tunnel-box-row">
            <div className="tunnel-meta">
              <span className="pill pill-ok" style={{ flexShrink: 0 }}>
                <span className="dot dot-ok" />
                {tunnelProvider === "ngrok" ? "ngrok active" : "Cloudflare active (HTTP/2)"}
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
                onClick={() => onCopyURL(activeTunnel.publicUrl)}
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
              Catatan plan gratis ngrok: pengunjung pertama akan melihat layar konfirmasi{" "}
              <strong>Visit Site</strong>.
            </div>
          ) : (
            <CloudflareHelpDetails />
          )}
        </div>
      )}
    </div>
  );
});
