import {
  type PointerEvent as ReactPointerEvent,
  useEffect,
  useId,
  useRef,
} from "react";
import { formatMobileProjectTypeLabel } from "../lib/deviceHelpers";
import {
  buildAndInstallProjectApk,
  cancelProjectMobileBuild,
  formatError,
  installProjectApk,
  pickApkFile,
} from "../lib/wailsBridge";
import type { MobileProjectType } from "../types/havenamp";

export interface ApkModalState {
  projectId: string;
  serial: string;
  deviceName: string;
  applicationId: string;
  projectType?: MobileProjectType;
  detectedApkPath?: string;
  busyAction: "build" | "install" | "pick" | null;
  canceling: boolean;
  error: string;
  hint: string;
}

interface MobileApkModalProps {
  modal: ApkModalState;
  canBuild: boolean;
  onUpdate: (updater: (prev: ApkModalState | null) => ApkModalState | null) => void;
  onClose: () => void;
  onRefreshMobileInfos: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

function isOutsideDialog(
  e: ReactPointerEvent<HTMLDialogElement>,
  dialog: HTMLDialogElement
): boolean {
  const rect = dialog.getBoundingClientRect();
  return (
    e.clientX < rect.left ||
    e.clientX > rect.right ||
    e.clientY < rect.top ||
    e.clientY > rect.bottom
  );
}

export function MobileApkModal({
  modal,
  canBuild,
  onUpdate,
  onClose,
  onRefreshMobileInfos,
  onNotify,
}: MobileApkModalProps) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const pressedOutsideRef = useRef(false);
  const mountedRef = useRef(true);
  const actionInFlightRef = useRef(false);
  const cancelInFlightRef = useRef(false);
  const titleId = useId();

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    if (!dialog.open) {
      dialog.showModal();
    }
    return () => {
      if (dialog.open) {
        dialog.close();
      }
    };
  }, []);

  const installApk = async (
    projectId: string,
    serial: string,
    apkPath: string,
    fromPick = false
  ) => {
    if (!fromPick) {
      if (actionInFlightRef.current || modal.busyAction !== null) {
        return;
      }
      actionInFlightRef.current = true;
    }
    onUpdate((prev) =>
      prev && prev.projectId === projectId
        ? { ...prev, busyAction: "install", canceling: false, error: "", hint: "" }
        : prev
    );
    try {
      const res = await installProjectApk(projectId, serial, apkPath);
      if (!mountedRef.current) {
        return;
      }
      if (res.success) {
        onClose();
        onNotify(res.warnings?.length ? "warn" : "ok", res.message || "APK installed and launched.");
        await onRefreshMobileInfos();
        return;
      }
      onUpdate((prev) =>
        prev && prev.projectId === projectId
          ? {
              ...prev,
              busyAction: null,
              canceling: false,
              error: res.message || "Failed to install APK.",
            }
          : prev
      );
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      onUpdate((prev) =>
        prev && prev.projectId === projectId
          ? { ...prev, busyAction: null, canceling: false, error: msg }
          : prev
      );
    } finally {
      actionInFlightRef.current = false;
    }
  };

  const handleBuildAndInstallApk = async () => {
    if (actionInFlightRef.current || modal.busyAction !== null) {
      return;
    }
    actionInFlightRef.current = true;
    const { projectId, serial } = modal;
    onUpdate((prev) =>
      prev && prev.projectId === projectId
        ? { ...prev, busyAction: "build", canceling: false, error: "", hint: "" }
        : prev
    );
    try {
      const res = await buildAndInstallProjectApk(projectId, serial);
      if (!mountedRef.current) {
        return;
      }
      if (res.success) {
        onClose();
        onNotify(
          res.warnings?.length ? "warn" : "ok",
          res.message || "APK built, installed, and launched."
        );
        await onRefreshMobileInfos();
        return;
      }
      const builtApkPath = res.data?.trim() ?? "";
      onUpdate((prev) =>
        prev && prev.projectId === projectId
          ? {
              ...prev,
              busyAction: null,
              canceling: false,
              ...(builtApkPath ? { detectedApkPath: builtApkPath } : {}),
              error: res.message || "Build & install failed.",
            }
          : prev
      );
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      onUpdate((prev) =>
        prev && prev.projectId === projectId
          ? { ...prev, busyAction: null, canceling: false, error: msg }
          : prev
      );
    } finally {
      actionInFlightRef.current = false;
    }
  };

  const handleCancelApkBuild = async () => {
    if (modal.busyAction !== "build" || modal.canceling || cancelInFlightRef.current) {
      return;
    }
    cancelInFlightRef.current = true;
    const { projectId } = modal;
    onUpdate((prev) =>
      prev && prev.projectId === projectId ? { ...prev, canceling: true, error: "", hint: "" } : prev
    );
    try {
      const res = await cancelProjectMobileBuild(projectId);
      if (!mountedRef.current) {
        return;
      }
      onUpdate((prev) =>
        prev && prev.projectId === projectId
          ? {
              ...prev,
              ...(res.success
                ? { hint: res.message || "Build cancellation requested." }
                : { error: res.message || "Failed to cancel build.", canceling: false }),
            }
          : prev
      );
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      onUpdate((prev) =>
        prev && prev.projectId === projectId ? { ...prev, canceling: false, error: msg } : prev
      );
    } finally {
      cancelInFlightRef.current = false;
    }
  };

  const handlePickAndInstallApk = async () => {
    if (actionInFlightRef.current || modal.busyAction !== null) {
      return;
    }
    actionInFlightRef.current = true;
    const { projectId, serial } = modal;
    let handedOffToInstall = false;
    onUpdate((prev) =>
      prev && prev.projectId === projectId
        ? { ...prev, busyAction: "pick", canceling: false, error: "", hint: "" }
        : prev
    );
    try {
      const res = await pickApkFile(projectId);
      if (!mountedRef.current) {
        return;
      }
      const pickedPath = res.data?.trim() ?? "";
      if (res.success && pickedPath) {
        handedOffToInstall = true;
        await installApk(projectId, serial, pickedPath, true);
        return;
      }
      const msg = res.message?.trim() ?? "";
      const isCancel = !msg;
      onUpdate((prev) =>
        prev && prev.projectId === projectId
          ? {
              ...prev,
              busyAction: null,
              error: !res.success && !isCancel ? msg : "",
              hint: "",
            }
          : prev
      );
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      const msg = formatError(err);
      onUpdate((prev) =>
        prev && prev.projectId === projectId ? { ...prev, busyAction: null, error: msg } : prev
      );
    } finally {
      if (!handedOffToInstall) {
        actionInFlightRef.current = false;
      }
    }
  };

  const isBusy = modal.busyAction !== null;
  const typeLabel = formatMobileProjectTypeLabel(modal.projectType);
  const detectedApkPath = modal.detectedApkPath;
  const buildStatusText = modal.canceling
    ? "Canceling build..."
    : modal.projectType === "flutter"
      ? "Building Flutter debug APK & installing..."
      : "Building debug APK (--no-daemon) & installing...";

  return (
    <dialog
      ref={dialogRef}
      className="update-modal mobile-apk-modal"
      aria-labelledby={titleId}
      {...({ closedby: isBusy ? "none" : "any" } as Record<string, string>)}
      onCancel={(e) => {
        if (isBusy) {
          e.preventDefault();
          onUpdate((prev) =>
            prev
              ? {
                  ...prev,
                  hint:
                    prev.busyAction === "build"
                      ? "Build is active. Click Cancel Build to stop."
                      : "Please wait for the current APK operation to finish.",
                }
              : prev
          );
          return;
        }
        e.preventDefault();
        onClose();
      }}
      onClose={() => {
        if (dialogRef.current) {
          dialogRef.current.returnValue = "";
        }
        if (isBusy) {
          dialogRef.current?.showModal();
          return;
        }
        onClose();
      }}
      onPointerDown={(e) => {
        if (isBusy || "closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        pressedOutsideRef.current = dialog ? isOutsideDialog(e, dialog) : false;
      }}
      onPointerUp={(e) => {
        if (isBusy || "closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        const wasOutside = pressedOutsideRef.current;
        pressedOutsideRef.current = false;
        if (wasOutside && dialog && isOutsideDialog(e, dialog)) {
          onClose();
        }
      }}
    >
      <div className="update-modal-card">
        <header className="update-modal-head">
          <div className="update-modal-title-wrap">
            <h1 id={titleId} className="update-modal-title">
              APK Not Found on Device
            </h1>
            {typeLabel && <span className="pill pill-accent">{typeLabel}</span>}
          </div>
          <button
            type="button"
            className="btn btn-xs btn-ghost mobile-apk-close"
            aria-label="Close modal"
            disabled={isBusy}
            onClick={onClose}
          >
            <span aria-hidden="true">×</span>
          </button>
        </header>

        <div className="update-modal-body">
          <p className="muted mobile-apk-desc">
            The package is not installed on the target device yet. Build and install a debug APK,
            or install an existing APK file directly.
          </p>

          <div className="mobile-apk-meta-grid">
            <div className="mobile-apk-meta-card">
              <span className="mobile-apk-meta-label">Application ID</span>
              <span className="mono mobile-apk-meta-value" title={modal.applicationId}>
                {modal.applicationId || "-"}
              </span>
            </div>
            <div className="mobile-apk-meta-card">
              <span className="mobile-apk-meta-label">Target Device</span>
              <span
                className="mobile-apk-meta-value"
                title={modal.serial ? `${modal.deviceName} (${modal.serial})` : modal.deviceName}
              >
                {modal.deviceName}
                {modal.serial && modal.serial !== modal.deviceName ? (
                  <span className="mono muted"> ({modal.serial})</span>
                ) : null}
              </span>
            </div>
          </div>

          {detectedApkPath ? (
            <div className="mobile-apk-path-wrap">
              <span className="mobile-apk-meta-label">Detected APK</span>
              <div className="mono mobile-apk-path" title={detectedApkPath}>
                {detectedApkPath}
              </div>
            </div>
          ) : null}

          <div className="mobile-apk-status" role="status" aria-live="polite">
            {modal.busyAction === "build" ? (
              <>
                <span className="diag-spinner" aria-hidden="true" />
                <span>{buildStatusText}</span>
              </>
            ) : modal.busyAction === "install" ? (
              <>
                <span className="diag-spinner" aria-hidden="true" />
                <span>Installing APK &amp; launching app...</span>
              </>
            ) : modal.busyAction === "pick" ? (
              <>
                <span className="diag-spinner" aria-hidden="true" />
                <span>Waiting for APK file selection...</span>
              </>
            ) : modal.hint ? (
              <span className="muted">{modal.hint}</span>
            ) : !canBuild ? (
              <span className="muted">
                Build tool not detected for this project. Use Install Existing APK instead.
              </span>
            ) : null}
          </div>

          {modal.error ? (
            <div className="notice notice-err mobile-apk-error" role="alert">
              <span>{modal.error}</span>
            </div>
          ) : null}

          <div className="mobile-apk-actions">
            {modal.busyAction === "build" ? (
              <button
                type="button"
                className="btn btn-sm btn-danger mobile-apk-action-btn mobile-apk-btn-primary"
                disabled={modal.canceling}
                onClick={() => void handleCancelApkBuild()}
              >
                {modal.canceling ? "Canceling..." : "Cancel Build"}
              </button>
            ) : (
              <button
                type="button"
                className="btn btn-sm btn-primary mobile-apk-action-btn mobile-apk-btn-primary"
                disabled={isBusy || !canBuild}
                onClick={() => void handleBuildAndInstallApk()}
              >
                Build &amp; Install APK
              </button>
            )}

            {detectedApkPath ? (
              <>
                <button
                  type="button"
                  className="btn btn-sm btn-success mobile-apk-action-btn mobile-apk-btn-secondary"
                  disabled={isBusy}
                  onClick={() => void installApk(modal.projectId, modal.serial, detectedApkPath)}
                >
                  Install Existing APK
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost mobile-apk-action-btn"
                  disabled={isBusy}
                  onClick={() => void handlePickAndInstallApk()}
                >
                  Choose Other APK...
                </button>
              </>
            ) : (
              <button
                type="button"
                className="btn btn-sm btn-ghost mobile-apk-action-btn mobile-apk-btn-secondary"
                disabled={isBusy}
                onClick={() => void handlePickAndInstallApk()}
              >
                Install Existing APK...
              </button>
            )}
          </div>
        </div>

        <footer className="update-modal-footer">
          <button
            type="button"
            className="btn btn-sm btn-ghost mobile-apk-action-btn"
            disabled={isBusy}
            onClick={onClose}
          >
            Cancel
          </button>
        </footer>
      </div>
    </dialog>
  );
}
