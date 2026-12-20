import type { LANNetworkState, Project } from "../types/havenamp";

const CANONICAL_IPV4_RE = /^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/;
const DNS_LABEL_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const MAX_DOMAIN_LENGTH = 253;
const MIN_PORT = 1;
const MAX_PORT = 65535;
const DEFAULT_HTTP_PORT = 80;
const DEFAULT_HTTPS_PORT = 443;

export interface LANFirewallStatusDisplay {
  tone: "ok" | "warn" | "muted";
  label: string;
  actionLabel: string;
  detail: string;
}

/** Returns true iff raw is a canonical non-reserved IPv4 address suitable for Wi-Fi LAN access. */
export function isValidLANIPv4(raw: string | undefined | null): raw is string {
  if (typeof raw !== "string" || !CANONICAL_IPV4_RE.test(raw)) {
    return false;
  }
  const octets = raw.split(".").map((part) => Number(part));
  if (octets.length !== 4 || octets.some((n) => n < 0 || n > 255)) {
    return false;
  }
  const [a, b] = octets;
  if (a === 0 || a === 127 || a >= 224) {
    return false;
  }
  if (a === 169 && b === 254) {
    return false;
  }
  return true;
}

/** Builds `<label>.<ipv4>.sslip.io` from a local project domain and canonical LAN IPv4. */
export function buildSSLIPDomain(
  projectDomain: string,
  ipv4: string | undefined | null
): string | null {
  if (typeof projectDomain !== "string" || !isValidLANIPv4(ipv4)) {
    return null;
  }
  let base = projectDomain.trim().toLowerCase();
  if (base.endsWith(".test")) {
    base = base.slice(0, -".test".length);
  }
  if (!base) {
    return null;
  }
  const labels = base.split(".");
  if (labels.some((label) => !DNS_LABEL_RE.test(label))) {
    return null;
  }
  const candidate = `${base}.${ipv4}.sslip.io`;
  if (candidate.length > MAX_DOMAIN_LENGTH) {
    return null;
  }
  return candidate;
}

/** Normalizes a TCP port integer in [1, 65535], returning fallback when invalid. */
export function normalizeLANPort(port: number | undefined | null, fallback: number): number {
  return typeof port === "number" &&
    Number.isInteger(port) &&
    port >= MIN_PORT &&
    port <= MAX_PORT
    ? port
    : fallback;
}

/** Builds the shareable Wi-Fi LAN URL for a project using its saved LAN IP (or fallback IP). */
export function buildProjectLANUrl(
  project: Pick<Project, "domain" | "sslEnabled" | "lanIp">,
  httpPort = DEFAULT_HTTP_PORT,
  httpsPort = DEFAULT_HTTPS_PORT,
  fallbackIp = ""
): string | null {
  const ip = isValidLANIPv4(project.lanIp)
    ? project.lanIp
    : isValidLANIPv4(fallbackIp)
      ? fallbackIp
      : "";
  const host = buildSSLIPDomain(project.domain, ip);
  if (!host) {
    return null;
  }
  const useHttps = Boolean(project.sslEnabled);
  const scheme = useHttps ? "https" : "http";
  const defaultPort = useHttps ? DEFAULT_HTTPS_PORT : DEFAULT_HTTP_PORT;
  const port = normalizeLANPort(useHttps ? httpsPort : httpPort, defaultPort);
  return port === defaultPort ? `${scheme}://${host}` : `${scheme}://${host}:${port}`;
}

/** Returns true when a LAN-enabled project's saved IP differs from the active laptop LAN IP. */
export function hasProjectLANIPMismatch(
  project: Pick<Project, "lanAccess" | "lanIp">,
  currentIp: string | undefined | null
): boolean {
  return (
    Boolean(project.lanAccess) &&
    isValidLANIPv4(currentIp) &&
    (project.lanIp ?? "").trim() !== currentIp.trim()
  );
}

/** Counts registered projects that have Wi-Fi LAN access enabled. */
export function countActiveLANProjects(
  projects: ReadonlyArray<Pick<Project, "lanAccess">>
): number {
  let count = 0;
  for (const project of projects) {
    if (project.lanAccess) {
      count += 1;
    }
  }
  return count;
}

/** Counts LAN-enabled projects whose saved IP no longer matches the laptop's current LAN IP. */
export function countStaleLANProjects(
  projects: ReadonlyArray<Pick<Project, "lanAccess" | "lanIp">>,
  currentIp: string | undefined | null
): number {
  let count = 0;
  for (const project of projects) {
    if (hasProjectLANIPMismatch(project, currentIp)) {
      count += 1;
    }
  }
  return count;
}

/** Maps Windows Private Firewall status into pill tone, label, button copy, and tooltip detail. */
export function formatLANFirewallStatus(
  state: Pick<LANNetworkState, "firewallEnabled" | "firewallMessage"> | null
): LANFirewallStatusDisplay {
  if (!state) {
    return {
      tone: "muted",
      label: "Firewall Unknown",
      actionLabel: "Open Private Firewall",
      detail: "Status Windows Firewall (Private) belum dimuat.",
    };
  }
  if (state.firewallEnabled) {
    return {
      tone: "ok",
      label: "Private Firewall Open",
      actionLabel: "Close Firewall",
      detail: state.firewallMessage || "Aturan Firewall profil Private aktif.",
    };
  }
  return {
    tone: "warn",
    label: "Private Firewall Closed",
    actionLabel: "Open Private Firewall",
    detail:
      state.firewallMessage ||
      "Buka Firewall profil Private agar HP di Wi-Fi yang sama bisa terhubung.",
  };
}
