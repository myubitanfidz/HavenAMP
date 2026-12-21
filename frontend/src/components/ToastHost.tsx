import {
  memo,
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
  type FocusEvent,
  type Ref,
} from "react";

export type ToastTone = "ok" | "warn" | "err";

export interface ToastHostHandle {
  show: (tone: ToastTone, message: string) => void;
  dismiss: () => void;
}

interface ToastItem {
  id: number;
  tone: ToastTone;
  message: string;
}

const AUTO_DISMISS_MS = 5000;

export const ToastHost = memo(function ToastHost({ ref }: { ref: Ref<ToastHostHandle> }) {
  const [toast, setToast] = useState<ToastItem | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const timerRef = useRef<number | null>(null);
  const idRef = useRef(0);
  const isHoveredRef = useRef(false);
  const isFocusedRef = useRef(false);
  const previousFocusRef = useRef<HTMLElement | null>(null);

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  const restoreFocusIfNeeded = useCallback(() => {
    const region = regionRef.current;
    const prev = previousFocusRef.current;
    previousFocusRef.current = null;

    if (
      region &&
      document.activeElement instanceof Node &&
      region.contains(document.activeElement) &&
      prev &&
      prev.isConnected
    ) {
      prev.focus();
    }
  }, []);

  const dismiss = useCallback(() => {
    clearTimer();
    restoreFocusIfNeeded();
    setToast(null);
  }, [clearTimer, restoreFocusIfNeeded]);

  const scheduleTimer = useCallback(() => {
    clearTimer();
    if (isHoveredRef.current || isFocusedRef.current) {
      return;
    }
    timerRef.current = window.setTimeout(() => {
      dismiss();
    }, AUTO_DISMISS_MS);
  }, [clearTimer, dismiss]);

  const show = useCallback((tone: ToastTone, message: string) => {
    const region = regionRef.current;
    const active = document.activeElement;
    if (active instanceof HTMLElement && (!region || !region.contains(active))) {
      previousFocusRef.current = active;
    }
    idRef.current += 1;
    setToast({ id: idRef.current, tone, message });
    (document as { ariaNotify?: (msg: string) => void }).ariaNotify?.(message);
  }, []);

  useImperativeHandle(
    ref,
    () => ({
      show,
      dismiss,
    }),
    [show, dismiss]
  );

  useEffect(() => {
    const el = regionRef.current as
      | (HTMLDivElement & { showPopover?: () => void; hidePopover?: () => void })
      | null;
    if (el) {
      try {
        if (toast) {
          if (typeof el.showPopover === "function") {
            let open = false;
            try {
              open = el.matches(":popover-open");
            } catch {
              open = false;
            }
            if (!open) {
              el.showPopover();
            }
          }
        } else if (typeof el.hidePopover === "function") {
          let open = true;
          try {
            open = el.matches(":popover-open");
          } catch {
            open = true;
          }
          if (open) {
            el.hidePopover();
          }
        }
      } catch {
        // Fallback visibility handled via data-open attribute
      }
    }

    if (!toast) {
      clearTimer();
      return;
    }

    scheduleTimer();
    return clearTimer;
  }, [toast, clearTimer, scheduleTimer]);

  const handleMouseEnter = () => {
    isHoveredRef.current = true;
    clearTimer();
  };

  const handleMouseLeave = () => {
    isHoveredRef.current = false;
    if (toast) {
      scheduleTimer();
    }
  };

  const handleFocusCapture = () => {
    isFocusedRef.current = true;
    clearTimer();
  };

  const handleBlurCapture = (e: FocusEvent<HTMLDivElement>) => {
    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
      isFocusedRef.current = false;
      if (toast) {
        scheduleTimer();
      }
    }
  };

  return (
    <>
      <div className="sr-only" aria-live="polite" aria-atomic="true">
        {toast?.message ?? ""}
      </div>
      <div
        ref={regionRef}
        className="toast-region"
        role="region"
        aria-label="Notifications"
        data-open={toast ? "true" : "false"}
        {...({ popover: "manual" } as Record<string, string>)}
        onMouseEnter={handleMouseEnter}
        onMouseLeave={handleMouseLeave}
        onFocusCapture={handleFocusCapture}
        onBlurCapture={handleBlurCapture}
      >
        {toast && (
          <div key={toast.id} className={`toast toast-${toast.tone}`}>
            <span className="toast-msg">{toast.message}</span>
            <button
              type="button"
              className="toast-close"
              aria-label="Dismiss notification"
              onClick={dismiss}
            >
              ×
            </button>
          </div>
        )}
      </div>
    </>
  );
});
