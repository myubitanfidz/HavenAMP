import { useEffect, useRef, useState } from "react";
import type { ToastTone } from "./ToastHost";
import { parseBridgePortsInput } from "../lib/deviceHelpers";
import {
  clearDevicePortBridge,
  formatError,
  setupDevicePortBridge,
} from "../lib/wailsBridge";
import type { MobileDevice } from "../types/havenamp";

interface InlineFeedback {
  tone: "ok" | "err" | "muted";
  text: string;
}

interface DevicePortBridgeFormProps {
  device: MobileDevice;
  panelId: string;
  isBusy: boolean;
  busyAction: string | null;
  onSetBusy: (cardId: string, action: string | null) => void;
  onNotify: (tone: ToastTone, message: string) => void;
  onActionResult: (res: { success: boolean; message: string; warnings?: string[] }) => void;
}

export function DevicePortBridgeForm({
  device,
  panelId,
  isBusy,
  busyAction,
  onSetBusy,
  onNotify,
  onActionResult,
}: DevicePortBridgeFormProps) {
  const [portsInput, setPortsInput] = useState("8000, 5173");
  const [feedback, setFeedback] = useState<InlineFeedback>({ tone: "muted", text: "" });
  const mountedRef = useRef(true);
  const actionInFlightRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const handleApply = async (overridePorts?: number[]) => {
    if (!device.serial || isBusy || actionInFlightRef.current) {
      return;
    }
    let ports: number[];
    if (overridePorts) {
      ports = overridePorts;
      setPortsInput(overridePorts.join(", "));
    } else {
      const parsed = parseBridgePortsInput(portsInput);
      if (!parsed.valid) {
        setFeedback({ tone: "err", text: parsed.error });
        return;
      }
      ports = parsed.ports;
    }

    actionInFlightRef.current = true;
    onSetBusy(device.id, "bridge-apply");
    setFeedback({ tone: "muted", text: `Applying port bridge (${ports.join(", ")})...` });
    try {
      const res = await setupDevicePortBridge(device.serial, ports);
      onActionResult(res);
      if (mountedRef.current) {
        setFeedback({
          tone: res.success ? "ok" : "err",
          text:
            res.message ||
            (res.success ? `Port bridge active: ${ports.join(", ")}.` : "Port bridge failed."),
        });
      }
    } catch (err) {
      const msg = formatError(err);
      if (mountedRef.current) {
        setFeedback({ tone: "err", text: msg });
      }
      onNotify("err", msg);
    } finally {
      actionInFlightRef.current = false;
      onSetBusy(device.id, null);
    }
  };

  const handleClear = async () => {
    if (!device.serial || isBusy || actionInFlightRef.current) {
      return;
    }
    actionInFlightRef.current = true;
    onSetBusy(device.id, "bridge-clear");
    setFeedback({ tone: "muted", text: "Clearing port bridge..." });
    try {
      const res = await clearDevicePortBridge(device.serial);
      onActionResult(res);
      if (mountedRef.current) {
        setFeedback({
          tone: res.success ? "ok" : "err",
          text: res.message || (res.success ? "Port bridge cleared." : "Clear failed."),
        });
      }
    } catch (err) {
      const msg = formatError(err);
      if (mountedRef.current) {
        setFeedback({ tone: "err", text: msg });
      }
      onNotify("err", msg);
    } finally {
      actionInFlightRef.current = false;
      onSetBusy(device.id, null);
    }
  };

  return (
    <form
      id={panelId}
      className="device-port-bridge-box"
      onSubmit={(e) => {
        e.preventDefault();
        void handleApply();
      }}
    >
      <div className="device-port-bridge-row">
        <button
          type="button"
          className="btn btn-xs btn-ghost device-btn"
          aria-label="Apply default ports 8000 and 5173"
          disabled={isBusy}
          onClick={() => void handleApply([8000, 5173])}
        >
          8000, 5173
        </button>
        <input
          type="text"
          className="input-text mono device-port-bridge-input"
          placeholder="8000, 5173, 3000"
          aria-label={`Reverse bridge ports for ${device.name || device.serial}`}
          value={portsInput}
          disabled={isBusy}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setPortsInput(e.target.value)}
        />
        <button
          type="submit"
          className="btn btn-sm btn-primary device-btn device-port-bridge-btn"
          disabled={isBusy}
        >
          {busyAction === "bridge-apply" ? "Applying..." : "Apply"}
        </button>
        <button
          type="button"
          className="btn btn-sm btn-ghost device-btn device-port-bridge-btn"
          disabled={isBusy}
          onClick={() => void handleClear()}
        >
          {busyAction === "bridge-clear" ? "Clearing..." : "Clear"}
        </button>
      </div>
      <div
        className={`device-port-bridge-feedback ${
          feedback.tone === "err" ? "is-error" : feedback.tone === "ok" ? "is-ok" : "muted"
        }`}
        aria-live="polite"
      >
        {feedback.text || "Gunakan port non-privileged >= 1024 (pakai LAN sslip.io untuk port 80/443)."}
      </div>
    </form>
  );
}
