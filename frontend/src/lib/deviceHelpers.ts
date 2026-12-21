import type {
  MobileConnectionType,
  MobileDevice,
  MobileDevicesState,
  MobileProjectType,
} from "../types/havenamp";

const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;
const WHITESPACE_RE = /\s/;
const IPV4_LIKE_RE = /^[0-9.]+$/;
const IPV4_OCTET_RE = /^(0|[1-9][0-9]{0,2})$/;
const HOSTNAME_LABEL_RE = /^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/;
const IPV6_HEXTET_RE = /^[0-9a-fA-F]{1,4}$/;
const PORT_RE = /^[1-9][0-9]{0,4}$/;
const PAIRING_CODE_RE = /^[0-9]{6}$/;

function isValidIPv4(host: string): boolean {
  const parts = host.split(".");
  if (parts.length !== 4) {
    return false;
  }
  for (const part of parts) {
    if (!IPV4_OCTET_RE.test(part)) {
      return false;
    }
    if (Number(part) > 255) {
      return false;
    }
  }
  return true;
}

function isValidIPv6(host: string): boolean {
  if (!host || !host.includes(":")) {
    return false;
  }
  const halves = host.split("::");
  if (halves.length > 2) {
    return false;
  }

  const countSide = (side: string, allowIPv4Tail: boolean): number => {
    if (!side) {
      return 0;
    }
    const groups = side.split(":");
    let total = 0;
    for (let i = 0; i < groups.length; i++) {
      const g = groups[i];
      if (!g) {
        return -1;
      }
      if (allowIPv4Tail && i === groups.length - 1 && g.includes(".")) {
        if (!isValidIPv4(g)) {
          return -1;
        }
        total += 2;
      } else if (IPV6_HEXTET_RE.test(g)) {
        total += 1;
      } else {
        return -1;
      }
    }
    return total;
  };

  if (halves.length === 1) {
    return countSide(halves[0], true) === 8;
  }

  const leftCount = countSide(halves[0], false);
  const rightCount = countSide(halves[1], true);
  if (leftCount < 0 || rightCount < 0) {
    return false;
  }
  return leftCount + rightCount < 8;
}

function isValidHostname(host: string): boolean {
  if (!host || host.length > 253) {
    return false;
  }
  if (host.startsWith(".") || host.endsWith(".") || host.startsWith("-") || host.endsWith("-")) {
    return false;
  }
  if (host.includes("..")) {
    return false;
  }
  const labels = host.split(".");
  for (const label of labels) {
    if (!HOSTNAME_LABEL_RE.test(label)) {
      return false;
    }
  }
  return true;
}

export function validateWirelessAddress(raw: string): {
  valid: boolean;
  normalized: string;
  error: string;
} {
  const input = raw ?? "";
  if (CONTROL_CHAR_RE.test(input)) {
    return { valid: false, normalized: input.trim(), error: "Alamat mengandung karakter kontrol tidak valid." };
  }
  const normalized = input.trim();
  if (!normalized) {
    return { valid: false, normalized, error: "Alamat IP:Port wajib diisi." };
  }
  if (WHITESPACE_RE.test(normalized)) {
    return { valid: false, normalized, error: "Alamat tidak boleh mengandung spasi." };
  }
  if (normalized.startsWith("-")) {
    return { valid: false, normalized, error: "Alamat tidak boleh diawali tanda '-'." };
  }

  let host = "";
  let portStr = "";

  if (normalized.startsWith("[")) {
    const closeIdx = normalized.indexOf("]");
    if (closeIdx <= 1 || normalized[closeIdx + 1] !== ":") {
      return { valid: false, normalized, error: "Format IPv6 harus [alamat]:port." };
    }
    host = normalized.slice(1, closeIdx);
    portStr = normalized.slice(closeIdx + 2);
    if (!isValidIPv6(host)) {
      return { valid: false, normalized, error: "Alamat IPv6 tidak valid." };
    }
  } else {
    const colonIdx = normalized.lastIndexOf(":");
    if (colonIdx <= 0) {
      return {
        valid: false,
        normalized,
        error: "Sertakan port dengan format IP:Port (contoh: 192.168.1.50:5555).",
      };
    }
    if (normalized.indexOf(":") !== colonIdx) {
      return {
        valid: false,
        normalized,
        error: "Gunakan tanda kurung siku untuk alamat IPv6 (contoh: [::1]:5555).",
      };
    }
    host = normalized.slice(0, colonIdx);
    portStr = normalized.slice(colonIdx + 1);
    const hostOk = IPV4_LIKE_RE.test(host) ? isValidIPv4(host) : isValidHostname(host);
    if (!hostOk) {
      return { valid: false, normalized, error: "Host atau alamat IP tidak valid." };
    }
  }

  if (!PORT_RE.test(portStr)) {
    return { valid: false, normalized, error: "Port harus berupa angka 1–65535." };
  }
  const port = Number(portStr);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    return { valid: false, normalized, error: "Port harus berada di rentang 1–65535." };
  }

  return { valid: true, normalized, error: "" };
}

