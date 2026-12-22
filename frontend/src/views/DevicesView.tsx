import { Suspense, lazy, memo, useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import type { AppLogcatTarget } from "../components/AppLogcatModal";
import { DevicePortBridgeForm } from "../components/DevicePortBridgeForm";
import type { ToastTone } from "../components/ToastHost";
import {
  formatDevicesSummary,
  getConnectionBadge,
  getDeviceHint,
  getDeviceStatusBadge,
  partitionMobileDevices,
  validatePairingCode,
  validateWirelessAddress,
} from "../lib/deviceHelpers";
import {
  connectWirelessAndroidDevice,
  disconnectWirelessAndroidDevice,
  formatError,
  getMobileDevicesState,
  mirrorAndroidDevice,
  pairWirelessAndroidDevice,
  pushRootCaToDevice,
  setActiveMobileTarget,
  startAndroidAvd,
  switchAndroidDeviceToWifi,
  updateMobileToolPaths,
} from "../lib/wailsBridge";
import "../styles/devices.css";
import type { MobileDevice, MobileDevicesState } from "../types/havenamp";

interface DevicesViewProps {
  windowVisible?: boolean;
  onNotify: (tone: ToastTone, message: string) => void;
  onRefreshDashboard: () => Promise<void>;
}

const AppLogcatModal = lazy(() =>
  import("../components/AppLogcatModal").then((m) => ({ default: m.AppLogcatModal }))
);

interface InlineFeedback {
  tone: "ok" | "err" | "muted";
  text: string;
}

const SCRCPY_INSTALL_CMD = "winget install Genymobile.scrcpy";

function feedbackToneClass(tone: InlineFeedback["tone"]): string {
  return tone === "err" ? "is-error" : tone === "ok" ? "is-ok" : "muted";
}

function notifyActionResult(
  onNotify: (tone: ToastTone, message: string) => void,
  res: { success: boolean; message: string; warnings?: string[] }
) {
  const warnSuffix = res.warnings?.length ? ` (${res.warnings.join(" | ")})` : "";
  if (res.success) {
    onNotify(res.warnings?.length ? "warn" : "ok", `${res.message}${warnSuffix}`);
    return;
  }
  onNotify("err", `${res.message || "Aksi perangkat gagal."}${warnSuffix}`);
}

export const DevicesView = memo(function DevicesView({
  windowVisible = true,
  onNotify,
  onRefreshDashboard,
}: DevicesViewProps) {
  const [state, setState] = useState<MobileDevicesState | null>(null);
  const [initialLoading, setInitialLoading] = useState(true);
  const [scanning, setScanning] = useState(false);
  const [wifiOpen, setWifiOpen] = useState(false);
  const [pathsOpen, setPathsOpen] = useState(false);

  const [connectAddress, setConnectAddress] = useState("");
  const [connectBusy, setConnectBusy] = useState(false);
  const [connectFeedback, setConnectFeedback] = useState<InlineFeedback>({
    tone: "muted",
    text: "",
  });

  const [pairAddress, setPairAddress] = useState("");
  const [pairCode, setPairCode] = useState("");
  const [pairBusy, setPairBusy] = useState(false);
  const [pairFeedback, setPairFeedback] = useState<InlineFeedback>({
    tone: "muted",
    text: "",
  });

  const [sdkPathInput, setSdkPathInput] = useState("");
  const [scrcpyPathInput, setScrcpyPathInput] = useState("");
  const [pathsBusy, setPathsBusy] = useState(false);
  const [pathsFeedback, setPathsFeedback] = useState<InlineFeedback>({
    tone: "muted",
    text: "",
  });

  const [busyCards, setBusyCards] = useState<Record<string, string>>({});
  const [screenOffBySerial, setScreenOffBySerial] = useState<Record<string, boolean>>({});
  const [openBridgeIds, setOpenBridgeIds] = useState<string[]>([]);
  const [logcatTarget, setLogcatTarget] = useState<AppLogcatTarget | null>(null);

  const mountedRef = useRef(true);
  const inFlightRef = useRef<Promise<void> | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const scanDevices = useCallback(
    async (options?: { skipIfBusy?: boolean; silent?: boolean }) => {
      const skipIfBusy = options?.skipIfBusy ?? false;
      const silent = options?.silent ?? false;

      if (inFlightRef.current) {
        if (skipIfBusy) {
          return inFlightRef.current;
        }
        await inFlightRef.current;
      }

      if (mountedRef.current) {
        setScanning(true);
      }

      const task = (async () => {
        try {
          const next = await getMobileDevicesState();
          if (mountedRef.current) {
            setState(next);
          }
        } catch (err) {
          if (!silent) {
            onNotify("err", formatError(err));
          }
        } finally {
          if (mountedRef.current) {
            setInitialLoading(false);
            setScanning(false);
          }
          inFlightRef.current = null;
        }
      })();

      inFlightRef.current = task;
      return task;
    },
    [onNotify]
  );

  useEffect(() => {
    void scanDevices({ silent: false });
  }, [scanDevices]);

  const setCardBusy = useCallback((cardId: string, action: string | null) => {
    if (!mountedRef.current) {
      return;
    }
    setBusyCards((prev) => {
      if (action === null) {
        if (!(cardId in prev)) {
          return prev;
        }
        const next = { ...prev };
        delete next[cardId];
        return next;
      }
      return { ...prev, [cardId]: action };
    });
  }, []);

  const handleActionResult = useCallback(
    (res: { success: boolean; message: string; warnings?: string[] }) => {
      notifyActionResult(onNotify, res);
    },
    [onNotify]
  );

  const handleTogglePaths = () => {
    setPathsOpen((prev) => {
      const nextOpen = !prev;
      if (nextOpen && state) {
        setSdkPathInput(state.tools.customSdkPath ?? "");
        setScrcpyPathInput(state.tools.customScrcpyPath ?? "");
        setPathsFeedback({ tone: "muted", text: "" });
      }
      return nextOpen;
    });
  };

  const handleConnectSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (connectBusy) {
      return;
    }
    const check = validateWirelessAddress(connectAddress);
    if (!check.valid) {
      setConnectFeedback({ tone: "err", text: check.error });
      return;
    }
    setConnectBusy(true);
    setConnectFeedback({ tone: "muted", text: `Menyambungkan ke ${check.normalized}...` });
    try {
      const res = await connectWirelessAndroidDevice(check.normalized);
      notifyActionResult(onNotify, res);
      if (mountedRef.current) {
        setConnectFeedback({
          tone: res.success ? "ok" : "err",
          text: res.message || (res.success ? "Terhubung." : "Gagal menyambungkan."),
        });
      }
      await scanDevices({ silent: true });
    } catch (err) {
      const msg = formatError(err);
      if (mountedRef.current) {
        setConnectFeedback({ tone: "err", text: msg });
      }
      onNotify("err", msg);
    } finally {
      if (mountedRef.current) {
        setConnectBusy(false);
      }
    }
  };

  const handlePairSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (pairBusy) {
      return;
    }
    const addrCheck = validateWirelessAddress(pairAddress);
    if (!addrCheck.valid) {
      setPairFeedback({ tone: "err", text: addrCheck.error });
      return;
    }
    const codeCheck = validatePairingCode(pairCode);
    if (!codeCheck.valid) {
      setPairFeedback({ tone: "err", text: codeCheck.error });
      return;
    }
    setPairBusy(true);
    setPairFeedback({ tone: "muted", text: `Pairing ke ${addrCheck.normalized}...` });
    try {
      const res = await pairWirelessAndroidDevice(addrCheck.normalized, codeCheck.normalized);
      notifyActionResult(onNotify, res);
      if (mountedRef.current) {
        setPairFeedback({
          tone: res.success ? "ok" : "err",
          text: res.message || (res.success ? "Pairing berhasil." : "Pairing gagal."),
        });
        if (res.success) {
          setPairCode("");
        }
      }
      await scanDevices({ silent: true });
    } catch (err) {
      const msg = formatError(err);
      if (mountedRef.current) {
        setPairFeedback({ tone: "err", text: msg });
      }
      onNotify("err", msg);
    } finally {
      if (mountedRef.current) {
        setPairBusy(false);
      }
    }
  };

  const handleSavePaths = async (sdkPath: string, scrcpyPath: string, isReset = false) => {
    if (pathsBusy) {
      return;
    }
    setPathsBusy(true);
    setPathsFeedback({
      tone: "muted",
      text: isReset ? "Mengembalikan ke deteksi otomatis..." : "Menyimpan path tool...",
    });
    try {
      const res = await updateMobileToolPaths(sdkPath.trim(), scrcpyPath.trim());
      notifyActionResult(onNotify, res);
      if (mountedRef.current) {
        if (res.success && isReset) {
          setSdkPathInput("");
          setScrcpyPathInput("");
        }
        setPathsFeedback({
          tone: res.success ? "ok" : "err",
          text: res.message || (res.success ? "Path tersimpan." : "Gagal menyimpan path."),
        });
      }
      await Promise.all([scanDevices({ silent: true }), onRefreshDashboard()]);
    } catch (err) {
      const msg = formatError(err);
      if (mountedRef.current) {
        setPathsFeedback({ tone: "err", text: msg });
      }
      onNotify("err", msg);
    } finally {
      if (mountedRef.current) {
        setPathsBusy(false);
      }
    }
  };

  const handleSetTarget = async (device: MobileDevice) => {
    if (busyCards[device.id]) {
      return;
    }
    const nextId = device.isActive ? "" : device.id;
    setCardBusy(device.id, "target");
    try {
      const res = await setActiveMobileTarget(nextId);
      notifyActionResult(onNotify, res);
      await Promise.all([scanDevices({ silent: true }), onRefreshDashboard()]);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      if (mountedRef.current) {
        setCardBusy(device.id, null);
      }
    }
  };

  const handleStartAvd = async (device: MobileDevice, coldBoot: boolean) => {
    const avdName = (device.avdName ?? "").trim();
    if (!avdName || busyCards[device.id]) {
      return;
    }
    setCardBusy(device.id, coldBoot ? "coldboot" : "start");
    try {
      const res = await startAndroidAvd(avdName, coldBoot);
      notifyActionResult(onNotify, res);
      await scanDevices({ silent: true });
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      if (mountedRef.current) {
        setCardBusy(device.id, null);
      }
    }
  };

  const handleMirror = async (device: MobileDevice) => {
    if (!device.serial || busyCards[device.id]) {
      return;
    }
    if (!state?.tools.scrcpyFound) {
      onNotify(
        "warn",
        `scrcpy belum terpasang. Jalankan "${SCRCPY_INSTALL_CMD}" atau atur path manual di Tool Paths.`
      );
      return;
    }
    const screenOff = Boolean(screenOffBySerial[device.serial]);
    setCardBusy(device.id, "mirror");
    try {
      const res = await mirrorAndroidDevice(device.serial, screenOff);
      notifyActionResult(onNotify, res);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      if (mountedRef.current) {
        setCardBusy(device.id, null);
      }
    }
  };

  const handleSwitchWifi = async (device: MobileDevice) => {
    if (!device.serial || busyCards[device.id]) {
      return;
    }
    setCardBusy(device.id, "wifi");
    try {
      const res = await switchAndroidDeviceToWifi(device.serial);
      notifyActionResult(onNotify, res);
      await scanDevices({ silent: true });
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      if (mountedRef.current) {
        setCardBusy(device.id, null);
      }
    }
  };

  const handleDisconnect = async (device: MobileDevice) => {
    if (!device.serial || busyCards[device.id]) {
      return;
    }
    setCardBusy(device.id, "disconnect");
    try {
      const res = await disconnectWirelessAndroidDevice(device.serial);
      notifyActionResult(onNotify, res);
      await scanDevices({ silent: true });
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      if (mountedRef.current) {
        setCardBusy(device.id, null);
      }
    }
  };

  const handleToggleBridge = (deviceId: string) => {
    setOpenBridgeIds((prev) =>
      prev.includes(deviceId) ? prev.filter((id) => id !== deviceId) : [...prev, deviceId]
    );
  };

  const handlePushRootCa = async (device: MobileDevice) => {
    if (!device.serial || busyCards[device.id]) {
      return;
    }
    setCardBusy(device.id, "rootca");
    try {
      const res = await pushRootCaToDevice(device.serial);
      notifyActionResult(onNotify, res);
    } catch (err) {
      onNotify("err", formatError(err));
    } finally {
      if (mountedRef.current) {
        setCardBusy(device.id, null);
      }
    }
  };

  const tools = state?.tools;
  const devices = state?.devices ?? [];
  const { active, stoppedAvds } = partitionMobileDevices(devices);
  const summaryText = formatDevicesSummary(state);

  const renderCard = (device: MobileDevice) => {
    const connBadge = getConnectionBadge(device.connection);
    const statusBadge = getDeviceStatusBadge(device.state);
    const hint = getDeviceHint(device);
    const busyAction = busyCards[device.id] ?? null;
    const isBusy = busyAction !== null;
    const isStoppedAvd = device.connection === "avd" && device.state === "stopped";
    const isRunningDevice = device.state === "device";
    const isUsbOnline = device.connection === "usb" && device.state === "device";
    const isWifiWithSerial = device.connection === "wifi" && Boolean(device.serial);
    const screenOffChecked = device.serial ? Boolean(screenOffBySerial[device.serial]) : false;
    const bridgeOpen = openBridgeIds.includes(device.id);
    const bridgePanelId = `device-port-bridge-${device.id.replace(/[^a-zA-Z0-9_-]/g, "-")}`;

    const metaParts: string[] = [];
    if (device.serial) {
      metaParts.push(device.serial);
    }
    if (device.avdName && device.avdName !== device.name) {
      metaParts.push(`AVD: ${device.avdName}`);
    }
    if (device.model && device.model !== device.name) {
      metaParts.push(device.model);
    }

    const statusDotClass = `dot dot-${statusBadge.tone}`;

    return (
      <article
        key={device.id}
        className={`device-card ${device.isActive ? "is-active-target" : ""}`}
      >
        <div className="device-card-head">
          <div className="device-card-identity">
            <h4 className="device-card-name">{device.name || device.serial || device.id}</h4>
            <span className={`pill pill-${connBadge.tone}`}>{connBadge.label}</span>
            <span className={`pill pill-${statusBadge.tone}`}>
              <span className={statusDotClass} aria-hidden="true" />
              <span>{statusBadge.label}</span>
            </span>
            {device.isActive ? <span className="pill pill-accent">Active Target</span> : null}
          </div>

          <button
            type="button"
            className={`btn btn-sm device-btn device-btn-target ${
              device.isActive ? "btn-primary" : "btn-ghost"
            }`}
            aria-pressed={device.isActive}
            disabled={isBusy}
            onClick={() => void handleSetTarget(device)}
          >
            {busyAction === "target"
              ? "Saving..."
              : device.isActive
                ? "Active Target"
                : "Set Target"}
          </button>
        </div>

        {metaParts.length > 0 ? (
          <div className="device-card-meta mono">{metaParts.join(" · ")}</div>
        ) : null}

        {hint ? (
          <div
            className={`device-hint ${
              statusBadge.tone === "err" ? "device-hint-err" : "device-hint-warn"
            }`}
          >
            {hint}
          </div>
        ) : null}

        {isStoppedAvd || isRunningDevice || isWifiWithSerial ? (
          <div className="device-card-actions">
            {isStoppedAvd ? (
              <>
                <button
                  type="button"
                  className="btn btn-sm btn-primary device-btn device-btn-start"
                  disabled={isBusy || !device.avdName || !tools?.emulatorFound}
                  onClick={() => void handleStartAvd(device, false)}
                >
                  {busyAction === "start" ? "Starting..." : "Start"}
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost device-btn device-btn-coldboot"
                  disabled={isBusy || !device.avdName || !tools?.emulatorFound}
                  onClick={() => void handleStartAvd(device, true)}
                >
                  {busyAction === "coldboot" ? "Booting..." : "Cold Boot"}
                </button>
              </>
            ) : null}

            {isRunningDevice && device.serial ? (
              <>
                <button
                  type="button"
                  className="btn btn-sm btn-primary device-btn device-btn-mirror"
                  disabled={isBusy}
                  onClick={() => void handleMirror(device)}
                >
                  {busyAction === "mirror" ? "Opening..." : "Mirror Screen"}
                </button>
                <label className="check-label device-screenoff-check">
                  <input
                    type="checkbox"
                    checked={screenOffChecked}
                    disabled={isBusy}
                    onChange={(e) =>
                      setScreenOffBySerial((prev) => ({
                        ...prev,
                        [device.serial]: e.target.checked,
                      }))
                    }
                  />
                  <span>Screen Off</span>
                </label>
                <button
                  type="button"
                  className={`btn btn-sm device-btn device-btn-bridge ${
                    bridgeOpen ? "btn-primary" : "btn-ghost"
                  }`}
                  aria-expanded={bridgeOpen}
                  aria-controls={bridgePanelId}
                  disabled={isBusy}
                  onClick={() => handleToggleBridge(device.id)}
                >
                  Port Bridge
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost device-btn device-btn-rootca"
                  disabled={isBusy}
                  onClick={() => void handlePushRootCa(device)}
                >
                  {busyAction === "rootca" ? "Sending..." : "Send Root CA"}
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost device-btn device-btn-logcat"
                  onClick={() =>
                    setLogcatTarget({
                      serial: device.serial,
                      deviceName: device.name || device.serial,
                      autoStart: false,
                    })
                  }
                >
                  App Logcat
                </button>
              </>
            ) : null}

            {isUsbOnline && device.serial ? (
              <button
                type="button"
                className="btn btn-sm btn-ghost device-btn device-btn-wifi"
                disabled={isBusy}
                onClick={() => void handleSwitchWifi(device)}
              >
                {busyAction === "wifi" ? "Switching..." : "Switch to Wi-Fi"}
              </button>
            ) : null}

            {isWifiWithSerial ? (
              <button
                type="button"
                className="btn btn-sm btn-danger-ghost device-btn device-btn-disconnect"
                disabled={isBusy}
                onClick={() => void handleDisconnect(device)}
              >
                {busyAction === "disconnect" ? "Disconnecting..." : "Disconnect"}
              </button>
            ) : null}
          </div>
        ) : null}

        {isRunningDevice && device.serial && bridgeOpen ? (
          <DevicePortBridgeForm
            device={device}
            panelId={bridgePanelId}
            isBusy={isBusy}
            busyAction={busyAction}
            onSetBusy={setCardBusy}
            onNotify={onNotify}
            onActionResult={handleActionResult}
          />
        ) : null}
      </article>
    );
  };

  const adbTitle = tools?.adbFound
    ? tools.adbPath
    : "ADB tidak ditemukan. Pasang Android SDK Platform-Tools atau atur Tool Paths.";
  const emuTitle = tools?.emulatorFound
    ? tools.emulatorPath || tools.sdkPath
    : "Android Emulator / SDK tidak ditemukan. Atur Android SDK Path bila sudah terpasang.";
  const scrcpyTitle = tools?.scrcpyFound
    ? tools.scrcpyPath
    : `scrcpy tidak ditemukan. Jalankan: ${SCRCPY_INSTALL_CMD}`;

  return (
    <div className="page devices-page">
      <div className="page-header">
        <div>
          <h2 className="page-title">Devices &amp; Emulators</h2>
          <p className="page-desc">
            Deteksi perangkat Android on-demand dan buka emulator atau mirroring sebagai jendela
            native terpisah (0 MB idle, tanpa polling latar belakang).
          </p>
        </div>
        <div className="devices-summary muted">{summaryText}</div>
      </div>

      <section className="panel devices-toolbar" aria-label="Status tool dan kontrol perangkat">
        <div className="devices-tool-pills">
          <span className="pill pill-muted" title={adbTitle}>
            <span
              className={`dot ${
                !tools ? "dot-muted" : tools.adbFound ? "dot-ok" : "dot-warn"
              }`}
              aria-hidden="true"
            />
            <span>ADB</span>
          </span>
          <span className="pill pill-muted" title={emuTitle}>
            <span
              className={`dot ${
                !tools ? "dot-muted" : tools.emulatorFound ? "dot-ok" : "dot-warn"
              }`}
              aria-hidden="true"
            />
            <span>SDK / Emulator</span>
          </span>
          <span className="pill pill-muted" title={scrcpyTitle}>
            <span
              className={`dot ${
                !tools ? "dot-muted" : tools.scrcpyFound ? "dot-ok" : "dot-warn"
              }`}
              aria-hidden="true"
            />
            <span>scrcpy</span>
          </span>
        </div>

        <div className="devices-toolbar-actions">
          <button
            type="button"
            className="btn btn-sm btn-primary device-btn devices-refresh-btn"
            disabled={scanning}
            onClick={() => void scanDevices({ skipIfBusy: true, silent: false })}
          >
            {scanning ? (
              <>
                <span className="diag-spinner" aria-hidden="true" />
                <span>Scanning...</span>
              </>
            ) : (
              "Refresh Devices"
            )}
          </button>
          <button
            type="button"
            className={`btn btn-sm device-btn ${wifiOpen ? "btn-primary" : "btn-ghost"}`}
            aria-expanded={wifiOpen}
            aria-controls="devices-wifi-panel"
            onClick={() => setWifiOpen((prev) => !prev)}
          >
            Wi-Fi ADB
          </button>
          <button
            type="button"
            className={`btn btn-sm device-btn ${pathsOpen ? "btn-primary" : "btn-ghost"}`}
            aria-expanded={pathsOpen}
            aria-controls="devices-paths-panel"
            onClick={handleTogglePaths}
          >
            Tool Paths
          </button>
        </div>
      </section>

      {wifiOpen ? (
        <section id="devices-wifi-panel" className="panel devices-subpanel">
          <div className="panel-header">
            <div>
              <h3 className="panel-title">Wi-Fi ADB</h3>
              <p className="panel-subtitle">
                Hubungkan perangkat via TCP/IP atau lakukan pairing Android 11+ Wireless Debugging.
              </p>
            </div>
          </div>
          <div className="panel-body devices-wifi-grid">
            <form className="devices-form-card" onSubmit={(e) => void handleConnectSubmit(e)}>
              <h4 className="devices-form-title">Connect</h4>
              <div className="form-field">
                <label htmlFor="devices-connect-addr">IP:Port</label>
                <div className="devices-inline-row">
                  <input
                    id="devices-connect-addr"
                    type="text"
                    className="input-text mono devices-flex-input"
                    placeholder="192.168.1.50:5555"
                    value={connectAddress}
                    onChange={(e) => setConnectAddress(e.target.value)}
                    disabled={connectBusy}
                    autoComplete="off"
                    spellCheck={false}
                  />
                  <button
                    type="submit"
                    className="btn btn-sm btn-primary device-btn devices-submit-btn"
                    disabled={connectBusy}
                  >
                    {connectBusy ? "Connecting..." : "Connect"}
                  </button>
                </div>
              </div>
              <div
                className={`devices-feedback ${feedbackToneClass(connectFeedback.tone)}`}
                aria-live="polite"
              >
                {connectFeedback.text}
              </div>
            </form>

            <form className="devices-form-card" onSubmit={(e) => void handlePairSubmit(e)}>
              <h4 className="devices-form-title">Pair Android 11+</h4>
              <div className="devices-pair-fields">
                <div className="form-field">
                  <label htmlFor="devices-pair-addr">IP:Port</label>
                  <input
                    id="devices-pair-addr"
                    type="text"
                    className="input-text mono"
                    placeholder="192.168.1.50:37123"
                    value={pairAddress}
                    onChange={(e) => setPairAddress(e.target.value)}
                    disabled={pairBusy}
                    autoComplete="off"
                    spellCheck={false}
                  />
                </div>
                <div className="form-field devices-pair-code-field">
                  <label htmlFor="devices-pair-code">Kode 6 Digit</label>
                  <input
                    id="devices-pair-code"
                    type="text"
                    inputMode="numeric"
                    maxLength={6}
                    className="input-text mono tabular"
                    placeholder="123456"
                    value={pairCode}
                    onChange={(e) => setPairCode(e.target.value)}
                    disabled={pairBusy}
                    autoComplete="off"
                  />
                </div>
                <button
                  type="submit"
                  className="btn btn-sm btn-primary device-btn devices-submit-btn devices-pair-btn"
                  disabled={pairBusy}
                >
                  {pairBusy ? "Pairing..." : "Pair"}
                </button>
              </div>
              <div
                className={`devices-feedback ${feedbackToneClass(pairFeedback.tone)}`}
                aria-live="polite"
              >
                {pairFeedback.text}
              </div>
            </form>
          </div>
        </section>
      ) : null}

      {pathsOpen ? (
        <section id="devices-paths-panel" className="panel devices-subpanel">
          <div className="panel-header">
            <div>
              <h3 className="panel-title">Tool Paths</h3>
              <p className="panel-subtitle">
                Opsional: override lokasi Android SDK atau biner <span className="mono">scrcpy</span>
                . Kosongkan untuk deteksi otomatis.
              </p>
            </div>
          </div>
          <div className="panel-body devices-paths-body">
            <div className="devices-paths-grid">
              <div className="form-field">
                <label htmlFor="devices-sdk-path">Android SDK Path</label>
                <input
                  id="devices-sdk-path"
                  type="text"
                  className="input-text mono"
                  placeholder={tools?.sdkPath || "Auto-detect (ANDROID_HOME / LocalAppData)"}
                  value={sdkPathInput}
                  onChange={(e) => setSdkPathInput(e.target.value)}
                  disabled={pathsBusy}
                  autoComplete="off"
                  spellCheck={false}
                />
              </div>
              <div className="form-field">
                <label htmlFor="devices-scrcpy-path">scrcpy Path</label>
                <input
                  id="devices-scrcpy-path"
                  type="text"
                  className="input-text mono"
                  placeholder={tools?.scrcpyPath || "Auto-detect (PATH / WinGet)"}
                  value={scrcpyPathInput}
                  onChange={(e) => setScrcpyPathInput(e.target.value)}
                  disabled={pathsBusy}
                  autoComplete="off"
                  spellCheck={false}
                />
              </div>
            </div>
            <div className="devices-paths-footer">
              <div className="btn-row">
                <button
                  type="button"
                  className="btn btn-sm btn-primary device-btn devices-submit-btn"
                  disabled={pathsBusy}
                  onClick={() => void handleSavePaths(sdkPathInput, scrcpyPathInput, false)}
                >
                  {pathsBusy ? "Saving..." : "Save Paths"}
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost device-btn"
                  disabled={pathsBusy}
                  onClick={() => void handleSavePaths("", "", true)}
                >
                  Reset Auto
                </button>
              </div>
              <div
                className={`devices-feedback ${feedbackToneClass(pathsFeedback.tone)}`}
                aria-live="polite"
              >
                {pathsFeedback.text}
              </div>
            </div>
          </div>
        </section>
      ) : null}

      {state && !state.tools.scrcpyFound ? (
        <div className="notice notice-info devices-notice" role="status">
          <div>
            <strong>scrcpy belum terdeteksi.</strong> Fitur deteksi, AVD, dan Wi-Fi ADB tetap aktif.
            Untuk mirroring layar, pasang lewat{" "}
            <code className="devices-inline-code mono">{SCRCPY_INSTALL_CMD}</code> atau atur path di{" "}
            <strong>Tool Paths</strong>.
          </div>
        </div>
      ) : null}

      {state?.scanError ? (
        <div className="notice notice-warn devices-notice" role="alert">
          <div>
            <strong>Catatan pemindaian:</strong> {state.scanError}
          </div>
        </div>
      ) : null}

      {initialLoading && !state ? (
        <section className="panel">
          <div className="panel-body devices-loading-box muted">
            Memindai perangkat Android dan daftar AVD...
          </div>
        </section>
      ) : !tools?.adbFound && !tools?.emulatorFound && devices.length === 0 ? (
        <section className="panel">
          <div className="panel-body devices-empty-state">
            <p className="devices-empty-title">Android SDK / ADB belum ditemukan</p>
            <p className="muted devices-empty-desc">
              Pasang Android Studio / SDK Platform-Tools, atau buka <strong>Tool Paths</strong>{" "}
              untuk menentukan lokasi <span className="mono">Android SDK</span> secara manual.
            </p>
          </div>
        </section>
      ) : devices.length === 0 ? (
        <section className="panel">
          <div className="panel-body devices-empty-state">
            <p className="devices-empty-title">Belum ada perangkat atau AVD yang terdeteksi</p>
            <p className="muted devices-empty-desc">
              Hubungkan ponsel lewat kabel USB (aktifkan USB Debugging), sambungkan via{" "}
              <strong>Wi-Fi ADB</strong>, atau buat AVD di Android Studio lalu tekan{" "}
              <strong>Refresh Devices</strong>.
            </p>
          </div>
        </section>
      ) : (
        <>
          <section className="panel" aria-labelledby="devices-active-heading">
            <div className="panel-header">
              <div className="devices-section-title-row">
                <h3 id="devices-active-heading" className="panel-title">
                  Connected Devices &amp; Active Emulators
                </h3>
                <span className="pill pill-muted mono tabular">{active.length}</span>
              </div>
              {state?.scannedAt ? (
                <span className="devices-scanned-at mono muted">
                  Scanned: {state.scannedAt}
                </span>
              ) : null}
            </div>
            <div className="panel-body devices-card-grid">
              {active.length === 0 ? (
                <div className="devices-group-empty muted">
                  Tidak ada perangkat fisik atau emulator yang sedang berjalan.
                </div>
              ) : (
                active.map(renderCard)
              )}
            </div>
          </section>

          <section className="panel" aria-labelledby="devices-stopped-heading">
            <div className="panel-header">
              <div className="devices-section-title-row">
                <h3 id="devices-stopped-heading" className="panel-title">
                  Stopped AVDs
                </h3>
                <span className="pill pill-muted mono tabular">{stoppedAvds.length}</span>
              </div>
            </div>
            <div className="panel-body devices-card-grid">
              {stoppedAvds.length === 0 ? (
                <div className="devices-group-empty muted">
                  Tidak ada emulator AVD dalam kondisi berhenti.
                </div>
              ) : (
                stoppedAvds.map(renderCard)
              )}
            </div>
          </section>
        </>
      )}
      {logcatTarget && (
        <Suspense fallback={null}>
          <AppLogcatModal
            key={`${logcatTarget.serial}:${logcatTarget.initialAppId ?? ""}`}
            target={logcatTarget}
            windowVisible={windowVisible}
            onClose={() => setLogcatTarget(null)}
            onNotify={onNotify}
          />
        </Suspense>
      )}
    </div>
  );
});
