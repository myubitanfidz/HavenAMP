import { memo, useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import {
  type PHPExtensionFilter,
  countPHPExtensions,
  filterAndSortPHPExtensions,
} from "../lib/outputPhpExtHelpers";
import { formatPHPVersionLabel } from "../lib/phpVersionHelpers";
import {
  formatError,
  getPHPExtensions,
  getPHPVersions,
  resetPHPExtensionsToDefaultForVersion,
  togglePHPExtension,
} from "../lib/wailsBridge";
import type { PHPExtensionsReport } from "../types/havenamp";
import type { PHPVersionsOverview } from "../types/runtimeControl";

interface PHPExtensionsPanelProps {
  phpOverview?: PHPVersionsOverview | null;
  onRefreshDashboard: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

interface VersionOption {
  id: string;
  label: string;
}

function formatActionFeedback(message: string, warnings?: string[]): string {
  const trimmed = message.trim();
  if (!warnings?.length) {
    return trimmed;
  }
  const suffix = warnings.join(" ");
  return trimmed ? `${trimmed} ${suffix}` : suffix;
}

export const PHPExtensionsPanel = memo(function PHPExtensionsPanel({
  phpOverview,
  onRefreshDashboard,
  onNotify,
}: PHPExtensionsPanelProps) {
  const [localOverview, setLocalOverview] = useState<PHPVersionsOverview | null>(null);
  const [requestedVersion, setRequestedVersion] = useState("");
  const [report, setReport] = useState<PHPExtensionsReport | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<PHPExtensionFilter>("all");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<{
    tone: "ok" | "warn" | "err";
    message: string;
  } | null>(null);

  const searchInputId = useId();
  const versionSelectId = useId();
  const resetDialogTitleId = useId();
  const resetDialogRef = useRef<HTMLDialogElement | null>(null);
  const mountedRef = useRef(true);
  const fetchSeqRef = useRef(0);
  // Synchronous write lock prevents double-clicks before React commits busyKey.
  const writeLockRef = useRef<string | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const activeOverview = phpOverview !== undefined ? phpOverview : localOverview;

  useEffect(() => {
    if (phpOverview !== undefined) {
      return;
    }
    let cancelled = false;
    void getPHPVersions()
      .then((ov) => {
        if (!cancelled) {
          setLocalOverview(ov);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [phpOverview]);

  const fetchExtensions = useCallback(async (versionOverride?: string) => {
    const versionToLoad = versionOverride !== undefined ? versionOverride : requestedVersion;
    const seq = ++fetchSeqRef.current;
    setLoading(true);
    setLoadError(null);
    try {
      const next = await getPHPExtensions(versionToLoad);
      if (!mountedRef.current || seq !== fetchSeqRef.current) {
        return;
      }
      setReport(next);
    } catch (err) {
      if (!mountedRef.current || seq !== fetchSeqRef.current) {
        return;
      }
      setLoadError(formatError(err));
    } finally {
      if (mountedRef.current && seq === fetchSeqRef.current) {
        setLoading(false);
      }
    }
  }, [requestedVersion]);

  useEffect(() => {
    void fetchExtensions();
  }, [fetchExtensions]);

  const versionOptions = useMemo<VersionOption[]>(() => {
    const overviewVersions = activeOverview?.versions ?? [];
    const byId = new Map<string, string>();
    for (const v of overviewVersions) {
      byId.set(v.id.toLowerCase(), `${formatPHPVersionLabel(v)}${v.isGlobal ? " (Global)" : ""}`);
    }

    const reportVersions = report?.availableVersions ?? [];
    const sourceIds =
      reportVersions.length > 0 ? reportVersions : overviewVersions.map((v) => v.id);

    const seen = new Set<string>();
    const options: VersionOption[] = [];
    for (const id of sourceIds) {
      const trimmed = id.trim();
      if (!trimmed) {
        continue;
      }
      const key = trimmed.toLowerCase();
      if (seen.has(key)) {
        continue;
      }
      seen.add(key);
      options.push({
        id: trimmed,
        label: byId.get(key) ?? trimmed,
      });
    }
    if (options.length === 0 && report?.phpVersion) {
      options.push({
        id: report.phpVersion,
        label: byId.get(report.phpVersion.toLowerCase()) ?? report.phpVersion,
      });
    }
    return options;
  }, [activeOverview?.versions, report?.availableVersions, report?.phpVersion]);

  const effectiveTargetVersion =
    requestedVersion ||
    report?.phpVersion ||
    activeOverview?.globalVersionId ||
    versionOptions[0]?.id ||
    "";

  const extensions = report?.extensions ?? [];
  const counts = useMemo(() => countPHPExtensions(extensions), [extensions]);
  const filteredExtensions = useMemo(
    () => filterAndSortPHPExtensions(extensions, query, filter),
    [extensions, filter, query]
  );

  const handleToggle = async (name: string, currentEnabled: boolean, dllFound: boolean) => {
    // Allow disabling stale entries whose DLL is missing; block enabling without DLL.
    if ((!dllFound && !currentEnabled) || writeLockRef.current !== null) {
      return;
    }
    const lockKey = `ext:${name}`;
    writeLockRef.current = lockKey;
    setBusyKey(lockKey);
    setFeedback(null);
    try {
      const res = await togglePHPExtension(effectiveTargetVersion, name, !currentEnabled);
      if (!mountedRef.current) {
        return;
      }
      const tone = !res.success ? "err" : res.warnings?.length ? "warn" : "ok";
      const message =
        formatActionFeedback(res.message, res.warnings) ||
        (res.success
          ? `Ekstensi ${name} diperbarui.`
          : `Gagal memperbarui ekstensi ${name}.`);
      setFeedback({ tone, message });
      onNotify(tone, message);
      await fetchExtensions(effectiveTargetVersion);
      if (res.success) {
        await onRefreshDashboard();
      }
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      setFeedback({ tone: "err", message: msg });
      onNotify("err", msg);
    } finally {
      writeLockRef.current = null;
      if (mountedRef.current) {
        setBusyKey(null);
      }
    }
  };

  const handleOpenResetDialog = () => {
    if (writeLockRef.current !== null) {
      return;
    }
    const dialog = resetDialogRef.current;
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  };

  const handleConfirmReset = async () => {
    resetDialogRef.current?.close();
    if (writeLockRef.current !== null) {
      return;
    }
    writeLockRef.current = "reset";
    setBusyKey("reset");
    setFeedback(null);
    try {
      const res = await resetPHPExtensionsToDefaultForVersion(effectiveTargetVersion);
      if (!mountedRef.current) {
        return;
      }
      const tone = res.verified && !res.restartRequired ? "ok" : "warn";
      const message =
        res.verified && res.restartRequired
          ? `${res.message} Restart layanan PHP agar perubahan aktif.`
          : res.message;
      setFeedback({ tone, message });
      onNotify(tone, message);
      await fetchExtensions(effectiveTargetVersion);
      if (res.verified) {
        await onRefreshDashboard();
      }
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      setFeedback({ tone: "err", message: msg });
      onNotify("err", msg);
    } finally {
      writeLockRef.current = null;
      if (mountedRef.current) {
        setBusyKey(null);
      }
    }
  };

  const isBusy = busyKey !== null;
  const activeError = loadError || report?.error || "";
  const iniPathText = activeError ? "" : report?.iniPath || "";

  return (
    <section className="panel rc-panel" aria-label="Manajemen ekstensi PHP">
      <div className="panel-header">
        <div className="rc-ext-heading">
          <h3 className="panel-title">Ekstensi PHP (php.ini)</h3>
          <p
            className={`panel-subtitle rc-ext-subtitle ${iniPathText ? "mono" : ""}`}
            title={iniPathText || undefined}
          >
            {iniPathText ||
              "Kelola berkas .dll di folder ext/ secara atomik dengan sinkronisasi php.ini."}
          </p>
        </div>

        <div className="btn-row">
          <button
            type="button"
            className="btn btn-sm btn-ghost rc-action-btn"
            disabled={isBusy || loading}
            onClick={() => void fetchExtensions(requestedVersion)}
          >
            Refresh
          </button>
          <button
            type="button"
            className="btn btn-sm btn-ghost rc-action-btn"
            disabled={isBusy || loading || Boolean(activeError)}
            onClick={handleOpenResetDialog}
          >
            {busyKey === "reset" ? (
              <>
                <span className="diag-spinner" aria-hidden="true" />
                <span>Mereset...</span>
              </>
            ) : (
              <span>Reset ke Default</span>
            )}
          </button>
        </div>
      </div>

      <div className="panel-body rc-ext-body">
        {feedback ? (
          <div
            className={`notice ${
              feedback.tone === "ok"
                ? "notice-ok"
                : feedback.tone === "warn"
                  ? "notice-warn"
                  : "notice-err"
            }`}
            role="status"
          >
            <span>{feedback.message}</span>
          </div>
        ) : null}

        <div className="rc-toolbar">
          {versionOptions.length >= 1 ? (
            <div className="rc-version-select-wrap">
              <label htmlFor={versionSelectId} className="sr-only">
                Target versi PHP untuk php.ini
              </label>
              <select
                id={versionSelectId}
                className="input-select input-select-sm mono"
                value={effectiveTargetVersion}
                disabled={isBusy}
                onChange={(e) => {
                  if (writeLockRef.current !== null) {
                    return;
                  }
                  setRequestedVersion(e.target.value);
                  setFeedback(null);
                }}
              >
                {versionOptions.map((option) => (
                  <option key={option.id} value={option.id}>
                    {option.label}
                  </option>
                ))}
              </select>
            </div>
          ) : null}

          <div className="rc-search-wrap">
            <label htmlFor={searchInputId} className="sr-only">
              Cari ekstensi PHP
            </label>
            <input
              id={searchInputId}
              type="search"
              className="input-text"
              placeholder="Cari ekstensi (mis. pdo_mysql, intl, gd)..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>

          <div className="tab-bar rc-filter-bar" role="group" aria-label="Filter status ekstensi">
            <button
              type="button"
              aria-pressed={filter === "all"}
              className={`tab-btn ${filter === "all" ? "active" : ""}`}
              onClick={() => setFilter("all")}
            >
              Semua ({counts.total})
            </button>
            <button
              type="button"
              aria-pressed={filter === "enabled"}
              className={`tab-btn ${filter === "enabled" ? "active" : ""}`}
              onClick={() => setFilter("enabled")}
            >
              Aktif ({counts.enabled})
            </button>
            <button
              type="button"
              aria-pressed={filter === "disabled"}
              className={`tab-btn ${filter === "disabled" ? "active" : ""}`}
              onClick={() => setFilter("disabled")}
            >
              Nonaktif ({counts.disabled})
            </button>
          </div>
        </div>

        <div className="rc-ext-list-wrap" aria-busy={loading}>
          {loading ? (
            <div className="rc-ext-skeleton" aria-hidden="true">
              {[0, 1, 2, 3].map((row) => (
                <div key={row} className="rc-ext-skeleton-row" />
              ))}
            </div>
          ) : activeError ? (
            <div className="notice notice-err" role="alert">
              <span>{activeError}</span>
              <button
                type="button"
                className="btn btn-sm"
                disabled={isBusy}
                onClick={() => void fetchExtensions(requestedVersion)}
              >
                Retry
              </button>
            </div>
          ) : filteredExtensions.length === 0 ? (
            <div className="empty-state">
              Tidak ada ekstensi yang cocok di folder <span className="mono">ext/</span>.
            </div>
          ) : (
            <div className="rc-ext-list">
              {filteredExtensions.map((ext) => {
                const rowBusy = busyKey === `ext:${ext.name}`;
                const toggleDisabled = isBusy || (!ext.dllFound && !ext.enabled);
                return (
                  <div key={ext.name} className="rc-ext-row">
                    <div className="rc-ext-meta">
                      <div className="rc-ext-name-row">
                        <span className="mono rc-ext-name">{ext.name}</span>
                        {ext.zend ? (
                          <span className="pill pill-round rc-ext-zend">zend_extension</span>
                        ) : null}
                        {ext.dllFound ? (
                          <span className="mono subtle rc-ext-dll">{ext.dllName}</span>
                        ) : (
                          <span
                            className="pill pill-round rc-ext-missing"
                            title=".dll tidak ditemukan di folder ext/"
                          >
                            DLL missing
                          </span>
                        )}
                      </div>
                      {ext.description ? (
                        <p className="rc-ext-desc">{ext.description}</p>
                      ) : null}
                    </div>

                    <div className="rc-ext-controls">
                      <span className={`pill pill-round ${ext.enabled ? "pill-ok" : "pill-muted"}`}>
                        {ext.enabled ? "Aktif" : "Nonaktif"}
                      </span>
                      <button
                        type="button"
                        role="switch"
                        aria-checked={ext.enabled}
                        aria-busy={rowBusy}
                        aria-label={`Toggle ekstensi ${ext.name}`}
                        className={`rc-switch ${ext.enabled ? "on" : ""}`}
                        disabled={toggleDisabled}
                        title={
                          !ext.dllFound
                            ? ".dll tidak ditemukan di folder ext/"
                            : ext.enabled
                              ? `Nonaktifkan ${ext.name}`
                              : `Aktifkan ${ext.name}`
                        }
                        onClick={() => void handleToggle(ext.name, ext.enabled, ext.dllFound)}
                      >
                        <span className="rc-switch-thumb" />
                      </button>
                      {rowBusy ? <span className="diag-spinner" aria-hidden="true" /> : null}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>

      <dialog
        ref={resetDialogRef}
        className="update-modal"
        aria-labelledby={resetDialogTitleId}
        onCancel={(e) => {
          e.preventDefault();
          resetDialogRef.current?.close();
        }}
        onClose={(e) => {
          e.currentTarget.returnValue = "";
        }}
      >
        <div className="update-modal-card">
          <div className="update-modal-head">
            <h2 id={resetDialogTitleId} className="update-modal-title">
              Reset Ekstensi PHP ke Default?
            </h2>
          </div>
          <div className="update-modal-body">
            <p className="rc-dialog-copy">
              Tindakan ini hanya mengembalikan daftar ekstensi di{" "}
              <span className="mono">php.ini</span> ke preset standar HavenAMP. Proyek, database,
              dan pengaturan lain seperti <span className="mono">memory_limit</span> tidak akan
              disentuh.
            </p>
          </div>
          <div className="update-modal-footer">
            <button
              type="button"
              className="btn btn-ghost"
              onClick={() => resetDialogRef.current?.close()}
            >
              Batal
            </button>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void handleConfirmReset()}
            >
              Ya, Reset ke Default
            </button>
          </div>
        </div>
      </dialog>
    </section>
  );
});