export function validatePairingCode(raw: string): {
  valid: boolean;
  normalized: string;
  error: string;
} {
  const normalized = (raw ?? "").trim();
  if (!PAIRING_CODE_RE.test(normalized)) {
    return {
      valid: false,
      normalized,
      error: "Kode pairing harus tepat 6 digit angka.",
    };
  }
  return { valid: true, normalized, error: "" };
}

export function getDeviceStatusBadge(state: string): {
  label: string;
  tone: "ok" | "warn" | "err" | "muted";
} {
  const normalized = (state ?? "").trim().toLowerCase();
  if (normalized === "device") {
    return { label: "Online", tone: "ok" };
  }
  if (normalized === "unauthorized") {
    return { label: "Unauthorized", tone: "warn" };
  }
  if (normalized === "offline") {
    return { label: "Offline", tone: "err" };
  }
  if (normalized === "stopped") {
    return { label: "Stopped", tone: "muted" };
  }
  return { label: normalized ? state.trim() : "Unknown", tone: "muted" };
}

export function getConnectionBadge(connection: MobileConnectionType): {
  label: string;
  tone: "accent" | "ok" | "muted";
} {
  if (connection === "usb") {
    return { label: "USB", tone: "accent" };
  }
  if (connection === "wifi") {
    return { label: "Wi-Fi", tone: "ok" };
  }
  return { label: "AVD", tone: "muted" };
}

export function getDeviceHint(device: Pick<MobileDevice, "state" | "connection">): string {
  const normalized = (device.state ?? "").trim().toLowerCase();
  if (normalized === "unauthorized") {
    return "Setujui dialog USB Debugging di layar perangkat Anda, lalu tekan Refresh Devices.";
  }
  if (normalized === "offline") {
    return device.connection === "wifi"
      ? "Perangkat offline. Periksa jaringan Wi-Fi atau sambungkan ulang lewat Wi-Fi ADB, lalu Refresh Devices."
      : "Perangkat offline. Cabut lalu pasang ulang kabel USB, matikan/nyalakan USB Debugging, atau restart ADB.";
  }
  return "";
}

export function partitionMobileDevices(devices: MobileDevice[]): {
  active: MobileDevice[];
  stoppedAvds: MobileDevice[];
} {
  const active: MobileDevice[] = [];
  const stoppedAvds: MobileDevice[] = [];
  for (const device of devices) {
    if (device.connection === "avd" && device.state === "stopped") {
      stoppedAvds.push(device);
    } else {
      active.push(device);
    }
  }
  return { active, stoppedAvds };
}

