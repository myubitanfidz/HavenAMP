import { memo } from "react";
import { getProtectedBadgeTitle, isProcessTerminable } from "../lib/portConflictHelpers";

interface StopProcessActionProps {
  pid: number;
  canTerminate: boolean;
  blockedReason?: string;
  confirming: boolean;
  busy: boolean;
  disabled?: boolean;
  onRequestConfirm: () => void;
  onConfirm: () => void;
  onCancel: () => void;
}

/** Stable-height two-step confirmation control for stopping an external conflicting process. */
export const StopProcessAction = memo(function StopProcessAction({
  pid,
  canTerminate,
  blockedReason,
  confirming,
  busy,
  disabled = false,
  onRequestConfirm,
  onConfirm,
  onCancel,
}: StopProcessActionProps) {
  if (!isProcessTerminable({ pid, canTerminate })) {
    return (
      <div className="port-conflict-action-slot">
        <span className="pill pill-muted" title={getProtectedBadgeTitle(blockedReason)}>
          System Protected
        </span>
      </div>
    );
  }

  return (
    <div className="port-conflict-action-slot">
      {confirming ? (
        <>
          <button
            type="button"
            className="btn btn-xs btn-danger"
            disabled={disabled || busy}
            onClick={onConfirm}
          >
            {busy ? "Stopping..." : `Confirm Kill (PID ${pid})`}
          </button>
          <button
            type="button"
            className="btn btn-xs btn-ghost"
            disabled={busy}
            onClick={onCancel}
          >
            Cancel
          </button>
        </>
      ) : (
        <button
          type="button"
          className="btn btn-xs btn-danger-ghost"
          disabled={disabled || busy}
          onClick={onRequestConfirm}
        >
          Stop Process
        </button>
      )}
    </div>
  );
});
