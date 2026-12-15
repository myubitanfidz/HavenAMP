import { memo, useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import {
  formatPHPVersionLabel,
  resolveExtensionTargetVersion,
  shouldShowExtensionVersionSelector,
} from "../lib/phpVersionHelpers";
import {
  formatError,
  getPHPVersions,
  havenampApi,
  listPHPExtensionsForVersion,
  resetPHPExtensionsToDefaultForVersion,
  setPHPExtensionEnabledForVersion,
} from "../lib/wailsBridge";
import type { PHPExtensionInfo, PHPVersionsOverview } from "../types/runtimeControl";

type ExtensionFilter = "all" | "enabled" | "disabled";

interface PHPExtensionsPanelProps {
  phpOverview?: PHPVersionsOverview | null;
  onRefreshDashboard: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const PHPExtensionsPanel = memo(function PHPExtensionsPanel({
  phpOverview,
  onRefreshDashboard,
  onNotify,
}: PHPExtensionsPanelProps) {
  const [localOverview, setLocalOverview] = useState<PHPVersionsOverview | null>(null);
  const [targetVersionId, setTargetVersionId] = useState("");
  const [extensions, setExtensions] = useState<PHPExtensionInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<ExtensionFilter>("all");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [restartRequired, setRestartRequired] = useState(false);
  const [feedback, setFeedback] = useState<{
    tone: "ok" | "warn" | "err";
    message: string;
  } | null>(null);
  const [pendingDisableExt, setPendingDisableExt] = useState<PHPExtensionInfo | null>(null);

  const searchInputId = useId();
  const versionSelectId = useId();
  const resetDialogTitleId = useId();
  const disableDialogTitleId = useId();
  const resetDialogRef = useRef<HTMLDialogElement | null>(null);
  const disableDialogRef = useRef<HTMLDialogElement | null>(null);

  const activeOverview = phpOverview !== undefined ? phpOverview : localOverview;
  const availableVersions = activeOverview?.versions ?? [];
  const showVersionSelector = shouldShowExtensionVersionSelector(availableVersions);
  const effectiveTargetVersion = resolveExtensionTargetVersion(targetVersionId, activeOverview);

  useEffect(() => {
    if (phpOverview !== undefined) {
      return;
    }
    void getPHPVersions()
      .then((ov) => setLocalOverview(ov))
      .catch(() => {});
  }, [phpOverview]);

  useEffect(() => {
    const globalId = activeOverview?.globalVersionId ?? "";
    if (globalId) {
      setTargetVersionId(globalId);
    }
  }, [activeOverview?.globalVersionId]);

  const fetchExtensions = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const list = await listPHPExtensionsForVersion(effectiveTargetVersion);
      setExtensions(list);
    } catch (err) {
      setLoadError(formatError(err));
    } finally {
      setLoading(false);
    }
  }, [effectiveTargetVersion]);

  useEffect(() => {
    void fetchExtensions();
  }, [fetchExtensions]);

  const counts = useMemo(() => {
    let enabled = 0;
    let disabled = 0;
    for (const ext of extensions) {
      if (ext.enabled) {
        enabled += 1;
      } else {
        disabled += 1;
      }
    }
    return { total: extensions.length, enabled, disabled };
  }, [extensions]);

  const filteredExtensions = useMemo(() => {
    const q = query.trim().toLowerCase();
    return extensions.filter((ext) => {
      if (filter === "enabled" && !ext.enabled) {
        return false;
      }
      if (filter === "disabled" && ext.enabled) {
        return false;
      }
      if (!q) {
        return true;
      }
      return (
        ext.name.toLowerCase().includes(q) ||
        ext.dllName.toLowerCase().includes(q)
      );
    });
  }, [extensions, filter, query]);

  const applyToggle = async (extName: string, nextEnabled: boolean) => {
    if (busyKey !== null) {
      return;
    }
    setBusyKey(`ext:${extName}`);
    setFeedback(null);
    try {
      const res = await setPHPExtensionEnabledForVersion(
        effectiveTargetVersion,
        extName,
        nextEnabled
      );
      const tone = res.verified ? "ok" : "warn";
      setFeedback({ tone, message: res.message });
      onNotify(tone, res.message);
      if (res.restartRequired) {
        setRestartRequired(true);
      }
      await fetchExtensions();
    } catch (err) {
      const msg = formatError(err);
      setFeedback({ tone: "err", message: msg });
      onNotify("err", msg);
    } finally {
      setBusyKey(null);
    }
  };

  const handleToggleClick = (ext: PHPExtensionInfo) => {
    if (busyKey !== null) {
      return;
    }
    const nextEnabled = !ext.enabled;
    if (!nextEnabled && ext.recommended) {
      setPendingDisableExt(ext);
      const dialog = disableDialogRef.current;
      if (dialog && !dialog.open) {
        dialog.showModal();
      }
      return;
    }
    void applyToggle(ext.name, nextEnabled);
  };

  const handleConfirmDisableRecommended = () => {
    const target = pendingDisableExt;
    disableDialogRef.current?.close();
    setPendingDisableExt(null);
    if (target) {
      void applyToggle(target.name, false);
    }
  };

  const handleOpenResetDialog = () => {
    if (busyKey !== null) {
      return;
    }
    const dialog = resetDialogRef.current;
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  };

  const handleConfirmReset = async () => {
    resetDialogRef.current?.close();
    if (busyKey !== null) {
      return;
    }
    setBusyKey("reset");
    setFeedback(null);
    try {
      const res = await resetPHPExtensionsToDefaultForVersion(effectiveTargetVersion);
      const tone = res.verified ? "ok" : "warn";
      setFeedback({ tone, message: res.message });
      onNotify(tone, res.message);
      if (res.restartRequired) {
        setRestartRequired(true);
      }
      await fetchExtensions();
    } catch (err) {
      const msg = formatError(err);
      setFeedback({ tone: "err", message: msg });
      onNotify("err", msg);
    } finally {
      setBusyKey(null);
    }
  };

  const handleRestartPHP = async () => {
    if (busyKey !== null) {
      return;
    }
    setBusyKey("restart-php");
    try {
      await havenampApi.ReloadService("php");
      setRestartRequired(false);
      await Promise.all([fetchExtensions(), onRefreshDashboard()]);
      onNotify("ok", "Layanan PHP berhasil dimuat ulang.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      setBusyKey(null);
    }
  };

  const isBusy = busyKey !== null;

  return (
    <section className="panel rc-panel" aria-label="Manajemen ekstensi PHP">
      <div className="panel-header">
        <div>
          <h3 className="panel-title">Ekstensi PHP (php.ini)</h3>
          <p className="panel-subtitle">
            Kelola berkas <span className="mono">.dll</span> di folder <span className="mono">ext/</span> dengan verifikasi <span className="mono">php -m</span> dan rollback otomatis.
          </p>
        </div>

        <button
          type="button"
          className="btn btn-sm btn-ghost rc-action-btn"
          disabled={isBusy || loading}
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

      <div className="panel-body rc-ext-body">
        {restartRequired ? (
          <div className="notice notice-warn rc-restart-banner" role="status">
            <span>Restart layanan PHP diperlukan agar perubahan aktif.</span>
            <button
              type="button"
              className="btn btn-sm btn-primary rc-action-btn"
              disabled={isBusy}
              onClick={() => void handleRestartPHP()}
            >
              {busyKey === "restart-php" ? (
                <>
                  <span className="diag-spinner" aria-hidden="true" />
                  <span>Merestart...</span>
                </>
              ) : (
                <span>Restart PHP</span>
              )}
            </button>
          </div>
        ) : null}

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
          {showVersionSelector ? (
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
                  setTargetVersionId(e.target.value);
                  setFeedback(null);
                  setRestartRequired(false);
                }}
              >
                {availableVersions.map((v) => (
                  <option key={v.id} value={v.id}>
                    {formatPHPVersionLabel(v)}
                    {v.isGlobal ? " (Global)" : ""}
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
              className={`tab-btn ${filter === "all" ? "active" : ""}`}
              onClick={() => setFilter("all")}
            >
              Semua ({counts.total})
            </button>
            <button
              type="button"
              className={`tab-btn ${filter === "enabled" ? "active" : ""}`}
              onClick={() => setFilter("enabled")}
            >
              Aktif ({counts.enabled})
            </button>
            <button
              type="button"
              className={`tab-btn ${filter === "disabled" ? "active" : ""}`}
              onClick={() => setFilter("disabled")}
            >
              Nonaktif ({counts.disabled})
            </button>
          </div>
        </div>

        {loading ? (
          <div className="rc-ext-skeleton" aria-busy="true" aria-hidden="true">
            {[0, 1, 2, 3].map((row) => (
              <div key={row} className="rc-ext-skeleton-row" />
            ))}
          </div>
        ) : loadError ? (
          <div className="notice notice-err" role="alert">
            <span>{loadError}</span>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void fetchExtensions()}
            >
              Coba Lagi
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
              return (
                <div key={ext.name} className="rc-ext-row">
                  <div className="rc-ext-meta">
                    <div className="rc-ext-name-row">
                      <span className="mono rc-ext-name">{ext.name}</span>
                      <span className="mono subtle rc-ext-dll">{ext.dllName}</span>
                      {ext.recommended ? (
                        <span className="pill pill-round pill-accent">Direkomendasikan</span>
                      ) : null}
                    </div>
                  </div>

                  <div className="rc-ext-controls">
                    <span className={`pill pill-round ${ext.enabled ? "pill-ok" : "pill-muted"}`}>
                      {ext.enabled ? "Aktif" : "Nonaktif"}
                    </span>
                    <span
                      className={`pill pill-round ${ext.loaded ? "pill-ok" : "pill-muted"}`}
                      title="Status termuat pada proses php -m saat ini"
                    >
                      {ext.loaded ? "Dimuat" : "Belum Dimuat"}
                    </span>

                    <button
                      type="button"
                      role="switch"
                      aria-checked={ext.enabled}
                      aria-label={`Toggle ekstensi ${ext.name}`}
                      className={`rc-switch ${ext.enabled ? "on" : ""}`}
                      disabled={isBusy}
                      onClick={() => handleToggleClick(ext)}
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

      <dialog
        ref={resetDialogRef}
        className="modal-dialog"
        aria-labelledby={resetDialogTitleId}
        onCancel={(e) => {
          e.preventDefault();
          resetDialogRef.current?.close();
        }}
      >
        <div className="modal-card">
          <div className="modal-head">
            <h3 id={resetDialogTitleId} className="panel-title">
              Reset Ekstensi PHP ke Default?
            </h3>
          </div>
          <div className="modal-body">
            <p className="rc-dialog-copy">
              Tindakan ini hanya mengembalikan daftar ekstensi di <span className="mono">php.ini</span> ke preset standar HavenAMP. Proyek, database, dan pengaturan lain seperti <span className="mono">memory_limit</span> tidak akan disentuh.
            </p>
          </div>
          <div className="modal-actions">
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

      <dialog
        ref={disableDialogRef}
        className="modal-dialog"
        aria-labelledby={disableDialogTitleId}
        onCancel={(e) => {
          e.preventDefault();
          disableDialogRef.current?.close();
          setPendingDisableExt(null);
        }}
      >
        <div className="modal-card">
          <div className="modal-head">
            <h3 id={disableDialogTitleId} className="panel-title">
              Matikan Ekstensi Direkomendasikan?
            </h3>
          </div>
          <div className="modal-body">
            <p className="rc-dialog-copy">
              Ekstensi <span className="mono">{pendingDisableExt?.name}</span> direkomendasikan oleh HavenAMP karena sering dibutuhkan framework PHP modern (Laravel, WordPress, Composer). Tetap matikan?
            </p>
          </div>
          <div className="modal-actions">
            <button
              type="button"
              className="btn btn-ghost"
              onClick={() => {
                disableDialogRef.current?.close();
                setPendingDisableExt(null);
              }}
            >
              Batal
            </button>
            <button
              type="button"
              className="btn btn-primary"
              onClick={handleConfirmDisableRecommended}
            >
              Tetap Matikan
            </button>
          </div>
        </div>
      </dialog>
    </section>
  );
});
