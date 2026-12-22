import { type FormEvent, memo, useEffect, useId, useRef, useState } from "react";
import { formatError, havenampApi, subscribeWailsEvent } from "../lib/wailsBridge";
import type { ShareDownloadProgress, ShareProvider, ShareStatus } from "../types/havenamp";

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

export function validateNgrokToken(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return "Masukkan authtoken ngrok terlebih dahulu.";
  }
  if (/\s/.test(trimmed)) {
    return "Tempel hanya kode authtoken tanpa spasi atau perintah CLI.";
  }
  return null;
}

export function computeShareProviderReadiness(shareStatus: ShareStatus | null): {
  selectedProvider: ShareProvider;
  selectedProviderReady: boolean;
  shareDisabledReason?: string;
} {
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

  return { selectedProvider, selectedProviderReady, shareDisabledReason };
}

interface ShareTunnelBarProps {
  shareStatus: ShareStatus | null;
  isBusy: boolean;
  busyKey: string | null;
  onBusyKeyChange: (key: string | null) => void;
  onShareStatusChange: (status: ShareStatus) => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const ShareTunnelBar = memo(function ShareTunnelBar({
  shareStatus,
  isBusy,
  busyKey,
  onBusyKeyChange,
  onShareStatusChange,
  onNotify,
}: ShareTunnelBarProps) {
  const [downloadProgress, setDownloadProgress] = useState<ShareDownloadProgress | null>(null);
  const [ngrokTokenInput, setNgrokTokenInput] = useState("");
  const [showNgrokToken, setShowNgrokToken] = useState(false);
  const [editingNgrokToken, setEditingNgrokToken] = useState(false);
  const [ngrokTokenDirty, setNgrokTokenDirty] = useState(false);
  const [ngrokTokenError, setNgrokTokenError] = useState<string | null>(null);
  const ngrokTokenInputRef = useRef<HTMLInputElement | null>(null);
  const ngrokTokenId = useId();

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

  const { selectedProvider, selectedProviderReady } = computeShareProviderReadiness(shareStatus);

  const handleCancelEditNgrokToken = () => {
    setEditingNgrokToken(false);
    setNgrokTokenInput("");
    setNgrokTokenDirty(false);
    setNgrokTokenError(null);
    setShowNgrokToken(false);
  };

  const handleSelectProvider = async (nextProvider: ShareProvider) => {
    if (nextProvider === selectedProvider) {
      return;
    }
    onBusyKeyChange("switch-provider");
    handleCancelEditNgrokToken();
    try {
      const next = await havenampApi.SetShareProvider(nextProvider);
      onShareStatusChange(next);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      onBusyKeyChange(null);
    }
  };

  const handleDownloadCloudflared = async () => {
    onBusyKeyChange("download-cf");
    setDownloadProgress(null);
    try {
      const next = await havenampApi.DownloadCloudflared();
      onShareStatusChange(next);
      onNotify("ok", "cloudflared.exe berhasil diunduh dan siap dipakai untuk Share Publik.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      onBusyKeyChange(null);
      setDownloadProgress(null);
    }
  };

  const handleDownloadNgrok = async () => {
    onBusyKeyChange("download-ngrok");
    setDownloadProgress(null);
    try {
      const next = await havenampApi.DownloadNgrok();
      onShareStatusChange(next);
      onNotify("ok", "ngrok.exe berhasil dipasang di runtime/bin/ngrok.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      onBusyKeyChange(null);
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
    onBusyKeyChange("save-ngrok-token");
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
      onBusyKeyChange(null);
    }
  };

  const handleStopAllShares = async () => {
    onBusyKeyChange("stop-all-shares");
    try {
      await havenampApi.StopAllShares();
      onNotify("ok", "Seluruh tunnel publik aktif telah dihentikan.");
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      onBusyKeyChange(null);
    }
  };

  return (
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
  );
});
