import type { ProjectType } from "../types/havenamp";

export const PROJECT_TYPE_PHP: ProjectType = "php";
export const PROJECT_TYPE_PROXY: ProjectType = "proxy";
export const MIN_PROXY_PORT = 1;
export const MAX_PROXY_PORT = 65535;

const DIGITS_ONLY_RE = /^\d+$/;
const MAX_SLUG_LENGTH = 63;

export type ProxyPortValidationResult =
  | { port: number; error: null }
  | { port: null; error: string };

function isValidProxyPortNumber(port?: number | null): port is number {
  return (
    typeof port === "number" &&
    Number.isInteger(port) &&
    port >= MIN_PROXY_PORT &&
    port <= MAX_PROXY_PORT
  );
}

/** Normalizes a project's runtime type, defaulting legacy or unknown entries to "php". */
export function effectiveProjectType(project?: { type?: string | null } | null): ProjectType {
  return (project?.type ?? "").trim().toLowerCase() === PROJECT_TYPE_PROXY
    ? PROJECT_TYPE_PROXY
    : PROJECT_TYPE_PHP;
}

/** Returns true when a project routes traffic via local Nginx reverse proxy. */
export function isProxyProject(project?: { type?: string | null } | null): boolean {
  return effectiveProjectType(project) === PROJECT_TYPE_PROXY;
}

/** Validates a local reverse-proxy target port (strictly integer 1..65535, no Nginx loop). */
export function validateProxyPort(
  rawOrPort: string | number,
  nginxHttpPort?: number,
  nginxHttpsPort?: number
): ProxyPortValidationResult {
  let port: number;

  if (typeof rawOrPort === "number") {
    if (!Number.isFinite(rawOrPort) || !Number.isInteger(rawOrPort)) {
      return {
        port: null,
        error: "Masukkan angka port bulat saja (1–65535), tanpa desimal.",
      };
    }
    port = rawOrPort;
  } else if (typeof rawOrPort === "string") {
    const trimmed = rawOrPort.trim();
    if (!trimmed) {
      return {
        port: null,
        error: "Port target wajib diisi.",
      };
    }
    if (!DIGITS_ONLY_RE.test(trimmed)) {
      return {
        port: null,
        error: "Masukkan angka port bulat saja (1–65535), tanpa host, spasi, atau URL.",
      };
    }
    port = Number(trimmed);
    if (!Number.isSafeInteger(port)) {
      return {
        port: null,
        error: `Port harus berada di rentang ${MIN_PROXY_PORT}–${MAX_PROXY_PORT}.`,
      };
    }
  } else {
    return {
      port: null,
      error: "Port target wajib diisi.",
    };
  }

  if (port < MIN_PROXY_PORT || port > MAX_PROXY_PORT) {
    return {
      port: null,
      error: `Port harus berada di rentang ${MIN_PROXY_PORT}–${MAX_PROXY_PORT}.`,
    };
  }

  if (typeof nginxHttpPort === "number" && nginxHttpPort > 0 && port === nginxHttpPort) {
    return {
      port: null,
      error: `Port ${port} sedang dipakai Nginx HTTP. Pilih port lain agar tidak terjadi loop.`,
    };
  }

  if (typeof nginxHttpsPort === "number" && nginxHttpsPort > 0 && port === nginxHttpsPort) {
    return {
      port: null,
      error: `Port ${port} sedang dipakai Nginx HTTPS. Pilih port lain agar tidak terjadi loop.`,
    };
  }

  return { port, error: null };
}

/** Formats a validated local reverse-proxy upstream host:port locked to 127.0.0.1. */
export function formatProxyUpstream(port?: number | null): string {
  if (!isValidProxyPortNumber(port)) {
    return "-";
  }
  return `127.0.0.1:${port}`;
}

/** Formats the compact badge label shown on reverse-proxy project cards. */
export function formatProxyBadge(port?: number | null): string {
  if (!isValidProxyPortNumber(port)) {
    return "Proxy";
  }
  return `Proxy :${port}`;
}

/** Converts a Windows or POSIX folder path into a valid lowercase .test domain slug (<= 63 chars). */
export function slugifyFolderName(folderPath: string): string {
  const withoutTrailing = folderPath.trim().replace(/[\\/]+$/, "");
  if (!withoutTrailing) {
    return "";
  }
  const parts = withoutTrailing.split(/[\\/]+/);
  const base = parts[parts.length - 1] ?? "";
  const normalized = base
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-+|-+$/g, "");
  return normalized.slice(0, MAX_SLUG_LENGTH).replace(/-+$/, "");
}
