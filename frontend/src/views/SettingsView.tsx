import {
  type FormEvent,
  Suspense,
  lazy,
  memo,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { AppearanceSettingsCard } from "../components/AppearanceSettingsCard";
import { HavenAMPLogo } from "../components/HavenAMPLogo";
import { PortConflictBanner } from "../components/PortConflictBanner";
import {
  DEFAULT_MAILPIT_HTTP_PORT,
  DEFAULT_MAILPIT_MAX_MESSAGES,
  DEFAULT_MAILPIT_SMTP_PORT,
  MAX_MAILPIT_MAX_MESSAGES,
  normalizeMailpitStorageMode,
} from "../lib/mailpitHelpers";
import {
  formatError,
  getPHPVersions,
  havenampApi,
  subscribeWailsEvent,
} from "../lib/wailsBridge";
import type { AppearanceSettings } from "../types/appearance";
import type { PHPVersionsOverview } from "../types/runtimeControl";
import "../styles/settings.css";
import type {
  AppConfig,
  HealthReport,
  MemoryProfile,
  PHPQuickConfig,
  PortConflictInfo,
  SSLStatus,
  SettingsPayload,
  SettingsResult,
} from "../types/havenamp";

const ModulesView = lazy(() =>
  import("./ModulesView").then((m) => ({ default: m.ModulesView }))
);
const RuntimeControlTab = lazy(() =>
  import("../components/RuntimeControlTab").then((m) => ({ default: m.RuntimeControlTab }))
);

const HEALTH_CACHE_TTL_MS = 60_000;
let cachedHealthState: { report: HealthReport; fetchedAt: number } | null = null;

function readFreshHealthCache(): HealthReport | null {
  if (!cachedHealthState) {
    return null;
  }
  if (Date.now() - cachedHealthState.fetchedAt >= HEALTH_CACHE_TTL_MS) {
    return null;
  }
  return cachedHealthState.report;
}

interface SettingsViewProps {
  runtimeRoot: string;
  appVersion: string;
  httpPort?: number;
  adminerAvailable?: boolean | null;
  onAdminerStatusChange?: (available: boolean) => void;
  onSslStatusChange?: (status: SSLStatus) => void;
  droppedZipPath: string | null;
  onConsumeZipDrop: () => void;
  onRefreshDashboard: () => Promise<void>;
  onOpenUpdater: () => void;
  onNavigateProjects: () => void;
  appearance: AppearanceSettings;
  onAppearanceChange: (next: AppearanceSettings) => void;
  onReleaseBackgroundVideo: () => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

function normalizeMemoryProfile(profile?: string): MemoryProfile {
  return profile === "low" ? "low" : "balanced";
}

function configToForm(cfg: AppConfig): SettingsPayload {
  return {
    httpPort: cfg.ports.http,
    httpsPort: cfg.ports.https,
    mysqlPort: cfg.ports.mysql,
    phpCgiBasePort: cfg.ports.phpCgiBase,
    phpPoolWorkers: cfg.phpPoolWorkers,
    memoryProfile: normalizeMemoryProfile(cfg.memoryProfile),
    syncUserPath: cfg.syncUserPath,
    minimizeToTray: cfg.minimizeToTray,
    startMinimized: Boolean(cfg.startMinimized),
    autoStartServices: Boolean(cfg.autoStartServices),
    skipMysqlOnStartAll: Boolean(cfg.skipMysqlOnStartAll),
    mailpitSmtpPort: cfg.mailpitSmtpPort || DEFAULT_MAILPIT_SMTP_PORT,
    mailpitHttpPort: cfg.mailpitHttpPort || DEFAULT_MAILPIT_HTTP_PORT,
    mailpitStorageMode: normalizeMailpitStorageMode(cfg.mailpitStorageMode),
    mailpitMaxMessages: cfg.mailpitMaxMessages || DEFAULT_MAILPIT_MAX_MESSAGES,
  };
}

const DEFAULT_FORM: SettingsPayload = {
  httpPort: 80,
  httpsPort: 443,
  mysqlPort: 3306,
  phpCgiBasePort: 9001,
  phpPoolWorkers: 4,
  memoryProfile: "balanced",
  syncUserPath: true,
  minimizeToTray: true,
  startMinimized: false,
  autoStartServices: false,
  skipMysqlOnStartAll: false,
  mailpitSmtpPort: DEFAULT_MAILPIT_SMTP_PORT,
  mailpitHttpPort: DEFAULT_MAILPIT_HTTP_PORT,
  mailpitStorageMode: "persistent",
  mailpitMaxMessages: DEFAULT_MAILPIT_MAX_MESSAGES,
};

const DEFAULT_PHP_QUICK: PHPQuickConfig = {
  uploadMaxFilesize: "64M",
  postMaxSize: "64M",
  memoryLimit: "256M",
  displayErrors: false,
};

const UPLOAD_MAX_OPTIONS = ["64M", "256M", "512M"];
const MEMORY_LIMIT_OPTIONS = ["256M", "512M", "1G"];

interface DownloadSourceLink {
  label: string;
  ariaLabel: string;
  url: string;
}

interface DownloadSourceItem {
  key: string;
  name: string;
  description: string;
  links: DownloadSourceLink[];
}

const DOWNLOAD_SOURCES: DownloadSourceItem[] = [
  {
    key: "havenamp",
    name: "HavenAMP Releases",
    description:
      "Semua versi rilis HavenAMP, paket Core ZIP, Full ZIP, dan file verifikasi checksums.sha256.",
    links: [
      {
        label: "Buka Releases",
        ariaLabel: "Buka Releases HavenAMP di browser eksternal",
        url: "https://github.com/myubitanfidz/HavenAMP/releases",
      },
    ],
  },
  {
    key: "php",
    name: "PHP (Windows Binaries)",
    description:
      "Pilihan versi rilis PHP serta arsip paket biner Windows (NTS/TS) untuk dipasang lewat menu Modules.",
    links: [
      {
        label: "php.net",
        ariaLabel: "Buka php.net di browser eksternal",
        url: "https://www.php.net/",
      },
      {
        label: "PHP Windows",
        ariaLabel: "Buka PHP Windows binaries di browser eksternal",
        url: "https://www.php.net/~windows/",
      },
    ],
  },
  {
    key: "mysql",
    name: "MySQL Community Server",
    description:
      "Pemilih versi LTS atau rilis terbaru serta arsip ZIP Windows untuk runtime database MySQL.",
    links: [
      {
        label: "Buka Unduhan",
        ariaLabel: "Buka Unduhan MySQL Community Server di browser eksternal",
        url: "https://dev.mysql.com/downloads/mysql/",
      },
    ],
  },
  {
    key: "nginx",
    name: "Nginx Downloads",
    description:
      "Daftar versi Mainline dan Stable termasuk paket ZIP Windows resmi.",
    links: [
      {
        label: "Buka Unduhan",
        ariaLabel: "Buka Unduhan Nginx di browser eksternal",
        url: "https://nginx.org/en/download.html",
      },
    ],
  },
];

export const SettingsView = memo(function SettingsView({
  runtimeRoot,
  appVersion,
  httpPort = 80,
  adminerAvailable = null,
  onAdminerStatusChange,
  onSslStatusChange,
  droppedZipPath,
  onConsumeZipDrop,
  onRefreshDashboard,
  onOpenUpdater,
  onNavigateProjects,
  appearance,
  onAppearanceChange,
  onReleaseBackgroundVideo,
  onNotify,
}: SettingsViewProps) {
  const rawVer = (appVersion || "").trim().replace(/^v/i, "");
  const versionLabel = rawVer ? `v${rawVer}` : "...";
  const [tab, setTab] = useState<"general" | "runtime" | "modules">("general");
  const [form, setForm] = useState<SettingsPayload>(DEFAULT_FORM);
  const [phpQuickForm, setPhpQuickForm] = useState<PHPQuickConfig>(DEFAULT_PHP_QUICK);
  const [conflicts, setConflicts] = useState<PortConflictInfo[]>([]);
  const [health, setHealth] = useState<HealthReport | null>(() => readFreshHealthCache());
  const [healthSettled, setHealthSettled] = useState<boolean>(() => readFreshHealthCache() !== null);
  const [phpOverview, setPhpOverview] = useState<PHPVersionsOverview | null>(null);
  const [phpOverviewLoading, setPhpOverviewLoading] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const uploadMaxId = useId();
  const memoryLimitId = useId();
  const trustDialogTitleId = useId();
  const trustDialogRef = useRef<HTMLDialogElement | null>(null);
  const phpQuickCardRef = useRef<HTMLFormElement | null>(null);
  const mountedRef = useRef(true);
  const phpQuickLoadedRef = useRef(false);
  const phpOverviewLoadedRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (droppedZipPath) {
      setTab("modules");
    }
  }, [droppedZipPath]);

  const loadSettings = useCallback(async () => {
    try {
      const cfg = await havenampApi.GetSettings();
      if (!mountedRef.current) {
        return;
      }
      setForm(configToForm(cfg));
    } catch (err) {
      if (mountedRef.current) {
        onNotify("err", formatError(err));
      }
    }
  }, [onNotify]);

  const loadPHPQuick = useCallback(async () => {
    try {
      const cfg = await havenampApi.GetPHPQuickConfig();
      if (!mountedRef.current) {
        return;
      }
      phpQuickLoadedRef.current = true;
      setPhpQuickForm(cfg);
    } catch {
      // Keep defaults if PHP ini has not been initialized yet.
    }
  }, []);

  const loadPortConflicts = useCallback(async () => {
    try {
      const list = await havenampApi.GetPortConflicts();
      if (!mountedRef.current) {
        return;
      }
      setConflicts(Array.isArray(list) ? list : list ? [list] : []);
    } catch {
      // Non-fatal if conflict probe is unavailable.
    }
  }, []);

  const loadPHPOverview = useCallback(async () => {
    if (mountedRef.current) {
      setPhpOverviewLoading(true);
    }
    try {
      const overview = await getPHPVersions();
      if (!mountedRef.current) {
        return;
      }
      phpOverviewLoadedRef.current = true;
      setPhpOverview(overview);
    } catch {
      // Non-fatal if PHP discovery is unavailable during initial mount.
    } finally {
      if (mountedRef.current) {
        setPhpOverviewLoading(false);
      }
    }
  }, []);

  const runHealthCheck = useCallback(async () => {
    if (mountedRef.current) {
      setBusyKey("health");
    }
    try {
      const report = await havenampApi.RunHealthCheck();
      cachedHealthState = { report, fetchedAt: Date.now() };
      if (!mountedRef.current) {
        return;
      }
      setHealth(report);
      const adminerItem = report.items.find((item) => item.key === "adminer");
      if (adminerItem) {
        onAdminerStatusChange?.(adminerItem.status === "ok");
      }
    } catch (err) {
      if (mountedRef.current) {
        onNotify("err", formatError(err));
      }
    } finally {
      if (mountedRef.current) {
        setHealthSettled(true);
        setBusyKey(null);
      }
    }
  }, [onAdminerStatusChange, onNotify]);

  useEffect(() => {
    let cancelled = false;
    void havenampApi
      .GetSettings()
      .then((cfg) => {
        if (!cancelled) {
          setForm(configToForm(cfg));
        }
      })
      .catch((err) => {
        if (!cancelled) {
          onNotify("err", formatError(err));
        }
      });

    void havenampApi
      .GetPortConflicts()
      .then((list) => {
        if (!cancelled) {
          setConflicts(Array.isArray(list) ? list : list ? [list] : []);
        }
      })
      .catch(() => {
        // Non-fatal if conflict probe is unavailable.
      });

    const unsub = subscribeWailsEvent<PortConflictInfo[] | PortConflictInfo>(
      "havenamp:port-conflict",
      (payload) => {
        if (!cancelled) {
          setConflicts(Array.isArray(payload) ? payload : payload ? [payload] : []);
        }
      }
    );

    return () => {
      cancelled = true;
      unsub();
    };
  }, [onNotify]);

  // Muat PHP overview secara lazy hanya ketika sub-tab runtime atau modules dibuka.
  useEffect(() => {
    if ((tab !== "runtime" && tab !== "modules") || phpOverviewLoadedRef.current) {
      return;
    }
    let cancelled = false;
    setPhpOverviewLoading(true);
    void getPHPVersions()
      .then((overview) => {
        if (cancelled) {
          return;
        }
        phpOverviewLoadedRef.current = true;
        setPhpOverview(overview);
      })
      .catch(() => {
        // Non-fatal if PHP discovery is unavailable.
      })
      .finally(() => {
        if (!cancelled) {
          setPhpOverviewLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [tab]);

  // Muat pengaturan cepat php.ini secara lazy saat kartu masuk viewport / tab runtime dipilih.
  useEffect(() => {
    if (phpQuickLoadedRef.current) {
      return;
    }
    let cancelled = false;
    const triggerLoad = () => {
      if (cancelled || phpQuickLoadedRef.current) {
        return;
      }
      phpQuickLoadedRef.current = true;
      void havenampApi
        .GetPHPQuickConfig()
        .then((cfg) => {
          if (!cancelled) {
            setPhpQuickForm(cfg);
          }
        })
        .catch(() => {
          // Keep defaults if PHP ini has not been initialized yet.
        });
    };

    if (tab === "runtime") {
      triggerLoad();
      return () => {
        cancelled = true;
      };
    }
    if (tab !== "general") {
      return;
    }
    const cardEl = phpQuickCardRef.current;
    if (!cardEl || typeof IntersectionObserver !== "function") {
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          observer.disconnect();
          triggerLoad();
        }
      },
      { rootMargin: "120px" }
    );
    observer.observe(cardEl);
    return () => {
      cancelled = true;
      observer.disconnect();
    };
  }, [tab]);

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusyKey("save");
    try {
      const res = await havenampApi.UpdateSettings(form);
      if (res?.config) {
        setForm(configToForm(res.config));
      }
      await onRefreshDashboard();
      await Promise.all([runHealthCheck(), loadPortConflicts(), loadPHPOverview()]);

      const notes: string[] = [];
      if (res.restarted?.length) {
        notes.push(`direstart: ${res.restarted.join(", ")}`);
      }
      if (res.warnings?.length) {
        onNotify("warn", `Pengaturan tersimpan dengan catatan: ${res.warnings.join(" | ")}`);
      } else {
        const suffix = notes.length > 0 ? ` (${notes.join("; ")})` : "";
        onNotify("ok", `Pengaturan berhasil disimpan${suffix}.`);
      }
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleReset = async () => {
    setBusyKey("reset");
    try {
      const res = await havenampApi.ResetDefaultSettings();
      setForm(configToForm(res.config));
      await onRefreshDashboard();
      await Promise.all([runHealthCheck(), loadPortConflicts()]);
      onNotify(
        "ok",
        "Pengaturan dikembalikan ke nilai bawaan (80, 443, 3306, 9001, 4 worker, Balanced)."
      );
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleSavePHPQuick = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setBusyKey("php-quick");
    try {
      const updated = await havenampApi.UpdatePHPQuickConfig({
        ...phpQuickForm,
        postMaxSize: phpQuickForm.uploadMaxFilesize,
      });
      setPhpQuickForm(updated);
      await onRefreshDashboard();
      onNotify("ok", "Pengaturan php.ini disimpan dan PHP berhasil dimuat ulang.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleConflictsResolved = async (res: SettingsResult) => {
    if (res?.config?.ports) {
      setForm(configToForm(res.config));
    } else {
      await loadSettings();
    }
    setConflicts([]);
    await onRefreshDashboard();
    await Promise.all([runHealthCheck(), loadPortConflicts()]);
  };

  const parseNum = (value: string, fallback: number): number => {
    const parsed = Number.parseInt(value, 10);
    return Number.isFinite(parsed) ? parsed : fallback;
  };

  const handleOpenExternalUrl = (url: string) => {
    void havenampApi.OpenExternalURL(url).catch((err) => onNotify("err", formatError(err)));
  };

  const handleOpenRuntimeBin = () => {
    const root = runtimeRoot.trim().replace(/[\\/]+$/, "");
    const req = root
      ? havenampApi.OpenFolderInExplorer(`${root}\\bin`)
      : havenampApi.OpenRuntimeFolder();
    void req.catch((err) => onNotify("err", formatError(err)));
  };

  const handleModulesRefresh = useCallback(async () => {
    await Promise.all([onRefreshDashboard(), runHealthCheck(), loadPHPOverview()]);
  }, [loadPHPOverview, onRefreshDashboard, runHealthCheck]);

  const handleOpenTrustCADialog = () => {
    const dialog = trustDialogRef.current;
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  };

  const handleConfirmTrustRootCA = async () => {
    trustDialogRef.current?.close();
    setBusyKey("trust-ca");
    try {
      const next = await havenampApi.TrustLocalRootCA();
      onSslStatusChange?.(next);
      await Promise.all([runHealthCheck(), onRefreshDashboard()]);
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

  const isBusy = busyKey !== null;
  const healthAdminerItem = health?.items.find((item) => item.key === "adminer");
  const resolvedAdminerAvailable = healthAdminerItem
    ? healthAdminerItem.status === "ok"
    : adminerAvailable;

  return (
    <div className="page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Settings</h2>
          <p className="page-desc">
            Configure service ports, PHP pool workers, system preferences, and runtime modules.
          </p>
        </div>

        <div className="btn-row" style={{ alignItems: "center" }}>
          <div className="tab-bar" role="tablist" aria-label="Settings sections">
            <button
              type="button"
              role="tab"
              aria-selected={tab === "general"}
              className={`tab-btn ${tab === "general" ? "active" : ""}`}
              onClick={() => setTab("general")}
            >
              General & Health
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === "runtime"}
              className={`tab-btn ${tab === "runtime" ? "active" : ""}`}
              onClick={() => setTab("runtime")}
            >
              Kontrol Runtime
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === "modules"}
              className={`tab-btn ${tab === "modules" ? "active" : ""}`}
              onClick={() => setTab("modules")}
            >
              Modules & PHP
            </button>
          </div>

          <button
            type="button"
            className="btn btn-ghost"
            onClick={() => onOpenUpdater?.()}
            title="Cek dan pasang pembaruan HavenAMP"
          >
            <span>Cek &amp; Update</span>
            <span className="pill pill-round pill-muted">{versionLabel}</span>
          </button>

          <button
            type="button"
            className="btn btn-ghost"
            onClick={() =>
              havenampApi.OpenRuntimeFolder().catch((err) => onNotify("err", formatError(err)))
            }
          >
            Open Runtime Folder
          </button>
        </div>
      </div>

      {tab === "modules" ? (
        <Suspense fallback={<div className="empty-state">Loading modules...</div>}>
          <ModulesView
            runtimeRoot={runtimeRoot}
            httpPort={form.httpPort || httpPort}
            adminerAvailable={resolvedAdminerAvailable}
            adminerLoading={resolvedAdminerAvailable === null && busyKey === "health" && !healthSettled}
            onAdminerStatusChange={onAdminerStatusChange}
            droppedZipPath={droppedZipPath}
            onConsumeZipDrop={onConsumeZipDrop}
            onRefreshDashboard={handleModulesRefresh}
            onNotify={onNotify}
          />
        </Suspense>
      ) : tab === "runtime" ? (
        <Suspense fallback={<div className="empty-state">Loading runtime controls...</div>}>
          <RuntimeControlTab
            phpOverview={phpOverview}
            phpOverviewLoading={phpOverviewLoading}
            onOverviewChange={setPhpOverview}
            onRefreshDashboard={onRefreshDashboard}
            onNotify={onNotify}
          />
        </Suspense>
      ) : (
        <div className="section-group">
          <PortConflictBanner
            conflicts={conflicts}
            onResolved={handleConflictsResolved}
            onProcessStopped={async () => {
              await Promise.all([onRefreshDashboard(), runHealthCheck(), loadPortConflicts()]);
            }}
            onNotify={onNotify}
          />

          <form className="section-group" onSubmit={handleSave}>
            <section>
              <div
                style={{
                  display: "flex",
                  alignItems: "baseline",
                  justifyContent: "space-between",
                  gap: 12,
                  marginBottom: 12,
                  flexWrap: "wrap",
                }}
              >
                <h3 className="panel-title">Network & PHP Pool</h3>
                <span className="mono subtle truncate" title={runtimeRoot || "-"}>
                  {runtimeRoot || "-"}
                </span>
              </div>

              <div className="form-grid">
                <div className="form-field">
                  <label htmlFor="httpPort">HTTP Port (Nginx)</label>
                  <input
                    id="httpPort"
                    type="number"
                    min={1}
                    max={65535}
                    className="input-text mono"
                    value={form.httpPort}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, httpPort: parseNum(e.target.value, 80) })}
                  />
                </div>

                <div className="form-field">
                  <label htmlFor="httpsPort">HTTPS Port (SSL)</label>
                  <input
                    id="httpsPort"
                    type="number"
                    min={1}
                    max={65535}
                    className="input-text mono"
                    value={form.httpsPort}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, httpsPort: parseNum(e.target.value, 443) })}
                  />
                </div>

                <div className="form-field">
                  <label htmlFor="mysqlPort">MySQL Port</label>
                  <input
                    id="mysqlPort"
                    type="number"
                    min={1}
                    max={65535}
                    className="input-text mono"
                    value={form.mysqlPort}
                    disabled={isBusy}
                    onChange={(e) =>
                      setForm({ ...form, mysqlPort: parseNum(e.target.value, 3306) })
                    }
                  />
                </div>

                <div className="form-field">
                  <label htmlFor="phpCgiBasePort">PHP-CGI Pool Base Port</label>
                  <input
                    id="phpCgiBasePort"
                    type="number"
                    min={1}
                    max={65535}
                    className="input-text mono"
                    value={form.phpCgiBasePort}
                    disabled={isBusy}
                    onChange={(e) =>
                      setForm({ ...form, phpCgiBasePort: parseNum(e.target.value, 9001) })
                    }
                  />
                </div>

                <div className="form-field">
                  <label htmlFor="phpPoolWorkers">PHP Workers (1-16)</label>
                  <input
                    id="phpPoolWorkers"
                    type="number"
                    min={1}
                    max={16}
                    className="input-text mono"
                    value={form.phpPoolWorkers}
                    disabled={isBusy}
                    onChange={(e) =>
                      setForm({ ...form, phpPoolWorkers: parseNum(e.target.value, 4) })
                    }
                  />
                </div>
              </div>

              <div className="memory-profile-block">
                <div className="memory-profile-row">
                  <span className="memory-profile-label">Memory Profile</span>
                  <div className="provider-switch" role="radiogroup" aria-label="Memory Profile">
                    <button
                      type="button"
                      role="radio"
                      aria-checked={normalizeMemoryProfile(form.memoryProfile) === "balanced"}
                      className={`provider-option memory-profile-option ${normalizeMemoryProfile(form.memoryProfile) === "balanced" ? "active" : ""}`}
                      disabled={isBusy}
                      onClick={() => setForm({ ...form, memoryProfile: "balanced" })}
                    >
                      Balanced
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={normalizeMemoryProfile(form.memoryProfile) === "low"}
                      className={`provider-option memory-profile-option ${normalizeMemoryProfile(form.memoryProfile) === "low" ? "active" : ""}`}
                      disabled={isBusy}
                      onClick={() => setForm({ ...form, memoryProfile: "low" })}
                    >
                      Low Memory
                    </button>
                  </div>
                </div>
                <p className="memory-profile-hint">
                  {normalizeMemoryProfile(form.memoryProfile) === "low"
                    ? "48 MB InnoDB buffer pool, maks 2 worker PHP (nilai worker tersimpan tetap aman)."
                    : "Standar: 128 MB InnoDB buffer pool, maks 100 koneksi MySQL, seluruh worker PHP aktif."}
                </p>
              </div>
            </section>

            <hr style={{ border: 0, borderTop: "1px solid var(--border)", margin: 0 }} />

            <section>
              <h3 className="panel-title" style={{ marginBottom: 12 }}>
                Local Mailpit
              </h3>

              <div className="form-grid">
                <div className="form-field">
                  <label htmlFor="mailpitSmtpPort">Mailpit SMTP Port</label>
                  <input
                    id="mailpitSmtpPort"
                    type="number"
                    min={1}
                    max={65535}
                    className="input-text mono"
                    value={form.mailpitSmtpPort ?? DEFAULT_MAILPIT_SMTP_PORT}
                    disabled={isBusy}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        mailpitSmtpPort: parseNum(e.target.value, DEFAULT_MAILPIT_SMTP_PORT),
                      })
                    }
                  />
                </div>

                <div className="form-field">
                  <label htmlFor="mailpitHttpPort">Mailpit HTTP Port</label>
                  <input
                    id="mailpitHttpPort"
                    type="number"
                    min={1}
                    max={65535}
                    className="input-text mono"
                    value={form.mailpitHttpPort ?? DEFAULT_MAILPIT_HTTP_PORT}
                    disabled={isBusy}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        mailpitHttpPort: parseNum(e.target.value, DEFAULT_MAILPIT_HTTP_PORT),
                      })
                    }
                  />
                </div>

                <div className="form-field">
                  <label htmlFor="mailpitMaxMessages">Max Stored Messages</label>
                  <input
                    id="mailpitMaxMessages"
                    type="number"
                    min={1}
                    max={MAX_MAILPIT_MAX_MESSAGES}
                    className="input-text mono"
                    value={form.mailpitMaxMessages ?? DEFAULT_MAILPIT_MAX_MESSAGES}
                    disabled={isBusy}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        mailpitMaxMessages: parseNum(e.target.value, DEFAULT_MAILPIT_MAX_MESSAGES),
                      })
                    }
                  />
                </div>
              </div>

              <div className="memory-profile-block">
                <div className="memory-profile-row">
                  <span className="memory-profile-label">Storage Mode</span>
                  <div className="provider-switch" role="radiogroup" aria-label="Mailpit Storage Mode">
                    <button
                      type="button"
                      role="radio"
                      aria-checked={
                        normalizeMailpitStorageMode(form.mailpitStorageMode) === "persistent"
                      }
                      className={`provider-option memory-profile-option ${normalizeMailpitStorageMode(form.mailpitStorageMode) === "persistent" ? "active" : ""}`}
                      disabled={isBusy}
                      onClick={() => setForm({ ...form, mailpitStorageMode: "persistent" })}
                    >
                      Keep History
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={
                        normalizeMailpitStorageMode(form.mailpitStorageMode) === "ephemeral"
                      }
                      className={`provider-option memory-profile-option ${normalizeMailpitStorageMode(form.mailpitStorageMode) === "ephemeral" ? "active" : ""}`}
                      disabled={isBusy}
                      onClick={() => setForm({ ...form, mailpitStorageMode: "ephemeral" })}
                    >
                      Clear on Stop
                    </button>
                  </div>
                </div>
                <p className="memory-profile-hint">
                  {normalizeMailpitStorageMode(form.mailpitStorageMode) === "ephemeral"
                    ? "In-memory: email uji otomatis dihapus setiap kali Mailpit dihentikan."
                    : "Persisten: riwayat email uji disimpan di database SQLite lokal hingga batas pesan."}
                </p>
              </div>
            </section>

            <hr style={{ border: 0, borderTop: "1px solid var(--border)", margin: 0 }} />

            <section>
              <h3 className="panel-title" style={{ marginBottom: 12 }}>
                System Behavior
              </h3>

              <div className="settings-behavior-grid">
                <label className="check-label">
                  <input
                    type="checkbox"
                    checked={form.syncUserPath}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, syncUserPath: e.target.checked })}
                  />
                  <span>Sync PHP &amp; MySQL to Windows User PATH</span>
                </label>

                <label className="check-label">
                  <input
                    type="checkbox"
                    checked={form.minimizeToTray}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, minimizeToTray: e.target.checked })}
                  />
                  <span>Minimize to System Tray when closing window</span>
                </label>

                <label className="check-label">
                  <input
                    type="checkbox"
                    checked={Boolean(form.startMinimized)}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, startMinimized: e.target.checked })}
                  />
                  <span>Start minimized to system tray</span>
                </label>

                <label className="check-label">
                  <input
                    type="checkbox"
                    checked={Boolean(form.autoStartServices)}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, autoStartServices: e.target.checked })}
                  />
                  <span>Auto-start services on launch</span>
                </label>

                <label className="check-label">
                  <input
                    type="checkbox"
                    checked={Boolean(form.skipMysqlOnStartAll)}
                    disabled={isBusy}
                    onChange={(e) => setForm({ ...form, skipMysqlOnStartAll: e.target.checked })}
                  />
                  <span>Skip MySQL on Start All (On-demand database)</span>
                </label>
              </div>

              <div className="btn-row">
                <button type="submit" className="btn btn-primary" disabled={isBusy}>
                  {busyKey === "save" ? "Saving & Applying..." : "Save & Apply"}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost"
                  disabled={isBusy}
                  onClick={handleReset}
                >
                  {busyKey === "reset" ? "Resetting..." : "Reset Defaults"}
                </button>
              </div>
            </section>
          </form>

          <hr style={{ border: 0, borderTop: "1px solid var(--border)", margin: 0 }} />

          <form
            ref={phpQuickCardRef}
            className="panel php-quick-card"
            onFocusCapture={() => {
              if (!phpQuickLoadedRef.current) {
                void loadPHPQuick();
              }
            }}
            onSubmit={(e) => void handleSavePHPQuick(e)}
          >
            <div className="panel-header">
              <div>
                <h3 className="panel-title">
                  Pengaturan Cepat <span className="mono">php.ini</span>
                </h3>
                <p className="panel-subtitle">
                  Sesuaikan batas unggahan, memori PHP, dan tampilan error tanpa edit file manual.
                </p>
              </div>
              <button type="submit" className="btn btn-sm btn-primary" disabled={isBusy}>
                {busyKey === "php-quick" ? "Menyimpan..." : "Simpan & Reload PHP"}
              </button>
            </div>

            <div className="panel-body php-quick-body">
              <div className="form-grid">
                <div className="form-field">
                  <label htmlFor={uploadMaxId} className="mono">
                    upload_max_filesize
                  </label>
                  <select
                    id={uploadMaxId}
                    className="input-select mono"
                    value={phpQuickForm.uploadMaxFilesize}
                    disabled={isBusy}
                    onChange={(e) =>
                      setPhpQuickForm((prev) => ({
                        ...prev,
                        uploadMaxFilesize: e.target.value,
                        postMaxSize: e.target.value,
                      }))
                    }
                  >
                    {!UPLOAD_MAX_OPTIONS.includes(phpQuickForm.uploadMaxFilesize) && (
                      <option value={phpQuickForm.uploadMaxFilesize}>
                        {phpQuickForm.uploadMaxFilesize}
                      </option>
                    )}
                    {UPLOAD_MAX_OPTIONS.map((opt) => (
                      <option key={opt} value={opt}>
                        {opt}
                      </option>
                    ))}
                  </select>
                  <span className="php-quick-hint">
                    <span className="mono">post_max_size</span> diselaraskan otomatis (
                    <span className="mono">{phpQuickForm.uploadMaxFilesize}</span>)
                  </span>
                </div>

                <div className="form-field">
                  <label htmlFor={memoryLimitId} className="mono">
                    memory_limit
                  </label>
                  <select
                    id={memoryLimitId}
                    className="input-select mono"
                    value={phpQuickForm.memoryLimit}
                    disabled={isBusy}
                    onChange={(e) =>
                      setPhpQuickForm((prev) => ({
                        ...prev,
                        memoryLimit: e.target.value,
                      }))
                    }
                  >
                    {!MEMORY_LIMIT_OPTIONS.includes(phpQuickForm.memoryLimit) && (
                      <option value={phpQuickForm.memoryLimit}>
                        {phpQuickForm.memoryLimit}
                      </option>
                    )}
                    {MEMORY_LIMIT_OPTIONS.map((opt) => (
                      <option key={opt} value={opt}>
                        {opt}
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              <label className="check-label">
                <input
                  type="checkbox"
                  checked={phpQuickForm.displayErrors}
                  disabled={isBusy}
                  onChange={(e) =>
                    setPhpQuickForm((prev) => ({
                      ...prev,
                      displayErrors: e.target.checked,
                    }))
                  }
                />
                <span>
                  <span className="mono">display_errors</span> (
                  {phpQuickForm.displayErrors ? "On" : "Off"})
                </span>
              </label>
            </div>
          </form>

          <hr style={{ border: 0, borderTop: "1px solid var(--border)", margin: 0 }} />

          <AppearanceSettingsCard
            settings={appearance}
            onChange={onAppearanceChange}
            onReleaseVideo={onReleaseBackgroundVideo}
            onNotify={onNotify}
          />

          <hr style={{ border: 0, borderTop: "1px solid var(--border)", margin: 0 }} />

          <section>
            <div
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                gap: 12,
                marginBottom: 12,
                flexWrap: "wrap",
              }}
            >
              <div>
                <h3 id="health-table-title" className="panel-title">
                  System Health
                </h3>
                {health && (
                  <div className="subtle" style={{ fontSize: 12, marginTop: 2 }}>
                    <span className="mono">runtime\bin</span>:{" "}
                    <strong className="mono tabular">{health.binSizeMb.toFixed(1)} MB</strong> |
                    Total <span className="mono">runtime\</span>:{" "}
                    <strong className="mono tabular">{health.totalSizeMb.toFixed(1)} MB</strong>
                  </div>
                )}
              </div>

              <div className="btn-row" style={{ alignItems: "center" }}>
                {health && (
                  <span
                    className={`pill ${
                      health.overallStatus === "ok"
                        ? "pill-ok"
                        : health.overallStatus === "warning"
                          ? "pill-warn"
                          : "pill-err"
                    }`}
                  >
                    {health.overallStatus === "ok"
                      ? "Healthy"
                      : health.overallStatus === "warning"
                        ? "Warning"
                        : "Needs Attention"}
                  </span>
                )}
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  disabled={isBusy}
                  onClick={() => void runHealthCheck()}
                >
                  {busyKey === "health"
                    ? "Scanning..."
                    : health
                      ? "Re-scan"
                      : "Periksa Kesehatan"}
                </button>
              </div>
            </div>

            <div className="panel">
              {!health ? (
                <div className="empty-state">
                  {busyKey === "health"
                    ? "Running system health audit..."
                    : "Klik \"Periksa Kesehatan\" untuk memindai ukuran runtime dan kesehatan komponen."}
                </div>
              ) : (
                <div
                  className="table-wrapper"
                  tabIndex={0}
                  role="region"
                  aria-labelledby="health-table-title"
                >
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>Component</th>
                        <th>Status</th>
                        <th>Details</th>
                      </tr>
                    </thead>
                    <tbody>
                      {health.items.map((item) => (
                        <tr key={item.key}>
                          <td>{item.title}</td>
                          <td>
                            <span
                              className={`pill ${
                                item.status === "ok"
                                  ? "pill-ok"
                                  : item.status === "warning"
                                    ? "pill-warn"
                                    : "pill-err"
                              }`}
                            >
                              {item.status === "ok"
                                ? "OK"
                                : item.status === "warning"
                                  ? "Warning"
                                  : "Error"}
                            </span>
                          </td>
                          <td className="subtle">
                            <div
                              style={{
                                display: "flex",
                                alignItems: "center",
                                justifyContent: "space-between",
                                gap: 10,
                                flexWrap: "wrap",
                              }}
                            >
                              <span>{item.message}</span>
                              {item.key === "ssl_ca" && item.status !== "ok" && (
                                <button
                                  type="button"
                                  className="btn btn-sm btn-primary"
                                  aria-label="Percayai Root CA lokal HavenAMP di Windows Trusted Root Store"
                                  disabled={isBusy}
                                  onClick={handleOpenTrustCADialog}
                                >
                                  {busyKey === "trust-ca"
                                    ? "Memasang Root CA..."
                                    : "Percayai Root CA"}
                                </button>
                              )}
                              {item.key === "ssl_ca" && item.status === "ok" && onNavigateProjects && (
                                <button
                                  type="button"
                                  className="btn btn-sm btn-ghost"
                                  aria-label="Kelola SSL di Proyek"
                                  onClick={onNavigateProjects}
                                >
                                  Kelola SSL di Proyek
                                </button>
                              )}
                            </div>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          </section>

          <section className="panel">
            <div className="panel-header">
              <div>
                <h3 className="panel-title">Sumber Unduhan Resmi (Pilih Versi Manual)</h3>
                <p className="panel-subtitle">
                  Akses halaman unduhan resmi untuk memilih versi rilis HavenAMP, PHP, MySQL, atau
                  Nginx sesuai kebutuhan.
                </p>
              </div>
              <div className="btn-row" style={{ flexShrink: 0 }}>
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={() => setTab("modules")}
                >
                  Pasang ZIP di Modules
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  aria-label="Buka runtime\bin di Windows Explorer"
                  onClick={handleOpenRuntimeBin}
                >
                  Buka runtime\bin
                </button>
              </div>
            </div>
            <div className="panel-body">
              <ul className="kv-list" style={{ listStyle: "none", margin: 0, padding: 0 }}>
                {DOWNLOAD_SOURCES.map((source) => (
                  <li
                    key={source.key}
                    className="kv-row"
                    style={{ alignItems: "center", flexWrap: "wrap" }}
                  >
                    <div style={{ minWidth: 0, flex: "1 1 260px" }}>
                      <div style={{ fontWeight: 600 }}>{source.name}</div>
                      <p className="subtle" style={{ fontSize: 12, margin: "2px 0 0" }}>
                        {source.description}
                      </p>
                    </div>
                    <div className="btn-row" style={{ flexShrink: 0 }}>
                      {source.links.map((link) => (
                        <button
                          key={link.url}
                          type="button"
                          className="btn btn-sm btn-ghost"
                          aria-label={link.ariaLabel}
                          title={link.url}
                          onClick={() => handleOpenExternalUrl(link.url)}
                        >
                          {link.label}
                        </button>
                      ))}
                    </div>
                  </li>
                ))}
              </ul>
              <p className="subtle" style={{ fontSize: 12, margin: "12px 0 0" }}>
                Struktur folder tujuan manual:{" "}
                <code className="mono">runtime\bin\php\&lt;versi&gt;</code>,{" "}
                <code className="mono">runtime\bin\mysql</code>, dan{" "}
                <code className="mono">runtime\bin\nginx</code> (atau gunakan installer ZIP otomatis
                di tab <strong>Modules &amp; PHP</strong>).
              </p>
            </div>
          </section>

          <section className="panel">
            <div className="panel-header">
              <div className="brand-id">
                <HavenAMPLogo size={28} />
                <div>
                  <h3 className="panel-title">Tentang &amp; Pembaruan HavenAMP</h3>
                  <p className="panel-subtitle">
                    Local Windows stack panel untuk Nginx, PHP, dan MySQL.
                  </p>
                </div>
              </div>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() => onOpenUpdater?.()}
              >
                Cek Pembaruan
              </button>
            </div>
            <div className="panel-body">
              <div className="kv-list">
                <div className="kv-row">
                  <span>Versi Terpasang</span>
                  <span className="mono">{versionLabel}</span>
                </div>
                <div className="kv-row">
                  <span>Runtime Root</span>
                  <span className="mono truncate" title={runtimeRoot || "-"}>
                    {runtimeRoot || "-"}
                  </span>
                </div>
              </div>
            </div>
          </section>
        </div>
      )}

      <dialog
        ref={trustDialogRef}
        className="update-modal"
        aria-labelledby={trustDialogTitleId}
        onCancel={(e) => {
          if (busyKey === "trust-ca") {
            e.preventDefault();
          }
        }}
        onClose={(e) => {
          e.currentTarget.returnValue = "";
        }}
      >
        <div className="update-modal-card">
          <div className="update-modal-head">
            <h1 id={trustDialogTitleId} className="update-modal-title">
              Percayai HavenAMP Local Root CA?
            </h1>
          </div>
          <div className="update-modal-body">
            <p style={{ margin: 0 }}>
              Windows akan menampilkan dialog izin <strong>UAC (Administrator)</strong> untuk
              memasang sertifikat <strong>HavenAMP Local Root CA</strong> ke{" "}
              <span className="mono">Windows Trusted Root Store</span> agar HTTPS lokal{" "}
              <span className="mono">.test</span> dipercaya browser tanpa peringatan.
            </p>
          </div>
          <div className="update-modal-footer">
            <button
              type="button"
              className="btn btn-ghost"
              autoFocus
              disabled={busyKey === "trust-ca"}
              onClick={() => trustDialogRef.current?.close()}
            >
              Batal
            </button>
            <button
              type="button"
              className="btn btn-primary"
              aria-label="Percayai Root CA sekarang melalui UAC Windows"
              disabled={busyKey === "trust-ca"}
              onClick={() => void handleConfirmTrustRootCA()}
            >
              Percayai Root CA
            </button>
          </div>
        </div>
      </dialog>
    </div>
  );
});