export function formatDevicesSummary(state: MobileDevicesState | null): string {
  if (!state) {
    return "Memindai perangkat dan emulator...";
  }
  if (!state.tools.adbFound && !state.tools.emulatorFound) {
    return "ADB dan Android Emulator belum terdeteksi. Atur Android SDK Path bila sudah terpasang.";
  }
  if (state.devices.length === 0) {
    return "Belum ada perangkat atau AVD yang terdeteksi.";
  }

  let online = 0;
  let attention = 0;
  let stoppedAvds = 0;
  let activeName = "";

  for (const device of state.devices) {
    if (device.isActive) {
      activeName = device.name || device.serial || device.id;
    }
    if (device.connection === "avd" && device.state === "stopped") {
      stoppedAvds += 1;
    } else if (device.state === "device") {
      online += 1;
    } else if (device.state === "unauthorized" || device.state === "offline") {
      attention += 1;
    }
  }

  const parts: string[] = [];
  if (online > 0) {
    parts.push(`${online} online`);
  }
  if (attention > 0) {
    parts.push(`${attention} perlu perhatian`);
  }
  if (stoppedAvds > 0) {
    parts.push(`${stoppedAvds} AVD berhenti`);
  }
  if (parts.length === 0) {
    parts.push(`${state.devices.length} perangkat`);
  }
  if (activeName) {
    parts.push(`Target: ${activeName}`);
  }
  return parts.join(" · ");
}

const MAX_BRIDGE_PORTS = 8;
const MIN_BRIDGE_PORT = 1024;

/** Parses comma- or whitespace-separated non-privileged TCP ports (1024–65535, unique, max 8). */
export function parseBridgePortsInput(raw: string): {
  valid: boolean;
  ports: number[];
  error: string;
} {
  const input = raw ?? "";
  if (CONTROL_CHAR_RE.test(input)) {
    return { valid: false, ports: [], error: "Ports contain invalid control characters." };
  }
  const trimmed = input.trim();
  if (!trimmed) {
    return { valid: false, ports: [], error: "Enter at least one port (1024–65535)." };
  }

  const tokens = trimmed.split(/[\s,]+/).filter(Boolean);
  if (tokens.length === 0) {
    return { valid: false, ports: [], error: "Enter at least one port (1024–65535)." };
  }

  const seen = new Set<number>();
  const ports: number[] = [];
  for (const token of tokens) {
    if (!PORT_RE.test(token)) {
      return {
        valid: false,
        ports: [],
        error: `Invalid port "${token}". Use integers 1024–65535 without leading zeros.`,
      };
    }
    const port = Number(token);
    if (port > 65535) {
      return { valid: false, ports: [], error: `Port ${token} is out of range (1024–65535).` };
    }
    if (port < MIN_BRIDGE_PORT) {
      return {
        valid: false,
        ports: [],
        error: `Port ${port} (< 1024) memerlukan root di Android. Gunakan port 1024–65535 (mis. 8000, 5173) atau LAN sslip.io untuk port 80/443.`,
      };
    }
    if (seen.has(port)) {
      return { valid: false, ports: [], error: `Duplicate port ${port}.` };
    }
    seen.add(port);
    ports.push(port);
  }

  if (ports.length > MAX_BRIDGE_PORTS) {
    return {
      valid: false,
      ports: [],
      error: `Maximum ${MAX_BRIDGE_PORTS} ports allowed per bridge.`,
    };
  }

  return { valid: true, ports, error: "" };
}

/** Returns the active online Android target with a non-empty serial, or null if none is ready. */
export function resolveActiveOnlineTarget(
  devicesState: MobileDevicesState | null
): MobileDevice | null {
  if (!devicesState || !Array.isArray(devicesState.devices)) {
    return null;
  }
  return (
    devicesState.devices.find(
      (d) => d.isActive && d.state === "device" && Boolean(d.serial)
    ) ?? null
  );
}

/** Returns the serial of the active online Android target, or "" if none is ready. */
export function resolveActiveTargetSerial(devicesState: MobileDevicesState | null): string {
  return resolveActiveOnlineTarget(devicesState)?.serial ?? "";
}

/** Formats the Run on Device button label based on active online target and busy state. */
export function formatRunOnDeviceLabel(
  devicesState: MobileDevicesState | null,
  running: boolean
): string {
  if (running) {
    return "Running...";
  }
  const target = resolveActiveOnlineTarget(devicesState);
  if (target) {
    return `Run on ${target.name || target.serial}`;
  }
  return "Run on Device";
}

/** Maps a mobile project type identifier to its compact display label. */
export function formatMobileProjectTypeLabel(projectType?: MobileProjectType): string {
  if (projectType === "android-gradle") {
    return "Android Gradle";
  }
  if (projectType === "flutter") {
    return "Flutter";
  }
  return "";
}
