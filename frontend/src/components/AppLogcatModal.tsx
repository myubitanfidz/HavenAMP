import {
  type PointerEvent as ReactPointerEvent,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import {
  LOGCAT_FILTERS,
  formatLogcatEntriesForCopy,
  formatLogcatEntryLine,
  getLogcatLevelTone,
  normalizeApplicationIdInput,
  shouldAutoScrollLogcat,
} from "../lib/logcatHelpers";
import {
  clearAppLogcat,
  formatError,
  getAppLogcatSnapshot,
  startAppLogcat,
  stopAppLogcat,
} from "../lib/wailsBridge";
import type { AppLogcatSnapshot, LogcatFilter } from "../types/havenamp";

export interface AppLogcatTarget {
  serial: string;
  deviceName: string;
  initialAppId?: string;
  autoStart?: boolean;
}

interface AppLogcatModalProps {
  target: AppLogcatTarget;
  windowVisible?: boolean;
  onClose: () => void;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

const POLL_INTERVAL_MS = 800;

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

function createEmptySnapshot(levelFilter: LogcatFilter): AppLogcatSnapshot {
  return {
    running: false,
    levelFilter,
    entries: [],
    totalBuffered: 0,
    droppedCount: 0,
  };
}

export function AppLogcatModal({
  target,
  windowVisible = true,
  onClose,
  onNotify,
}: AppLogcatModalProps) {
  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const outputRef = useRef<HTMLDivElement | null>(null);
  const pressedOutsideRef = useRef(false);
  const mountedRef = useRef(true);
  const closedRef = useRef(false);
  const onCloseCalledRef = useRef(false);
  const autoStartedRef = useRef(false);
  const ignoreNextCloseRef = useRef(false);
  const activeOrStartingRef = useRef(false);
  const stopSentRef = useRef(false);
  const snapshotRunningRef = useRef(false);
  const windowVisibleRef = useRef(windowVisible);
  const pausedByVisibilityRef = useRef(false);
  const pollTimerRef = useRef<number | null>(null);
  const requestSeqRef = useRef(0);
  const startAttemptSeqRef = useRef(0);
  const busyActionRef = useRef<"start" | "stop" | "clear" | null>(null);
  const filterRef = useRef<LogcatFilter>("all");
  const followLatestRef = useRef(true);

  const [appIdInput, setAppIdInput] = useState(target.initialAppId ?? "");
  const [appIdError, setAppIdError] = useState<string | null>(null);
  const [levelFilter, setLevelFilter] = useState<LogcatFilter>("all");
  const [snapshot, setSnapshot] = useState<AppLogcatSnapshot>(() => createEmptySnapshot("all"));
  const [busyAction, setBusyAction] = useState<"start" | "stop" | "clear" | null>(null);
  const [followLatest, setFollowLatest] = useState(true);

  const titleId = useId();
  const appIdInputId = useId();
  const appIdErrId = useId();

  const updateBusy = useCallback((next: "start" | "stop" | "clear" | null) => {
    busyActionRef.current = next;
    if (mountedRef.current && !closedRef.current) {
      setBusyAction(next);
    }
  }, []);

  const clearPollTimer = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  const cleanupAndStop = useCallback(() => {
    clearPollTimer();
    snapshotRunningRef.current = false;
    closedRef.current = true;
    busyActionRef.current = null;
    requestSeqRef.current += 1;
    if (activeOrStartingRef.current && !stopSentRef.current) {
      stopSentRef.current = true;
      activeOrStartingRef.current = false;
      void stopAppLogcat().catch(() => {});
    }
  }, [clearPollTimer]);

  const handleDismiss = useCallback(() => {
    cleanupAndStop();
    if (!onCloseCalledRef.current) {
      onCloseCalledRef.current = true;
      onClose();
    }
  }, [cleanupAndStop, onClose]);

  const schedulePollRef = useRef<() => void>(() => {});

  const applySnapshot = useCallback(
    (next: AppLogcatSnapshot) => {
      snapshotRunningRef.current = next.running;
      activeOrStartingRef.current = next.running;
      if (!next.running) {
        clearPollTimer();
      }
      setSnapshot(next);
    },
    [clearPollTimer]
  );

  const isVisibilityActive = useCallback(() => {
    return windowVisibleRef.current && (typeof document === "undefined" || !document.hidden);
  }, []);

  const pollOnce = useCallback(async () => {
    pollTimerRef.current = null;
    if (closedRef.current || !mountedRef.current || !snapshotRunningRef.current) {
      return;
    }
    if (!isVisibilityActive()) {
      pausedByVisibilityRef.current = true;
      return;
    }
    const seq = ++requestSeqRef.current;
    const activeFilter = filterRef.current;
    try {
      const next = await getAppLogcatSnapshot(activeFilter);
      if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
        return;
      }
      applySnapshot(next);
      if (next.running) {
        if (isVisibilityActive()) {
          schedulePollRef.current();
        } else {
          pausedByVisibilityRef.current = true;
        }
      }
    } catch (err) {
      if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
        return;
      }
      const message = formatError(err);
      snapshotRunningRef.current = false;
      activeOrStartingRef.current = false;
      clearPollTimer();
      setSnapshot((prev) => ({
        ...prev,
        running: false,
        error: message,
      }));
    }
  }, [applySnapshot, clearPollTimer, isVisibilityActive]);

  const schedulePoll = useCallback(() => {
    clearPollTimer();
    if (closedRef.current || !mountedRef.current || !snapshotRunningRef.current) {
      return;
    }
    if (!isVisibilityActive()) {
      pausedByVisibilityRef.current = true;
      return;
    }
    pausedByVisibilityRef.current = false;
    pollTimerRef.current = window.setTimeout(() => {
      void pollOnce();
    }, POLL_INTERVAL_MS);
  }, [clearPollTimer, isVisibilityActive, pollOnce]);

  useEffect(() => {
    schedulePollRef.current = schedulePoll;
  }, [schedulePoll]);

  useEffect(() => {
    windowVisibleRef.current = windowVisible;
    const syncVisibilityPolling = () => {
      if (!isVisibilityActive()) {
        pausedByVisibilityRef.current = true;
        clearPollTimer();
        return;
      }
      if (
        pausedByVisibilityRef.current &&
        snapshotRunningRef.current &&
        !closedRef.current &&
        mountedRef.current
      ) {
        pausedByVisibilityRef.current = false;
        clearPollTimer();
        void pollOnce();
      }
    };

    syncVisibilityPolling();
    document.addEventListener("visibilitychange", syncVisibilityPolling);
    return () => {
      document.removeEventListener("visibilitychange", syncVisibilityPolling);
    };
  }, [clearPollTimer, isVisibilityActive, pollOnce, windowVisible]);

  const startSession = useCallback(
    async (rawAppId: string) => {
      const check = normalizeApplicationIdInput(rawAppId);
      if (check.error) {
        setAppIdError(check.error);
        return;
      }
      if (busyActionRef.current !== null || closedRef.current) {
        return;
      }
      setAppIdError(null);
      setAppIdInput(check.value);
      clearPollTimer();
      stopSentRef.current = false;
      activeOrStartingRef.current = true;
      updateBusy("start");
      const seq = ++requestSeqRef.current;
      const startAttempt = ++startAttemptSeqRef.current;
      try {
        let next = await startAppLogcat(target.serial, check.value);
        if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
          if (next.running && startAttempt === startAttemptSeqRef.current) {
            stopSentRef.current = true;
            activeOrStartingRef.current = false;
            void stopAppLogcat().catch(() => {});
          }
          return;
        }
        if (next.running && next.levelFilter !== filterRef.current) {
          next = await getAppLogcatSnapshot(filterRef.current);
          if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
            if (next.running && startAttempt === startAttemptSeqRef.current) {
              stopSentRef.current = true;
              activeOrStartingRef.current = false;
              void stopAppLogcat().catch(() => {});
            }
            return;
          }
        }
        applySnapshot(next);
        if (next.running) {
          schedulePoll();
        }
      } catch (err) {
        if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
          return;
        }
        activeOrStartingRef.current = false;
        snapshotRunningRef.current = false;
        clearPollTimer();
        setSnapshot((prev) => ({
          ...prev,
          running: false,
          error: formatError(err),
        }));
      } finally {
        if (
          !closedRef.current &&
          mountedRef.current &&
          startAttempt === startAttemptSeqRef.current
        ) {
          updateBusy(null);
        }
      }
    },
    [applySnapshot, clearPollTimer, schedulePoll, target.serial, updateBusy]
  );

  const stopSession = useCallback(async () => {
    clearPollTimer();
    snapshotRunningRef.current = false;
    requestSeqRef.current += 1;
    if (busyActionRef.current === "stop") {
      return;
    }
    stopSentRef.current = true;
    updateBusy("stop");
    try {
      await stopAppLogcat();
      activeOrStartingRef.current = false;
      if (closedRef.current || !mountedRef.current) {
        return;
      }
      setSnapshot((prev) => ({
        ...prev,
        running: false,
      }));
    } catch (err) {
      if (closedRef.current || !mountedRef.current) {
        return;
      }
      setSnapshot((prev) => ({
        ...prev,
        running: false,
        error: formatError(err),
      }));
    } finally {
      if (!closedRef.current && mountedRef.current) {
        updateBusy(null);
      }
    }
  }, [clearPollTimer, updateBusy]);

  const handleFilterChange = useCallback(
    async (nextFilter: LogcatFilter) => {
      if (nextFilter === filterRef.current || closedRef.current) {
        return;
      }
      if (busyActionRef.current === "stop") {
        return;
      }
      filterRef.current = nextFilter;
      setLevelFilter(nextFilter);
      if (busyActionRef.current === "start") {
        return;
      }
      clearPollTimer();
      const seq = ++requestSeqRef.current;
      try {
        const next = await getAppLogcatSnapshot(nextFilter);
        if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
          return;
        }
        applySnapshot(next);
        if (next.running) {
          schedulePoll();
        }
      } catch (err) {
        if (closedRef.current || !mountedRef.current || seq !== requestSeqRef.current) {
          return;
        }
        snapshotRunningRef.current = false;
        activeOrStartingRef.current = false;
        setSnapshot((prev) => ({
          ...prev,
          running: false,
          levelFilter: nextFilter,
          error: formatError(err),
        }));
      }
    },
    [applySnapshot, clearPollTimer, schedulePoll]
  );

  const handleClear = useCallback(async () => {
    if (busyActionRef.current !== null || closedRef.current) {
      return;
    }
    clearPollTimer();
    requestSeqRef.current += 1;
    updateBusy("clear");
    try {
      await clearAppLogcat();
      if (closedRef.current || !mountedRef.current) {
        return;
      }
      setSnapshot((prev) => ({
        ...prev,
        entries: [],
        totalBuffered: 0,
        droppedCount: 0,
      }));
      followLatestRef.current = true;
      setFollowLatest(true);
    } catch (err) {
      if (closedRef.current || !mountedRef.current) {
        return;
      }
      onNotify("err", formatError(err));
    } finally {
      if (!closedRef.current && mountedRef.current) {
        updateBusy(null);
        if (snapshotRunningRef.current) {
          schedulePollRef.current();
        }
      }
    }
  }, [clearPollTimer, onNotify, updateBusy]);

  const handleCopy = useCallback(async () => {
    const text = formatLogcatEntriesForCopy(snapshot.entries);
    if (!text) {
      return;
    }
    try {
      await navigator.clipboard.writeText(text);
      onNotify("ok", `Copied ${snapshot.entries.length} logcat line(s).`);
    } catch {
      onNotify("warn", "Failed to copy logcat output to clipboard.");
    }
  }, [onNotify, snapshot.entries]);

  useEffect(() => {
    mountedRef.current = true;
    closedRef.current = false;
    onCloseCalledRef.current = false;
    return () => {
      mountedRef.current = false;
      autoStartedRef.current = false;
      cleanupAndStop();
    };
  }, [cleanupAndStop]);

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
        ignoreNextCloseRef.current = true;
        dialog.close();
      }
    };
  }, []);

  useEffect(() => {
    if (autoStartedRef.current || !target.autoStart || !target.initialAppId) {
      return;
    }
    const check = normalizeApplicationIdInput(target.initialAppId);
    if (check.error) {
      return;
    }
    autoStartedRef.current = true;
    void startSession(check.value);
  }, [startSession, target.autoStart, target.initialAppId]);

  useEffect(() => {
    if (!followLatestRef.current || !outputRef.current) {
      return;
    }
    outputRef.current.scrollTop = outputRef.current.scrollHeight;
  }, [snapshot.entries]);

  const handleOutputScroll = () => {
    const el = outputRef.current;
    if (!el) {
      return;
    }
    const atBottom = shouldAutoScrollLogcat(el.scrollHeight, el.scrollTop, el.clientHeight);
    if (atBottom !== followLatestRef.current) {
      followLatestRef.current = atBottom;
      setFollowLatest(atBottom);
    }
  };

  const handleFollowLatest = () => {
    const el = outputRef.current;
    followLatestRef.current = true;
    setFollowLatest(true);
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  };

  const isRunning = snapshot.running;
  const isBusy = busyAction !== null;
  const statusTone = isRunning ? "ok" : snapshot.appNotRunning ? "warn" : "muted";
  const statusDot = isRunning ? "dot-ok" : snapshot.appNotRunning ? "dot-warn" : "dot-off";
  const statusLabel = isRunning ? "Live" : snapshot.appNotRunning ? "Not Running" : "Stopped";
  const deviceLabel =
    target.serial && target.serial !== target.deviceName
      ? `${target.deviceName} (${target.serial})`
      : target.deviceName || target.serial;

  return (
    <dialog
      ref={dialogRef}
      className="update-modal logcat-modal"
      aria-labelledby={titleId}
      {...({ closedby: "any" } as Record<string, string>)}
      onCancel={(e) => {
        e.preventDefault();
        handleDismiss();
      }}
      onClose={() => {
        if (dialogRef.current) {
          dialogRef.current.returnValue = "";
        }
        if (ignoreNextCloseRef.current) {
          ignoreNextCloseRef.current = false;
          return;
        }
        handleDismiss();
      }}
      onPointerDown={(e) => {
        if ("closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        pressedOutsideRef.current = dialog ? isOutsideDialog(e, dialog) : false;
      }}
      onPointerUp={(e) => {
        if ("closedBy" in HTMLDialogElement.prototype) {
          pressedOutsideRef.current = false;
          return;
        }
        const dialog = dialogRef.current;
        const wasOutside = pressedOutsideRef.current;
        pressedOutsideRef.current = false;
        if (wasOutside && dialog && isOutsideDialog(e, dialog)) {
          handleDismiss();
        }
      }}
    >
      <div className="update-modal-card">
        <header className="update-modal-head">
          <div className="update-modal-title-wrap">
            <h1 id={titleId} className="update-modal-title">
              App Logcat
            </h1>
            <span className={`pill pill-${statusTone}`} role="status" aria-live="polite">
              <span className={`dot ${statusDot}`} aria-hidden="true" />
              <span>{statusLabel}</span>
            </span>
          </div>
          <button
            type="button"
            className="btn btn-xs btn-ghost mobile-apk-close"
            aria-label="Close modal"
            onClick={handleDismiss}
          >
            <span aria-hidden="true">×</span>
          </button>
        </header>

        <div className="update-modal-body logcat-modal-body">
          <div className="logcat-meta-row">
            <span className="logcat-meta-device" title={deviceLabel}>
              {deviceLabel}
            </span>
            <div className="logcat-meta-stats mono tabular muted">
              <span>PID: {snapshot.pid ?? "-"}</span>
              <span>
                {snapshot.totalBuffered} buffered
                {snapshot.droppedCount > 0 ? ` · ${snapshot.droppedCount} dropped` : ""}
              </span>
            </div>
          </div>

          <div className="logcat-toolbar-wrap">
            <div className="logcat-toolbar">
              <label htmlFor={appIdInputId} className="sr-only">
                Application ID
              </label>
              <input
                id={appIdInputId}
                type="text"
                className={`input-text mono logcat-appid-input${appIdError ? " is-invalid" : ""}`}
                placeholder="com.example.app"
                value={appIdInput}
                disabled={isRunning || isBusy}
                autoComplete="off"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                aria-invalid={appIdError ? "true" : undefined}
                aria-describedby={appIdError ? appIdErrId : undefined}
                onChange={(e) => {
                  setAppIdInput(e.target.value);
                  if (appIdError) {
                    setAppIdError(null);
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !isRunning && !isBusy) {
                    e.preventDefault();
                    void startSession(appIdInput);
                  }
                }}
              />

              <button
                type="button"
                className={`btn btn-sm logcat-toggle-btn ${
                  isRunning ? "btn-danger-ghost" : "btn-primary"
                }`}
                disabled={isBusy}
                onClick={() => void (isRunning ? stopSession() : startSession(appIdInput))}
              >
                {busyAction === "start"
                  ? "Starting..."
                  : busyAction === "stop"
                    ? "Stopping..."
                    : isRunning
                      ? "Stop"
                      : "Start"}
              </button>

              <fieldset
                className="logcat-filters"
                aria-label="Logcat level filter"
                disabled={busyAction === "start" || busyAction === "stop"}
              >
                {LOGCAT_FILTERS.map((opt) => {
                  const active = levelFilter === opt.value;
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      className={`btn btn-xs logcat-filter-btn ${
                        active ? "btn-primary" : "btn-ghost"
                      }`}
                      aria-pressed={active}
                      onClick={() => void handleFilterChange(opt.value)}
                    >
                      {opt.label}
                    </button>
                  );
                })}
              </fieldset>

              <div className="logcat-toolbar-utils">
                <button
                  type="button"
                  className="btn btn-sm btn-ghost logcat-util-btn"
                  disabled={isBusy}
                  onClick={() => void handleClear()}
                >
                  {busyAction === "clear" ? "Clearing..." : "Clear"}
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost logcat-util-btn"
                  disabled={snapshot.entries.length === 0}
                  onClick={() => void handleCopy()}
                >
                  Copy
                </button>
              </div>
            </div>

            <div
              id={appIdErrId}
              className="logcat-appid-error"
              role={appIdError ? "alert" : "status"}
              aria-live="polite"
            >
              {appIdError ?? ""}
            </div>
          </div>

          {snapshot.error && !snapshot.appNotRunning ? (
            <div className="notice notice-err logcat-error-banner" role="alert">
              <span>{snapshot.error}</span>
            </div>
          ) : null}

          <div className="logcat-output-wrap">
            <div
              ref={outputRef}
              className="logcat-output mono"
              role="log"
              aria-live={isRunning ? "polite" : "off"}
              aria-label="App Logcat output"
              onScroll={handleOutputScroll}
            >
              {snapshot.appNotRunning && !isRunning ? (
                <div className="logcat-empty">
                  <p className="logcat-empty-title">App is not currently running on this device</p>
                  <p className="muted logcat-empty-desc">
                    {snapshot.error ||
                      "Launch the app on the target device first, then retry streaming logcat."}
                  </p>
                  <button
                    type="button"
                    className="btn btn-sm btn-primary logcat-retry-btn"
                    disabled={isBusy}
                    onClick={() => void startSession(appIdInput)}
                  >
                    {busyAction === "start" ? "Starting..." : "Retry"}
                  </button>
                </div>
              ) : snapshot.entries.length === 0 ? (
                <div className="logcat-empty">
                  <p className="logcat-empty-title">
                    {isRunning ? "Waiting for logcat output..." : "Ready to stream app logs"}
                  </p>
                  <p className="muted logcat-empty-desc">
                    {isRunning
                      ? "Streaming logs on demand for the active app PID."
                      : "Enter an Application ID and click Start to capture logs on demand."}
                  </p>
                </div>
              ) : (
                snapshot.entries.map((entry) => {
                  const tone = getLogcatLevelTone(entry.level);
                  return (
                    <div key={entry.seq} className={`logcat-line logcat-line-${tone}`}>
                      {formatLogcatEntryLine(entry)}
                    </div>
                  );
                })
              )}
            </div>

            {!followLatest && snapshot.entries.length > 0 ? (
              <button
                type="button"
                className="btn btn-xs btn-primary logcat-follow-btn"
                onClick={handleFollowLatest}
              >
                Follow latest
              </button>
            ) : null}
          </div>
        </div>
      </div>
    </dialog>
  );
}
