import { memo, useId, useState } from "react";
import { formatFastCGIEndpoint, formatPHPVersionLabel } from "../lib/phpVersionHelpers";
import { formatError, setGlobalPHPVersion } from "../lib/wailsBridge";
import type { PHPVersionsOverview } from "../types/runtimeControl";

interface GlobalPHPVersionCardProps {
  overview: PHPVersionsOverview | null;
  loading?: boolean;
  onOverviewChange: (next: PHPVersionsOverview) => void;
  onRefreshDashboard: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const GlobalPHPVersionCard = memo(function GlobalPHPVersionCard({
  overview,
  loading = false,
  onOverviewChange,
  onRefreshDashboard,
  onNotify,
}: GlobalPHPVersionCardProps) {
  const [busy, setBusy] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const selectId = useId();

  const versions = overview?.versions ?? [];
  const globalPort = overview?.globalPort ?? 0;

  const handleSelectChange = async (nextVersionId: string) => {
    if (!nextVersionId || nextVersionId === overview?.globalVersionId || busy) {
      return;
    }
    setBusy(true);
    setErrorMsg(null);
    try {
      const res = await setGlobalPHPVersion(nextVersionId);
      onOverviewChange(res.overview);
      await onRefreshDashboard();
      onNotify("ok", res.message);
    } catch (err) {
      const msg = formatError(err);
      setErrorMsg(msg);
      onNotify("err", msg);
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="panel rc-panel" aria-label="Pemilih versi PHP global">
      <div className="panel-header">
        <div>
          <h3 className="panel-title">Versi PHP Global &amp; Pool FastCGI</h3>
          <p className="panel-subtitle">
            Pilih versi PHP default untuk domain <span className="mono">.test</span> tanpa override, dengan pra-validasi <span className="mono">nginx -t</span> dan rollback otomatis.
          </p>
        </div>

        {overview && versions.length > 0 ? (
          <div className="php-ver-header-pills">
            <span className="pill pill-round pill-muted mono">
              {formatFastCGIEndpoint(globalPort)}
            </span>
            <span className={`pill pill-round ${overview.phpRunning ? "pill-ok" : "pill-muted"}`}>
              <span className={`dot ${overview.phpRunning ? "dot-ok" : "dot-off"}`} />
              {overview.phpRunning ? "Pool Aktif" : "Pool Berhenti"}
            </span>
          </div>
        ) : null}
      </div>

      <div className="panel-body php-ver-body">
        {loading && !overview ? (
          <div className="rc-placeholder">Memindai direktori runtime PHP terpasang...</div>
        ) : versions.length === 0 ? (
          <div className="empty-state">
            Belum ada runtime PHP terdeteksi di <span className="mono">runtime/php</span> atau{" "}
            <span className="mono">runtime/bin/php</span>.
          </div>
        ) : (
          <>
            <div className="php-ver-selector-row">
              <div className="form-field php-ver-select-field">
                <label htmlFor={selectId}>Versi PHP Global Aktif</label>
                <div className="php-ver-select-wrap">
                  <select
                    id={selectId}
                    className="input-select mono"
                    value={overview?.globalVersionId ?? ""}
                    disabled={busy}
                    onChange={(e) => void handleSelectChange(e.target.value)}
                  >
                    {versions.map((v) => (
                      <option key={v.id} value={v.id}>
                        {formatPHPVersionLabel(v)} ({formatFastCGIEndpoint(v.port)})
                      </option>
                    ))}
                  </select>
                  {busy ? (
                    <span className="php-ver-applying subtle">
                      <span className="diag-spinner" aria-hidden="true" />
                      <span>Menerapkan &amp; validasi nginx -t...</span>
                    </span>
                  ) : null}
                </div>
              </div>
            </div>

            {errorMsg ? (
              <div className="notice notice-err" role="alert">
                <span>{errorMsg}</span>
              </div>
            ) : null}

            <div className="php-ver-list">
              {versions.map((v) => (
                <div key={v.id} className="php-ver-row">
                  <div className="php-ver-meta">
                    <span className="php-ver-label">{formatPHPVersionLabel(v)}</span>
                    <span className="mono subtle php-ver-id">{v.id}</span>
                    {v.isGlobal ? (
                      <span className="pill pill-round pill-accent">Global</span>
                    ) : null}
                    {v.legacy ? (
                      <span className="pill pill-round pill-muted">Legacy</span>
                    ) : null}
                  </div>
                  <div className="php-ver-status">
                    <span className="mono subtle">{formatFastCGIEndpoint(v.port)}</span>
                    <span className={`pill pill-round ${v.running ? "pill-ok" : "pill-muted"}`}>
                      {v.running ? "Aktif" : "Berhenti"}
                    </span>
                  </div>
                </div>
              ))}
            </div>
          </>
        )}
      </div>
    </section>
  );
});
