import { memo, useCallback, useEffect, useRef, useState } from "react";
import type { ToastTone } from "../components/ToastHost";
import {
  DEFAULT_MAILPIT_HTTP_PORT,
  DEFAULT_MAILPIT_MAX_MESSAGES,
  DEFAULT_MAILPIT_SMTP_PORT,
  formatMailpitSummaryLine,
  normalizeMailpitOtp,
  normalizeMailpitStorageMode,
  shouldPollMailpit,
} from "../lib/mailpitHelpers";
import {
  clearMailpitInbox,
  formatError,
  getMailpitReleaseUrl,
  getMailpitStatus,
  havenampApi,
  importMailpitBinary,
  installMailpit,
  openMailpit,
} from "../lib/wailsBridge";
import type { MailpitStatus, MailpitStorageMode, NavPage } from "../types/havenamp";
import "../styles/mailpit.css";

interface MailpitViewProps {
  activeNav: NavPage;
  windowVisible?: boolean;
  onRefreshDashboard: () => Promise<void>;
  onNotify: (tone: ToastTone, message: string) => void;
}

export const MailpitView = memo(function MailpitView({
  activeNav,
  windowVisible = true,
  onRefreshDashboard,
  onNotify,
}: MailpitViewProps) {
  const [status, setStatus] = useState<MailpitStatus | null>(null);
  const [initialLoading, setInitialLoading] = useState(true);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [copiedRecipientKey, setCopiedRecipientKey] = useState<string | null>(null);
  const inFlightRef = useRef(false);
  const lastStatusJsonRef = useRef("");
  const mountedLoadedRef = useRef(false);
  const copyResetTimerRef = useRef<number | null>(null);

  const loadStatus = useCallback(
    async (skipIfBusy = false, silentOnError = false) => {
      if (skipIfBusy && inFlightRef.current) {
        return;
      }
      inFlightRef.current = true;
      try {
        const next = await getMailpitStatus();
        const serialized = JSON.stringify(next);
        if (serialized !== lastStatusJsonRef.current) {
          lastStatusJsonRef.current = serialized;
          setStatus(next);
        }
      } catch (err) {
        if (!silentOnError) {
          onNotify("err", formatError(err));
        }
      } finally {
        mountedLoadedRef.current = true;
        setInitialLoading(false);
        inFlightRef.current = false;
      }
    },
    [onNotify]
  );

  useEffect(() => {
    void loadStatus(false, false);
  }, [loadStatus]);

  const installed = Boolean(status?.installed);
  const running = Boolean(status?.running);
  const pollActive = shouldPollMailpit({
    activeNav,
    windowVisible,
    installed,
    running,
  });

  useEffect(() => {
    if (!pollActive) {
      return;
    }
    const timer = window.setInterval(() => {
      if (document.hidden || !windowVisible) {
        return;
      }
      void loadStatus(true, true);
    }, 4000);
    return () => window.clearInterval(timer);
  }, [loadStatus, pollActive, windowVisible]);

  useEffect(() => {
    if (windowVisible && mountedLoadedRef.current) {
      void loadStatus(true, true);
    }
  }, [loadStatus, windowVisible]);

  useEffect(() => {
    return () => {
      if (copyResetTimerRef.current !== null) {
        window.clearTimeout(copyResetTimerRef.current);
      }
    };
  }, []);

  const handleStartStop = async () => {
    if (!status?.installed || busyKey !== null) {
      return;
    }
    const stopping = status.running;
    setBusyKey("toggle");
    try {
      if (stopping) {
        await havenampApi.StopService("mailpit");
      } else {
        await havenampApi.StartService("mailpit");
      }
      await Promise.all([loadStatus(false, false), onRefreshDashboard()]);
      onNotify(
        "ok",
        stopping ? "Mailpit dihentikan (0 MB RAM)." : "Mailpit aktif dan siap menangkap email."
      );
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleInstall = async () => {
    if (busyKey !== null) {
      return;
    }
    setBusyKey("install");
    try {
      const res = await installMailpit();
      await Promise.all([loadStatus(false, true), onRefreshDashboard()]);
      if (res.warnings?.length) {
        onNotify("warn", `${res.message} (${res.warnings.join(" | ")})`);
      } else {
        onNotify(res.success ? "ok" : "err", res.message);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleImportBinary = async () => {
    if (busyKey !== null) {
      return;
    }
    setBusyKey("import");
    try {
      const res = await importMailpitBinary();
      if (res.success) {
        await Promise.all([loadStatus(false, true), onRefreshDashboard()]);
        if (res.warnings?.length) {
          onNotify("warn", `${res.message} (${res.warnings.join(" | ")})`);
        } else {
          onNotify("ok", res.message);
        }
      } else if (res.message && !/batal|cancel/i.test(res.message)) {
        await loadStatus(false, true);
        onNotify("err", res.message);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleOpenReleases = async () => {
    try {
      const url = await getMailpitReleaseUrl();
      await havenampApi.OpenExternalURL(url);
    } catch (err) {
      onNotify("err", formatError(err));
    }
  };

  const handleOpenWebmail = async (recipientFilter = "") => {
    if (busyKey !== null) {
      return;
    }
    setBusyKey(recipientFilter ? `recipient-${recipientFilter}` : "open");
    try {
      const res = await openMailpit(recipientFilter);
      await Promise.all([loadStatus(false, true), onRefreshDashboard()]);
      if (res.success) {
        onNotify("ok", res.message);
      } else if (res.warnings?.length) {
        onNotify("warn", `${res.message} (${res.warnings.join(" | ")})`);
      } else {
        onNotify("err", res.message);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleClearInbox = async () => {
    if (busyKey !== null) {
      return;
    }
    setBusyKey("clear");
    try {
      const res = await clearMailpitInbox();
      await loadStatus(false, true);
      onNotify(res.success ? "ok" : "err", res.message);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleCopyOtp = async (recipientAddress: string, rawOtp: string) => {
    const otp = normalizeMailpitOtp(rawOtp);
    if (!otp) {
      return;
    }
    try {
      if (typeof navigator === "undefined" || typeof navigator.clipboard?.writeText !== "function") {
        throw new Error("clipboard unavailable");
      }
      await navigator.clipboard.writeText(otp);
      setCopiedRecipientKey(recipientAddress.toLowerCase());
      if (copyResetTimerRef.current !== null) {
        window.clearTimeout(copyResetTimerRef.current);
      }
      copyResetTimerRef.current = window.setTimeout(() => {
        setCopiedRecipientKey(null);
        copyResetTimerRef.current = null;
      }, 1500);
      onNotify("ok", `Kode OTP ${otp} untuk ${recipientAddress} disalin ke clipboard.`);
    } catch {
      onNotify("warn", `Salin manual kode OTP berikut: ${otp}`);
    }
  };

  const handleChangeStorageMode = async (nextMode: MailpitStorageMode) => {
    const currentMode = normalizeMailpitStorageMode(status?.storageMode);
    if (busyKey !== null || nextMode === currentMode) {
      return;
    }
    setBusyKey("storage");
    try {
      const cfg = await havenampApi.GetSettings();
      const res = await havenampApi.UpdateSettings({
        httpPort: cfg.ports.http,
        httpsPort: cfg.ports.https,
        mysqlPort: cfg.ports.mysql,
        phpCgiBasePort: cfg.ports.phpCgiBase,
        phpPoolWorkers: cfg.phpPoolWorkers,
        memoryProfile: cfg.memoryProfile,
        syncUserPath: cfg.syncUserPath,
        minimizeToTray: cfg.minimizeToTray,
        startMinimized: Boolean(cfg.startMinimized),
        autoStartServices: Boolean(cfg.autoStartServices),
        skipMysqlOnStartAll: Boolean(cfg.skipMysqlOnStartAll),
        mailpitSmtpPort: cfg.mailpitSmtpPort || DEFAULT_MAILPIT_SMTP_PORT,
        mailpitHttpPort: cfg.mailpitHttpPort || DEFAULT_MAILPIT_HTTP_PORT,
        mailpitStorageMode: nextMode,
        mailpitMaxMessages: cfg.mailpitMaxMessages || DEFAULT_MAILPIT_MAX_MESSAGES,
      });
      await Promise.all([loadStatus(false, true), onRefreshDashboard()]);
      const modeLabel = nextMode === "ephemeral" ? "Clear on Stop" : "Keep History";
      if (res.warnings?.length) {
        onNotify("warn", `Mode ${modeLabel} disimpan dengan catatan: ${res.warnings.join(" | ")}`);
      } else {
        const restartedSuffix = res.restarted?.length
          ? ` (${res.restarted.join(", ")} dimuat ulang)`
          : "";
        onNotify("ok", `Mode penyimpanan diubah ke ${modeLabel}${restartedSuffix}.`);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const isBusy = busyKey !== null;
  const smtpPort = status?.smtpPort || DEFAULT_MAILPIT_SMTP_PORT;
  const httpPort = status?.httpPort || DEFAULT_MAILPIT_HTTP_PORT;
  const storageMode = normalizeMailpitStorageMode(status?.storageMode);
  const recipients = status?.recipients ?? [];
  const totalMessages = status?.totalMessages ?? 0;

  const statusDotClass = !status
    ? "dot dot-muted"
    : !status.installed
      ? "dot dot-warn"
      : status.running
        ? "dot dot-ok"
        : "dot dot-muted";

  const statusLabel = !status
    ? "Memeriksa..."
    : !status.installed
      ? "Not Installed"
      : status.running
        ? `Running · 127.0.0.1:${smtpPort}`
        : "Stopped";

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Local Mailpit</h2>
          <p className="page-desc">
            SMTP trap on-demand dengan webmail lokal{" "}
            <span className="mono">{status?.webmailUrl || "http://mail.test"}</span> dan multi-inbox
            penerima virtual.
          </p>
        </div>
      </div>

      <section className="panel mailpit-card">
        <div className="panel-header mailpit-card-header">
          <div className="mailpit-header-title">
            <h3 className="panel-title">Local Mailpit</h3>
            <span className="mailpit-status-inline">
              <span className={statusDotClass} aria-hidden="true" />
              <span className="mono tabular">{statusLabel}</span>
            </span>
          </div>

          <div className="mailpit-header-meta">
            <span className="pill pill-muted mono tabular">
              SMTP: {smtpPort} · Web UI: {httpPort}
            </span>
            {status?.installed && (
              <button
                type="button"
                className={`btn btn-sm ${status.running ? "btn-danger-ghost" : "btn-success"}`}
                disabled={isBusy}
                onClick={() => void handleStartStop()}
              >
                {busyKey === "toggle"
                  ? status.running
                    ? "Stopping..."
                    : "Starting..."
                  : status.running
                    ? "Stop Mailpit"
                    : "Start Mailpit"}
              </button>
            )}
          </div>
        </div>

        <div className="panel-body mailpit-body">
          {initialLoading && !status ? (
            <div className="mailpit-loading-box muted">Memuat status Local Mailpit...</div>
          ) : !status?.installed ? (
            <div className="mailpit-install-box">
              <div className="mailpit-install-copy">
                <p className="mailpit-install-title">Mailpit berjalan on-demand (0 MB RAM saat tidak dipakai)</p>
                <p className="muted mailpit-install-desc">
                  Biner resmi Windows <span className="mono">mailpit.exe</span> hanya diunduh saat
                  dibutuhkan, diverifikasi SHA-256 terhadap checksum resmi GitHub Releases, dan tidak
                  memakan memori ketika berhenti.
                </p>
              </div>
              <div className="mailpit-action-bar">
                <button
                  type="button"
                  className="btn btn-primary mailpit-action-btn"
                  disabled={isBusy}
                  onClick={() => void handleInstall()}
                >
                  {busyKey === "install" ? (
                    <>
                      <span className="diag-spinner" aria-hidden="true" />
                      <span>Mengunduh &amp; verifikasi SHA-256...</span>
                    </>
                  ) : (
                    "Install Mailpit"
                  )}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost mailpit-action-btn"
                  disabled={isBusy}
                  onClick={() => void handleImportBinary()}
                >
                  {busyKey === "import" ? (
                    <>
                      <span className="diag-spinner" aria-hidden="true" />
                      <span>Mengimpor...</span>
                    </>
                  ) : (
                    "Import ZIP / EXE"
                  )}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost mailpit-action-btn"
                  disabled={isBusy}
                  onClick={() => void handleOpenReleases()}
                >
                  Releases Link
                </button>
              </div>
            </div>
          ) : (
            <>
              <div className="mailpit-action-bar">
                <button
                  type="button"
                  className="btn btn-primary mailpit-action-btn"
                  disabled={isBusy}
                  onClick={() => void handleOpenWebmail("")}
                >
                  {busyKey === "open" ? "Membuka Webmail..." : "Open Webmail"}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost mailpit-action-btn"
                  disabled={isBusy || !status.running || totalMessages <= 0}
                  onClick={() => void handleClearInbox()}
                >
                  {busyKey === "clear" ? "Clearing..." : "Clear Inbox"}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost mailpit-action-btn"
                  disabled={isBusy}
                  onClick={() => void handleImportBinary()}
                >
                  {busyKey === "import" ? (
                    <>
                      <span className="diag-spinner" aria-hidden="true" />
                      <span>Mengimpor...</span>
                    </>
                  ) : (
                    "Import ZIP / EXE"
                  )}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost mailpit-action-btn"
                  disabled={isBusy}
                  onClick={() => void handleOpenReleases()}
                >
                  Releases Link
                </button>
              </div>

              <div className="mailpit-storage-row">
                <div className="mailpit-storage-controls">
                  <span className="mailpit-storage-label">Storage Mode</span>
                  <div
                    className="provider-switch"
                    role="radiogroup"
                    aria-label="Mailpit Storage Mode"
                  >
                    <button
                      type="button"
                      role="radio"
                      aria-checked={storageMode === "persistent"}
                      className={`provider-option mailpit-mode-option ${storageMode === "persistent" ? "active" : ""}`}
                      disabled={isBusy}
                      onClick={() => void handleChangeStorageMode("persistent")}
                    >
                      Keep History
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={storageMode === "ephemeral"}
                      className={`provider-option mailpit-mode-option ${storageMode === "ephemeral" ? "active" : ""}`}
                      disabled={isBusy}
                      onClick={() => void handleChangeStorageMode("ephemeral")}
                    >
                      Clear on Stop
                    </button>
                  </div>
                </div>
                <p className="mailpit-storage-hint muted">
                  {storageMode === "ephemeral"
                    ? "In-memory: seluruh email uji dibersihkan otomatis saat Mailpit berhenti."
                    : `Persisten SQLite lokal (maks ${status.maxMessages} pesan) tetap tersimpan antar sesi.`}
                </p>
              </div>

              {status.running && status.statusError && (
                <div className="notice notice-warn" role="status">
                  <span>{status.statusError}</span>
                </div>
              )}

              <div className="mailpit-inbox-section">
                <div className="mailpit-inbox-head">
                  <div className="mailpit-inbox-meta">
                    <span className="mailpit-inbox-title">Active Multi-Inbox</span>
                    <span className="muted tabular">{formatMailpitSummaryLine(status)}</span>
                  </div>
                  <button
                    type="button"
                    className="btn btn-xs btn-ghost mailpit-action-btn"
                    disabled={isBusy}
                    onClick={() => void loadStatus(false, false)}
                  >
                    Refresh
                  </button>
                </div>

                <div className="mailpit-recipients-box">
                  {!status.running ? (
                    <div className="mailpit-recipients-empty muted">
                      Mailpit sedang berhenti (0 MB RAM). Klik <strong>Open Webmail</strong> atau{" "}
                      <strong>Start Mailpit</strong> untuk mulai menangkap email pada{" "}
                      <span className="mono">127.0.0.1:{smtpPort}</span>.
                    </div>
                  ) : recipients.length === 0 ? (
                    <div className="mailpit-recipients-empty muted">
                      Belum ada penerima aktif. Kirim email uji ke{" "}
                      <span className="mono">127.0.0.1:{smtpPort}</span> atau gunakan{" "}
                      <strong>Sync .env Mail</strong> pada kartu proyek PHP/Laravel.
                    </div>
                  ) : (
                    <div className="mailpit-recipients-list">
                      {recipients.map((rec) => {
                        const recipientTitle = rec.name
                          ? `${rec.name} <${rec.address}> — ${rec.unread} belum dibaca`
                          : `${rec.address} — ${rec.unread} belum dibaca`;
                        const latestOtp = normalizeMailpitOtp(rec.latestOtp);
                        const isCopied = copiedRecipientKey === rec.address.toLowerCase();
                        return (
                          <div key={rec.address} className="mailpit-recipient-item">
                            <button
                              type="button"
                              className="mailpit-recipient-pill mono tabular"
                              disabled={isBusy}
                              title={recipientTitle}
                              onClick={() => void handleOpenWebmail(rec.address)}
                            >
                              {rec.unread > 0 && <span className="dot dot-ok" aria-hidden="true" />}
                              <span className="mailpit-recipient-addr">{rec.address}</span>
                              <span className="mailpit-recipient-count">({rec.total})</span>
                            </button>
                            {latestOtp && (
                              <button
                                type="button"
                                className={`mailpit-otp-btn mono tabular${isCopied ? " is-copied" : ""}`}
                                aria-label={`Salin kode OTP ${latestOtp} untuk ${rec.address}`}
                                title={`Salin kode OTP ${latestOtp}`}
                                onClick={() => void handleCopyOtp(rec.address, latestOtp)}
                              >
                                <span className="mailpit-otp-btn-sizer" aria-hidden="true">
                                  Copy OTP ({latestOtp})
                                </span>
                                <span className="mailpit-otp-btn-label">
                                  {isCopied ? "Copied" : `Copy OTP (${latestOtp})`}
                                </span>
                              </button>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              </div>
            </>
          )}
        </div>
      </section>
    </div>
  );
});
