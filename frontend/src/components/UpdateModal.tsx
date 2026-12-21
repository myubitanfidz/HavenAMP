import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  parseChangelogMarkdown,
  sanitizeHttpsUrl,
  type InlineToken,
  type MarkdownBlock,
} from "../lib/changelogMarkdown";
import { formatError, havenampApi, subscribeWailsEvent } from "../lib/wailsBridge";
import type {
  UpdateAsset,
  UpdateCheckResult,
  UpdateProgressEvent,
} from "../types/havenamp";
import { HavenAMPLogo } from "./HavenAMPLogo";

interface UpdateModalProps {
  open: boolean;
  currentVersion: string;
  onClose: () => void;
  onApplyingChange?: (applying: boolean) => void;
  onUpdated: () => Promise<void> | void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

const STAGE_LABELS: Record<string, string> = {
  downloading: "Mengunduh",
  validating: "Memvalidasi",
  extracting: "Mengekstrak",
  staging: "Mengekstrak",
  applying: "Menerapkan",
  restarting: "Memulai ulang...",
  done: "Selesai",
};

function formatVersion(raw?: string): string {
  const cleaned = (raw ?? "").trim().replace(/^v/i, "");
  return cleaned ? `v${cleaned}` : "—";
}

function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return "0 B";
  }
  const units = ["B", "KB", "MB", "GB"];
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${idx === 0 ? value : value.toFixed(1)} ${units[idx]}`;
}

function formatPublishedDate(raw?: string): string | null {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return null;
  }
  const ts = Date.parse(trimmed);
  if (Number.isNaN(ts)) {
    return null;
  }
  return new Intl.DateTimeFormat("id-ID", {
    day: "numeric",
    month: "short",
    year: "numeric",
  }).format(new Date(ts));
}

function renderInlineTokens(
  tokens: InlineToken[],
  onOpenLink: (href: string) => void
) {
  return tokens.map((token, idx) => {
    switch (token.type) {
      case "strong":
        return <strong key={idx}>{token.text}</strong>;
      case "code":
        return <code key={idx}>{token.text}</code>;
      case "link":
        return (
          <a
            key={idx}
            href={token.href}
            rel="noopener noreferrer"
            onClick={(e) => {
              e.preventDefault();
              onOpenLink(token.href);
            }}
          >
            {token.label}
          </a>
        );
      case "text":
        return <span key={idx}>{token.text}</span>;
    }
  });
}

function renderMarkdownBlocks(
  blocks: MarkdownBlock[],
  onOpenLink: (href: string) => void
) {
  return blocks.map((block, idx) => {
    switch (block.type) {
      case "heading": {
        const children = renderInlineTokens(block.tokens, onOpenLink);
        if (block.level === 1) {
          return <h2 key={idx}>{children}</h2>;
        }
        if (block.level === 2) {
          return <h3 key={idx}>{children}</h3>;
        }
        return <h4 key={idx}>{children}</h4>;
      }
      case "list": {
        const items = block.items.map((itemTokens, itemIdx) => (
          <li key={itemIdx}>{renderInlineTokens(itemTokens, onOpenLink)}</li>
        ));
        return block.ordered ? <ol key={idx}>{items}</ol> : <ul key={idx}>{items}</ul>;
      }
      case "paragraph":
        return <p key={idx}>{renderInlineTokens(block.tokens, onOpenLink)}</p>;
    }
  });
}

function isOutsideDialog(e: React.PointerEvent<HTMLDialogElement>, dialog: HTMLDialogElement): boolean {
  const rect = dialog.getBoundingClientRect();
  return (
    e.clientX < rect.left ||
    e.clientX > rect.right ||
    e.clientY < rect.top ||
    e.clientY > rect.bottom
  );
}

/** Modal native <dialog> untuk memeriksa rilis terbaru dan menerapkan pembaruan HavenAMP. */
export const UpdateModal = memo(function UpdateModal({
  open,
  currentVersion,
  onClose,
  onApplyingChange,
  onUpdated,
  onNotify,
}: UpdateModalProps) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const prevOpenRef = useRef(false);
  const pressedOutsideRef = useRef(false);
  const ignoreCloseRef = useRef(false);
  const mountedRef = useRef(true);
  const applyingRef = useRef(false);

  const [checking, setChecking] = useState(false);
  const [applying, setApplying] = useState(false);
  const [result, setResult] = useState<UpdateCheckResult | null>(null);
  const [selectedAssetName, setSelectedAssetName] = useState("");
  const [progress, setProgress] = useState<UpdateProgressEvent | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      onApplyingChange?.(false);
    };
  }, [onApplyingChange]);

  useEffect(() => {
    applyingRef.current = applying;
    onApplyingChange?.(applying);
  }, [applying, onApplyingChange]);

  const requestCloseDialog = useCallback(() => {
    if (applying) {
      return;
    }
    const dialog = dialogRef.current;
    if (dialog?.open) {
      dialog.close();
      return;
    }
    onClose();
  }, [applying, onClose]);

  const runCheck = useCallback(async () => {
    setChecking(true);
    setError(null);
    try {
      const res = await havenampApi.CheckForUpdates();
      if (!mountedRef.current) {
        return;
      }
      setResult(res);
      const assets = res.assets ?? [];
      setSelectedAssetName((prev) => {
        if (prev && assets.some((a) => a.name === prev)) {
          return prev;
        }
        return assets.find((a) => a.kind === "core")?.name ?? assets[0]?.name ?? "";
      });
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      setError(formatError(err));
    } finally {
      if (mountedRef.current) {
        setChecking(false);
      }
    }
  }, []);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    if (open) {
      if (!dialog.open) {
        dialog.showModal();
      }
      if (!prevOpenRef.current) {
        setProgress(null);
        setError(null);
        void runCheck();
      }
    } else {
      if (dialog.open) {
        ignoreCloseRef.current = true;
        dialog.close();
      }
      if (!applying) {
        setResult(null);
        setProgress(null);
        setError(null);
      }
    }
    prevOpenRef.current = open;
  }, [applying, open, runCheck]);

  useEffect(() => {
    const dialog = dialogRef.current;
    return () => {
      if (dialog?.open) {
        ignoreCloseRef.current = true;
        dialog.close();
      }
    };
  }, []);

  useEffect(() => {
    if (!open && !applying) {
      return;
    }
    return subscribeWailsEvent<UpdateProgressEvent>("updater:progress", (payload) => {
      if (payload) {
        setProgress(payload);
      }
    });
  }, [open, applying]);

  const assets: UpdateAsset[] = result?.assets ?? [];
  const selectedAsset =
    assets.find((asset) => asset.name === selectedAssetName) ?? assets[0] ?? null;

  const safeReleaseUrl = useMemo(
    () => sanitizeHttpsUrl(result?.releaseUrl),
    [result?.releaseUrl]
  );
  const changelogBlocks = useMemo(
    () => parseChangelogMarkdown(result?.releaseNotes ?? ""),
    [result?.releaseNotes]
  );
  const publishedDateLabel = useMemo(
    () => formatPublishedDate(result?.publishedAt),
    [result?.publishedAt]
  );
  const openExternalLink = useCallback(
    (href: string) => {
      const safe = sanitizeHttpsUrl(href);
      if (!safe) {
        return;
      }
      void havenampApi.OpenExternalURL(safe).catch((err) => {
        onNotify("err", formatError(err));
      });
    },
    [onNotify]
  );

  const displayedCurrentVer = formatVersion(result?.currentVersion || currentVersion);
  const displayedTargetVer = formatVersion(result?.latestVersion);
  const primarySizeBytes = selectedAsset?.size ?? result?.assetSize ?? 0;

  const handleApply = async () => {
    if (!selectedAsset || applyingRef.current || checking) {
      return;
    }
    applyingRef.current = true;
    setApplying(true);
    setError(null);
    setProgress({
      stage: "downloading",
      message: `Menyiapkan ${selectedAsset.name}...`,
      downloaded: 0,
      total: selectedAsset.size,
      percent: 0,
    });

    let keepApplying = false;
    try {
      const res = await havenampApi.ApplyUpdateAsset(
        selectedAsset.name,
        selectedAsset.downloadUrl
      );
      if (!res.success) {
        const msg = res.message || "Gagal menerapkan pembaruan.";
        setError(msg);
        onNotify("err", msg);
        return;
      }

      if (res.requiresRestart) {
        keepApplying = true;
        const msg = res.message || "Pembaruan siap. Memulai ulang aplikasi...";
        setProgress({
          stage: "restarting",
          message: msg,
          downloaded: selectedAsset.size,
          total: selectedAsset.size,
          percent: 100,
        });
        onNotify("ok", msg);
        return;
      }

      setProgress({
        stage: "done",
        message: res.message || "Pembaruan selesai.",
        downloaded: selectedAsset.size,
        total: selectedAsset.size,
        percent: 100,
      });
      await onUpdated();
      onNotify("ok", res.message || "Pembaruan berhasil diterapkan.");
      applyingRef.current = false;
      setApplying(false);
      if (dialogRef.current?.open) {
        dialogRef.current.close();
      } else {
        onClose();
      }
    } catch (err) {
      const msg = formatError(err);
      setError(msg);
      onNotify("err", msg);
    } finally {
      if (!keepApplying) {
        applyingRef.current = false;
        setApplying(false);
      }
    }
  };

  let statusPillClass = "pill pill-round pill-muted";
  let statusPillLabel = "Memeriksa...";
  if (!checking) {
    if (error && !result) {
      statusPillClass = "pill pill-round pill-err";
      statusPillLabel = "Gagal Memeriksa";
    } else if (result?.updateAvailable) {
      statusPillClass = "pill pill-round pill-accent";
      statusPillLabel = "Tersedia Pembaruan";
    } else if (result) {
      statusPillClass = "pill pill-round pill-ok";
      statusPillLabel = "Sudah Paling Baru";
    }
  }

  const stageLabel = progress
    ? (STAGE_LABELS[progress.stage] ?? progress.stage ?? "Memproses...")
    : "";
  const percent = Math.max(0, Math.min(100, Math.round(progress?.percent ?? 0)));

  return (
    <dialog
      ref={dialogRef}
      className="update-modal"
      aria-labelledby="update-modal-title"
      {...({ closedby: applying ? "none" : "any" } as Record<string, string>)}
      onCancel={(e) => {
        if (applying) {
          e.preventDefault();
        }
      }}
      onClose={() => {
        if (dialogRef.current) {
          dialogRef.current.returnValue = "";
        }
        if (ignoreCloseRef.current) {
          ignoreCloseRef.current = false;
          return;
        }
        if (applyingRef.current) {
          dialogRef.current?.showModal();
          return;
        }
        setResult(null);
        setProgress(null);
        setError(null);
        onClose();
      }}
      onPointerDown={(e) => {
        if (applying || "closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        pressedOutsideRef.current = dialog ? isOutsideDialog(e, dialog) : false;
      }}
      onPointerUp={(e) => {
        if (applying || "closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        const wasOutside = pressedOutsideRef.current;
        pressedOutsideRef.current = false;
        if (wasOutside && dialog && isOutsideDialog(e, dialog)) {
          requestCloseDialog();
        }
      }}
    >
      <div className="update-modal-card">
        <header className="update-modal-head">
          <div className="update-modal-title-wrap">
            <HavenAMPLogo size={24} />
            <h1 id="update-modal-title" className="update-modal-title">
              Pembaruan HavenAMP
            </h1>
          </div>
          <span className={statusPillClass}>{statusPillLabel}</span>
        </header>

        <div className="update-modal-body">
          <div className="update-version-grid">
            <div className="update-version-card">
              <span className="update-version-label">Versi Terpasang</span>
              <span className="update-version-value">
                {formatVersion(result?.currentVersion || currentVersion)}
              </span>
            </div>
            <div className="update-version-card">
              <span className="update-version-label">Versi Terbaru</span>
              <span className="update-version-value">
                {formatVersion(result?.latestVersion)}
              </span>
            </div>
          </div>

          {error && (
            <div className="notice notice-err" role="alert">
              <span>{error}</span>
            </div>
          )}

          {result && (
            <>
              <div className="update-notes-wrap">
                <div className="update-notes-head">
                  <span className="update-notes-label">
                    Catatan Rilis{result.releaseName ? ` — ${result.releaseName}` : ""}
                  </span>
                  {safeReleaseUrl && (
                    <button
                      type="button"
                      className="btn-link update-release-link"
                      onClick={() => openExternalLink(safeReleaseUrl)}
                    >
                      Lihat di GitHub
                    </button>
                  )}
                </div>

                <div className="update-notes-meta">
                  <span className="mono">{`${displayedCurrentVer} -> ${displayedTargetVer}`}</span>
                  {publishedDateLabel && <span>{`Rilis ${publishedDateLabel}`}</span>}
                  {primarySizeBytes > 0 && <span>{formatSize(primarySizeBytes)}</span>}
                </div>

                <div
                  className="update-notes update-notes-md"
                  role="region"
                  aria-label="Catatan Rilis"
                >
                  {changelogBlocks.length > 0 ? (
                    renderMarkdownBlocks(changelogBlocks, openExternalLink)
                  ) : (
                    <p className="update-notes-empty">Tidak ada catatan rilis.</p>
                  )}
                </div>
              </div>

              {assets.length > 0 && (
                <div className="form-field update-field">
                  <label htmlFor="update-asset-select">Paket Pembaruan</label>
                  <select
                    id="update-asset-select"
                    className="input-select"
                    value={selectedAsset?.name ?? ""}
                    disabled={checking || applying}
                    onChange={(e) => setSelectedAssetName(e.target.value)}
                  >
                    {assets.map((asset) => (
                      <option key={asset.name} value={asset.name}>
                        {`${asset.label} — ${asset.name} (${formatSize(asset.size)})`}
                      </option>
                    ))}
                  </select>
                </div>
              )}
            </>
          )}

          {(applying || progress) && (
            <div className="progress-wrap">
              <div className="progress-meta">
                <span>
                  {stageLabel}
                  {progress?.message ? ` — ${progress.message}` : ""}
                </span>
                <span>{percent}%</span>
              </div>
              <progress className="progress-bar" max={100} value={percent} />
            </div>
          )}
        </div>

        <footer className="update-modal-footer">
          <button
            type="button"
            className="btn btn-ghost"
            disabled={checking || applying}
            onClick={() => void runCheck()}
          >
            Periksa Ulang
          </button>
          <button
            type="button"
            className="btn btn-ghost"
            disabled={applying}
            onClick={requestCloseDialog}
          >
            Tutup
          </button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={checking || applying || !selectedAsset}
            onClick={() => void handleApply()}
          >
            Unduh &amp; Update Otomatis
          </button>
        </footer>
      </div>
    </dialog>
  );
});
